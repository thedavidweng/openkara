package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) DeleteSongs(ctx context.Context, ids []string) (model.DeleteSongsResult, error) {
	root, db, library, e := s.activeWithLibrary()
	if e != nil {
		return model.DeleteSongsResult{}, e
	}
	res := model.DeleteSongsResult{DeletedSongIDs: []string{}, Failed: []model.DeleteSongsFailure{}}
	if len(ids) == 0 {
		return res, nil
	}
	songsByHash, err := db.GetSongsByHash(ctx, ids)
	if err != nil {
		for _, id := range ids {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
		}
		return res, nil
	}

	foundSongs := make([]model.Song, 0, len(ids))
	foundHashes := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrSongNotFound, Message: "song not found", Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		song, ok := songsByHash[id]
		if !ok {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrSongNotFound, Message: "song not found", Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		seen[id] = true
		foundSongs = append(foundSongs, song)
		foundHashes = append(foundHashes, id)
	}

	var stemsByHash map[string]cache.StemCacheEntry
	if library.Kind == model.LibraryKindRemote && s.remoteObjectDeletionQueue != nil && len(foundHashes) > 0 {
		stemsByHash, _ = db.GetStemsBySongHashes(ctx, foundHashes)
	}

	eligible := make([]model.Song, 0, len(foundSongs))
	batchItems := make([]cache.DeleteSongRowItem, 0, len(foundSongs))
	for _, song := range foundSongs {
		if library.Kind == model.LibraryKindRemote && s.remoteObjectDeletionQueue != nil {
			var stems *cache.StemCacheEntry
			if st, ok := stemsByHash[song.Hash]; ok {
				stems = &st
			}
			if err := s.remoteObjectDeletionQueue(ctx, library.ID, remoteDeletionPathsForSong(&song, stems)); err != nil {
				res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: song.Hash, Error: &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
				continue
			}
		}
		item := cache.DeleteSongRowItem{Hash: song.Hash}
		if library.Kind == model.LibraryKindRemote && song.FilePath != nil && strings.HasPrefix(*song.FilePath, "media/") {
			item.ExcludedMediaPath = *song.FilePath
		}
		eligible = append(eligible, song)
		batchItems = append(batchItems, item)
	}

	if len(batchItems) > 0 {
		// Announce the mutation before the batch transaction commits. Remote
		// snapshot adoption uses that signal as an in-flight-edit guard; announcing
		// only after file cleanup would let a downloaded snapshot restore rows
		// already deleted here.
		if err := db.RecordMutation(ctx); err != nil {
			return res, err
		}
		if deleteErr := db.DeleteSongRowsBatch(ctx, batchItems); deleteErr != nil {
			for _, song := range eligible {
				res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: song.Hash, Error: &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: deleteErr.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
			}
			return res, nil
		}
		// A publish that snapshots the pre-commit transaction must see another
		// mutation after the commit; otherwise it can upload the stale rows and
		// mark the library clean. The committed write is already durable, so this
		// signal must survive cancellation of the caller's context.
		if err := db.RecordMutation(context.WithoutCancel(ctx)); err != nil {
			return res, err
		}
		artworkPaths := make([]string, 0, len(eligible)*2)
		seenArtwork := make(map[string]bool, len(eligible)*2)
		for _, song := range eligible {
			if song.FilePath != nil {
				_ = os.Remove(root.Resolve(*song.FilePath))
			}
			if song.CdgPath != nil {
				_ = os.Remove(root.Resolve(*song.CdgPath))
			}
			if isSafeStemHash(song.Hash) {
				_ = os.RemoveAll(filepath.Join(root.Path(), "stems", song.Hash))
			}
			artworkPaths = appendUniqueSongArtworkPaths(artworkPaths, seenArtwork, &song)
			res.DeletedSongIDs = append(res.DeletedSongIDs, song.Hash)
		}
		cleanupUnreferencedArtworkPaths(ctx, root, db, artworkPaths)
	}
	if len(res.DeletedSongIDs) > 0 {
		s.publish("delete")
	}
	return res, nil
}

type managedPathLstatResult struct {
	info os.FileInfo
	err  error
}

type managedPathLstatCache map[string]managedPathLstatResult

func lstatManagedPath(cache managedPathLstatCache, path string) (os.FileInfo, error) {
	if cache != nil {
		if result, ok := cache[path]; ok {
			return result.info, result.err
		}
	}
	info, err := os.Lstat(path)
	if cache != nil {
		cache[path] = managedPathLstatResult{info: info, err: err}
	}
	return info, err
}

