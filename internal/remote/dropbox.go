package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strings"
)

type dropboxMetadata struct {
	Tag         string `json:".tag"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Rev         string `json:"rev"`
	Size        int64  `json:"size"`
	PathDisplay string `json:"path_display"`
}
type dropboxListResponse struct {
	Entries []dropboxMetadata `json:"entries"`
	Cursor  string            `json:"cursor"`
	HasMore bool              `json:"has_more"`
}

type DropboxProvider struct {
	RootPath             string
	Tokens               tokenProvider
	APIBase, ContentBase string
	Client               *http.Client
}

func NewDropboxProvider(rootPath string, tokens tokenProvider, client *http.Client) *DropboxProvider {
	return &DropboxProvider{RootPath: cleanRootPath(rootPath, ""), Tokens: tokens, APIBase: endpointEnv("OPENKARA_DROPBOX_API_BASE", dropboxAPIBase), ContentBase: endpointEnv("OPENKARA_DROPBOX_CONTENT_BASE", dropboxContentBase), Client: httpClientOrDefault(client)}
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
func dropboxResponse[T any](resp *http.Response, out *T) error {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPStatusError(resp, "Dropbox")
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
func (p *DropboxProvider) Stat(ctx context.Context, objectPath string) (string, int64, error) {
	meta, err := p.metadata(ctx, objectPath)
	if err != nil || meta.Tag == "folder" {
		if err == nil {
			err = ErrNotFound
		}
		return "", 0, err
	}
	return meta.Rev, meta.Size, nil
}
func (p *DropboxProvider) ReadRange(ctx context.Context, objectPath string, off, n int64) (io.ReadCloser, error) {
	full, err := p.fullPath(objectPath)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return emptyRangeReader(), nil
	}
	headers := rangeHeader(off, n)
	resp, err := p.contentRequest(ctx, "/2/files/download", map[string]any{"path": full}, nil, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		defer resp.Body.Close()
		return nil, mapHTTPStatusError(resp, "Dropbox")
	}
	return resp.Body, nil
}
func decodeDropboxMetadata(reader io.Reader) (dropboxMetadata, error) {
	var meta dropboxMetadata
	data, err := io.ReadAll(io.LimitReader(reader, 2<<20))
	if err == nil {
		err = json.Unmarshal(data, &meta)
	}
	return meta, err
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
	for offset := firstLen; offset < len(data); {
		end := min(offset+chunkSize, len(data))
		arg := map[string]any{"cursor": map[string]any{"session_id": started.SessionID, "offset": offset}, "close": end == len(data)}
		resp, err := p.contentRequest(ctx, "/2/files/upload_session/append_v2", arg, bytes.NewReader(data[offset:end]), nil)
		if err != nil {
			return dropboxMetadata{}, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := mapHTTPStatusError(resp, "Dropbox")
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
		return dropboxMetadata{}, mapHTTPStatusError(resp, "Dropbox")
	}
	return decodeDropboxMetadata(resp.Body)
}
func directoryChain(dir string) []string {
	if dir == "" || dir == "." || dir == "/" {
		return nil
	}
	parts := strings.Split(strings.Trim(dir, "/"), "/")
	out := make([]string, 0, len(parts))
	for i := range parts {
		out = append(out, strings.Join(parts[:i+1], "/"))
	}
	return out
}
func parentDirs(objectPath string) []string { return directoryChain(path.Dir(objectPath)) }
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
		if err := mapHTTPStatusError(resp, "Dropbox"); err != ErrConflict {
			return err
		}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
func (p *DropboxProvider) ensureParents(ctx context.Context, objectPath string) error {
	for _, dir := range parentDirs(objectPath) {
		if err := p.EnsureDir(ctx, dir); err != nil {
			return err
		}
	}
	return nil
}
func (p *DropboxProvider) Put(ctx context.Context, objectPath string, r io.Reader, size int64, ifRev string) (string, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return "", err
	}
	data, err := readAllStore(r, size)
	if err != nil {
		return "", err
	}
	if err := p.ensureParents(ctx, objectPath); err != nil {
		return "", err
	}
	mode := any(map[string]any{".tag": "add"})
	if ifRev != "" {
		mode = map[string]any{".tag": "update", "update": ifRev}
	}
	meta, err := p.uploadSession(ctx, objectPath, data, mode)
	return meta.Rev, err
}
func (p *DropboxProvider) listEntries(ctx context.Context, objectPath string) ([]dropboxMetadata, error) {
	if err := validatePrefix(objectPath); err != nil {
		return nil, err
	}
	full, err := p.fullPath(objectPath)
	if err != nil {
		return nil, err
	}
	entries := []dropboxMetadata{}
	endpoint := "/2/files/list_folder"
	arg := map[string]any{"path": full, "recursive": false, "include_deleted": false, "include_mounted_folders": true}
	for {
		resp, err := p.rpc(ctx, endpoint, arg)
		if err != nil {
			return nil, err
		}
		var decoded dropboxListResponse
		if err = dropboxResponse(resp, &decoded); err != nil {
			return nil, err
		}
		entries = append(entries, decoded.Entries...)
		if !decoded.HasMore {
			return entries, nil
		}
		endpoint, arg = "/2/files/list_folder/continue", map[string]any{"cursor": decoded.Cursor}
	}
}

func (p *DropboxProvider) ListDirs(ctx context.Context, objectPath string) ([]Dir, error) {
	entries, err := p.listEntries(ctx, objectPath)
	if err == ErrNotFound {
		return []Dir{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Dir{}
	for _, entry := range entries {
		if entry.Tag == "folder" {
			name := entry.Name
			out = append(out, Dir{Name: name, Path: strings.Trim(strings.TrimSuffix(objectPath, "/")+"/"+name, "/")})
		}
	}
	return out, nil
}

func dropboxRelativePath(root, display string) (string, bool) {
	if len(display) <= len(root) || !strings.EqualFold(display[:len(root)], root) || display[len(root)] != '/' {
		return "", false
	}
	return display[len(root)+1:], true
}

func (p *DropboxProvider) ListFiles(ctx context.Context, objectPath string, pageSize int, yield func([]ListedFile) error) error {
	if err := validatePrefix(objectPath); err != nil {
		return err
	}
	full, err := p.fullPath(objectPath)
	if err != nil {
		return err
	}
	pageSize = listFilesPageSize(pageSize)
	endpoint := "/2/files/list_folder"
	arg := map[string]any{"path": full, "recursive": true, "include_deleted": false, "include_mounted_folders": true, "limit": pageSize}
	for {
		resp, err := p.rpc(ctx, endpoint, arg)
		if err != nil {
			return err
		}
		var decoded dropboxListResponse
		if err = dropboxResponse(resp, &decoded); err != nil {
			if err == ErrNotFound {
				return nil
			}
			return err
		}
		page := make([]ListedFile, 0, min(pageSize, len(decoded.Entries)))
		flush := func() error {
			if len(page) == 0 {
				return nil
			}
			out := append([]ListedFile(nil), page...)
			page = page[:0]
			return yield(out)
		}
		for _, entry := range decoded.Entries {
			if entry.Tag != "file" {
				continue
			}
			relative, ok := dropboxRelativePath(p.RootPath, entry.PathDisplay)
			if !ok {
				continue
			}
			page = append(page, ListedFile{Path: relative, Size: entry.Size, Revision: entry.Rev})
			if len(page) == pageSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
		if !decoded.HasMore {
			return nil
		}
		endpoint, arg = "/2/files/list_folder/continue", map[string]any{"cursor": decoded.Cursor}
	}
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

func (p *DropboxProvider) deleteObject(ctx context.Context, objectPath string) error {
	full, err := p.fullPath(objectPath)
	if err != nil {
		return err
	}
	resp, err := p.rpc(ctx, "/2/files/delete_v2", map[string]any{"path": full})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPStatusError(resp, "Dropbox")
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (p *DropboxProvider) DeleteFolderIfEmpty(ctx context.Context, objectPath string) error {
	entries, err := p.listEntries(ctx, objectPath)
	if err == ErrNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return nil
	}
	return p.deleteObject(ctx, objectPath)
}

func (p *DropboxProvider) Delete(ctx context.Context, objectPath string) error {
	if objectPath == "" {
		return p.DeleteFolderIfEmpty(ctx, objectPath)
	}
	return p.deleteObject(ctx, objectPath)
}
