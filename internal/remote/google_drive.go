package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const googleFolderMimeType = "application/vnd.google-apps.folder"

type tokenProvider interface {
	token(context.Context) (string, error)
}

type staticTokenProvider string

func (s staticTokenProvider) token(context.Context) (string, error) { return string(s), nil }

type driveFile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	MimeType       string `json:"mimeType"`
	Size           string `json:"size"`
	ModifiedTime   string `json:"modifiedTime"`
	MD5Checksum    string `json:"md5Checksum"`
	HeadRevisionID string `json:"headRevisionId"`
	ETag           string `json:"etag"`
	Trashed        bool   `json:"trashed"`
}

type driveListResponse struct {
	Files         []driveFile `json:"files"`
	NextPageToken string      `json:"nextPageToken"`
}

// GoogleDriveProvider implements repository storage against Drive REST v3.
// Uploads use resumable sessions. Revisions are the strongest file identity
// Google exposes (ETag/head revision/content hash) and PutCAS rechecks that
// identity immediately before updating.
type GoogleDriveProvider struct {
	RootFolderID string
	Tokens       tokenProvider
	APIBase      string
	Client       *http.Client
}

func NewGoogleDriveProvider(rootFolderID string, tokens tokenProvider, client *http.Client) *GoogleDriveProvider {
	if client == nil {
		client = http.DefaultClient
	}
	return &GoogleDriveProvider{
		RootFolderID: rootFolderID,
		Tokens:       tokens,
		APIBase:      endpointEnv("OPENKARA_GOOGLE_API_BASE", googleDriveAPIBase),
		Client:       client,
	}
}

func (p *GoogleDriveProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *GoogleDriveProvider) request(ctx context.Context, method, url string, body io.Reader, contentType string, headers map[string]string) (*http.Response, error) {
	if p.Tokens == nil {
		return nil, ErrAuthRequired
	}
	token, err := p.Tokens.token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return p.httpClient().Do(req)
}

func driveStatusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	message := strings.TrimSpace(string(body))
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict, http.StatusPreconditionFailed:
		return ErrConflict
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: Google Drive status %d: %s", ErrAuthRequired, resp.StatusCode, message)
	default:
		return fmt.Errorf("Google Drive request failed with status %d: %s", resp.StatusCode, message)
	}
}

func driveRevision(file driveFile) string {
	if file.ETag != "" {
		return normalizeETag(file.ETag)
	}
	if file.HeadRevisionID != "" {
		return file.HeadRevisionID
	}
	if file.MD5Checksum != "" || file.ModifiedTime != "" {
		return file.MD5Checksum + ":" + file.ModifiedTime
	}
	return file.ID
}

func driveSize(file driveFile) uint64 {
	size, _ := strconv.ParseUint(file.Size, 10, 64)
	return size
}

func driveModifiedMS(file driveFile) int64 {
	if parsed, err := time.Parse(time.RFC3339, file.ModifiedTime); err == nil {
		return parsed.UnixMilli()
	}
	return 0
}

func driveMeta(file driveFile) ObjectMeta {
	revision := driveRevision(file)
	return ObjectMeta{Size: driveSize(file), Revision: revision, ETag: revision, ModifiedAtMS: driveModifiedMS(file)}
}

func (p *GoogleDriveProvider) apiURL(endpoint string, query url.Values) string {
	base := strings.TrimRight(p.APIBase, "/")
	if query != nil && len(query) != 0 {
		return base + endpoint + "?" + query.Encode()
	}
	return base + endpoint
}

func (p *GoogleDriveProvider) listChildren(ctx context.Context, parentID string) ([]driveFile, error) {
	files := make([]driveFile, 0)
	pageToken := ""
	for {
		q := fmt.Sprintf("'%s' in parents and trashed=false", parentID)
		query := url.Values{}
		query.Set("q", q)
		query.Set("fields", "nextPageToken,files(id,name,mimeType,size,modifiedTime,md5Checksum,headRevisionId,etag,trashed)")
		query.Set("pageSize", "1000")
		query.Set("supportsAllDrives", "true")
		query.Set("includeItemsFromAllDrives", "true")
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		resp, err := p.request(ctx, http.MethodGet, p.apiURL("/drive/v3/files", query), nil, "", nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := driveStatusError(resp)
			_ = resp.Body.Close()
			return nil, err
		}
		var decoded driveListResponse
		err = json.NewDecoder(resp.Body).Decode(&decoded)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		files = append(files, decoded.Files...)
		if decoded.NextPageToken == "" {
			return files, nil
		}
		pageToken = decoded.NextPageToken
	}
}

