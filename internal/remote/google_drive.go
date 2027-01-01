package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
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
	Trashed        bool   `json:"trashed"`
}

type GoogleDriveProvider struct {
	rootFolder          string
	tokens              tokenProvider
	apiBase, uploadBase string
	client              *http.Client

	stateMu        sync.Mutex
	snapshotSet    []string
	offered        map[string]string
	objectIDs      map[string]string
	ownedObjectIDs map[string]string
	metaCache      map[string]cachedDriveMeta
	folderCache    map[string]cachedFolderSet
	rootIsNamed    atomic.Bool
}

func NewGoogleDriveProvider(rootFolder string, tokens tokenProvider, client *http.Client) *GoogleDriveProvider {
	return &GoogleDriveProvider{rootFolder: rootFolder, tokens: tokens, apiBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_API_BASE", driveAPIBase), uploadBase: endpointEnv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", driveUploadBase), client: httpClientOrDefault(client), objectIDs: map[string]string{}, ownedObjectIDs: map[string]string{}, metaCache: map[string]cachedDriveMeta{}, folderCache: map[string]cachedFolderSet{}}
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

func driveRangeHeaders(off, n int64) map[string]string {
	headers := rangeHeader(off, n)
	if headers == nil {
		headers = map[string]string{}
	}
	headers["Accept-Encoding"] = "identity"
	return headers
}

func (p *GoogleDriveProvider) readRangeByID(ctx context.Context, id string, off, n int64) (io.ReadCloser, error) {
	requestURL := p.apiURL("/drive/v3/files/"+url.PathEscape(id), url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}})
	resp, err := doAuthorized(ctx, p.client, p.tokens, http.MethodGet, requestURL, nil, driveRangeHeaders(off, n))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		defer resp.Body.Close()
		return nil, mapHTTPStatusError(resp, "Google Drive")
	}
	return resp.Body, nil
}

func (p *GoogleDriveProvider) ReadRange(ctx context.Context, objectPath string, off, n int64) (io.ReadCloser, error) {
	if n == 0 {
		return emptyRangeReader(), nil
	}
	if err := ValidateObjectPath(objectPath); err != nil {
		return nil, err
	}
	if id := p.rememberedObjectID(objectPath); objectPath != snapshotObject && id != "" {
		reader, err := p.readRangeByID(ctx, id, off, n)
		if err == nil {
			return reader, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		p.forgetObjectID(objectPath, id)
	}
	file, err := p.findFile(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	return p.readRangeByID(ctx, file.ID, off, n)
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
		p.cacheDriveMeta(objectPath, file)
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
		if err != nil {
			p.invalidateObjectMeta(objectPath)
		}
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
	if err != nil {
		p.invalidateObjectMeta(objectPath)
	}
	return driveRevision(file), err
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
	p.invalidateFolderCache()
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
	p.invalidateFolderCache()
	return nil
}

func (p *GoogleDriveProvider) Delete(ctx context.Context, objectPath string) error {
	if objectPath == "" {
		return p.DeleteFolderIfEmpty(ctx, objectPath)
	}
	p.invalidateFolderCache()
	p.invalidateObjectMeta(objectPath)
	// Reading a replacement at the same path must never make that replacement
	// owned. Only files OpenKara created or deliberately overwrote are deleted.
	id := p.rememberedOwnedObjectID(objectPath)
	if id == "" {
		return nil
	}
	candidates, err := p.fileCandidatesMode(ctx, objectPath, false)
	if errors.Is(err, ErrNotFound) {
		p.forgetObjectID(objectPath, id)
		return nil
	}
	if err != nil {
		return err
	}
	if objectPath == snapshotObject {
		file, err := p.selectFile(objectPath, candidates)
		if err != nil {
			return err
		}
		if file.ID != id {
			return nil
		}
	}
	for _, file := range candidates {
		if file.ID == id {
			err := p.deleteByID(ctx, id)
			if err == nil {
				p.forgetObjectID(objectPath, id)
			}
			return err
		}
	}
	return nil
}
