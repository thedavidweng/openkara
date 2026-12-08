package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
)

type dropboxMetadata struct {
	Tag            string `json:".tag"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	PathLower      string `json:"path_lower"`
	PathDisplay    string `json:"path_display"`
	Rev            string `json:"rev"`
	Size           uint64 `json:"size"`
	ServerModified string `json:"server_modified"`
}

type dropboxListResponse struct {
	Entries []dropboxMetadata `json:"entries"`
	Cursor  string            `json:"cursor"`
	HasMore bool              `json:"has_more"`
}

// DropboxProvider implements repository storage against Dropbox API v2.
// Writes use upload sessions even when they fit in one chunk, and manifest CAS
// is enforced by Dropbox's update-with-revision commit mode.
type DropboxProvider struct {
	RootPath    string
	Tokens      tokenProvider
	APIBase     string
	ContentBase string
	Client      *http.Client
}

func NewDropboxProvider(rootPath string, tokens tokenProvider, client *http.Client) *DropboxProvider {
	if client == nil {
		client = http.DefaultClient
	}
	return &DropboxProvider{
		RootPath:    NormalizeDropboxRootPath(rootPath, ""),
		Tokens:      tokens,
		APIBase:     endpointEnv("OPENKARA_DROPBOX_API_BASE", dropboxAPIBase),
		ContentBase: endpointEnv("OPENKARA_DROPBOX_CONTENT_BASE", dropboxContentBase),
		Client:      client,
	}
}

func NormalizeDropboxRootPath(rootPath, displayName string) string {
	trimmed := strings.TrimSpace(rootPath)
	if trimmed == "" {
		trimmed = displayName
		if trimmed == "" {
			trimmed = "remote-library"
		}
		trimmed = slugify(trimmed)
	}
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		trimmed = "remote-library"
	}
	return "/" + trimmed
}

func slugify(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out strings.Builder
	lastDash := false
	for _, r := range value {
		alnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if alnum {
			out.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			out.WriteByte('-')
			lastDash = true
		}
	}
	result := strings.Trim(out.String(), "-")
	if result == "" {
		return "remote-library"
	}
	return result
}

func (p *DropboxProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *DropboxProvider) fullPath(objectPath string) (string, error) {
	if objectPath != "" {
		if err := ValidateObjectPath(strings.TrimSuffix(objectPath, "/")); err != nil {
			return "", err
		}
	}
	if objectPath == "" {
		return p.RootPath, nil
	}
	return path.Join(p.RootPath, objectPath), nil
}

func (p *DropboxProvider) rpc(ctx context.Context, endpoint string, payload any) (*http.Response, error) {
	if p.Tokens == nil {
		return nil, ErrAuthRequired
	}
	token, err := p.Tokens.token(ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.APIBase, "/")+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return p.httpClient().Do(req)
}

func (p *DropboxProvider) contentRequest(ctx context.Context, base, endpoint string, arg any, body io.Reader, headers map[string]string) (*http.Response, error) {
	if p.Tokens == nil {
		return nil, ErrAuthRequired
	}
	token, err := p.Tokens.token(ctx)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(arg)
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Dropbox-API-Arg", string(encoded))
	req.Header.Set("Content-Type", "application/octet-stream")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return p.httpClient().Do(req)
}

func dropboxStatusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	message := strings.TrimSpace(string(body))
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed || strings.Contains(message, "conflict") || strings.Contains(message, "incorrect_revision") {
		return ErrConflict
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: Dropbox status %d: %s", ErrAuthRequired, resp.StatusCode, message)
	default:
		if strings.Contains(message, "not_found") {
			return ErrNotFound
		}
		return fmt.Errorf("Dropbox request failed with status %d: %s", resp.StatusCode, message)
	}
}

func dropboxModifiedMS(meta dropboxMetadata) int64 {
	if parsed, err := time.Parse(time.RFC3339, meta.ServerModified); err == nil {
		return parsed.UnixMilli()
	}
	return 0
}

func dropboxMeta(meta dropboxMetadata) ObjectMeta {
	return ObjectMeta{Size: meta.Size, Revision: meta.Rev, ETag: meta.Rev, ModifiedAtMS: dropboxModifiedMS(meta)}
}

func decodeDropboxMetadata(data []byte) (dropboxMetadata, error) {
	var meta dropboxMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, err
	}
	return meta, nil
}

func (p *DropboxProvider) metadata(ctx context.Context, objectPath string) (dropboxMetadata, error) {
	full, err := p.fullPath(objectPath)
	if err != nil {
		return dropboxMetadata{}, err
	}
	resp, err := p.rpc(ctx, "/2/files/get_metadata", map[string]any{"path": full, "include_deleted": false})
	if err != nil {
		return dropboxMetadata{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if strings.Contains(string(body), "not_found") {
			return dropboxMetadata{}, ErrNotFound
		}
		return dropboxMetadata{}, ErrConflict
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return dropboxMetadata{}, dropboxStatusError(resp)
	}
	return decodeDropboxMetadataMust(resp.Body)
}

func decodeDropboxMetadataMust(reader io.Reader) (dropboxMetadata, error) {
	data, err := io.ReadAll(io.LimitReader(reader, 2<<20))
	if err != nil {
		return dropboxMetadata{}, err
	}
	return decodeDropboxMetadata(data)
}

func dropboxRelative(root, remotePath string) (string, bool) {
	root = strings.TrimSuffix(root, "/")
	remotePath = strings.TrimSuffix(remotePath, "/")
	if remotePath == root {
		return "", true
	}
	prefix := root + "/"
	if !strings.HasPrefix(remotePath, prefix) {
		return "", false
	}
	return strings.TrimPrefix(remotePath, prefix), true
}

func (p *DropboxProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	full, err := p.fullPath(prefix)
	if err != nil {
		return nil, err
	}
	resp, err := p.rpc(ctx, "/2/files/list_folder", map[string]any{
		"path":                                full,
		"recursive":                           true,
		"include_deleted":                     false,
		"include_has_explicit_shared_members": false,
		"include_mounted_folders":             true,
	})
	if err != nil {
		return nil, err
	}
	out := make([]ListedObject, 0)
	for {
		if resp.StatusCode == http.StatusConflict {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if strings.Contains(string(body), "not_found") {
				return []ListedObject{}, nil
			}
			return nil, ErrConflict
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := dropboxStatusError(resp)
			_ = resp.Body.Close()
			return nil, err
		}
		var decoded dropboxListResponse
		err := json.NewDecoder(resp.Body).Decode(&decoded)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, entry := range decoded.Entries {
			if entry.Tag != "file" {
				continue
			}
			remotePath := entry.PathLower
			if remotePath == "" {
				remotePath = entry.PathDisplay
			}
			relative, ok := dropboxRelative(p.RootPath, remotePath)
			if !ok || relative == "" {
				continue
			}
			if pathUnderPrefix(relative, prefix) {
				out = append(out, ListedObject{Path: relative, Meta: dropboxMeta(entry)})
			}
		}
		if !decoded.HasMore {
			return out, nil
		}
		resp, err = p.rpc(ctx, "/2/files/list_folder/continue", map[string]any{"cursor": decoded.Cursor})
		if err != nil {
			return nil, err
		}
	}
}

func (p *DropboxProvider) Get(ctx context.Context, objectPath string) ([]byte, ObjectMeta, error) {
	return p.GetRange(ctx, objectPath, 0, ^uint64(0))
}

func (p *DropboxProvider) GetRange(ctx context.Context, objectPath string, offset, length uint64) ([]byte, ObjectMeta, error) {
	full, err := p.fullPath(objectPath)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if length == 0 {
		meta, err := p.metadata(ctx, objectPath)
		if err != nil {
			return nil, ObjectMeta{}, err
		}
		return []byte{}, dropboxMeta(meta), nil
	}
	headers := map[string]string{}
	if length != ^uint64(0) {
		headers["Range"] = fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
	} else if offset != 0 {
		headers["Range"] = fmt.Sprintf("bytes=%d-", offset)
	}
	resp, err := p.contentRequest(ctx, p.ContentBase, "/2/files/download", map[string]any{"path": full}, nil, headers)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, ObjectMeta{}, dropboxStatusError(resp)
	}
	result := resp.Header.Get("Dropbox-API-Result")
	meta, err := decodeDropboxMetadata([]byte(result))
	if err != nil || meta.Rev == "" {
		stat, statErr := p.metadata(ctx, objectPath)
		if statErr == nil {
			meta = stat
		}
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if headers["Range"] != "" && resp.StatusCode != http.StatusPartialContent {
		if offset != 0 || uint64(len(data)) > length {
			return nil, ObjectMeta{}, fmt.Errorf("%w: Dropbox ignored Range", ErrIntegrity)
		}
	}
	return data, dropboxMeta(meta), nil
}

type dropboxUploadSessionStart struct {
	SessionID string `json:"session_id"`
}

func (p *DropboxProvider) uploadSession(ctx context.Context, objectPath string, data []byte, mode any) (dropboxMetadata, error) {
	const chunkSize = 8 << 20
	full, err := p.fullPath(objectPath)
	if err != nil {
		return dropboxMetadata{}, err
	}
	firstLen := len(data)
	if firstLen > chunkSize {
		firstLen = chunkSize
	}
	closeStart := firstLen == len(data)
	startResp, err := p.contentRequest(ctx, p.ContentBase, "/2/files/upload_session/start", map[string]any{"close": closeStart}, bytes.NewReader(data[:firstLen]), nil)
	if err != nil {
		return dropboxMetadata{}, err
	}
	if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
		err := dropboxStatusError(startResp)
		_ = startResp.Body.Close()
		return dropboxMetadata{}, err
	}
	var started dropboxUploadSessionStart
	err = json.NewDecoder(startResp.Body).Decode(&started)
	_ = startResp.Body.Close()
	if err != nil {
		return dropboxMetadata{}, err
	}
	if started.SessionID == "" {
		return dropboxMetadata{}, fmt.Errorf("%w: Dropbox upload session response had no session id", ErrIntegrity)
	}
	offset := firstLen
	for offset < len(data) {
		end := offset + chunkSize
		if end > len(data) {
			end = len(data)
		}
		last := end == len(data)
		cursor := map[string]any{"session_id": started.SessionID, "offset": offset}
		var endpoint string
		var arg map[string]any
		if last {
			endpoint = "/2/files/upload_session/append_v2"
			arg = map[string]any{"cursor": cursor, "close": true}
		} else {
			endpoint = "/2/files/upload_session/append_v2"
			arg = map[string]any{"cursor": cursor, "close": false}
		}
		resp, err := p.contentRequest(ctx, p.ContentBase, endpoint, arg, bytes.NewReader(data[offset:end]), nil)
		if err != nil {
			return dropboxMetadata{}, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := dropboxStatusError(resp)
			_ = resp.Body.Close()
			return dropboxMetadata{}, err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		offset = end
	}
	commit := map[string]any{
		"path":            full,
		"mode":            mode,
		"autorename":      false,
		"mute":            true,
		"strict_conflict": true,
	}
	finishArg := map[string]any{
		"cursor": map[string]any{"session_id": started.SessionID, "offset": len(data)},
		"commit": commit,
	}
	finishResp, err := p.contentRequest(ctx, p.ContentBase, "/2/files/upload_session/finish", finishArg, nil, nil)
	if err != nil {
		return dropboxMetadata{}, err
	}
	defer finishResp.Body.Close()
	if finishResp.StatusCode < 200 || finishResp.StatusCode >= 300 {
		return dropboxMetadata{}, dropboxStatusError(finishResp)
	}
	return decodeDropboxMetadataMust(finishResp.Body)
}

func (p *DropboxProvider) parentDirs(objectPath string) []string {
	dir := path.Dir(objectPath)
	if dir == "." || dir == "/" {
		return nil
	}
	parts := strings.Split(dir, "/")
	out := make([]string, 0, len(parts))
	current := ""
	for _, part := range parts {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		out = append(out, current)
	}
	return out
}

func (p *DropboxProvider) PutImmutable(ctx context.Context, objectPath string, data []byte) (ObjectMeta, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return ObjectMeta{}, err
	}
	for _, dir := range p.parentDirs(objectPath) {
		if err := p.EnsureDir(ctx, dir); err != nil {
			return ObjectMeta{}, err
		}
	}
	meta, err := p.uploadSession(ctx, objectPath, data, map[string]any{".tag": "add"})
	if err != nil {
		return ObjectMeta{}, err
	}
	return dropboxMeta(meta), nil
}

func (p *DropboxProvider) PutCAS(ctx context.Context, objectPath string, data []byte, expectedRevision *string) (ObjectMeta, error) {
	if expectedRevision == nil {
		return p.PutImmutable(ctx, objectPath, data)
	}
	for _, dir := range p.parentDirs(objectPath) {
		if err := p.EnsureDir(ctx, dir); err != nil {
			return ObjectMeta{}, err
		}
	}
	meta, err := p.uploadSession(ctx, objectPath, data, map[string]any{".tag": "update", "update": *expectedRevision})
	if err != nil {
		return ObjectMeta{}, err
	}
	return dropboxMeta(meta), nil
}

func (p *DropboxProvider) Delete(ctx context.Context, objectPath string) error {
	full, err := p.fullPath(objectPath)
	if err != nil {
		return err
	}
	resp, err := p.rpc(ctx, "/2/files/delete_v2", map[string]any{"path": full})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if strings.Contains(string(body), "not_found") {
			return nil
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return dropboxStatusError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (p *DropboxProvider) EnsureDir(ctx context.Context, dir string) error {
	if dir != "" {
		if err := validatePrefix(dir); err != nil {
			return err
		}
	}
	full, err := p.fullPath(dir)
	if err != nil {
		return err
	}
	resp, err := p.rpc(ctx, "/2/files/create_folder_v2", map[string]any{"path": full, "autorename": false})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusConflict && strings.Contains(string(body), "conflict") {
			return nil
		}
		return dropboxStatusErrorBytes(resp.StatusCode, body)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func dropboxStatusErrorBytes(status int, body []byte) error {
	message := strings.TrimSpace(string(body))
	if status == http.StatusConflict || strings.Contains(message, "conflict") || strings.Contains(message, "incorrect_revision") {
		if strings.Contains(message, "not_found") {
			return ErrNotFound
		}
		return ErrConflict
	}
	if status == http.StatusNotFound || strings.Contains(message, "not_found") {
		return ErrNotFound
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return fmt.Errorf("%w: Dropbox status %d: %s", ErrAuthRequired, status, message)
	}
	return fmt.Errorf("Dropbox request failed with status %d: %s", status, message)
}

func (p *DropboxProvider) TestConnection(ctx context.Context) error {
	resp, err := p.rpc(ctx, "/2/users/get_current_account", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return dropboxStatusError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func dropboxAccountID(ctx context.Context, client *http.Client, token string) (string, error) {
	provider := NewDropboxProvider("/probe", staticTokenProvider(token), client)
	resp, err := provider.rpc(ctx, "/2/users/get_current_account", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", dropboxStatusError(resp)
	}
	var decoded struct {
		AccountID string `json:"account_id"`
		Email     string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return "", err
	}
	if decoded.AccountID != "" {
		return decoded.AccountID, nil
	}
	return decoded.Email, nil
}

func dropboxEnsureRoot(ctx context.Context, client *http.Client, token, displayName string) (string, error) {
	root := NormalizeDropboxRootPath("", displayName)
	provider := NewDropboxProvider(root, staticTokenProvider(token), client)
	resp, err := provider.rpc(ctx, "/2/files/create_folder_v2", map[string]any{"path": root, "autorename": false})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusConflict && strings.Contains(string(body), "conflict") {
			return root, nil
		}
		if errors.Is(dropboxStatusErrorBytes(resp.StatusCode, body), ErrNotFound) {
			return "", dropboxStatusErrorBytes(resp.StatusCode, body)
		}
		return "", dropboxStatusErrorBytes(resp.StatusCode, body)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return root, nil
}
