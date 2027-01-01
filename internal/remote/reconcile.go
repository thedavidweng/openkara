package remote

import (
	"context"
	"errors"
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

func (s *Service) reconcileStatus(rt *libraryRuntime, err error) error {
	s.setStatus(rt, StateOffline, err)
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
			if ValidateObjectPath(path) != nil || isIgnoredRemotePath(path) {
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

func isRemoteAudioFile(path string) bool {
	return strings.HasPrefix(path, "media/") && remoteAudioExtensions[remoteFileExt(path)]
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
	wasDirty := rt.state.Dirty
	rt.state.MutationSeq++
	rt.state.Dirty = true
	if !wasDirty || rt.stateJournalDirty {
		_ = s.writeStateJournalLocked(rt, critical)
	}
	rt.mu.Unlock()
	if s.activeLibraryID() == rt.library.ID && s.library.ActiveSongsChanged != nil {
		s.library.ActiveSongsChanged()
	}
}

func (s *Service) reconcileRuntime(ctx context.Context, rt *libraryRuntime) (retErr error) {
	dbRoot := s.dbRootFor(rt.library)
	libraryRoot := dbRoot
	if rt.library.Kind == model.LibraryKindSyncedFolder && rt.library.RootPath != "" {
		libraryRoot = rt.library.RootPath
	}
	root, db, err := openReconcileDB(libraryRoot, liveDBPath(dbRoot))
	if err != nil {
		return s.reconcileStatus(rt, err)
	}
	defer db.Close()

	files, order, err := collectRemoteFiles(ctx, rt.store)
	listingMissing := errors.Is(err, ErrNotFound)
	if err != nil && !listingMissing {
		return s.reconcileStatus(rt, err)
	}
	if listingMissing {
		files = map[string]ListedFile{}
		order = nil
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
	defer func() {
		if retErr == nil || !changed {
			return
		}
		rt.mu.Lock()
		if !rt.retired && rt.stateJournalDirty {
			_ = s.writeStateJournalLocked(rt, critical)
		}
		rt.mu.Unlock()
	}()
	var importErr error
	var scanErr error
	for i, path := range order {
		if err := ctx.Err(); err != nil {
			scanErr = err
			break
		}
		if isRemoteAudioFile(path) && !knownPrimary[path] {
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
			if stemsChanged {
				changed = true
			}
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
		rt.mu.Unlock()
		err = s.publishRuntimeSerialized(pubCtx, rt, false)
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
		return s.reconcileStatus(rt, importErr)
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
