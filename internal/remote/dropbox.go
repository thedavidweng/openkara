package remote

import (
	"bytes"
	"context"
	"encoding/json"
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
type DropboxProvider struct {
	RootPath             string
	Tokens               tokenProvider
	APIBase, ContentBase string
	Client               *http.Client
}

func NewDropboxProvider(rootPath string, tokens tokenProvider, client *http.Client) *DropboxProvider {
	return &DropboxProvider{RootPath: NormalizeDropboxRootPath(rootPath, ""), Tokens: tokens, APIBase: endpointEnv("OPENKARA_DROPBOX_API_BASE", dropboxAPIBase), ContentBase: endpointEnv("OPENKARA_DROPBOX_CONTENT_BASE", dropboxContentBase), Client: httpClientOrDefault(client)}
}
func NormalizeDropboxRootPath(rootPath, displayName string) string {
	return cleanRootPath(rootPath, displayName)
}
func slugify(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out strings.Builder
	lastDash := false
	for _, r := range value {
		alnum := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if alnum {
			out.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			out.WriteByte('-')
			lastDash = true
		}
	}
	if result := strings.Trim(out.String(), "-"); result != "" {
		return result
	}
	return "remote-library"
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
	return doJSON(ctx, p.Client, p.Tokens, http.MethodPost, strings.TrimRight(p.APIBase, "/")+endpoint, payload, nil)
}
func (p *DropboxProvider) contentRequest(ctx context.Context, endpoint string, arg any, body io.Reader, headers map[string]string) (*http.Response, error) {
	encoded, err := json.Marshal(arg)
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = bytes.NewReader(nil)
	}
	all := map[string]string{"Dropbox-API-Arg": string(encoded), "Content-Type": "application/octet-stream"}
	for key, value := range headers {
		all[key] = value
	}
	return doAuthorized(ctx, p.Client, p.Tokens, http.MethodPost, strings.TrimRight(p.ContentBase, "/")+endpoint, body, all)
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
func decodeDropboxMetadata(reader io.Reader) (dropboxMetadata, error) {
	var meta dropboxMetadata
	data, err := io.ReadAll(io.LimitReader(reader, 2<<20))
	if err == nil {
		err = json.Unmarshal(data, &meta)
	}
	return meta, err
}
func dropboxError(resp *http.Response) error { return mapHTTPStatusError(resp, "Dropbox") }
func dropboxResponse[T any](resp *http.Response, out *T) error {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return dropboxError(resp)
	}
	return json.NewDecoder(resp.Body).Decode(out)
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
	var meta dropboxMetadata
	return meta, dropboxResponse(resp, &meta)
}
func dropboxRelative(root, remotePath string) (string, bool) {
	root, remotePath = strings.TrimSuffix(root, "/"), strings.TrimSuffix(remotePath, "/")
	if remotePath == root {
		return "", true
	}
	if !strings.HasPrefix(remotePath, root+"/") {
		return "", false
	}
	return strings.TrimPrefix(remotePath, root+"/"), true
}
func (p *DropboxProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	full, err := p.fullPath(prefix)
	if err != nil {
		return nil, err
	}
	out := make([]ListedObject, 0)
	endpoint := "/2/files/list_folder"
	arg := map[string]any{"path": full, "recursive": true, "include_deleted": false, "include_has_explicit_shared_members": false, "include_mounted_folders": true}
	for {
		resp, err := p.rpc(ctx, endpoint, arg)
		if err != nil {
			return nil, err
		}
		var decoded dropboxListResponse
		err = dropboxResponse(resp, &decoded)
		if err != nil {
			if err == ErrNotFound {
				return []ListedObject{}, nil
			}
			return nil, err
		}
		for _, entry := range decoded.Entries {
			remotePath := entry.PathLower
			if remotePath == "" {
				remotePath = entry.PathDisplay
			}
			relative, ok := dropboxRelative(p.RootPath, remotePath)
			if entry.Tag == "file" && ok && relative != "" && pathUnderPrefix(relative, prefix) {
				out = append(out, ListedObject{Path: relative, Meta: dropboxMeta(entry)})
			}
		}
		if !decoded.HasMore {
			return out, nil
		}
		endpoint, arg = "/2/files/list_folder/continue", map[string]any{"cursor": decoded.Cursor}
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
		return []byte{}, dropboxMeta(meta), err
	}
	headers := map[string]string{}
	if length != ^uint64(0) {
		headers["Range"] = fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
	} else if offset != 0 {
		headers["Range"] = fmt.Sprintf("bytes=%d-", offset)
	}
	resp, err := p.contentRequest(ctx, "/2/files/download", map[string]any{"path": full}, nil, headers)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, ObjectMeta{}, dropboxError(resp)
	}
	meta, metaErr := decodeDropboxMetadata(strings.NewReader(resp.Header.Get("Dropbox-API-Result")))
	if metaErr != nil || meta.Rev == "" {
		if stat, err := p.metadata(ctx, objectPath); err == nil {
			meta = stat
		}
	}
	data, err := readRangeResponse(resp, offset, length)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	return data, dropboxMeta(meta), nil
}
func (p *DropboxProvider) uploadSession(ctx context.Context, objectPath string, data []byte, mode any) (dropboxMetadata, error) {
	const chunkSize = 8 << 20
	full, err := p.fullPath(objectPath)
	if err != nil {
		return dropboxMetadata{}, err
	}
	firstLen := min(len(data), chunkSize)
	resp, err := p.contentRequest(ctx, "/2/files/upload_session/start", map[string]any{"close": firstLen == len(data)}, bytes.NewReader(data[:firstLen]), nil)
	if err != nil {
		return dropboxMetadata{}, err
	}
	var started struct {
		SessionID string `json:"session_id"`
	}
	if err := dropboxResponse(resp, &started); err != nil {
		return dropboxMetadata{}, err
	}
	if started.SessionID == "" {
		return dropboxMetadata{}, fmt.Errorf("%w: Dropbox upload session response had no session id", ErrIntegrity)
	}
	for offset := firstLen; offset < len(data); {
		end := min(offset+chunkSize, len(data))
		arg := map[string]any{"cursor": map[string]any{"session_id": started.SessionID, "offset": offset}, "close": end == len(data)}
		resp, err := p.contentRequest(ctx, "/2/files/upload_session/append_v2", arg, bytes.NewReader(data[offset:end]), nil)
		if err != nil {
			return dropboxMetadata{}, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := dropboxError(resp)
			_ = resp.Body.Close()
			return dropboxMetadata{}, err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		offset = end
	}
	arg := map[string]any{"cursor": map[string]any{"session_id": started.SessionID, "offset": len(data)}, "commit": map[string]any{"path": full, "mode": mode, "autorename": false, "mute": true, "strict_conflict": true}}
	resp, err = p.contentRequest(ctx, "/2/files/upload_session/finish", arg, nil, nil)
	if err != nil {
		return dropboxMetadata{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return dropboxMetadata{}, dropboxError(resp)
	}
	return decodeDropboxMetadata(resp.Body)
}
func parentDirs(objectPath string) []string {
	dir := path.Dir(objectPath)
	if dir == "." || dir == "/" {
		return nil
	}
	parts := strings.Split(dir, "/")
	out := make([]string, 0, len(parts))
	for i := range parts {
		out = append(out, strings.Join(parts[:i+1], "/"))
	}
	return out
}
func (p *DropboxProvider) ensureParents(ctx context.Context, objectPath string) error {
	for _, dir := range parentDirs(objectPath) {
		if err := p.EnsureDir(ctx, dir); err != nil {
			return err
		}
	}
	return nil
}
func (p *DropboxProvider) PutImmutable(ctx context.Context, objectPath string, data []byte) (ObjectMeta, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return ObjectMeta{}, err
	}
	if err := p.ensureParents(ctx, objectPath); err != nil {
		return ObjectMeta{}, err
	}
	meta, err := p.uploadSession(ctx, objectPath, data, map[string]any{".tag": "add"})
	return dropboxMeta(meta), err
}
func (p *DropboxProvider) PutCAS(ctx context.Context, objectPath string, data []byte, expectedRevision *string) (ObjectMeta, error) {
	if expectedRevision == nil {
		return p.PutImmutable(ctx, objectPath, data)
	}
	if err := ValidateObjectPath(objectPath); err != nil {
		return ObjectMeta{}, err
	}
	if err := p.ensureParents(ctx, objectPath); err != nil {
		return ObjectMeta{}, err
	}
	meta, err := p.uploadSession(ctx, objectPath, data, map[string]any{".tag": "update", "update": *expectedRevision})
	return dropboxMeta(meta), err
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
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if err := dropboxError(resp); err != ErrNotFound {
			return err
		}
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
		if err := dropboxError(resp); err != ErrConflict {
			return err
		}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
func (p *DropboxProvider) TestConnection(ctx context.Context) error {
	resp, err := p.rpc(ctx, "/2/users/get_current_account", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return dropboxError(resp)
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
	var decoded struct {
		AccountID string `json:"account_id"`
		Email     string `json:"email"`
	}
	if err := dropboxResponse(resp, &decoded); err != nil {
		return "", err
	}
	if decoded.AccountID != "" {
		return decoded.AccountID, nil
	}
	return decoded.Email, nil
}
func dropboxStatusError(resp *http.Response) error { return dropboxError(resp) }
