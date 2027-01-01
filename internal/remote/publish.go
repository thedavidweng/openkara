package remote

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

type mediaReference struct {
	Path   string
	SongID string
}

func appendMediaReference(out []mediaReference, seen map[string]bool, songID string, value sql.NullString) []mediaReference {
	if !value.Valid {
		return out
	}
	p := value.String
	if strings.IndexByte(p, '\\') >= 0 {
		p = strings.ReplaceAll(p, "\\", "/")
	}
	for _, prefix := range []string{"media/", "media-g/", "stems/", "artwork/"} {
		if strings.HasPrefix(p, prefix) && !seen[p] {
			seen[p] = true
			return append(out, mediaReference{Path: p, SongID: songID})
		}
	}
	return out
}

func scanMediaReferences(rows *sql.Rows, out []mediaReference, seen map[string]bool, columns int) ([]mediaReference, error) {
	values := make([]sql.NullString, columns)
	dest := make([]any, columns)
	for i := range values {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		songID := values[0].String
		for _, value := range values[1:] {
			out = appendMediaReference(out, seen, songID, value)
		}
	}
	return out, rows.Err()
}

func referencedMedia(dbPath string) ([]mediaReference, error) {
	db, err := sql.Open("sqlite", cache.SQLiteDSN(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	seen := map[string]bool{}
	out := []mediaReference{}
	rows, err := db.Query(`SELECT hash,file_path,cdg_path,artwork_thumb_path,artwork_preview_path FROM songs`)
	if err != nil {
		return nil, err
	}
	out, err = scanMediaReferences(rows, out, seen, 5)
	closeErr := rows.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	rows, err = db.Query(`SELECT song_hash,vocals_path,accomp_path,drums_path,bass_path,other_path FROM stems`)
	if err != nil {
		return nil, err
	}
	out, err = scanMediaReferences(rows, out, seen, 6)
	closeErr = rows.Close()
	if err != nil {
		return nil, err
	}
	return out, closeErr
}

func vacuumSnapshot(liveDB string) (string, error) {
	tmp, err := os.CreateTemp("", "openkara-snapshot-*.db")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", cache.SQLiteDSN(liveDB))
	if err != nil {
		return "", err
	}
	escaped := strings.ReplaceAll(path, "'", "''")
	_, err = db.Exec(`VACUUM INTO '` + escaped + `'`)
	closeErr := db.Close()
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return "", closeErr
	}
	return path, nil
}

var errLocalMediaNotFound = errors.New("local media file not found")

func uploadFile(ctx context.Context, store Store, root, rel string) error {
	if _, _, err := store.Stat(ctx, rel); err == nil {
		return nil
	} else if err != ErrNotFound {
		return err
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return errLocalMediaNotFound
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	_, err = store.Put(ctx, rel, f, st.Size(), "")
	if err == ErrConflict {
		// Immutable media is content-addressed; an existing object is already the needed object.
		return nil
	}
	return err
}

func (s *Service) recordUpload(rt *libraryRuntime, snapshot model.UploadStatusSnapshot) {
	rt.mu.Lock()
	captureObjectIDs(rt.store, &rt.state)
	if rt.state.UploadStatuses == nil {
		rt.state.UploadStatuses = map[string]model.UploadStatusSnapshot{}
	}
	rt.state.UploadStatuses[snapshot.SongID] = snapshot
	_ = s.writeStateJournalLocked(rt, progress)
	hook := s.hooks.Upload
	rt.mu.Unlock()
	if hook != nil {
		hook(snapshot)
	}
}

func uploadFailure(err error) *model.CommandError {
	return &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRetry}
}

func (s *Service) UploadStatuses(ctx context.Context) ([]model.UploadStatusSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := []model.UploadStatusSnapshot{}
	for _, lib := range s.remoteLibraries() {
		s.mu.Lock()
		rt := s.libs[lib.ID]
		s.mu.Unlock()
		if rt != nil {
			rt.mu.Lock()
			for _, status := range rt.state.UploadStatuses {
				out = append(out, status)
			}
			rt.mu.Unlock()
			continue
		}
		for _, status := range loadState(s.statePath(lib.ID)).UploadStatuses {
			out = append(out, status)
		}
	}
	return out, nil
}

func deletableRemoteObjectPath(objectPath string) bool {
	if err := ValidateObjectPath(objectPath); err != nil {
		return false
	}
	for _, prefix := range []string{"media/", "media-g/", "stems/", "artwork/"} {
		if strings.HasPrefix(objectPath, prefix) {
			return true
		}
	}
	return false
}

func (s *Service) queueRemoteObjectDeletion(ctx context.Context, libraryID string, objectPaths []string, valid func(string) bool) error {
	lib := s.findLibrary(libraryID)
	if lib == nil || lib.Kind != model.LibraryKindRemote {
		return os.ErrNotExist
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.retired {
		return errRuntimeRetired
	}
	if rt.state.PendingDeletes == nil {
		rt.state.PendingDeletes = map[string]bool{}
	}
	for _, objectPath := range objectPaths {
		rel := strings.ReplaceAll(objectPath, "\\", "/")
		if !valid(rel) {
			return ErrIntegrity
		}
		rt.state.PendingDeletes[rel] = true
	}
	return s.writeStateJournalLocked(rt, critical)
}

// QueueStemObjectDeletion records remote stem objects made obsolete by a
// downgrade. They are deleted only after a published snapshot no longer
// references them, so a failed or interrupted downgrade cannot remove files
// still needed by the remote library.
func (s *Service) QueueStemObjectDeletion(ctx context.Context, songID string, objectPaths []string) error {
	libraryID := s.activeLibraryID()
	prefix := "stems/" + songID + "/"
	return s.queueRemoteObjectDeletion(ctx, libraryID, objectPaths, func(rel string) bool {
		return strings.HasPrefix(rel, prefix) && deletableRemoteObjectPath(rel)
	})
}

// QueueRemoteObjectDeletion records managed objects made obsolete by deleting
// a song. They are removed only after a published snapshot no longer references
// them, so other devices never lose media before they receive the deletion.
func (s *Service) QueueRemoteObjectDeletion(ctx context.Context, libraryID string, objectPaths []string) error {
	return s.queueRemoteObjectDeletion(ctx, libraryID, objectPaths, deletableRemoteObjectPath)
}

func (s *Service) processPendingDeletes(ctx context.Context, rt *libraryRuntime, referenced []mediaReference) error {
	rt.mu.Lock()
	if len(rt.state.PendingDeletes) == 0 {
		rt.mu.Unlock()
		return nil
	}
	paths := make([]string, 0, len(rt.state.PendingDeletes))
	for objectPath := range rt.state.PendingDeletes {
		paths = append(paths, objectPath)
	}
	rt.mu.Unlock()
	deleter, ok := rt.store.(objectDeleter)
	if !ok {
		return errors.New("remote provider does not support deletion")
	}
	referencedPaths := map[string]bool{}
	for _, ref := range referenced {
		referencedPaths[ref.Path] = true
	}
	sort.Strings(paths)
	targets := make([]string, 0, len(paths))
	for _, objectPath := range paths {
		if !referencedPaths[objectPath] {
			targets = append(targets, objectPath)
		}
	}
	if len(targets) == 0 {
		return nil
	}

	workerCount := min(6, len(targets))
	type deleteJob struct {
		index int
		path  string
	}
	type deleteResult struct {
		index int
		path  string
		err   error
	}
	workerCtx := ctx
	jobs := make(chan deleteJob)
	results := make(chan deleteResult, len(targets))
	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				err := deleter.Delete(workerCtx, job.path)
				if errors.Is(err, ErrNotFound) {
					err = nil
				}
				results <- deleteResult{index: job.index, path: job.path, err: err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for i, objectPath := range targets {
			select {
			case <-workerCtx.Done():
				return
			case jobs <- deleteJob{index: i, path: objectPath}:
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	ordered := make([]deleteResult, len(targets))
	received := 0
	var firstErr error
	for result := range results {
		ordered[result.index] = result
		received++
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
	}
	if err := ctx.Err(); err != nil && firstErr == nil {
		firstErr = err
	}
	deleted := make([]string, 0, received)
	for i, objectPath := range targets {
		result := ordered[i]
		if result.path == "" || result.err != nil {
			continue
		}
		deleted = append(deleted, objectPath)
	}
	if err := s.mutateStateJournal(rt, final, func(state *libraryState) {
		for _, objectPath := range deleted {
			delete(state.PendingDeletes, objectPath)
			if state.MediaUploaded != nil {
				delete(state.MediaUploaded, objectPath)
			}
		}
		if len(state.PendingDeletes) == 0 {
			state.PendingDeletes = nil
		}
	}); err != nil {
		return err
	}
	return firstErr
}

func (s *Service) publishRuntimeSerialized(ctx context.Context, rt *libraryRuntime, overwrite bool) error {
	return s.publishRuntimeFromMediaRoot(ctx, rt, overwrite, "")
}

func (s *Service) publishRuntimeFromMediaRoot(ctx context.Context, rt *libraryRuntime, overwrite bool, mediaRootOverride string) error {
	id := rt.library.ID
	fail := func(err error) error {
		if errors.Is(err, ErrChoiceNeeded) {
			s.markRuntimeChoiceNeeded(rt)
		} else {
			s.setStatus(rt, StateOffline, err)
		}
		return err
	}
	// Do not upload media before discovering that Drive needs a snapshot choice.
	if p, ok := rt.store.(*GoogleDriveProvider); ok {
		rt.mu.Lock()
		paused := rt.state.ChoiceNeeded
		rt.mu.Unlock()
		if paused && !overwrite {
			return fail(ErrChoiceNeeded)
		}
		if _, _, err := p.Stat(ctx, snapshotObject); err != nil && !errors.Is(err, ErrNotFound) {
			return fail(err)
		}
	}
	s.setStatus(rt, StatePublishing, nil)
	dbRoot := s.dbRootFor(rt.library)
	mediaRoot := dbRoot
	if rt.library.Kind == model.LibraryKindSyncedFolder && rt.library.RootPath != "" {
		mediaRoot = rt.library.RootPath
	}
	if mediaRootOverride != "" {
		mediaRoot = mediaRootOverride
	}
	liveDB := liveDBPath(dbRoot)
	if _, err := os.Stat(liveDB); err != nil {
		return fail(err)
	}
	rt.mu.Lock()
	mutationSeq := rt.state.MutationSeq
	publishedRev := rt.state.PublishedRev
	mediaUploaded := make(map[string]bool, len(rt.state.MediaUploaded))
	for path, uploaded := range rt.state.MediaUploaded {
		mediaUploaded[path] = uploaded
	}
	rt.mu.Unlock()
	snapshot, err := vacuumSnapshot(liveDB)
	if err != nil {
		return fail(err)
	}
	defer os.Remove(snapshot)
	media, err := referencedMedia(snapshot)
	if err != nil {
		return fail(err)
	}
	groups := map[string][]string{}
	order := []string{}
	for _, ref := range media {
		if mediaUploaded[ref.Path] {
			continue
		}
		songID := ref.SongID
		if songID == "" {
			songID = ref.Path
		}
		if _, ok := groups[songID]; !ok {
			order = append(order, songID)
		}
		groups[songID] = append(groups[songID], ref.Path)
	}
	type publishJob struct {
		index  int
		songID string
		paths  []string
	}
	type publishResult struct {
		index    int
		songID   string
		uploaded []string
		missing  int
		err      error
	}
	if len(order) != 0 {
		workerCount := min(6, len(order))
		workerCtx, cancelWorkers := context.WithCancel(ctx)
		defer cancelWorkers()
		jobs := make(chan publishJob)
		results := make(chan publishResult, len(order))
		var wg sync.WaitGroup
		for range workerCount {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobs {
					result := publishResult{index: job.index, songID: job.songID}
					for _, rel := range job.paths {
						if err := uploadFile(workerCtx, rt.store, mediaRoot, rel); err != nil {
							if errors.Is(err, errLocalMediaNotFound) {
								result.missing++
								continue
							}
							result.err = err
							break
						}
						if err := s.journalStoreObjectIDs(rt); err != nil {
							result.err = err
							break
						}
						result.uploaded = append(result.uploaded, rel)
					}
					results <- result
				}
			}()
		}
		go func() {
			defer close(jobs)
			for i, songID := range order {
				job := publishJob{index: i, songID: songID, paths: groups[songID]}
				select {
				case <-workerCtx.Done():
					return
				case jobs <- job:
				}
			}
		}()
		go func() {
			wg.Wait()
			close(results)
		}()

		ordered := make([]*publishResult, len(order))
		nextCommit := 0
		commitStopped := false
		var firstErr error
		var firstCancel error
		for result := range results {
			result := result
			ordered[result.index] = &result
			if result.err != nil {
				cancelWorkers()
				if errors.Is(result.err, context.Canceled) || errors.Is(result.err, context.DeadlineExceeded) {
					if firstCancel == nil {
						firstCancel = result.err
					}
				} else if firstErr == nil {
					firstErr = result.err
				}
			}
			for nextCommit < len(order) && ordered[nextCommit] != nil {
				result := ordered[nextCommit]
				nextCommit++
				if commitStopped {
					continue
				}
				remoteID := rt.library.ID
				s.recordUpload(rt, model.UploadStatusSnapshot{SongID: result.songID, State: model.UploadRunning, Percent: 0, RemoteLibraryID: &remoteID})
				if len(result.uploaded) != 0 {
					uploaded := append([]string(nil), result.uploaded...)
					_ = s.mutateStateJournal(rt, progress, func(state *libraryState) {
						if state.MediaUploaded == nil {
							state.MediaUploaded = map[string]bool{}
						}
						for _, rel := range uploaded {
							state.MediaUploaded[rel] = true
						}
					})
				}
				if result.err != nil {
					// A worker context cancellation can be the consequence of an earlier
					// primary upload failure. Do not attribute that failure to this song;
					// still keep any objects it uploaded before stopping.
					secondaryCancel := firstErr != nil && (errors.Is(result.err, context.Canceled) || errors.Is(result.err, context.DeadlineExceeded))
					if !secondaryCancel {
						s.recordUpload(rt, model.UploadStatusSnapshot{SongID: result.songID, State: model.UploadFailed, Percent: 0, RemoteLibraryID: &remoteID, Error: uploadFailure(result.err)})
						commitStopped = true
					}
					continue
				}
				if result.missing != 0 {
					detail := fmt.Sprintf("%d referenced media file(s) are missing locally and remotely", result.missing)
					s.recordUpload(rt, model.UploadStatusSnapshot{SongID: result.songID, State: model.UploadSkipped, Percent: 0, RemoteLibraryID: &remoteID, Detail: &detail})
					continue
				}
				s.recordUpload(rt, model.UploadStatusSnapshot{SongID: result.songID, State: model.UploadCompleted, Percent: 100, RemoteLibraryID: &remoteID})
			}
		}
		if firstErr == nil {
			firstErr = firstCancel
		}
		if firstErr != nil {
			return fail(firstErr)
		}
	}
	f, err := os.Open(snapshot)
	if err != nil {
		return fail(err)
	}
	st, _ := f.Stat()
	ifRev := publishedRev
	if overwrite {
		rev, _, statErr := rt.store.Stat(ctx, snapshotObject)
		if statErr != nil && statErr != ErrNotFound {
			_ = f.Close()
			return fail(statErr)
		}
		ifRev = rev
	}
	newRev, putErr := rt.store.Put(ctx, snapshotObject, f, st.Size(), ifRev)
	_ = f.Close()
	if putErr == ErrConflict {
		rt.mu.Lock()
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return putErr
	}
	if putErr != nil {
		return fail(putErr)
	}
	rt.mu.Lock()
	rt.state.PublishedRev = newRev
	rt.state.ChoiceNeeded = false
	rt.mu.Unlock()
	if err := s.processPendingDeletes(ctx, rt, media); err != nil {
		return fail(err)
	}
	rt.mu.Lock()
	stillDirty := rt.state.MutationSeq != mutationSeq
	var (
		hook      func(string, State, string)
		libraryID string
		status    State
		lastError string
	)
	if !stillDirty {
		rt.state.Dirty = false
		hook, libraryID, status, lastError = s.applyStatusLocked(rt, StateUpToDate, nil)
	} else {
		rt.state.Dirty = true
		hook, libraryID, status, lastError = s.applyStatusLocked(rt, StatePublishing, nil)
	}
	rt.mu.Unlock()
	invokeStatusHook(hook, libraryID, status, lastError)
	if stillDirty {
		s.enqueueDirty(id)
	}
	return nil
}
