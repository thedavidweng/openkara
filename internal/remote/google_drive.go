package remote

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const driveFileFields = "id,name,size,md5Checksum,createdTime,modifiedTime,headRevisionId"
const driveFolderMIME = "application/vnd.google-apps.folder"

type driveFile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Size           string `json:"size"`
	MD5Checksum    string `json:"md5Checksum"`
	CreatedTime    string `json:"createdTime"`
	ModifiedTime   string `json:"modifiedTime"`
	HeadRevisionID string `json:"headRevisionId"`
	MIMEType       string `json:"mimeType"`
}

// ObjectChoice is one duplicate remote object a user can explicitly adopt.
type ObjectChoice struct {
	ID           string
	Size         int64
	ModifiedTime time.Time
}

type driveFolderSet struct {
	createID string
	ids      []string
}

type GoogleDriveProvider struct {
	rootFolder          string
	tokens              tokenProvider
	apiBase, uploadBase string
	client              *http.Client

	stateMu        sync.Mutex
	objectIDs      map[string]string
	ownedObjectIDs map[string]string
}

func NewGoogleDriveProvider(rootFolder string, tokens tokenProvider, client *http.Client) *GoogleDriveProvider {
	return &GoogleDriveProvider{rootFolder: rootFolder, tokens: tokens, apiBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_API_BASE", driveAPIBase), uploadBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", driveUploadBase), client: httpClientOrDefault(client), objectIDs: map[string]string{}, ownedObjectIDs: map[string]string{}}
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

func (p *GoogleDriveProvider) queryFiles(ctx context.Context, q string) ([]driveFile, error) {
	query := url.Values{
		"q":      {q},
		"fields": {"nextPageToken,files(" + driveFileFields + ")"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "pageSize": {"1000"},
	}
	out := []driveFile{}
	for {
		var decoded struct {
			Files         []driveFile `json:"files"`
			NextPageToken string      `json:"nextPageToken"`
		}
		if err := p.driveGet(ctx, "/drive/v3/files", query, &decoded); err != nil {
			return nil, err
		}
		out = append(out, decoded.Files...)
		if decoded.NextPageToken == "" {
			return out, nil
		}
		query.Set("pageToken", decoded.NextPageToken)
	}
}
func dedupeDriveFiles(files []driveFile) []driveFile {
	seen := map[string]bool{}
	out := make([]driveFile, 0, len(files))
	for _, file := range files {
		if file.ID == "" || seen[file.ID] {
			continue
		}
		seen[file.ID] = true
		out = append(out, file)
	}
	return out
}
func (p *GoogleDriveProvider) lookupChildren(ctx context.Context, parentIDs []string, name string, folders bool) ([]driveFile, error) {
	condition := "mimeType = '" + driveFolderMIME + "'"
	if !folders {
		condition = "mimeType != '" + driveFolderMIME + "'"
	}
	out := []driveFile{}
	for _, parentID := range parentIDs {
		files, err := p.queryFiles(ctx, fmt.Sprintf("name = '%s' and '%s' in parents and %s and trashed = false", driveQueryEscape(name), parentID, condition))
		if err != nil {
			return nil, err
		}
		out = append(out, files...)
	}
	return dedupeDriveFiles(out), nil
}
func (p *GoogleDriveProvider) allChildren(ctx context.Context, parentID string) ([]driveFile, error) {
	return p.queryFiles(ctx, fmt.Sprintf("'%s' in parents and trashed = false", parentID))
}
func driveTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, value)
	return parsed
}
func driveCreatedLess(a, b driveFile) bool {
	at, bt := driveTime(a.CreatedTime), driveTime(b.CreatedTime)
	if !at.Equal(bt) {
		if at.IsZero() {
			return false
		}
		if bt.IsZero() {
			return true
		}
		return at.Before(bt)
	}
	return a.ID < b.ID
}
func driveModifiedLess(a, b driveFile) bool {
	at, bt := driveTime(a.ModifiedTime), driveTime(b.ModifiedTime)
	if !at.Equal(bt) {
		if at.IsZero() {
			return true
		}
		if bt.IsZero() {
			return false
		}
		return at.Before(bt)
	}
	return a.ID < b.ID
}
func newestDriveFile(files []driveFile) driveFile {
	newest := files[0]
	for _, file := range files[1:] {
		if driveModifiedLess(newest, file) {
			newest = file
		}
	}
	return newest
}
func folderSetFromMatches(matches []driveFile) driveFolderSet {
	oldest := matches[0]
	ids := make([]string, 0, len(matches))
	for _, file := range matches {
		if driveCreatedLess(file, oldest) {
			oldest = file
		}
		ids = append(ids, file.ID)
	}
	return driveFolderSet{createID: oldest.ID, ids: dedupeStrings(ids)}
}
func dedupeStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
func singleFolderSet(id string) driveFolderSet {
	return driveFolderSet{createID: id, ids: []string{id}}
}