func resolveManagedPathNoSymlinks(root *Root, rel string, allowed map[string]bool) (string, error) {
	return resolveManagedPathNoSymlinksCached(root, rel, allowed, nil)
}

func resolveManagedPathNoSymlinksCached(root *Root, rel string, allowed map[string]bool, cache managedPathLstatCache) (string, error) {
	if !validManagedPath(rel, allowed) {
		return "", errors.New("invalid managed asset path")
	}
	current := root.Path()
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		st, err := lstatManagedPath(cache, current)
		if os.IsNotExist(err) {
			return current, nil
		}
		if err != nil {
			return "", err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("managed asset path contains a symlink")
		}
	}
	return current, nil
}

func appendUniqueSongArtworkPaths(out []string, seen map[string]bool, song *model.Song) []string {
	if song == nil {
		return out
	}
	if song.ArtworkThumbPath != nil {
		if p := *song.ArtworkThumbPath; strings.TrimSpace(p) != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if strings.TrimSpace(song.ArtworkPreviewPath) != "" && !seen[song.ArtworkPreviewPath] {
		seen[song.ArtworkPreviewPath] = true
		out = append(out, song.ArtworkPreviewPath)
	}
	return out
}

func cleanupUnreferencedArtworkPaths(ctx context.Context, root *Root, db *cache.DB, paths []string) {
	if len(paths) == 0 {
		return
	}
	referenced, err := db.ReferencedArtworkPaths(ctx, paths)
	if err != nil {
		return
	}
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		_ = DeleteArtworkIfUnreferenced(root, p, referenced[p])
	}
}

const maxRemoteExistsWorkers = 8

func (s *Service) RemoveMissingLibraryEntries(ctx context.Context, hashes []string) (model.IntegrityCleanupResult, error) {
	root, db, library, e := s.activeWithLibrary()
	if e != nil {
		return model.IntegrityCleanupResult{}, e
	}
	cloudRemote := library.Kind == model.LibraryKindRemote && s.remoteObjectExists != nil
	result := model.IntegrityCleanupResult{DeletedSongHashes: []string{}, SkippedSongHashes: []string{}}
	seen := make(map[string]bool, len(hashes))
	unique := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		if hash == "" || seen[hash] {
			continue
		}
		seen[hash] = true
		unique = append(unique, hash)
	}
	sort.Strings(unique)
	if len(unique) == 0 {
		return result, nil
	}

	songsByHash, err := db.GetSongsByHash(ctx, unique)
	if err != nil {
		return result, err
	}

	primary := map[string]bool{"media": true, "media-g": true}
	cdgdirs := map[string]bool{"media-g": true}
	broken := make([]bool, len(unique))
	type remoteCheckJob struct {
		index    int
		filePath string
	}
	var remoteJobs []remoteCheckJob
	lstatCache := managedPathLstatCache{}

	for i, hash := range unique {
		song, ok := songsByHash[hash]
		if !ok || song.IsRemote() {
			continue
		}
		if song.FilePath == nil || !validManagedPath(*song.FilePath, primary) {
			broken[i] = true
			continue
		}
		if cloudRemote {
			remoteJobs = append(remoteJobs, remoteCheckJob{index: i, filePath: *song.FilePath})
			continue
		}
		path, err := resolveManagedPathNoSymlinksCached(root, *song.FilePath, primary, lstatCache)
		if err != nil {
			broken[i] = true
			continue
		}
		st, err := lstatManagedPath(lstatCache, path)
		broken[i] = err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 || st.Size() == 0
	}

	if len(remoteJobs) > 0 {
		checkCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		workers := min(maxRemoteExistsWorkers, len(remoteJobs))
		jobsCh := make(chan remoteCheckJob, len(remoteJobs))
		for _, job := range remoteJobs {
			jobsCh <- job
		}
		close(jobsCh)

		var (
			wg       sync.WaitGroup
			errOnce  sync.Once
			firstErr error
		)
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for job := range jobsCh {
					if checkCtx.Err() != nil {
						return
					}
					exists, err := s.remoteObjectExists(checkCtx, library.ID, job.filePath)
					if err != nil {
						errOnce.Do(func() {
							firstErr = err
							cancel()
						})
						return
					}
					broken[job.index] = !exists
				}
			}()
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if firstErr != nil {
			return result, firstErr
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	brokenHashes := make([]string, 0)
	brokenSongs := make([]model.Song, 0)
	for i, hash := range unique {
		if broken[i] {
			brokenHashes = append(brokenHashes, hash)
			brokenSongs = append(brokenSongs, songsByHash[hash])
		} else {
			result.SkippedSongHashes = append(result.SkippedSongHashes, hash)
		}
	}

	if len(brokenHashes) > 0 {
		deleteItems := make([]cache.DeleteSongFilePathItem, 0, len(brokenSongs))
		for _, song := range brokenSongs {
			deleteItems = append(deleteItems, cache.DeleteSongFilePathItem{Hash: song.Hash, FilePath: song.FilePath})
		}
		deletedHashes, err := db.DeleteSongRowsIfFilePaths(ctx, deleteItems)
		if err != nil {
			return result, err
		}
		deletedSet := make(map[string]bool, len(deletedHashes))
		for _, hash := range deletedHashes {
			deletedSet[hash] = true
		}
		deletedSongs := make([]model.Song, 0, len(deletedHashes))
		for _, song := range brokenSongs {
			if deletedSet[song.Hash] {
				deletedSongs = append(deletedSongs, song)
			}
		}

		if len(deletedSongs) > 0 {
			artworkPaths := make([]string, 0, len(deletedSongs)*2)
			seenArtwork := make(map[string]bool, len(deletedSongs)*2)
			cdgPaths := make([]string, 0)
			seenCDG := make(map[string]bool)
			for _, song := range deletedSongs {
				if isSafeStemHash(song.Hash) {
					_ = os.RemoveAll(filepath.Join(root.Path(), "stems", song.Hash))
				}
				artworkPaths = appendUniqueSongArtworkPaths(artworkPaths, seenArtwork, &song)
				if song.CdgPath != nil && *song.CdgPath != "" && validManagedPath(*song.CdgPath, cdgdirs) && !seenCDG[*song.CdgPath] {
					seenCDG[*song.CdgPath] = true
					cdgPaths = append(cdgPaths, *song.CdgPath)
				}
			}
			cleanupUnreferencedArtworkPaths(ctx, root, db, artworkPaths)
			if len(cdgPaths) > 0 {
				if referencedCDG, err := db.ReferencedCDGPaths(ctx, cdgPaths); err == nil {
					for _, cdgPath := range cdgPaths {
						if !referencedCDG[cdgPath] {
							_ = removeOptionalManagedFile(root, cdgPath, cdgdirs)
						}
					}
				}
			}
			_ = db.RecordMutation(ctx)
			s.publish("integrity-cleanup")
		}

		result.DeletedSongHashes = result.DeletedSongHashes[:0]
		result.SkippedSongHashes = result.SkippedSongHashes[:0]
		for i, hash := range unique {
			if broken[i] && deletedSet[hash] {
				result.DeletedSongHashes = append(result.DeletedSongHashes, hash)
			} else {
				result.SkippedSongHashes = append(result.SkippedSongHashes, hash)
			}
		}
	}
	return result, nil
}