func (p *GoogleDriveProvider) findChild(ctx context.Context, parentID, name string) (driveFile, bool, error) {
	children, err := p.listChildren(ctx, parentID)
	if err != nil {
		return driveFile{}, false, err
	}
	for _, child := range children {
		if child.Name == name {
			return child, true, nil
		}
	}
	return driveFile{}, false, nil
}

func (p *GoogleDriveProvider) lookup(ctx context.Context, objectPath string) (driveFile, bool, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return driveFile{}, false, err
	}
	parent := p.RootFolderID
	if parent == "" {
		parent = "root"
	}
	parts := strings.Split(objectPath, "/")
	for index, part := range parts {
		child, found, err := p.findChild(ctx, parent, part)
		if err != nil || !found {
			return driveFile{}, false, err
		}
		if index == len(parts)-1 {
			return child, true, nil
		}
		if child.MimeType != googleFolderMimeType {
			return driveFile{}, false, nil
		}
		parent = child.ID
	}
	return driveFile{}, false, nil
}

func (p *GoogleDriveProvider) createFolder(ctx context.Context, parentID, name string) (driveFile, error) {
	metadata, err := json.Marshal(map[string]any{
		"name":     name,
		"mimeType": googleFolderMimeType,
		"parents":  []string{parentID},
	})
	if err != nil {
		return driveFile{}, err
	}
	resp, err := p.request(ctx, http.MethodPost, p.apiURL("/drive/v3/files", url.Values{"supportsAllDrives": {"true"}}), bytes.NewReader(metadata), "application/json; charset=utf-8", nil)
	if err != nil {
		return driveFile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return driveFile{}, driveStatusError(resp)
	}
	var file driveFile
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return driveFile{}, err
	}
	return file, nil
}

func (p *GoogleDriveProvider) ensureFolder(ctx context.Context, parentID, name string) (driveFile, error) {
	child, found, err := p.findChild(ctx, parentID, name)
	if err != nil {
		return driveFile{}, err
	}
	if found {
		if child.MimeType != googleFolderMimeType {
			return driveFile{}, fmt.Errorf("%w: Drive path component %q is a file", ErrConflict, name)
		}
		return child, nil
	}
	return p.createFolder(ctx, parentID, name)
}

func (p *GoogleDriveProvider) ensurePathParent(ctx context.Context, objectPath string) (string, error) {
	parent := p.RootFolderID
	if parent == "" {
		parent = "root"
	}
	parts := strings.Split(objectPath, "/")
	for _, part := range parts[:len(parts)-1] {
		folder, err := p.ensureFolder(ctx, parent, part)
		if err != nil {
			return "", err
		}
		parent = folder.ID
	}
	return parent, nil
}

func (p *GoogleDriveProvider) EnsureDir(ctx context.Context, dir string) error {
	if dir == "" {
		return nil
	}
	if err := validatePrefix(dir); err != nil {
		return err
	}
	parent := p.RootFolderID
	if parent == "" {
		parent = "root"
	}
	for _, part := range strings.Split(strings.Trim(dir, "/"), "/") {
		folder, err := p.ensureFolder(ctx, parent, part)
		if err != nil {
			return err
		}
		parent = folder.ID
	}
	return nil
}

func (p *GoogleDriveProvider) walk(ctx context.Context, folderID, prefix string, out *[]ListedObject) error {
	children, err := p.listChildren(ctx, folderID)
	if err != nil {
		return err
	}
	for _, child := range children {
		objectPath := child.Name
		if prefix != "" {
			objectPath = prefix + "/" + child.Name
		}
		if child.MimeType == googleFolderMimeType {
			if err := p.walk(ctx, child.ID, objectPath, out); err != nil {
				return err
			}
			continue
		}
		*out = append(*out, ListedObject{Path: objectPath, Meta: driveMeta(child)})
	}
	return nil
}