func (p *GoogleDriveProvider) createFolder(ctx context.Context, parentID, name string) (string, error) {
	metadata := map[string]any{"name": name, "mimeType": driveFolderMIME, "parents": []string{parentID}}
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
func (p *GoogleDriveProvider) resolveRootSet(ctx context.Context, createMissing bool) (driveFolderSet, error) {
	if p.rootFolder == "" || p.rootFolder == "root" {
		return singleFolderSet("root"), nil
	}
	var file driveFile
	if err := p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(p.rootFolder), url.Values{"fields": {"id,mimeType,trashed"}, "supportsAllDrives": {"true"}}, &file); err == nil && file.ID != "" {
		return singleFolderSet(file.ID), nil
	}
	return p.resolveNamedFolderSet(ctx, singleFolderSet("root"), p.rootFolder, createMissing)
}

func (p *GoogleDriveProvider) resolveNamedFolderSet(ctx context.Context, parent driveFolderSet, folderPath string, createMissing bool) (driveFolderSet, error) {
	current := parent
	for _, part := range strings.Split(strings.Trim(folderPath, "/"), "/") {
		if part == "" {
			continue
		}
		matches, err := p.lookupChildren(ctx, current.ids, part, true)
		if err != nil {
			return driveFolderSet{}, err
		}
		if len(matches) == 0 {
			if !createMissing {
				return driveFolderSet{}, ErrNotFound
			}
			id, err := p.createFolder(ctx, current.createID, part)
			if err != nil {
				return driveFolderSet{}, err
			}
			matches = []driveFile{{ID: id, Name: part}}
		}
		current = folderSetFromMatches(matches)
	}
	return current, nil
}
func (p *GoogleDriveProvider) objectID(ctx context.Context, objectPath string, createParents bool) (driveFolderSet, string, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return driveFolderSet{}, "", err
	}
	parent, err := p.resolveRootSet(ctx, createParents)
	if err != nil {
		return driveFolderSet{}, "", err
	}
	dir := path.Dir(objectPath)
	if dir == "." || dir == "/" {
		return parent, path.Base(objectPath), nil
	}
	parent, err = p.resolveNamedFolderSet(ctx, parent, dir, createParents)
	if err != nil {
		return driveFolderSet{}, "", err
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

type driveAmbiguityError struct {
	objectPath string
	files      []driveFile
}

func (e *driveAmbiguityError) Error() string {
	return fmt.Sprintf("%v: %s has %d Google Drive files with the same name", ErrChoiceNeeded, e.objectPath, len(e.files))
}
func (e *driveAmbiguityError) Unwrap() error { return ErrChoiceNeeded }

func mediaMD5FromPath(objectPath string) string {
	base := strings.TrimSuffix(path.Base(objectPath), path.Ext(objectPath))
	if len(base) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(base); err != nil {
		return ""
	}
	return strings.ToLower(base)
}
func (p *GoogleDriveProvider) rememberedObjectID(objectPath string) string {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.objectIDs[objectPath]
}
func (p *GoogleDriveProvider) rememberObjectID(objectPath, id string) {
	if id == "" {
		return
	}
	p.stateMu.Lock()
	p.objectIDs[objectPath] = id
	p.stateMu.Unlock()
}

// SetRememberedObjectIDs restores the per-path Drive file choices persisted in sync state.
func (p *GoogleDriveProvider) SetRememberedObjectIDs(ids map[string]string) {
	copy := map[string]string{}
	for path, id := range ids {
		if path != "" && id != "" {
			copy[path] = id
		}
	}
	p.stateMu.Lock()
	p.objectIDs = copy
	p.stateMu.Unlock()
}

// RememberedObjectIDs returns a copy of the per-path Drive file choices.
func (p *GoogleDriveProvider) RememberedObjectIDs() map[string]string {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	out := make(map[string]string, len(p.objectIDs))
	for path, id := range p.objectIDs {
		out[path] = id
	}
	return out
}

func (p *GoogleDriveProvider) rememberedOwnedObjectID(objectPath string) string {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.ownedObjectIDs[objectPath]
}
func (p *GoogleDriveProvider) rememberOwnedObjectID(objectPath, id string) {
	if id == "" {
		return
	}
	p.stateMu.Lock()
	p.ownedObjectIDs[objectPath] = id
	p.stateMu.Unlock()
}

// SetOwnedObjectIDs restores the Drive files created or overwritten by OpenKara.
func (p *GoogleDriveProvider) SetOwnedObjectIDs(ids map[string]string) {
	copy := map[string]string{}
	for path, id := range ids {
		if path != "" && id != "" {
			copy[path] = id
		}
	}
	p.stateMu.Lock()
	p.ownedObjectIDs = copy
	p.stateMu.Unlock()
}

// OwnedObjectIDs returns the files deletion may remove. Lookup-only duplicate
// selections deliberately do not enter this map.
func (p *GoogleDriveProvider) OwnedObjectIDs() map[string]string {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	out := make(map[string]string, len(p.ownedObjectIDs))
	for path, id := range p.ownedObjectIDs {
		out[path] = id
	}
	return out
}

func (p *GoogleDriveProvider) selectFile(objectPath string, candidates []driveFile) (driveFile, error) {
	if len(candidates) == 0 {
		return driveFile{}, ErrNotFound
	}
	if remembered := p.rememberedObjectID(objectPath); remembered != "" {
		for _, file := range candidates {
			if file.ID == remembered {
				return file, nil
			}
		}
	}
	if len(candidates) > 1 && objectPath == snapshotObject {
		return driveFile{}, &driveAmbiguityError{objectPath: objectPath, files: append([]driveFile(nil), candidates...)}
	}
	pool := candidates
	if expectedMD5 := mediaMD5FromPath(objectPath); expectedMD5 != "" {
		matching := []driveFile{}
		for _, file := range candidates {
			if strings.EqualFold(file.MD5Checksum, expectedMD5) {
				matching = append(matching, file)
			}
		}
		if len(matching) != 0 {
			pool = matching
		}
	}
	chosen := newestDriveFile(pool)
	p.rememberObjectID(objectPath, chosen.ID)
	return chosen, nil
}
func (p *GoogleDriveProvider) fileCandidates(ctx context.Context, objectPath string) ([]driveFile, error) {
	parent, name, err := p.objectID(ctx, objectPath, false)
	if err != nil {
		return nil, err
	}
	files, err := p.lookupChildren(ctx, parent.ids, name, false)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, ErrNotFound
	}
	return files, nil
}
func (p *GoogleDriveProvider) findFile(ctx context.Context, objectPath string) (driveFile, error) {
	files, err := p.fileCandidates(ctx, objectPath)
	if err != nil {
		return driveFile{}, err
	}
	return p.selectFile(objectPath, files)
}
func driveObjectChoice(file driveFile) ObjectChoice {
	size, _ := strconv.ParseInt(file.Size, 10, 64)
	return ObjectChoice{ID: file.ID, Size: size, ModifiedTime: driveTime(file.ModifiedTime)}
}

