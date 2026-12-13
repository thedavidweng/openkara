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
	"strconv"
	"strings"
)

const driveFileFields = "id,name,size,md5Checksum,modifiedTime,headRevisionId"

type driveFile struct {
	ID, Name, Size, MD5Checksum, ModifiedTime, HeadRevisionID string
	MIMEType                                                  string
}

type GoogleDriveProvider struct {
	rootFolder          string
	tokens              tokenProvider
	apiBase, uploadBase string
	client              *http.Client
	rootID              string
	ids                 map[string]string
}

func NewGoogleDriveProvider(rootFolder string, tokens tokenProvider, client *http.Client) *GoogleDriveProvider {
	return &GoogleDriveProvider{rootFolder: rootFolder, tokens: tokens, apiBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_API_BASE", driveAPIBase), uploadBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", driveUploadBase), client: httpClientOrDefault(client), ids: map[string]string{}}
}
func (p *GoogleDriveProvider) apiURL(pathname string, query url.Values) string {
	base := strings.TrimRight(p.apiBase, "/") + pathname
	if len(query) != 0 {
		base += "?" + query.Encode()
	}
	return base
}
func (p *GoogleDriveProvider) jsonRequest(ctx context.Context, method, pathname string, payload any, query url.Values) (*http.Response, error) {
	return doJSON(ctx, p.client, p.tokens, method, p.apiURL(pathname, query), payload, nil)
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
	folderMIME := "application/vnd.google-apps.folder"
	condition := "mimeType = '" + folderMIME + "'"
	if !folders {
		condition = "mimeType != '" + folderMIME + "'"
	}
	q := url.Values{
		"q":      {fmt.Sprintf("name = '%s' and '%s' in parents and %s and trashed = false", driveQueryEscape(name), parentID, condition)},
		"fields": {"files(" + driveFileFields + ")"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "pageSize": {"10"},
	}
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
	metadata := map[string]any{"name": name, "mimeType": "application/vnd.google-apps.folder", "parents": []string{parentID}}
	resp, err := p.jsonRequest(ctx, http.MethodPost, "/drive/v3/files", metadata, url.Values{"fields": {"id"}, "supportsAllDrives": {"true"}})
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
	if p.rootFolder == "" || p.rootFolder == "root" {
		p.rootID = "root"
		return p.rootID, nil
	}
	var file driveFile
	if err := p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(p.rootFolder), url.Values{"fields": {"id,mimeType,trashed"}, "supportsAllDrives": {"true"}}, &file); err == nil && file.ID != "" {
		p.rootID = file.ID
		return file.ID, nil
	}
	id, err := p.resolveNamedFolder(ctx, "root", p.rootFolder)
	if err == nil {
		p.rootID = id
	}
	return id, err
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
	if dir == "." || dir == "/" {
		return parent, path.Base(objectPath), nil
	}
	key := "dir:" + dir
	if id := p.ids[key]; id != "" {
		return id, path.Base(objectPath), nil
	}
	if createParents {
		parent, err = p.resolveNamedFolder(ctx, parent, dir)
	} else {
		for _, part := range strings.Split(dir, "/") {
			var file driveFile
			if file, err = p.lookupChild(ctx, parent, part, true); err != nil {
				return "", "", err
			}
			parent = file.ID
		}
	}
	if err != nil {
		return "", "", err
	}
	p.ids[key] = parent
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
	err = p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(file.ID), url.Values{"fields": {driveFileFields}, "supportsAllDrives": {"true"}}, &full)
	return full, err
}
func (p *GoogleDriveProvider) Stat(ctx context.Context, objectPath string) (string, int64, error) {
	file, err := p.findFile(ctx, objectPath)
	if err != nil {
		return "", 0, err
	}
	size, _ := strconv.ParseInt(file.Size, 10, 64)
	return driveRevision(file), size, nil
}
func (p *GoogleDriveProvider) ReadRange(ctx context.Context, objectPath string, off, n int64) (io.ReadCloser, error) {
	if n == 0 {
		return emptyRangeReader(), nil
	}
	file, err := p.findFile(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	url := p.apiURL("/drive/v3/files/"+url.PathEscape(file.ID), url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}})
	resp, err := doAuthorized(ctx, p.client, p.tokens, http.MethodGet, url, nil, rangeHeader(off, n))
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
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return driveFile{}, err
	}
	return file, nil
}
func (p *GoogleDriveProvider) uploadMultipart(ctx context.Context, method, uploadURL string, metadata map[string]any, data []byte) (driveFile, error) {
	body, boundary, err := multipartBody(metadata, data)
	if err != nil {
		return driveFile{}, err
	}
	resp, err := doAuthorized(ctx, p.client, p.tokens, method, uploadURL, body, map[string]string{"Content-Type": "multipart/related; boundary=" + boundary})
	if err != nil {
		return driveFile{}, err
	}
	return parseDriveResponse(resp)
}
func (p *GoogleDriveProvider) uploadResumable(ctx context.Context, method, startURL string, data []byte) (driveFile, error) {
	resp, err := doAuthorized(ctx, p.client, p.tokens, method, startURL, bytes.NewReader(data), map[string]string{"Content-Type": "application/octet-stream"})
	if err != nil {
		return driveFile{}, err
	}
	return parseDriveResponse(resp)
}
func (p *GoogleDriveProvider) upload(ctx context.Context, objectPath string, data []byte, create bool, fileID string) (driveFile, error) {
	metadata := map[string]any{}
	method := http.MethodPatch
	pathname := "/upload/drive/v3/files/" + url.PathEscape(fileID)
	if create {
		parent, name, err := p.objectID(ctx, objectPath, true)
		if err != nil {
			return driveFile{}, err
		}
		metadata = map[string]any{"name": name, "parents": []string{parent}}
		method = http.MethodPost
		pathname = "/upload/drive/v3/files"
	}
	base := strings.TrimRight(p.uploadBase, "/")
	if len(data) < 5<<20 {
		return p.uploadMultipart(ctx, method, base+pathname+"?uploadType=multipart&fields=id,name,size,md5Checksum,modifiedTime,headRevisionId&supportsAllDrives=true", metadata, data)
	}
	query := url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}}
	startResp, err := doJSON(ctx, p.client, p.tokens, method, base+pathname+"?"+query.Encode(), metadata, nil)
	if err != nil {
		return driveFile{}, err
	}
	location := startResp.Header.Get("Location")
	_ = startResp.Body.Close()
	if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
		return driveFile{}, fmt.Errorf("Google Drive resumable initiation failed with status %d", startResp.StatusCode)
	}
	if location == "" {
		return driveFile{}, fmt.Errorf("Google Drive resumable initiation omitted Location")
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
func (p *GoogleDriveProvider) ListDirs(ctx context.Context, objectPath string) ([]Dir, error) {
	parent, err := p.resolveRootID(ctx)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.Trim(objectPath, "/"), "/") {
		if part == "" {
			continue
		}
		file, err := p.lookupChild(ctx, parent, part, true)
		if err == ErrNotFound {
			return []Dir{}, nil
		}
		if err != nil {
			return nil, err
		}
		parent = file.ID
	}
	q := url.Values{
		"q":      {fmt.Sprintf("'%s' in parents and mimeType = 'application/vnd.google-apps.folder' and trashed = false", parent)},
		"fields": {"files(id,name)"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "pageSize": {"1000"},
	}
	var decoded struct {
		Files []driveFile `json:"files"`
	}
	if err := p.driveGet(ctx, "/drive/v3/files", q, &decoded); err != nil {
		return nil, err
	}
	out := make([]Dir, 0, len(decoded.Files))
	for _, file := range decoded.Files {
		out = append(out, Dir{Name: file.Name, Path: strings.Trim(strings.TrimSuffix(objectPath, "/")+"/"+file.Name, "/")})
	}
	return out, nil
}

type driveFilesPage struct {
	Files         []driveFile `json:"files"`
	NextPageToken string      `json:"nextPageToken"`
}

func (p *GoogleDriveProvider) driveChildrenPage(ctx context.Context, parentID, pageToken string, pageSize int, name string, foldersOnly bool) (driveFilesPage, error) {
	folderMIME := "application/vnd.google-apps.folder"
	condition := ""
	if foldersOnly {
		condition = " and mimeType = '" + folderMIME + "'"
	}
	nameCondition := ""
	if name != "" {
		nameCondition = "name = '" + driveQueryEscape(name) + "' and "
	}
	q := url.Values{
		"q":      {fmt.Sprintf("%s'%s' in parents%s and trashed = false", nameCondition, parentID, condition)},
		"fields": {"nextPageToken,files(" + driveFileFields + ",mimeType)"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "pageSize": {strconv.Itoa(min(max(pageSize, 1), 1000))},
	}
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	var decoded driveFilesPage
	err := p.driveGet(ctx, "/drive/v3/files", q, &decoded)
	return decoded, err
}

// driveListingFolderIDs deliberately follows every same-named folder. Object
// paths cannot distinguish duplicate Drive folders, but recursive reconciliation
// still sees the files in each of them.
func (p *GoogleDriveProvider) driveListingFolderIDs(ctx context.Context, objectPath string) ([]string, error) {
	root, err := p.resolveRootID(ctx)
	if err != nil {
		return nil, err
	}
	current := []string{root}
	for _, part := range strings.Split(strings.Trim(objectPath, "/"), "/") {
		if part == "" {
			continue
		}
		next := []string{}
		for _, parentID := range current {
			pageToken := ""
			for {
				page, err := p.driveChildrenPage(ctx, parentID, pageToken, 1000, part, true)
				if err != nil {
					return nil, err
				}
				for _, file := range page.Files {
					next = append(next, file.ID)
				}
				pageToken = page.NextPageToken
				if pageToken == "" {
					break
				}
			}
		}
		if len(next) == 0 {
			return []string{}, nil
		}
		current = next
	}
	return current, nil
}

func joinListedPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return strings.TrimSuffix(prefix, "/") + "/" + name
}

func (p *GoogleDriveProvider) listDriveFiles(ctx context.Context, parentID, prefix string, pageSize int, add func(ListedFile) error) error {
	pageToken := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := p.driveChildrenPage(ctx, parentID, pageToken, pageSize, "", false)
		if err != nil {
			return err
		}
		for _, file := range page.Files {
			relative := joinListedPath(prefix, file.Name)
			if file.MIMEType == "application/vnd.google-apps.folder" {
				if err := p.listDriveFiles(ctx, file.ID, relative, pageSize, add); err != nil {
					return err
				}
				continue
			}
			size, _ := strconv.ParseInt(file.Size, 10, 64)
			if err := add(ListedFile{Path: relative, Size: size, Revision: driveRevision(file)}); err != nil {
				return err
			}
		}
		pageToken = page.NextPageToken
		if pageToken == "" {
			return nil
		}
	}
}

