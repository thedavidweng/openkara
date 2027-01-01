package remote

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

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
			if isIgnoredRemotePath(relative) {
				continue
			}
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
				if ValidateObjectPath(relative) == nil && !isIgnoredRemotePath(relative) && isImmutableDrivePath(relative) {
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
