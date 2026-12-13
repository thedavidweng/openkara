package remote

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

func openReconcileDB(libraryRoot, dbPath string) (*librarypkg.Root, *cache.DB, error) {
	root, err := librarypkg.OpenRoot(libraryRoot)
	if err != nil {
		return nil, nil, err
	}
	db, err := cache.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	return root, db, nil
}

func (s *Service) recordReconcile(rt *libraryRuntime, progress model.RemoteReconcileProgress, report *model.IntegrityReport) {
	rt.mu.Lock()
	rt.reconcileProgress = progress
	if report != nil {
		copy := *report
		rt.reconcileReport = &copy
	}
	hook := s.hooks.Reconcile
	rt.mu.Unlock()
	if hook != nil {
		hook(progress)
	}
}

func (s *Service) reconcileStatusLocked(rt *libraryRuntime, err error) error {
	s.setStatusLocked(rt, StateOffline, err)
	return err
}

func normalizeRemoteObjectPath(path string) string {
	return strings.ReplaceAll(path, "\\", "/")
}

func remoteStreamingSong(song model.Song) bool {
	return song.AudioSourceKind != "" && song.IsRemote()
}

func collectRemoteFiles(ctx context.Context, store Store) (map[string]ListedFile, []string, error) {
	files := map[string]ListedFile{}
	order := []string{}
	err := store.ListFiles(ctx, "", 256, func(page []ListedFile) error {
		for _, file := range page {
			path := normalizeRemoteObjectPath(file.Path)
			if ValidateObjectPath(path) != nil {
				continue
			}
			if _, exists := files[path]; exists {
				continue
			}
			files[path] = file
			order = append(order, path)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(order)
	return files, order, nil
}

var remoteAudioExtensions = map[string]bool{
	"mp3": true, "flac": true, "wav": true, "ogg": true, "m4a": true,
	"aac": true, "wma": true, "opus": true, "aiff": true, "aif": true,
}

func remoteFileExt(path string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	return ext
}

func isRemoteAudioFile(path string) bool {
	return strings.HasPrefix(path, "media/") && remoteAudioExtensions[remoteFileExt(path)]
}

func collectStemFiles(order []string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, path := range order {
		parts := strings.Split(path, "/")
		if len(parts) != 3 || parts[0] != "stems" || !remoteAudioExtensions[remoteFileExt(path)] {
			continue
		}
		stem := strings.TrimSuffix(parts[2], filepath.Ext(parts[2]))
		if stem == "accompaniment" {
			stem = "accomp"
		}
		switch stem {
		case "vocals", "accomp", "drums", "bass", "other":
		default:
			continue
		}
		if out[parts[1]] == nil {
			out[parts[1]] = map[string]string{}
		}
		if _, exists := out[parts[1]][stem]; !exists {
			out[parts[1]][stem] = path
		}
	}
	return out
}

func desiredStemEntry(hash string, files map[string]string, existing *cache.StemCacheEntry, now int64) *cache.StemCacheEntry {
	vocals := files["vocals"]
	if vocals == "" {
		return nil
	}
	entry := &cache.StemCacheEntry{SongHash: hash, VocalsPath: vocals, SeparatedAt: now, ModelVariant: string(model.ModelVariantHtdemucs)}
	if existing != nil {
		entry.SeparatedAt = existing.SeparatedAt
		entry.ModelVariant = existing.ModelVariant
	}
	if drums, bass, other := files["drums"], files["bass"], files["other"]; drums != "" && bass != "" && other != "" {
		entry.DrumsPath = &drums
		entry.BassPath = &bass
		entry.OtherPath = &other
		return entry
	}
	if files["accomp"] == "" {
		return nil
	}
	entry.AccompPath = files["accomp"]
	return entry
}

func sameStemEntry(a, b *cache.StemCacheEntry) bool {
	if a == nil || b == nil {
		return a == b
	}
	optionalEqual := func(x, y *string) bool {
		if x == nil || y == nil {
			return x == y
		}
		return *x == *y
	}
	return a.VocalsPath == b.VocalsPath && a.AccompPath == b.AccompPath && optionalEqual(a.DrumsPath, b.DrumsPath) && optionalEqual(a.BassPath, b.BassPath) && optionalEqual(a.OtherPath, b.OtherPath)
}

func reconcileStemRows(ctx context.Context, db *cache.DB, songs []model.Song, order []string) (bool, error) {
	stemFiles := collectStemFiles(order)
	changed := false
	now := time.Now().Unix()
	for _, song := range songs {
		existing, err := db.GetStems(ctx, song.Hash)
		if err != nil {
			return false, err
		}
		desired := desiredStemEntry(song.Hash, stemFiles[song.Hash], existing, now)
		if desired == nil {
			if existing != nil {
				if err := db.DeleteStems(ctx, song.Hash); err != nil {
					return false, err
				}
				changed = true
			}
			continue
		}
		if !sameStemEntry(existing, desired) {
			if err := db.UpsertStems(ctx, *desired); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

func (s *Service) reconcileRuntime(ctx context.Context, rt *libraryRuntime) error {
	dbRoot := s.dbRootFor(rt.library)
	libraryRoot := dbRoot
	if rt.library.Kind == model.LibraryKindSyncedFolder && rt.library.RootPath != "" {
		libraryRoot = rt.library.RootPath
	}
	root, db, err := openReconcileDB(libraryRoot, liveDBPath(dbRoot))
	if err != nil {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return s.reconcileStatusLocked(rt, err)
	}
	defer db.Close()

	files, order, err := collectRemoteFiles(ctx, rt.store)
	if err != nil {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return s.reconcileStatusLocked(rt, err)
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		return err
	}
	knownPrimary := map[string]bool{}
	for _, song := range songs {
		if remoteStreamingSong(song) || song.FilePath == nil || *song.FilePath == "" {
			continue
		}
		knownPrimary[normalizeRemoteObjectPath(*song.FilePath)] = true
	}

	progress := model.RemoteReconcileProgress{LibraryID: rt.library.ID, Running: true, Total: len(order)}
	s.recordReconcile(rt, progress, nil)
	added := 0
	changed := false
	var importErr error
	for i, path := range order {
		if isRemoteAudioFile(path) && !knownPrimary[path] {
			var reader io.ReadSeekCloser
			var err error
			if rt.library.Kind == model.LibraryKindSyncedFolder {
				reader, err = os.Open(filepath.Join(libraryRoot, filepath.FromSlash(path)))
			} else {
				reader, err = s.cache.OpenRangeReader(ctx, rt.store, rt.library.ID, path, uint64(files[path].Size))
			}
			if err == nil {
				_, err = librarypkg.ImportRemoteAudioObject(ctx, root, db, reader, path)
				_ = reader.Close()
			}
			if err != nil {
				if importErr == nil {
					importErr = err
				}
			} else {
				added++
				changed = true
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		progress.Checked = i + 1
		s.recordReconcile(rt, progress, nil)
	}

	songs, err = db.ListSongs(ctx)
	if err != nil {
		return err
	}
	report := model.IntegrityReport{MissingPrimaryMedia: []model.ManagedAssetIssue{}, EmptyPrimaryMedia: []model.ManagedAssetIssue{}, MissingOptionalAssets: []model.ManagedAssetIssue{}, EmptyOptionalAssets: []model.ManagedAssetIssue{}, OrphanedManagedFiles: []string{}}
	for _, song := range songs {
		if remoteStreamingSong(song) {
			report.SkippedRemoteSongs++
			continue
		}
		report.CheckedRemoteSongs++
		if song.FilePath == nil || *song.FilePath == "" {
			continue
		}
		path := normalizeRemoteObjectPath(*song.FilePath)
		if _, ok := files[path]; !ok {
			report.MissingPrimaryMedia = append(report.MissingPrimaryMedia, model.ManagedAssetIssue{SongHash: song.Hash, AssetType: "primary_media", Path: path})
		}
	}
	stemsChanged, err := reconcileStemRows(ctx, db, songs, order)
	if err != nil {
		return err
	}
	changed = changed || stemsChanged

	progress.Running = false
	progress.Finished = true
	progress.AddedSongs = added
	progress.MissingEntries = len(report.MissingPrimaryMedia)
	s.recordReconcile(rt, progress, &report)

	if changed {
		rt.mu.Lock()
		rt.state.MutationSeq++
		rt.state.Dirty = true
		err = s.publishRuntimeLocked(ctx, rt, false)
		rt.mu.Unlock()
		if err != nil {
			return err
		}
	}
	if importErr != nil {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return s.reconcileStatusLocked(rt, importErr)
	}
	return nil
}

func (s *Service) ReconcileStatus(libraryID string) (model.RemoteReconcileProgress, *model.IntegrityReport) {
	s.mu.Lock()
	rt := s.libs[libraryID]
	s.mu.Unlock()
	if rt == nil {
		return model.RemoteReconcileProgress{}, nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	progress := rt.reconcileProgress
	var report *model.IntegrityReport
	if rt.reconcileReport != nil {
		copy := *rt.reconcileReport
		report = &copy
	}
	return progress, report
}
