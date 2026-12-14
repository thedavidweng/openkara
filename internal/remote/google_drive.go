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
	"sync/atomic"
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
	Trashed        bool   `json:"trashed"`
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

type cachedDriveMeta struct {
	id        string
	rev       string
	size      int64
	expiresAt time.Time
}

// DriveIndexEntry is the persistent metadata needed to reopen an immutable
// media object directly by Drive ID after an app restart.
type DriveIndexEntry struct {
	ID   string `json:"id"`
	Rev  string `json:"rev"`
	Size int64  `json:"size"`
}

type cachedFolderSet struct {
	set       driveFolderSet
	expiresAt time.Time
}

type GoogleDriveProvider struct {
	rootFolder          string
	tokens              tokenProvider
	apiBase, uploadBase string
	client              *http.Client

	stateMu        sync.Mutex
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
func cloneDriveFolderSet(set driveFolderSet) driveFolderSet {
	return driveFolderSet{createID: set.createID, ids: append([]string(nil), set.ids...)}
}

func folderCacheKey(parentIDs []string, segment string) string {
	ids := append([]string(nil), parentIDs...)
	sort.Strings(ids)
	return strings.Join(ids, "\x01") + "\x02" + segment
}

func markFolderCacheUsed(usedCache *bool) {
	if usedCache != nil {
		*usedCache = true
	}
}

func (p *GoogleDriveProvider) cachedFolderSet(key string) (driveFolderSet, bool) {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	cached, ok := p.folderCache[key]
	if !ok || !cached.expiresAt.After(time.Now()) {
		return driveFolderSet{}, false
	}
	return cloneDriveFolderSet(cached.set), true
}

func (p *GoogleDriveProvider) rememberFolderSet(key string, set driveFolderSet) {
	if key == "" || set.createID == "" {
		return
	}
	p.stateMu.Lock()
	if p.folderCache == nil {
		p.folderCache = map[string]cachedFolderSet{}
	}
	p.folderCache[key] = cachedFolderSet{set: cloneDriveFolderSet(set), expiresAt: time.Now().Add(time.Minute)}
	p.stateMu.Unlock()
}

func (p *GoogleDriveProvider) invalidateFolderCache() {
	p.stateMu.Lock()
	p.folderCache = map[string]cachedFolderSet{}
	p.stateMu.Unlock()
}

func (p *GoogleDriveProvider) resolveRootSet(ctx context.Context, createMissing bool) (driveFolderSet, error) {
	return p.resolveRootSetMode(ctx, createMissing, true, nil)
}

func (p *GoogleDriveProvider) resolveRootSetMode(ctx context.Context, createMissing, useCache bool, usedCache *bool) (driveFolderSet, error) {
	if p.rootFolder == "" || p.rootFolder == "root" {
		return singleFolderSet("root"), nil
	}
	cacheKey := "root\x00" + p.rootFolder
	if useCache {
		if cached, ok := p.cachedFolderSet(cacheKey); ok {
			markFolderCacheUsed(usedCache)
			return cached, nil
		}
	}
	if strings.Contains(p.rootFolder, "/") {
		p.rootIsNamed.Store(true)
	}
	if !p.rootIsNamed.Load() {
		var file driveFile
		err := p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(p.rootFolder), url.Values{"fields": {"id,mimeType,trashed"}, "supportsAllDrives": {"true"}}, &file)
		if err == nil && file.ID != "" {
			set := singleFolderSet(file.ID)
			if useCache {
				p.rememberFolderSet(cacheKey, set)
			}
			return set, nil
		}
		if errors.Is(err, ErrNotFound) {
			p.rootIsNamed.Store(true)
		}
	}
	set, err := p.resolveNamedFolderSetMode(ctx, singleFolderSet("root"), p.rootFolder, createMissing, useCache, usedCache)
	if err == nil && useCache {
		p.rememberFolderSet(cacheKey, set)
	}
	return set, err
}

func (p *GoogleDriveProvider) resolveNamedFolderSet(ctx context.Context, parent driveFolderSet, folderPath string, createMissing bool) (driveFolderSet, error) {
	return p.resolveNamedFolderSetMode(ctx, parent, folderPath, createMissing, true, nil)
}