func (p *GoogleDriveProvider) ListFiles(ctx context.Context, objectPath string, pageSize int, yield func([]ListedFile) error) error {
	if err := validatePrefix(objectPath); err != nil {
		return err
	}
	roots, err := p.driveListingFolderIDs(ctx, objectPath)
	if err != nil {
		return err
	}
	pageSize = listFilesPageSize(pageSize)
	page := make([]ListedFile, 0, pageSize)
	flush := func() error {
		if len(page) == 0 {
			return nil
		}
		out := append([]ListedFile(nil), page...)
		page = page[:0]
		return yield(out)
	}
	add := func(file ListedFile) error {
		page = append(page, file)
		if len(page) == pageSize {
			return flush()
		}
		return nil
	}
	prefix := strings.Trim(objectPath, "/")
	for _, rootID := range roots {
		if err := p.listDriveFiles(ctx, rootID, prefix, pageSize, add); err != nil {
			return err
		}
	}
	return flush()
}

func driveAccountID(ctx context.Context, client *http.Client, token string) (string, error) {
	provider := NewGoogleDriveProvider("root", staticTokenProvider(token), client)
	var decoded struct {
		User struct{ EmailAddress, PermissionID string } `json:"user"`
	}
	if err := provider.driveGet(ctx, "/drive/v3/about", url.Values{"fields": {"user"}}, &decoded); err != nil {
		return "", err
	}
	return firstNonempty(decoded.User.PermissionID, decoded.User.EmailAddress), nil
}

func (p *GoogleDriveProvider) Delete(ctx context.Context, objectPath string) error {
	if objectPath != "" {
		file, err := p.findFile(ctx, objectPath)
		if err == ErrNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		objectPath = file.ID
	} else {
		if p.rootFolder == "" || p.rootFolder == "root" {
			return fmt.Errorf("refusing to delete the Google Drive root")
		}
		id, err := p.resolveRootID(ctx)
		if err != nil {
			return err
		}
		objectPath = id
	}
	resp, err := p.jsonRequest(ctx, http.MethodDelete, "/drive/v3/files/"+url.PathEscape(objectPath), nil, url.Values{"supportsAllDrives": {"true"}})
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
