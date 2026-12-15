package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) DeleteSongs(ctx context.Context, ids []string) (model.DeleteSongsResult, error) {
	root, db, library, e := s.activeWithLibrary()
	if e != nil {
		return model.DeleteSongsResult{}, e
	}
	res := model.DeleteSongsResult{DeletedSongIDs: []string{}, Failed: []model.DeleteSongsFailure{}}
	for _, id := range ids {
		song, err := db.GetSong(ctx, id)
		if err != nil || song == nil {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrSongNotFound, Message: "song not found", Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		art, _ := db.GetArtworkRecord(ctx, id)
		if library.Kind == model.LibraryKindRemote && s.remoteObjectDeletionQueue != nil {
			if err := s.remoteObjectDeletionQueue(ctx, library.ID, remoteDeletionPathsForSong(ctx, db, song)); err != nil {
				res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
				continue
			}
		}
		var deleteErr error
		if library.Kind == model.LibraryKindRemote && song.FilePath != nil && strings.HasPrefix(*song.FilePath, "media/") {
			deleteErr = db.DeleteSongRowExcludingMedia(ctx, id, *song.FilePath)
		} else {
			deleteErr = db.DeleteSongRow(ctx, id)
		}
		if deleteErr != nil {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: deleteErr.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		if song.FilePath != nil {
			_ = os.Remove(root.Resolve(*song.FilePath))
		}
		if song.CdgPath != nil {
			_ = os.Remove(root.Resolve(*song.CdgPath))
		}
		if isSafeStemHash(id) {
			_ = os.RemoveAll(filepath.Join(root.Path(), "stems", id))
		}
		cleanupUnreferencedArtwork(ctx, root, db, art)
		res.DeletedSongIDs = append(res.DeletedSongIDs, id)
	}
	if len(res.DeletedSongIDs) > 0 {
		_ = db.RecordMutation(ctx)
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

func cleanupUnreferencedArtwork(ctx context.Context, root *Root, db *cache.DB, art *cache.ArtworkRecord) {
	if art == nil {
		return
	}
	for _, p := range []*string{art.ArtworkThumbPath, art.ArtworkPreviewPath} {
		if p != nil {
			n, _ := db.CountArtworkPathReferences(ctx, *p)
			_ = DeleteArtworkIfUnreferenced(root, *p, n > 0)
		}
	}
}

func (s *Service) RemoveMissingLibraryEntries(ctx context.Context, hashes []string) (model.IntegrityCleanupResult, error) {
	root, db, library, e := s.activeWithLibrary()
	if e != nil {
		return model.IntegrityCleanupResult{}, e
	}
	cloudRemote := library.Kind == model.LibraryKindRemote && s.remoteObjectExists != nil
	unique := append([]string(nil), hashes...)
	sort.Strings(unique)
	result := model.IntegrityCleanupResult{DeletedSongHashes: []string{}, SkippedSongHashes: []string{}}
	seen := map[string]bool{}
	primary := map[string]bool{"media": true, "media-g": true}
	cdgdirs := map[string]bool{"media-g": true}
	for _, hash := range unique {
		if hash == "" || seen[hash] {
			continue
		}
		seen[hash] = true
		song, err := db.GetSong(ctx, hash)
		if err != nil {
			return result, err
		}
		if song == nil || song.IsRemote() {
			result.SkippedSongHashes = append(result.SkippedSongHashes, hash)
			continue
		}
		broken := song.FilePath == nil || !validManagedPath(*song.FilePath, primary)
		if !broken {
			if cloudRemote {
				exists, err := s.remoteObjectExists(ctx, library.ID, *song.FilePath)
				if err != nil {
					return result, err
				}
				broken = !exists
			} else {
				path, err := resolveManagedPathNoSymlinks(root, *song.FilePath, primary)
				if err != nil {
					broken = true
				} else {
					st, err := os.Lstat(path)
					broken = err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 || st.Size() == 0
				}
			}
		}
		if !broken {
			result.SkippedSongHashes = append(result.SkippedSongHashes, hash)
			continue
		}
		art, _ := db.GetArtworkRecord(ctx, hash)
		cdgPath := ""
		if song.CdgPath != nil {
			cdgPath = *song.CdgPath
		}
		if err := db.DeleteSongRow(ctx, hash); err != nil {
			return result, err
		}
		if isSafeStemHash(hash) {
			_ = os.RemoveAll(filepath.Join(root.Path(), "stems", hash))
		}
		cleanupUnreferencedArtwork(ctx, root, db, art)
		if cdgPath != "" && validManagedPath(cdgPath, cdgdirs) {
			if n, err := db.CountCDGPathReferences(ctx, cdgPath); err == nil && n == 0 {
				_ = removeOptionalManagedFile(root, cdgPath, cdgdirs)
			}
		}
		result.DeletedSongHashes = append(result.DeletedSongHashes, hash)
	}
	if len(result.DeletedSongHashes) > 0 {
		_ = db.RecordMutation(ctx)
		s.publish("integrity-cleanup")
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

func remoteDeletionPathsForSong(ctx context.Context, db *cache.DB, song *model.Song) []string {
	seen := map[string]bool{}
	out := appendPortableObjectPath(nil, seen, song.FilePath)
	out = appendPortableObjectPath(out, seen, song.CdgPath)
	if stems, err := db.GetStems(ctx, song.Hash); err == nil && stems != nil {
		out = appendPortableObjectPath(out, seen, &stems.VocalsPath)
		out = appendPortableObjectPath(out, seen, &stems.AccompPath)
		out = appendPortableObjectPath(out, seen, stems.DrumsPath)
		out = appendPortableObjectPath(out, seen, stems.BassPath)
		out = appendPortableObjectPath(out, seen, stems.OtherPath)
	}
	if art, err := db.GetArtworkRecord(ctx, song.Hash); err == nil && art != nil {
		out = appendPortableObjectPath(out, seen, art.ArtworkThumbPath)
		out = appendPortableObjectPath(out, seen, art.ArtworkPreviewPath)
	}
	return out
}