func (p *GoogleDriveProvider) resolveNamedFolderSetMode(ctx context.Context, parent driveFolderSet, folderPath string, createMissing, useCache bool, usedCache *bool) (driveFolderSet, error) {
	current := parent
	for _, part := range strings.Split(strings.Trim(folderPath, "/"), "/") {
		if part == "" {
			continue
		}
		cacheKey := folderCacheKey(current.ids, part)
		if useCache {
			if cached, ok := p.cachedFolderSet(cacheKey); ok {
				markFolderCacheUsed(usedCache)
				current = cached
				continue
			}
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
		if useCache {
			p.rememberFolderSet(cacheKey, current)
		}
	}
	return current, nil
}
func (p *GoogleDriveProvider) objectID(ctx context.Context, objectPath string, createParents bool) (driveFolderSet, string, error) {
	return p.objectIDMode(ctx, objectPath, createParents, true, nil)
}

func (p *GoogleDriveProvider) objectIDMode(ctx context.Context, objectPath string, createParents, useCache bool, usedCache *bool) (driveFolderSet, string, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return driveFolderSet{}, "", err
	}
	parent, err := p.resolveRootSetMode(ctx, createParents, useCache, usedCache)
	if err != nil {
		return driveFolderSet{}, "", err
	}
	dir := path.Dir(objectPath)
	if dir == "." || dir == "/" {
		return parent, path.Base(objectPath), nil
	}
	parent, err = p.resolveNamedFolderSetMode(ctx, parent, dir, createParents, useCache, usedCache)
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

func isImmutableDrivePath(objectPath string) bool {
	for _, prefix := range []string{"media/", "media-g/", "stems/", "artwork/"} {
		if strings.HasPrefix(objectPath, prefix) {
			return true
		}
	}
	return false
}

func (p *GoogleDriveProvider) cacheDriveMeta(objectPath string, file driveFile) {
	if objectPath == snapshotObject || file.ID == "" {
		return
	}
	size, _ := strconv.ParseInt(file.Size, 10, 64)
	p.stateMu.Lock()
	if p.metaCache == nil {
		p.metaCache = map[string]cachedDriveMeta{}
	}
	ttl := 5 * time.Minute
	if isImmutableDrivePath(objectPath) {
		ttl = 30 * time.Minute
	}
	p.metaCache[objectPath] = cachedDriveMeta{id: file.ID, rev: driveRevision(file), size: size, expiresAt: time.Now().Add(ttl)}
	p.stateMu.Unlock()
}

func (p *GoogleDriveProvider) invalidateObjectMeta(objectPath string) {
	p.stateMu.Lock()
	delete(p.metaCache, objectPath)
	p.stateMu.Unlock()
}

func (p *GoogleDriveProvider) forgetObjectID(objectPath, id string) {
	p.stateMu.Lock()
	if id == "" || p.objectIDs[objectPath] == id {
		delete(p.objectIDs, objectPath)
	}
	delete(p.metaCache, objectPath)
	p.stateMu.Unlock()
}

// ExportMediaIndex returns the immutable media metadata that can be reused after a restart.
func (p *GoogleDriveProvider) ExportMediaIndex() map[string]DriveIndexEntry {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	out := make(map[string]DriveIndexEntry, len(p.metaCache))
	for objectPath, meta := range p.metaCache {
		if !isImmutableDrivePath(objectPath) || meta.id == "" || meta.rev == "" {
			continue
		}
		out[objectPath] = DriveIndexEntry{ID: meta.id, Rev: meta.rev, Size: meta.size}
	}
	return out
}

// ImportMediaIndex restores immutable media metadata persisted by an earlier run.
func (p *GoogleDriveProvider) ImportMediaIndex(entries map[string]DriveIndexEntry) {
	if len(entries) == 0 {
		return
	}
	expiresAt := time.Now().Add(30 * time.Minute)
	p.stateMu.Lock()
	if p.objectIDs == nil {
		p.objectIDs = map[string]string{}
	}
	if p.metaCache == nil {
		p.metaCache = map[string]cachedDriveMeta{}
	}
	for objectPath, entry := range entries {
		if ValidateObjectPath(objectPath) != nil || !isImmutableDrivePath(objectPath) || entry.ID == "" || entry.Rev == "" {
			continue
		}
		if _, exists := p.objectIDs[objectPath]; !exists {
			p.objectIDs[objectPath] = entry.ID
		}
		p.metaCache[objectPath] = cachedDriveMeta{id: entry.ID, rev: entry.Rev, size: entry.Size, expiresAt: expiresAt}
	}
	p.stateMu.Unlock()
}

// CachedStat returns fresh cached metadata for immutable media objects.
func (p *GoogleDriveProvider) CachedStat(objectPath string) (rev string, size int64, ok bool) {
	if !isImmutableDrivePath(objectPath) {
		return "", 0, false
	}
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	cached, ok := p.metaCache[objectPath]
	if !ok || !cached.expiresAt.After(time.Now()) {
		return "", 0, false
	}
	return cached.rev, cached.size, true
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
	return p.fileCandidatesMode(ctx, objectPath, true)
}

func (p *GoogleDriveProvider) fileCandidatesMode(ctx context.Context, objectPath string, useFolderCache bool) ([]driveFile, error) {
	lookup := func(useCache bool) ([]driveFile, bool, error) {
		usedCache := false
		parent, name, err := p.objectIDMode(ctx, objectPath, false, useCache, &usedCache)
		if err != nil {
			return nil, usedCache, err
		}
		files, err := p.lookupChildren(ctx, parent.ids, name, false)
		if err != nil {
			return nil, usedCache, err
		}
		if len(files) == 0 {
			return nil, usedCache, ErrNotFound
		}
		return files, usedCache, nil
	}
	files, usedCache, err := lookup(useFolderCache)
	if errors.Is(err, ErrNotFound) && useFolderCache && usedCache {
		p.invalidateFolderCache()
		files, _, err = lookup(true)
	}
	if errors.Is(err, ErrNotFound) {
		p.invalidateObjectMeta(objectPath)
	}
	if err != nil {
		return nil, err
	}
	return files, nil
}
func (p *GoogleDriveProvider) findFile(ctx context.Context, objectPath string) (driveFile, error) {
	files, err := p.fileCandidates(ctx, objectPath)
	if err != nil {
		return driveFile{}, err
	}
	file, err := p.selectFile(objectPath, files)
	if err == nil {
		p.cacheDriveMeta(objectPath, file)
	}
	return file, err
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
	if err := ValidateObjectPath(objectPath); err != nil {
		return "", 0, err
	}
	if objectPath != snapshotObject {
		if id := p.rememberedObjectID(objectPath); id != "" {
			var file driveFile
			err := p.driveGet(ctx, "/drive/v3/files/"+url.PathEscape(id), url.Values{
				"fields":            {"id,name,size,md5Checksum,createdTime,modifiedTime,headRevisionId,trashed"},
				"supportsAllDrives": {"true"},
			}, &file)
			if err == nil && !file.Trashed {
				size, _ := strconv.ParseInt(file.Size, 10, 64)
				p.cacheDriveMeta(objectPath, file)
				return driveRevision(file), size, nil
			}
			if errors.Is(err, ErrNotFound) || (err == nil && file.Trashed) {
				p.forgetObjectID(objectPath, id)
			} else if err != nil {
				return "", 0, err
			}
		}
	}
	file, err := p.findFile(ctx, objectPath)
	if err != nil {
		return "", 0, err
	}
	size, _ := strconv.ParseInt(file.Size, 10, 64)
	return driveRevision(file), size, nil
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
	if id := p.rememberedObjectID(objectPath); id != "" {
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
	resolve := func() (driveFolderSet, bool, error) {
		usedCache := false
		parent, err := p.resolveRootSetMode(ctx, false, true, &usedCache)
		if err != nil {
			return driveFolderSet{}, usedCache, err
		}
		if strings.Trim(objectPath, "/") == "" {
			return parent, usedCache, nil
		}
		folder, err := p.resolveNamedFolderSetMode(ctx, parent, objectPath, false, true, &usedCache)
		return folder, usedCache, err
	}
	folder, usedCache, err := resolve()
	if errors.Is(err, ErrNotFound) && usedCache {
		p.invalidateFolderCache()
		folder, _, err = resolve()
	}
	return folder, err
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
	root, err := p.resolveRootSetMode(ctx, false, false, nil)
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
	p.invalidateFolderCache()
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
		p.cacheDriveMeta(objectPath, selected)
		size, _ := strconv.ParseInt(selected.Size, 10, 64)
		if err := add(ListedFile{Path: objectPath, Size: size, Revision: driveRevision(selected)}); err != nil {
			return err
		}
	}
	return flush()
}

type driveWarmFolder struct {
	id     string
	prefix string
}

func runDriveWarmJobs(ctx context.Context, count int, run func(int)) {
	if count == 0 {
		return
	}
	workers := min(8, count)
	var next atomic.Int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				index := int(next.Add(1) - 1)
				if index >= count {
					return
				}
				run(index)
			}
		}()
	}
	wg.Wait()
}

