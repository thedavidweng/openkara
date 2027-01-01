package remote

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ObjectChoice is one duplicate remote object a user can explicitly adopt.
type ObjectChoice struct {
	ID           string
	Size         int64
	ModifiedTime time.Time
	Count        int
	Unique       []string
	Partial      bool
	Problem      string
	Selected     bool
	Changed      bool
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
	remembered := p.rememberedObjectID(objectPath)
	if objectPath == snapshotObject && p.snapshotChanged(candidates) {
		return driveFile{}, &driveAmbiguityError{objectPath: objectPath, files: append([]driveFile(nil), candidates...)}
	}
	if remembered != "" {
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
	return p.fileCandidatesMode(ctx, objectPath, objectPath != snapshotObject)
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
	// A missing pinned set must not turn a sync into an implicit create.
	if objectPath == snapshotObject && errors.Is(err, ErrNotFound) && p.snapshotChanged(nil) {
		return driveFile{}, ErrChoiceNeeded
	}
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
	if objectPath == snapshotObject && (len(files) > 1 || p.snapshotChanged(files)) {
		if err := p.previewSnapshots(ctx, files, out); err != nil {
			return nil, err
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
			if objectPath == snapshotObject {
				if !p.offerMatches(files) {
					return ErrChoiceNeeded
				}
				p.pinSnapshot(files, id)
			} else {
				p.rememberObjectID(objectPath, id)
			}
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