func (p *GoogleDriveProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	folderID := p.RootFolderID
	if folderID == "" {
		folderID = "root"
	}
	if prefix != "" {
		file, found, err := p.lookup(ctx, strings.TrimSuffix(prefix, "/"))
		if err != nil {
			return nil, err
		}
		if !found {
			return []ListedObject{}, nil
		}
		if file.MimeType != googleFolderMimeType {
			return []ListedObject{}, nil
		}
		folderID = file.ID
	}
	out := make([]ListedObject, 0)
	if err := p.walk(ctx, folderID, prefix, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *GoogleDriveProvider) Get(ctx context.Context, objectPath string) ([]byte, ObjectMeta, error) {
	return p.GetRange(ctx, objectPath, 0, ^uint64(0))
}

func (p *GoogleDriveProvider) GetRange(ctx context.Context, objectPath string, offset, length uint64) ([]byte, ObjectMeta, error) {
	file, found, err := p.lookup(ctx, objectPath)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if !found || file.MimeType == googleFolderMimeType {
		return nil, ObjectMeta{}, ErrNotFound
	}
	if length == 0 {
		return []byte{}, driveMeta(file), nil
	}
	headers := map[string]string{}
	if length != ^uint64(0) {
		headers["Range"] = fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
	} else if offset != 0 {
		headers["Range"] = fmt.Sprintf("bytes=%d-", offset)
	}
	query := url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}
	resp, err := p.request(ctx, http.MethodGet, p.apiURL("/drive/v3/files/"+url.PathEscape(file.ID), query), nil, "", headers)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, ObjectMeta{}, driveStatusError(resp)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if headers["Range"] != "" && resp.StatusCode != http.StatusPartialContent {
		if offset != 0 || uint64(len(data)) > length {
			return nil, ObjectMeta{}, fmt.Errorf("%w: Google Drive ignored Range", ErrIntegrity)
		}
	}
	return data, driveMeta(file), nil
}

func (p *GoogleDriveProvider) initiateResumable(ctx context.Context, endpoint string, metadata []byte, size int) (string, error) {
	query := url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}}
	headers := map[string]string{
		"X-Upload-Content-Length": strconv.Itoa(size),
		"X-Upload-Content-Type":   "application/octet-stream",
	}
	method := http.MethodPost
	if strings.Contains(endpoint, "/files/") {
		method = http.MethodPatch
	}
	resp, err := p.request(ctx, method, p.apiURL(endpoint, query), bytes.NewReader(metadata), "application/json; charset=utf-8", headers)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", driveStatusError(resp)
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return "", fmt.Errorf("%w: Google Drive resumable upload did not return a session URI", ErrIntegrity)
	}
	if strings.HasPrefix(location, "/") {
		location = strings.TrimRight(p.APIBase, "/") + location
	}
	return location, nil
}