func (p *GoogleDriveProvider) warmFolderChildren(ctx context.Context, parentID string) ([]driveFile, error) {
	out := []driveFile{}
	pageToken := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := p.driveChildrenPage(ctx, parentID, pageToken, 1000, "", false)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Files...)
		pageToken = page.NextPageToken
		if pageToken == "" {
			return out, nil
		}
	}
}

func (p *GoogleDriveProvider) warmTopLevelFolders(ctx context.Context, root driveFolderSet, names []string) (map[string][]driveFile, error) {
	type lookup struct {
		parentID string
		name     string
	}
	type result struct {
		name  string
		files []driveFile
		err   error
	}
	lookups := []lookup{}
	for _, parentID := range root.ids {
		for _, name := range names {
			lookups = append(lookups, lookup{parentID: parentID, name: name})
		}
	}
	results := make([]result, len(lookups))
	runDriveWarmJobs(ctx, len(lookups), func(index int) {
		lookup := lookups[index]
		files, err := p.lookupChildren(ctx, []string{lookup.parentID}, lookup.name, true)
		results[index] = result{name: lookup.name, files: files, err: err}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := map[string][]driveFile{}
	for _, result := range results {
		if result.err != nil {
			return nil, result.err
		}
		out[result.name] = append(out[result.name], result.files...)
	}
	for name, files := range out {
		out[name] = dedupeDriveFiles(files)
	}
	return out, nil
}

func (p *GoogleDriveProvider) warmDriveTrees(ctx context.Context, folders []string, rootsByFolder map[string][]driveFile) error {
	pending := []driveWarmFolder{}
	seen := map[string]bool{}
	for _, folder := range folders {
		for _, root := range rootsByFolder[folder] {
			key := root.ID + "\x00" + folder
			if root.ID == "" || seen[key] {
				continue
			}
			seen[key] = true
			pending = append(pending, driveWarmFolder{id: root.ID, prefix: folder})
		}
	}
	if len(pending) == 0 {
		return nil
	}
	candidates := map[string][]driveFile{}
	for len(pending) != 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		type result struct {
			folder driveWarmFolder
			files  []driveFile
			err    error
		}
		results := make([]result, len(pending))
		runDriveWarmJobs(ctx, len(pending), func(index int) {
			folder := pending[index]
			files, err := p.warmFolderChildren(ctx, folder.id)
			results[index] = result{folder: folder, files: files, err: err}
		})
		if err := ctx.Err(); err != nil {
			return err
		}
		pending = nil
		for _, result := range results {
			if result.err != nil {
				return result.err
			}
			for _, file := range result.files {
				relative := joinListedPath(result.folder.prefix, file.Name)
				if file.MIMEType == driveFolderMIME {
					key := file.ID + "\x00" + relative
					if file.ID != "" && !seen[key] {
						seen[key] = true
						pending = append(pending, driveWarmFolder{id: file.ID, prefix: relative})
					}
					continue
				}
				if ValidateObjectPath(relative) == nil && isImmutableDrivePath(relative) {
					candidates[relative] = append(candidates[relative], file)
				}
			}
		}
	}
	for objectPath, files := range candidates {
		selected, err := p.selectFile(objectPath, dedupeDriveFiles(files))
		if err == nil {
			p.cacheDriveMeta(objectPath, selected)
		}
	}
	return nil
}

// WarmMediaIndex indexes the immutable media trees so later playback can use
// remembered Drive IDs without folder traversal. Missing trees are simply absent.
func (p *GoogleDriveProvider) WarmMediaIndex(ctx context.Context) {
	root, err := p.resolveRootSetMode(ctx, false, true, nil)
	if err != nil {
		return
	}
	folders, err := p.warmTopLevelFolders(ctx, root, []string{"media", "media-g", "stems", "artwork"})
	if err != nil {
		return
	}
	if err := p.warmDriveTrees(ctx, []string{"media"}, folders); err != nil {
		return
	}
	_ = p.warmDriveTrees(ctx, []string{"media-g", "stems", "artwork"}, folders)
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