func removeOptionalManagedFile(root *Root, rel string, allowed map[string]bool) error {
	path, err := resolveManagedPathNoSymlinks(root, rel, allowed)
	if err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return err
	}
	return os.Remove(path)
}

func isSafeStemHash(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\\`)
}

func (s *Service) CheckLibraryIntegrity(ctx context.Context) (model.IntegrityReport, error) {
	root, db, libraryID, e := s.activeWithID()
	if e != nil {
		return model.IntegrityReport{}, e
	}
	songs, err := db.ListSongManagedAssets(ctx)
	if err != nil {
		return model.IntegrityReport{}, err
	}
	stemEntries, err := db.ListStems(ctx)
	if err != nil {
		return model.IntegrityReport{}, err
	}
	stemsByHash := make(map[string]cache.StemCacheEntry, len(stemEntries))
	for _, entry := range stemEntries {
		stemsByHash[entry.SongHash] = entry
	}
	lstatCache := managedPathLstatCache{}
	r := model.IntegrityReport{LibraryID: libraryID, MissingPrimaryMedia: []model.ManagedAssetIssue{}, EmptyPrimaryMedia: []model.ManagedAssetIssue{}, MissingOptionalAssets: []model.ManagedAssetIssue{}, EmptyOptionalAssets: []model.ManagedAssetIssue{}, OrphanedManagedFiles: []string{}}
	refs := map[string]bool{}
	add := func(dst *[]model.ManagedAssetIssue, hash, typ, path string) {
		*dst = append(*dst, model.ManagedAssetIssue{SongHash: hash, AssetType: typ, Path: reportPath(path)})
	}
	check := func(song model.Song, rel *string, typ string, optional bool, allowed map[string]bool) {
		if rel == nil || *rel == "" {
			return
		}
		p := *rel
		missing, empty := &r.MissingPrimaryMedia, &r.EmptyPrimaryMedia
		if optional {
			missing, empty = &r.MissingOptionalAssets, &r.EmptyOptionalAssets
		}
		if !validManagedPath(p, allowed) {
			add(missing, song.Hash, typ, p)
			return
		}
		refs[p] = true
		resolved, resolveErr := resolveManagedPathNoSymlinksCached(root, p, allowed, lstatCache)
		var st os.FileInfo
		var statErr error
		if resolveErr == nil {
			st, statErr = lstatManagedPath(lstatCache, resolved)
		}
		if resolveErr != nil || statErr != nil || st.Mode().IsDir() || st.Mode()&os.ModeSymlink != 0 {
			add(missing, song.Hash, typ, p)
			return
		}
		if st.Size() == 0 {
			add(empty, song.Hash, typ, p)
		}
	}
	primary := map[string]bool{"media": true, "media-g": true}
	cdgdirs := map[string]bool{"media-g": true}
	stemdirs := map[string]bool{"stems": true}
	artdirs := map[string]bool{"artwork": true}
	type managedWalkEntry struct {
		rel  string
		info os.FileInfo
	}
	walked := []managedWalkEntry{}
	for _, top := range []string{"media", "media-g", "stems", "artwork"} {
		base := filepath.Join(root.Path(), top)
		_ = filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
			if info != nil {
				lstatCache[path] = managedPathLstatResult{info: info}
			}
			if err != nil || info == nil || path == base {
				return nil
			}
			rel, err := root.ToRelative(path)
			if err != nil {
				return nil
			}
			walked = append(walked, managedWalkEntry{rel: rel, info: info})
			return nil
		})
	}
	for _, song := range songs {
		if song.IsRemote() {
			r.SkippedRemoteSongs++
			continue
		}
		r.CheckedLocalSongs++
		check(song, song.FilePath, "primary_media", false, primary)
		check(song, song.CdgPath, "cdg", true, cdgdirs)
		check(song, song.ArtworkThumbPath, "artwork_thumb", true, artdirs)
		if st, ok := stemsByHash[song.Hash]; ok {
			check(song, &st.VocalsPath, "stem_vocals", true, stemdirs)
			if st.AccompPath != "" {
				check(song, &st.AccompPath, "stem_accomp", true, stemdirs)
			}
			check(song, st.DrumsPath, "stem_drums", true, stemdirs)
			check(song, st.BassPath, "stem_bass", true, stemdirs)
			check(song, st.OtherPath, "stem_other", true, stemdirs)
		}
		if song.ArtworkPreviewPath != "" {
			check(song, &song.ArtworkPreviewPath, "artwork_preview", true, artdirs)
		}
	}
	for _, entry := range walked {
		if entry.info.Mode()&os.ModeSymlink != 0 {
			r.OrphanedManagedFiles = append(r.OrphanedManagedFiles, entry.rel)
			continue
		}
		if entry.info.Mode().IsRegular() && !refs[entry.rel] {
			r.OrphanedManagedFiles = append(r.OrphanedManagedFiles, entry.rel)
		}
	}
	sort.Strings(r.OrphanedManagedFiles)
	return r, nil
}

func validManagedPath(p string, allowed map[string]bool) bool {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || len(p) > 1 && p[1] == ':' {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 || !allowed[parts[0]] {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func reportPath(p string) string {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || len(p) > 1 && p[1] == ':' {
		return "<invalid path>"
	}
	return p
}

func appendPortableObjectPath(out []string, seen map[string]bool, value *string) []string {
	if value == nil || *value == "" {
		return out
	}
	rel := strings.ReplaceAll(*value, "\\", "/")
	if !seen[rel] {
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

func remoteDeletionPathsForSong(song *model.Song, stems *cache.StemCacheEntry) []string {
	seen := map[string]bool{}
	out := appendPortableObjectPath(nil, seen, song.FilePath)
	out = appendPortableObjectPath(out, seen, song.CdgPath)
	if stems != nil {
		out = appendPortableObjectPath(out, seen, &stems.VocalsPath)
		out = appendPortableObjectPath(out, seen, &stems.AccompPath)
		out = appendPortableObjectPath(out, seen, stems.DrumsPath)
		out = appendPortableObjectPath(out, seen, stems.BassPath)
		out = appendPortableObjectPath(out, seen, stems.OtherPath)
	}
	out = appendPortableObjectPath(out, seen, song.ArtworkThumbPath)
	out = appendPortableObjectPath(out, seen, &song.ArtworkPreviewPath)
	return out
}