func (p *GoogleDriveProvider) uploadResumable(ctx context.Context, sessionURI string, data []byte) (driveFile, error) {
	const chunkSize = 8 << 20
	var file driveFile
	for offset := 0; offset < len(data) || (len(data) == 0 && offset == 0); {
		end := offset + chunkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := data[offset:end]
		headers := map[string]string{
			"Content-Range": fmt.Sprintf("bytes %d-%d/%d", offset, max(end-1, 0), len(data)),
		}
		if len(data) == 0 {
			headers["Content-Range"] = "bytes */0"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, sessionURI, bytes.NewReader(chunk))
		if err != nil {
			return driveFile{}, err
		}
		token, err := p.Tokens.token(ctx)
		if err != nil {
			return driveFile{}, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/octet-stream")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := p.httpClient().Do(req)
		if err != nil {
			return driveFile{}, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return driveFile{}, readErr
		}
		if resp.StatusCode == 308 {
			offset = end
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return driveFile{}, fmt.Errorf("Google Drive resumable upload failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if len(body) != 0 {
			if err := json.Unmarshal(body, &file); err != nil {
				return driveFile{}, fmt.Errorf("parse Google Drive upload response: %w", err)
			}
		}
		break
	}
	return file, nil
}

func (p *GoogleDriveProvider) PutImmutable(ctx context.Context, objectPath string, data []byte) (ObjectMeta, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return ObjectMeta{}, err
	}
	if _, found, err := p.lookup(ctx, objectPath); err != nil {
		return ObjectMeta{}, err
	} else if found {
		return ObjectMeta{}, ErrConflict
	}
	parentID, err := p.ensurePathParent(ctx, objectPath)
	if err != nil {
		return ObjectMeta{}, err
	}
	metadata, err := json.Marshal(map[string]any{"name": path.Base(objectPath), "parents": []string{parentID}})
	if err != nil {
		return ObjectMeta{}, err
	}
	sessionURI, err := p.initiateResumable(ctx, "/upload/drive/v3/files", metadata, len(data))
	if err != nil {
		return ObjectMeta{}, err
	}
	file, err := p.uploadResumable(ctx, sessionURI, data)
	if err != nil {
		return ObjectMeta{}, err
	}
	if file.ID == "" {
		resolved, found, lookupErr := p.lookup(ctx, objectPath)
		if lookupErr != nil || !found {
			return ObjectMeta{}, fmt.Errorf("%w: uploaded Drive object could not be resolved", ErrIntegrity)
		}
		file = resolved
	}
	return driveMeta(file), nil
}

func (p *GoogleDriveProvider) PutCAS(ctx context.Context, objectPath string, data []byte, expectedRevision *string) (ObjectMeta, error) {
	if expectedRevision == nil {
		return p.PutImmutable(ctx, objectPath, data)
	}
	file, found, err := p.lookup(ctx, objectPath)
	if err != nil {
		return ObjectMeta{}, err
	}
	if !found {
		return ObjectMeta{}, ErrConflict
	}
	if driveRevision(file) != *expectedRevision {
		return ObjectMeta{}, ErrConflict
	}
	metadata, err := json.Marshal(map[string]any{})
	if err != nil {
		return ObjectMeta{}, err
	}
	// Drive exposes ETag/head-revision identity rather than a universally
	// documented object-version header for media replacement; rechecking that
	// identity here is the strongest compare-and-swap the API supports.
	sessionURI, err := p.initiateResumable(ctx, "/upload/drive/v3/files/"+url.PathEscape(file.ID), metadata, len(data))
	if err != nil {
		return ObjectMeta{}, err
	}
	uploaded, err := p.uploadResumable(ctx, sessionURI, data)
	if err != nil {
		return ObjectMeta{}, err
	}
	if uploaded.ID == "" {
		uploaded = file
		uploaded.Size = strconv.Itoa(len(data))
		uploaded.HeadRevisionID = ""
		uploaded.ETag = ""
		uploaded.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	}
	return driveMeta(uploaded), nil
}

func (p *GoogleDriveProvider) Delete(ctx context.Context, objectPath string) error {
	file, found, err := p.lookup(ctx, objectPath)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	query := url.Values{"supportsAllDrives": {"true"}}
	resp, err := p.request(ctx, http.MethodDelete, p.apiURL("/drive/v3/files/"+url.PathEscape(file.ID), query), nil, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return driveStatusError(resp)
	}
	return nil
}

func (p *GoogleDriveProvider) TestConnection(ctx context.Context) error {
	query := url.Values{"fields": {"user"}}
	resp, err := p.request(ctx, http.MethodGet, p.apiURL("/drive/v3/about", query), nil, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return driveStatusError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func googleDriveAccountID(ctx context.Context, client *http.Client, token string) (string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointEnv("OPENKARA_GOOGLE_USERINFO_URL", googleDriveUserinfoURL), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Google userinfo failed with status %d", resp.StatusCode)
	}
	var decoded struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return "", err
	}
	if decoded.Sub != "" {
		return decoded.Sub, nil
	}
	return decoded.Email, nil
}

func googleDriveCreateRoot(ctx context.Context, client *http.Client, token, displayName string) (string, error) {
	provider := NewGoogleDriveProvider("root", staticTokenProvider(token), client)
	folder, err := provider.ensureFolder(ctx, "root", displayName)
	if err != nil {
		if errors.Is(err, ErrAuthRequired) {
			return "", err
		}
		return "", err
	}
	return folder.ID, nil
}
