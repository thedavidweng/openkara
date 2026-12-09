package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"strings"
	"time"
)

type driveFile struct {
	ID, Name, MimeType, Size, MD5Checksum, ModifiedTime, HeadRevisionID string
	Parents                                                             []string
	Trashed                                                             bool
}

func (f *driveFile) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID, Name, MimeType, Size, MD5Checksum, ModifiedTime, HeadRevisionID string
		Parents                                                             []string
		Trashed                                                             bool
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.ID, f.Name, f.MimeType, f.Size, f.MD5Checksum, f.ModifiedTime, f.HeadRevisionID, f.Parents, f.Trashed = raw.ID, raw.Name, raw.MimeType, raw.Size, raw.MD5Checksum, raw.ModifiedTime, raw.HeadRevisionID, raw.Parents, raw.Trashed
	return nil
}

type GoogleDriveProvider struct {
	RootFolder, RootPath string
	Tokens               tokenProvider
	APIBase, UploadBase  string
	Client               *http.Client
	rootID               string
	ids                  map[string]string
}

func NewGoogleDriveProvider(rootFolder string, tokens tokenProvider, client *http.Client) *GoogleDriveProvider {
	return &GoogleDriveProvider{RootFolder: rootFolder, Tokens: tokens, APIBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_API_BASE", driveAPIBase), UploadBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", driveUploadBase), Client: httpClientOrDefault(client), ids: map[string]string{}}
}
func (p *GoogleDriveProvider) apiURL(pathname string, query url.Values) string {
	base := strings.TrimRight(p.APIBase, "/") + pathname
	if len(query) != 0 {
		base += "?" + query.Encode()
	}
	return base
}
func (p *GoogleDriveProvider) jsonRequest(ctx context.Context, method, pathname string, payload any, query url.Values) (*http.Response, error) {
	return doJSON(ctx, p.Client, p.Tokens, method, p.apiURL(pathname, query), payload, nil)
}
func (p *GoogleDriveProvider) driveGet(ctx context.Context, pathname string, query url.Values, out any) error {
	resp, err := p.jsonRequest(ctx, http.MethodGet, pathname, nil, query)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPStatusError(resp, "Google Drive")
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
func driveQueryEscape(value string) string { return strings.ReplaceAll(value, `'`, `\'`) }
func (p *GoogleDriveProvider) lookupChild(ctx context.Context, parentID, name string, folders bool) (driveFile, error) {
	mime := "application/vnd.google-apps.folder"
	cond := "mimeType = '" + mime + "'"
	if !folders {
		cond = "mimeType != '" + mime + "'"
	}
	q := url.Values{"q": {fmt.Sprintf("name = '%s' and '%s' in parents and %s and trashed = false", driveQueryEscape(name), parentID, cond)}, "fields": {"files(id,name,mimeType,size,md5Checksum,modifiedTime,headRevisionId,parents,trashed)"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "pageSize": {"10"}}
	var decoded struct {
		Files []driveFile `json:"files"`
	}
	if err := p.driveGet(ctx, "/drive/v3/files", q, &decoded); err != nil {
		return driveFile{}, err
	}
	if len(decoded.Files) == 0 {
		return driveFile{}, ErrNotFound
	}
	return decoded.Files[0], nil
}
func (p *GoogleDriveProvider) createFolder(ctx context.Context, parentID, name string) (string, error) {
	resp, err := p.jsonRequest(ctx, http.MethodPost, "/drive/v3/files", map[string]any{"name": name, "mimeType": "application/vnd.google-apps.folder", "parents": []string{parentID}}, url.Values{"fields": {"id"}, "supportsAllDrives": {"true"}})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", mapHTTPStatusError(resp, "Google Drive")
	}
	var file driveFile
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return "", err
	}
	return file.ID, nil
}
func (p *GoogleDriveProvider) resolveRootID(ctx context.Context) (string, error) {
	if p.rootID != "" {
		return p.rootID, nil
	}
	if p.RootFolder == "" || p.RootFolder == "root" {
		p.rootID = "root"
		return p.rootID, nil
	}
	var file driveFile
	if err := p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(p.RootFolder), url.Values{"fields": {"id,mimeType,trashed"}, "supportsAllDrives": {"true"}}, &file); err == nil && file.ID != "" {
		p.rootID = file.ID
		return file.ID, nil
	}
	parent, err := p.resolveNamedFolder(ctx, "root", p.RootFolder)
	if err != nil {
		return "", err
	}
	p.rootID = parent
	return parent, nil
}
func (p *GoogleDriveProvider) resolveNamedFolder(ctx context.Context, parentID, folderPath string) (string, error) {
	for _, part := range strings.Split(strings.Trim(folderPath, "/"), "/") {
		if part == "" {
			continue
		}
		file, err := p.lookupChild(ctx, parentID, part, true)
		if err == ErrNotFound {
			parentID, err = p.createFolder(ctx, parentID, part)
		} else if err == nil {
			parentID = file.ID
		}
		if err != nil {
			return "", err
		}
	}
	return parentID, nil
}
func (p *GoogleDriveProvider) objectID(ctx context.Context, objectPath string, createParents bool) (parentID, name string, err error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return "", "", err
	}
	parent, err := p.resolveRootID(ctx)
	if err != nil {
		return "", "", err
	}
	dir := path.Dir(objectPath)
	if dir != "." && dir != "/" {
		key := "dir:" + dir
		if id := p.ids[key]; id != "" {
			parent = id
		} else {
			if createParents {
				parent, err = p.resolveNamedFolder(ctx, parent, dir)
			} else {
				for _, part := range strings.Split(dir, "/") {
					var file driveFile
					file, err = p.lookupChild(ctx, parent, part, true)
					if err != nil {
						return "", "", err
					}
					parent = file.ID
				}
			}
			if err != nil {
				return "", "", err
			}
			p.ids[key] = parent
		}
	}
	return parent, path.Base(objectPath), nil
}
func driveRevision(file driveFile) string {
	if file.HeadRevisionID != "" {
		return file.HeadRevisionID
	}
	if file.MD5Checksum != "" {
		return file.MD5Checksum
	}
	return file.ModifiedTime + ":" + file.Size
}
func (p *GoogleDriveProvider) findFile(ctx context.Context, objectPath string) (driveFile, error) {
	parent, name, err := p.objectID(ctx, objectPath, false)
	if err != nil {
		return driveFile{}, err
	}
	file, err := p.lookupChild(ctx, parent, name, false)
	if err != nil {
		return driveFile{}, err
	}
	var full driveFile
	if err := p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(file.ID), url.Values{"fields": {"id,name,mimeType,size,md5Checksum,modifiedTime,headRevisionId,parents,trashed"}, "supportsAllDrives": {"true"}}, &full); err != nil {
		return driveFile{}, err
	}
	return full, nil
}
func (p *GoogleDriveProvider) Stat(ctx context.Context, objectPath string) (string, int64, error) {
	file, err := p.findFile(ctx, objectPath)
	if err != nil {
		return "", 0, err
	}
	var size int64
	fmt.Sscan(file.Size, &size)
	return driveRevision(file), size, nil
}
func (p *GoogleDriveProvider) ReadRange(ctx context.Context, objectPath string, off, n int64) (io.ReadCloser, error) {
	file, err := p.findFile(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{}
	if n >= 0 {
		if n == 0 {
			return io.NopCloser(bytes.NewReader(nil)), nil
		}
		headers["Range"] = fmt.Sprintf("bytes=%d-%d", off, off+n-1)
	} else if off != 0 {
		headers["Range"] = fmt.Sprintf("bytes=%d-", off)
	}
	resp, err := doAuthorized(ctx, p.Client, p.Tokens, http.MethodGet, p.apiURL("/drive/v3/files/"+url.PathEscape(file.ID), url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}), nil, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		defer resp.Body.Close()
		return nil, mapHTTPStatusError(resp, "Google Drive")
	}
	return resp.Body, nil
}
func multipartBody(metadata map[string]any, data []byte) (*bytes.Buffer, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	metaPart, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if err != nil {
		return nil, "", err
	}
	if err := json.NewEncoder(metaPart).Encode(metadata); err != nil {
		return nil, "", err
	}
	mediaPart, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return nil, "", err
	}
	if _, err := mediaPart.Write(data); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return &body, writer.Boundary(), nil
}
func parseDriveResponse(resp *http.Response) (driveFile, error) {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return driveFile{}, mapHTTPStatusError(resp, "Google Drive")
	}
	var file driveFile
	return file, json.NewDecoder(resp.Body).Decode(&file)
}
func (p *GoogleDriveProvider) uploadResumable(ctx context.Context, method, startURL string, data []byte) (driveFile, error) {
	token, err := p.Tokens.token(ctx)
	if err != nil {
		return driveFile{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method, startURL, bytes.NewReader(data))
	if err != nil {
		return driveFile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := httpClientOrDefault(p.Client).Do(req)
	if err != nil {
		return driveFile{}, err
	}
	return parseDriveResponse(resp)
}
func (p *GoogleDriveProvider) upload(ctx context.Context, objectPath string, data []byte, create bool, fileID string) (driveFile, error) {
	if len(data) < 5<<20 {
		if create {
			parent, name, err := p.objectID(ctx, objectPath, true)
			if err != nil {
				return driveFile{}, err
			}
			body, boundary, err := multipartBody(map[string]any{"name": name, "parents": []string{parent}}, data)
			if err != nil {
				return driveFile{}, err
			}
			token, err := p.Tokens.token(ctx)
			if err != nil {
				return driveFile{}, err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.UploadBase, "/")+"/upload/drive/v3/files?uploadType=multipart&fields=id,name,size,md5Checksum,modifiedTime,headRevisionId&supportsAllDrives=true", body)
			if err != nil {
				return driveFile{}, err
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "multipart/related; boundary="+boundary)
			resp, err := httpClientOrDefault(p.Client).Do(req)
			if err != nil {
				return driveFile{}, err
			}
			return parseDriveResponse(resp)
		}
		body, boundary, err := multipartBody(map[string]any{}, data)
		if err != nil {
			return driveFile{}, err
		}
		token, err := p.Tokens.token(ctx)
		if err != nil {
			return driveFile{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPatch, strings.TrimRight(p.UploadBase, "/")+"/upload/drive/v3/files/"+url.PathEscape(fileID)+"?uploadType=multipart&fields=id,name,size,md5Checksum,modifiedTime,headRevisionId&supportsAllDrives=true", body)
		if err != nil {
			return driveFile{}, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "multipart/related; boundary="+boundary)
		resp, err := httpClientOrDefault(p.Client).Do(req)
		if err != nil {
			return driveFile{}, err
		}
		return parseDriveResponse(resp)
	}
	var startResp *http.Response
	var err error
	if create {
		parent, name, oidErr := p.objectID(ctx, objectPath, true)
		if oidErr != nil {
			return driveFile{}, oidErr
		}
		startResp, err = p.jsonRequest(ctx, http.MethodPost, "/upload/drive/v3/files", map[string]any{"name": name, "parents": []string{parent}}, url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}})
	} else {
		startResp, err = p.jsonRequest(ctx, http.MethodPatch, "/upload/drive/v3/files/"+url.PathEscape(fileID), map[string]any{}, url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}})
	}
	if err != nil {
		return driveFile{}, err
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
		return driveFile{}, fmt.Errorf("Google Drive resumable initiation failed with status %d", startResp.StatusCode)
	}
	location := startResp.Header.Get("Location")
	if location == "" {
		return driveFile{}, fmt.Errorf("Google Drive resumable initiation omitted Location")
	}
	method := http.MethodPost
	if !create {
		method = http.MethodPatch
	}
	return p.uploadResumable(ctx, method, location, data)
}
func (p *GoogleDriveProvider) Put(ctx context.Context, objectPath string, r io.Reader, size int64, ifRev string) (string, error) {
	data, err := readAllStore(r, size)
	if err != nil {
		return "", err
	}
	existing, statErr := p.findFile(ctx, objectPath)
	if ifRev == "" {
		if statErr == nil {
			return "", ErrConflict
		}
		if statErr != ErrNotFound {
			return "", statErr
		}
		file, err := p.upload(ctx, objectPath, data, true, "")
		return driveRevision(file), err
	}
	if statErr != nil {
		return "", statErr
	}
	// compare-then-update is not provider-side atomic CAS; Drive has no conditional update precondition for revisions.
	if driveRevision(existing) != ifRev {
		return "", ErrConflict
	}
	file, err := p.upload(ctx, objectPath, data, false, existing.ID)
	return driveRevision(file), err
}
func (p *GoogleDriveProvider) Delete(ctx context.Context, objectPath string) error {
	file, err := p.findFile(ctx, objectPath)
	if err == ErrNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	resp, err := p.jsonRequest(ctx, http.MethodDelete, "/drive/v3/files/"+url.PathEscape(file.ID), nil, url.Values{"supportsAllDrives": {"true"}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPStatusError(resp, "Google Drive")
	}
	return nil
}
func (p *GoogleDriveProvider) ListDirs(ctx context.Context, objectPath string) ([]Dir, error) {
	parent, err := p.resolveRootID(ctx)
	if err != nil {
		return nil, err
	}
	if objectPath != "" {
		for _, part := range strings.Split(strings.Trim(objectPath, "/"), "/") {
			file, err := p.lookupChild(ctx, parent, part, true)
			if err == ErrNotFound {
				return []Dir{}, nil
			}
			if err != nil {
				return nil, err
			}
			parent = file.ID
		}
	}
	q := url.Values{"q": {fmt.Sprintf("'%s' in parents and mimeType = 'application/vnd.google-apps.folder' and trashed = false", parent)}, "fields": {"files(id,name)"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "pageSize": {"1000"}}
	var decoded struct {
		Files []driveFile `json:"files"`
	}
	if err := p.driveGet(ctx, "/drive/v3/files", q, &decoded); err != nil {
		return nil, err
	}
	out := []Dir{}
	for _, file := range decoded.Files {
		out = append(out, Dir{Name: file.Name, Path: strings.Trim(strings.TrimSuffix(objectPath, "/")+"/"+file.Name, "/")})
	}
	return out, nil
}
func (p *GoogleDriveProvider) TestConnection(ctx context.Context) error {
	var decoded struct {
		User struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"user"`
	}
	return p.driveGet(ctx, "/drive/v3/about", url.Values{"fields": {"user"}}, &decoded)
}
func driveAccountID(ctx context.Context, client *http.Client, token string) (string, error) {
	provider := NewGoogleDriveProvider("root", staticTokenProvider(token), client)
	var decoded struct {
		User struct{ EmailAddress, PermissionID string } `json:"user"`
	}
	if err := provider.driveGet(ctx, "/drive/v3/about", url.Values{"fields": {"user"}}, &decoded); err != nil {
		return "", err
	}
	if decoded.User.PermissionID != "" {
		return decoded.User.PermissionID, nil
	}
	return decoded.User.EmailAddress, nil
}
func driveModifiedMS(file driveFile) int64 {
	if parsed, err := time.Parse(time.RFC3339, file.ModifiedTime); err == nil {
		return parsed.UnixMilli()
	}
	return 0
}
