package remote

import (
	"context"
	"errors"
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

func remoteStreamingSong(song model.Song) bool {
	return song.AudioSourceKind != "" && song.IsRemote()
}

func collectRemoteFiles(ctx context.Context, store Store) (map[string]ListedFile, []string, error) {
	files := map[string]ListedFile{}
	order := []string{}
	err := store.ListFiles(ctx, "", 256, func(page []ListedFile) error {
		for _, file := range page {
			path := file.Path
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

func localStemFile(root, portable string) bool {
	if portable == "" {
		return false
	}
	path := filepath.Join(root, filepath.FromSlash(portable))
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func stemPathListed(order []string, portable string) bool {
	for _, objectPath := range order {
		if objectPath == portable {
			return true
		}
	}
	return false
}

func stemPathAvailable(libraryRoot string, order []string, portable string) bool {
	return localStemFile(libraryRoot, portable) || stemPathListed(order, portable)
}

func stemEntryPaths(entry *cache.StemCacheEntry) []string {
	if entry == nil || entry.VocalsPath == "" {
		return nil
	}
	paths := []string{entry.VocalsPath}
	if entry.DrumsPath != nil && entry.BassPath != nil && entry.OtherPath != nil {
		return append(paths, *entry.DrumsPath, *entry.BassPath, *entry.OtherPath)
	}
	if entry.AccompPath == "" {
		return nil
	}
	return append(paths, entry.AccompPath)
}

func stemEntryHasUnpublishedLocalFiles(root string, entry *cache.StemCacheEntry, uploaded map[string]bool) bool {
	paths := stemEntryPaths(entry)
	if len(paths) == 0 {
		return false
	}
	unpublished := false
	for _, path := range paths {
		if !localStemFile(root, path) {
			return false
		}
		if !uploaded[path] {
			unpublished = true
		}
	}
	return unpublished
}

func reconcileStemRows(ctx context.Context, db *cache.DB, songs []model.Song, order []string, libraryRoot string, uploaded map[string]bool, mutation func()) (bool, error) {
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
				// A separation that finishes after the remote listing is absent from
				// that listing. Its files are local and must not be deleted by stale
				// remote state; publishing uploads them instead.
				if stemEntryHasUnpublishedLocalFiles(libraryRoot, existing, uploaded) {
					continue
				}
				if err := db.DeleteStems(ctx, song.Hash); err != nil {
					return false, err
				}
				if mutation != nil {
					mutation()
				}
				changed = true
			}
			continue
		}
		if !sameStemEntry(existing, desired) {
			if existing != nil && existing.AccompPath != "" && existing.DrumsPath == nil && existing.BassPath == nil && existing.OtherPath == nil && desired.DrumsPath != nil {
				// Optional objects left by an earlier four-stem separation must not
				// resurrect that row after the authoritative record was downgraded.
				// Keep the two-stem row only while both of its files remain usable.
				if stemPathAvailable(libraryRoot, order, existing.VocalsPath) && stemPathAvailable(libraryRoot, order, existing.AccompPath) {
					continue
				}
			}
			if stemEntryHasUnpublishedLocalFiles(libraryRoot, existing, uploaded) {
				continue
			}
			if err := db.UpsertStems(ctx, *desired); err != nil {
				return false, err
			}
			if mutation != nil {
				mutation()
			}
			changed = true
		}
	}
	return changed, nil
}

// markRuntimeLocalMutation durably records a commit made directly in the
// reconcile working copy. It deliberately does not enqueue the background
// publisher: reconciliation itself publishes before returning, and a concurrent
// publish must not serialize a half-finished reconcile scan.
func (s *Service) markRuntimeLocalMutation(rt *libraryRuntime) {
	rt.mu.Lock()
	if rt.retired {
		rt.mu.Unlock()
		return
	}
	rt.state.MutationSeq++
	rt.state.Dirty = true
	_ = saveState(s.statePath(rt.library.ID), rt.state)
	rt.mu.Unlock()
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
	listingMissing := errors.Is(err, ErrNotFound)
	if err != nil && !listingMissing {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return s.reconcileStatusLocked(rt, err)
	}
	if listingMissing {
		files = map[string]ListedFile{}
		order = nil
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		return err
	}
	deletedMedia, err := db.DeletedMediaPaths(ctx)
	if err != nil {
		return err
	}
	knownPrimary := map[string]bool{}
	for _, song := range songs {
		if remoteStreamingSong(song) || song.FilePath == nil || *song.FilePath == "" {
			continue
		}
		knownPrimary[*song.FilePath] = true
	}

	progress := model.RemoteReconcileProgress{LibraryID: rt.library.ID, Running: true, Total: len(order)}
	s.recordReconcile(rt, progress, nil)
	defer func() {
		if progress.Running {
			progress.Running = false
			s.recordReconcile(rt, progress, nil)
		}
	}()
	added := 0
	changed := false
	var importErr error
	var scanErr error
	for i, path := range order {
		if err := ctx.Err(); err != nil {
			scanErr = err
			break
		}
		if isRemoteAudioFile(path) && !knownPrimary[path] && deletedMedia[path] != "1" {
			var imported *model.Song
			reader, err := s.cache.OpenRangeReader(ctx, rt.store, rt.library.ID, path, uint64(files[path].Size))
			if err != nil {
				// Opening the reader happens before the import can write anything.
				if importErr == nil {
					importErr = err
				}
			} else {
				imported, err = librarypkg.ImportRemoteAudioObject(ctx, root, db, reader, path)
				_ = reader.Close()
				if err != nil {
					// Importing can commit part of a per-song batch and still report that
					// song as failed. Publish conservatively so no committed row is left
					// only in the local working copy.
					s.markRuntimeLocalMutation(rt)
					changed = true
					if importErr == nil {
						importErr = err
					}
				}
			}
			if err == nil {
				knownPrimary[path] = true
				if imported != nil && imported.FilePath != nil {
					if *imported.FilePath == path {
						s.markRuntimeLocalMutation(rt)
						added++
						changed = true
					} else if _, oldExists := files[*imported.FilePath]; !oldExists {
						if updateErr := db.UpdateSongFilePath(ctx, imported.Hash, path); updateErr != nil {
							if importErr == nil {
								importErr = updateErr
							}
						} else {
							s.markRuntimeLocalMutation(rt)
							changed = true
						}
					}
				}
			}
		}
		if err := ctx.Err(); err != nil {
			scanErr = err
			break
		}
		progress.Checked = i + 1
		s.recordReconcile(rt, progress, nil)
	}

	songs, err = db.ListSongs(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	report := model.IntegrityReport{LibraryID: rt.library.ID, MissingPrimaryMedia: []model.ManagedAssetIssue{}, EmptyPrimaryMedia: []model.ManagedAssetIssue{}, MissingOptionalAssets: []model.ManagedAssetIssue{}, EmptyOptionalAssets: []model.ManagedAssetIssue{}, OrphanedManagedFiles: []string{}}
	for _, song := range songs {
		if remoteStreamingSong(song) {
			report.SkippedRemoteSongs++
			continue
		}
		report.CheckedRemoteSongs++
		if song.FilePath == nil || *song.FilePath == "" {
			continue
		}
		path := *song.FilePath
		if _, ok := files[path]; !ok {
			report.MissingPrimaryMedia = append(report.MissingPrimaryMedia, model.ManagedAssetIssue{SongHash: song.Hash, AssetType: "primary_media", Path: path})
		}
	}
	if scanErr == nil && !listingMissing {
		rt.mu.Lock()
		uploaded := make(map[string]bool, len(rt.state.MediaUploaded))
		for path, done := range rt.state.MediaUploaded {
			uploaded[path] = done
		}
		rt.mu.Unlock()
		stemsChanged, err := reconcileStemRows(ctx, db, songs, order, libraryRoot, uploaded, func() { s.markRuntimeLocalMutation(rt) })
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			scanErr = err
			// A canceled stem write can leave an earlier row committed. Publish or
			// at least persist Dirty conservatively rather than stranding it locally.
			changed = true
		} else {
			changed = changed || stemsChanged
		}
	}

	progress.Running = false
	progress.Finished = false
	progress.AddedSongs = added
	progress.MissingEntries = len(report.MissingPrimaryMedia)
	if listingMissing {
		// A missing repository root is an empty view for the integrity report,
		// not authoritative remote state. Report what is absent without deleting
		// local rows or publishing an empty replacement library.
		progress.Finished = true
		s.recordReconcile(rt, progress, &report)
		return nil
	}
	s.recordReconcile(rt, progress, &report)

	if changed {
		pubCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rt.mu.Lock()
		rt.state.MutationSeq++
		rt.state.Dirty = true
		err = s.publishRuntimeLocked(pubCtx, rt, false)
		rt.mu.Unlock()
		cancel()
		if err != nil {
			if scanErr != nil {
				return scanErr
			}
			return err
		}
	}
	if scanErr != nil {
		return scanErr
	}
	if importErr != nil {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return s.reconcileStatusLocked(rt, importErr)
	}
	progress.Finished = true
	s.recordReconcile(rt, progress, &report)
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