// ObjectChoices lists every same-name non-folder object at a repository path.
func (p *GoogleDriveProvider) ObjectChoices(ctx context.Context, objectPath string) ([]ObjectChoice, error) {
	files, err := p.fileCandidates(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	out := make([]ObjectChoice, 0, len(files))
	for _, file := range files {
		out = append(out, driveObjectChoice(file))
	}
	for i := 0; i+1 < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[i].ModifiedTime.Before(out[j].ModifiedTime) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

// ChooseObject pins one same-name Drive file as the object for a repository path.
func (p *GoogleDriveProvider) ChooseObject(ctx context.Context, objectPath, id string) error {
	files, err := p.fileCandidates(ctx, objectPath)
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.ID == id {
			p.rememberObjectID(objectPath, id)
			return nil
		}
	}
	return ErrNotFound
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
		metadata = map[string]any{"name": name, "parents": []string{parent.createID}}
		method = http.MethodPost
		pathname = "/upload/drive/v3/files"
	}
	base := strings.TrimRight(p.uploadBase, "/")
	var file driveFile
	var err error
	if len(data) < 5<<20 {
		file, err = p.uploadMultipart(ctx, method, base+pathname+"?uploadType=multipart&fields="+driveFileFields+"&supportsAllDrives=true", metadata, data)
	} else {
		// The fields named here shape the response to the final upload request.
		query := url.Values{"uploadType": {"resumable"}, "fields": {driveFileFields}, "supportsAllDrives": {"true"}}
		startResp, startErr := doJSON(ctx, p.client, p.tokens, method, base+pathname+"?"+query.Encode(), metadata, nil)
		if startErr != nil {
			return driveFile{}, startErr
		}
		location := startResp.Header.Get("Location")
		_ = startResp.Body.Close()
		if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
			return driveFile{}, fmt.Errorf("Google Drive resumable initiation failed with status %d", startResp.StatusCode)
		}
		if location == "" {
			return driveFile{}, fmt.Errorf("Google Drive resumable initiation omitted Location")
		}
		file, err = p.uploadResumable(ctx, method, location, data)
	}
	if err == nil {
		p.rememberObjectID(objectPath, file.ID)
		p.rememberOwnedObjectID(objectPath, file.ID)
	}
	return file, err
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
func (p *GoogleDriveProvider) childFolders(ctx context.Context, parentIDs []string) ([]driveFile, error) {
	out := []driveFile{}
	for _, parentID := range parentIDs {
		files, err := p.queryFiles(ctx, fmt.Sprintf("'%s' in parents and mimeType = '%s' and trashed = false", parentID, driveFolderMIME))
		if err != nil {
			return nil, err
		}
		out = append(out, files...)
	}
	return dedupeDriveFiles(out), nil
}
func (p *GoogleDriveProvider) resolveObjectFolder(ctx context.Context, objectPath string) (driveFolderSet, error) {
	parent, err := p.resolveRootSet(ctx, false)
	if err != nil {
		return driveFolderSet{}, err
	}
	if strings.Trim(objectPath, "/") == "" {
		return parent, nil
	}
	return p.resolveNamedFolderSet(ctx, parent, objectPath, false)
}
func (p *GoogleDriveProvider) ListDirs(ctx context.Context, objectPath string) ([]Dir, error) {
	parent, err := p.resolveObjectFolder(ctx, objectPath)
	if errors.Is(err, ErrNotFound) {
		return []Dir{}, nil
	}
	if err != nil {
		return nil, err
	}
	folders, err := p.childFolders(ctx, parent.ids)
	if err != nil {
		return nil, err
	}
	seenNames := map[string]bool{}
	out := make([]Dir, 0, len(folders))
	for _, file := range folders {
		if seenNames[file.Name] {
			continue
		}
		seenNames[file.Name] = true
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
	root, err := p.resolveRootSet(ctx, false)
	if errors.Is(err, ErrNotFound) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	current := root.ids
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

func (p *GoogleDriveProvider) collectDriveFiles(ctx context.Context, parentID, prefix string, pageSize int, files map[string][]driveFile) error {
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
				if err := p.collectDriveFiles(ctx, file.ID, relative, pageSize, files); err != nil {
					return err
				}
				continue
			}
			files[relative] = append(files[relative], file)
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
	candidates := map[string][]driveFile{}
	for _, rootID := range roots {
		if err := p.collectDriveFiles(ctx, rootID, prefix, pageSize, candidates); err != nil {
			return err
		}
	}
	paths := make([]string, 0, len(candidates))
	for objectPath := range candidates {
		paths = append(paths, objectPath)
	}
	sort.Strings(paths)
	for _, objectPath := range paths {
		// Reconciliation, Stat and playback must all resolve the same duplicate
		// Drive copy. Run the shared selection rules instead of exposing whichever
		// duplicate the Drive list API happened to return first.
		selected, err := p.selectFile(objectPath, dedupeDriveFiles(candidates[objectPath]))
		if err != nil {
			return err
		}
		size, _ := strconv.ParseInt(selected.Size, 10, 64)
		if err := add(ListedFile{Path: objectPath, Size: size, Revision: driveRevision(selected)}); err != nil {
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

func (p *GoogleDriveProvider) deleteByID(ctx context.Context, id string) error {
	resp, err := p.jsonRequest(ctx, http.MethodDelete, "/drive/v3/files/"+url.PathEscape(id), nil, url.Values{"supportsAllDrives": {"true"}})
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

// DeleteFolderIfEmpty deletes every Drive folder represented by a logical path,
// but only when that individual folder has no remaining children.
func (p *GoogleDriveProvider) DeleteFolderIfEmpty(ctx context.Context, objectPath string) error {
	if objectPath == "" && (p.rootFolder == "" || p.rootFolder == "root") {
		return fmt.Errorf("refusing to delete the Google Drive root")
	}
	folder, err := p.resolveObjectFolder(ctx, objectPath)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, id := range folder.ids {
		children, err := p.allChildren(ctx, id)
		if err != nil {
			return err
		}
		if len(children) != 0 {
			continue
		}
		if err := p.deleteByID(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (p *GoogleDriveProvider) Delete(ctx context.Context, objectPath string) error {
	if objectPath == "" {
		return p.DeleteFolderIfEmpty(ctx, objectPath)
	}
	// Reading a replacement at the same path must never make that replacement
	// owned. Only files OpenKara created or deliberately overwrote are deleted.
	id := p.rememberedOwnedObjectID(objectPath)
	if id == "" {
		return nil
	}
	candidates, err := p.fileCandidates(ctx, objectPath)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range candidates {
		if file.ID == id {
			return p.deleteByID(ctx, id)
		}
	}
	return nil
}
