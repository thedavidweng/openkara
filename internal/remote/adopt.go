package remote

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"

	"github.com/thedavidweng/openkara/internal/cache"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

func syncDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return firstError(syncErr, closeErr)
}

func removeSQLiteSidecars(dbPath string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func validateSnapshotDatabase(path string) error {
	db, err := sql.Open("sqlite", cache.SQLiteDSN(path))
	if err != nil {
		return fmt.Errorf("%w: invalid downloaded library snapshot: %v", ErrIntegrity, err)
	}
	var quickCheck string
	quickErr := db.QueryRow(`PRAGMA quick_check`).Scan(&quickCheck)
	closeErr := db.Close()
	if quickErr != nil {
		return fmt.Errorf("%w: invalid downloaded library snapshot: %v", ErrIntegrity, quickErr)
	}
	if closeErr != nil {
		return fmt.Errorf("%w: invalid downloaded library snapshot: %v", ErrIntegrity, closeErr)
	}
	if quickCheck != "ok" {
		return fmt.Errorf("%w: invalid downloaded library snapshot", ErrIntegrity)
	}
	return nil
}

func (s *Service) activeLibraryID() string {
	if s.cfg == nil {
		return ""
	}
	cfgValue := s.cfg.Config()
	if cfgValue.ActiveLibraryID == nil {
		return ""
	}
	return *cfgValue.ActiveLibraryID
}

type adoptLocalGuard struct {
	expectedSeq uint64
}

func (s *Service) adoptRemote(ctx context.Context, rt *libraryRuntime, expectedRev string) error {
	return s.adoptRemoteSnapshot(ctx, rt, expectedRev, "")
}

func (s *Service) adoptRemoteSnapshot(ctx context.Context, rt *libraryRuntime, expectedRev, snapshotPath string) error {
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	rt.mu.Lock()
	if rt.state.Dirty || rt.state.ChoiceNeeded {
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return ErrChoiceNeeded
	}
	expectedSeq := rt.state.MutationSeq
	rt.mu.Unlock()
	return s.adoptRemoteSerializedSnapshot(ctx, rt, expectedRev, &adoptLocalGuard{expectedSeq: expectedSeq}, snapshotPath)
}

func (s *Service) adoptRemoteSerialized(ctx context.Context, rt *libraryRuntime, expectedRev string, guard *adoptLocalGuard) error {
	return s.adoptRemoteSerializedSnapshot(ctx, rt, expectedRev, guard, "")
}

func (s *Service) adoptRemoteSerializedSnapshot(ctx context.Context, rt *libraryRuntime, expectedRev string, guard *adoptLocalGuard, snapshotPath string) error {
	id := rt.library.ID
	fail := func(err error) error {
		s.setStatus(rt, StateOffline, err)
		return err
	}
	root := s.dbRootFor(rt.library)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fail(err)
	}
	dbPath := liveDBPath(root)
	tmp := snapshotPath
	if tmp == "" {
		tmp = dbPath + ".incoming"
		reader, err := rt.store.ReadRange(ctx, snapshotObject, 0, -1)
		if err != nil {
			return fail(err)
		}
		out, err := os.Create(tmp)
		if err != nil {
			_ = reader.Close()
			return fail(err)
		}
		_, copyErr := io.Copy(out, reader)
		readerCloseErr := reader.Close()
		syncErr := out.Sync()
		closeErr := out.Close()
		if err := firstError(copyErr, readerCloseErr, syncErr, closeErr); err != nil {
			_ = os.Remove(tmp)
			return fail(err)
		}
		if err := validateSnapshotDatabase(tmp); err != nil {
			_ = os.Remove(tmp)
			_ = removeSQLiteSidecars(tmp)
			return fail(err)
		}
	} else if _, err := os.Stat(tmp); err != nil {
		return fail(err)
	}
	rt.mu.Lock()
	if guard != nil && (rt.state.Dirty || rt.state.ChoiceNeeded || rt.state.MutationSeq != guard.expectedSeq || rt.pendingMutationSignals.Load() != 0) {
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		_ = os.Remove(tmp)
		invokeStatusHook(hook, libraryID, status, lastError)
		return ErrChoiceNeeded
	}
	failSwapLocked := func(err error, removeTmp bool) error {
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateOffline, err)
		rt.mu.Unlock()
		if removeTmp {
			_ = os.Remove(tmp)
		}
		invokeStatusHook(hook, libraryID, status, lastError)
		return err
	}
	active := s.activeLibraryID() == id
	if active && s.library.CloseActive != nil {
		s.library.CloseActive()
	}
	if err := removeSQLiteSidecars(dbPath); err != nil {
		return failSwapLocked(err, true)
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return failSwapLocked(err, true)
	}
	if err := syncDir(filepath.Dir(dbPath)); err != nil {
		return failSwapLocked(err, false)
	}
	mutationSeq := rt.state.MutationSeq
	rt.mu.Unlock()
	if active && s.library.OpenActive != nil {
		if openErr := s.library.OpenActive(); openErr != nil {
			return fail(openErr)
		}
	}
	rt.mu.Lock()
	rt.state.PublishedRev = expectedRev
	rt.state.ChoiceNeeded = false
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
	adoptedHook := s.hooks.Adopted
	rt.mu.Unlock()
	if active && adoptedHook != nil {
		adoptedHook(id)
	}
	invokeStatusHook(hook, libraryID, status, lastError)
	if stillDirty {
		s.enqueueDirty(id)
	}
	return nil
}

type objectChoiceStore interface {
	ObjectChoices(context.Context, string) ([]ObjectChoice, error)
	ChooseObject(context.Context, string, string) error
}

// SnapshotChoices lists the duplicate snapshot objects that need a user choice.
func (s *Service) SnapshotChoices(ctx context.Context, libraryID string) ([]ObjectChoice, error) {
	return s.snapshotChoices(ctx, libraryID, false)
}

// ReselectSnapshotChoices also lists duplicates after an explicit choice.
func (s *Service) ReselectSnapshotChoices(ctx context.Context, libraryID string) ([]ObjectChoice, error) {
	return s.snapshotChoices(ctx, libraryID, true)
}

func (s *Service) snapshotChoices(ctx context.Context, libraryID string, all bool) ([]ObjectChoice, error) {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return nil, errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return nil, err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return nil, errRuntimeRetired
	}
	chooser, ok := rt.store.(objectChoiceStore)
	if !ok {
		return nil, nil
	}
	if all {
		choices, err := chooser.ObjectChoices(ctx, snapshotObject)
		if errors.Is(err, ErrNotFound) || err == nil && len(choices) == 1 && !choices[0].Changed {
			return nil, nil
		}
		return choices, err
	}
	_, _, statErr := rt.store.Stat(ctx, snapshotObject)
	if statErr == nil || errors.Is(statErr, ErrNotFound) {
		return nil, nil
	}
	if !errors.Is(statErr, ErrChoiceNeeded) {
		return nil, statErr
	}
	choices, err := chooser.ObjectChoices(ctx, snapshotObject)
	if err == nil && len(choices) == 1 && !choices[0].Changed {
		return nil, ErrChoiceNeeded
	}
	return choices, err
}

// ChooseSnapshot adopts the verified copy locally, without publishing or scanning media.
func (s *Service) ChooseSnapshot(ctx context.Context, libraryID, fileID string) error {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	chooser, ok := rt.store.(*GoogleDriveProvider)
	if !ok {
		store, ok := rt.store.(objectChoiceStore)
		if !ok {
			return errors.New("remote provider does not expose object choices")
		}
		if err := store.ChooseObject(ctx, snapshotObject, fileID); err != nil {
			return err
		}
		rt.mu.Lock()
		rt.state.ChoiceNeeded = false
		rt.mu.Unlock()
		if err := s.prepareRuntimeForReconcile(ctx, rt); errors.Is(err, errReconcileDeferred) {
			return ErrChoiceNeeded
		} else {
			return err
		}
	}
	files, err := chooser.fileCandidates(ctx, snapshotObject)
	if errors.Is(err, ErrNotFound) {
		return ErrChoiceNeeded
	}
	if err != nil {
		return err
	}
	if !chooser.offerMatches(files) || len(files) == 1 && !chooser.snapshotChanged(files) {
		return ErrChoiceNeeded
	}
	var selected driveFile
	for _, f := range files {
		if f.ID == fileID {
			selected = f
			break
		}
	}
	if selected.ID == "" {
		return ErrChoiceNeeded
	}
	root := s.dbRootFor(*lib)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	path, _, problem := chooser.downloadPreview(ctx, root, selected)
	if problem != "" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("snapshot: %s", problem)
	}
	defer removePreview(path)
	current, err := chooser.fileCandidates(ctx, snapshotObject)
	if errors.Is(err, ErrNotFound) {
		return ErrChoiceNeeded
	}
	if err != nil {
		return err
	}
	if !maps.Equal(snapshotRevisions(files), snapshotRevisions(current)) {
		return ErrChoiceNeeded
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rt.mu.Lock()
	beforeIDs := chooser.RememberedObjectIDs()
	beforePin := rt.state.SnapshotPin
	beforeChoice := rt.state.ChoiceNeeded
	chooser.pinSnapshot(files, fileID)
	rt.state.SnapshotPin = &snapshotPin{Account: lib.AccountID, Folder: lib.RemoteRootLocator, File: fileID, IDs: snapshotIDs(files)}
	rt.state.ChoiceNeeded = false
	seq := rt.state.MutationSeq
	rt.mu.Unlock()
	err = s.adoptRemoteSerializedSnapshot(ctx, rt, driveRevision(selected), &adoptLocalGuard{expectedSeq: seq}, path)
	if errors.Is(err, ErrChoiceNeeded) {
		// Keep the pin, but make the caller resolve the local conflict.
		return ErrChoiceNeeded
	}
	if err != nil {
		rt.mu.Lock()
		chooser.SetRememberedObjectIDs(beforeIDs)
		chooser.restoreSnapshotPin(*lib, beforePin)
		rt.state.SnapshotPin = beforePin
		rt.state.ObjectIDs = beforeIDs
		rt.state.ChoiceNeeded = beforeChoice
		_ = s.writeStateJournalLocked(rt, critical)
		rt.mu.Unlock()
	}
	return err
}

func (s *Service) Resolve(ctx context.Context, libraryID string, keepLocal bool) error {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	if keepLocal {
		return s.publishRuntimeSerialized(ctx, rt, true)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		s.setStatus(rt, StateOffline, err)
		return err
	}
	return s.adoptRemoteSerialized(ctx, rt, rev, nil)
}

func (s *Service) MirrorLocalLibrary(ctx context.Context, localLibraryID, remoteLibraryID string) (err error) {
	local := s.findLibrary(localLibraryID)
	if local == nil || local.Kind != model.LibraryKindLocal || local.RootPath == "" {
		return errors.New("the source library must be a local library")
	}
	target := s.findLibrary(remoteLibraryID)
	if target == nil || !syncedLibraryKind(target.Kind) {
		return errors.New("the target library must be a synced library")
	}
	if target.Kind == model.LibraryKindSyncedFolder && target.RootPath == local.RootPath {
		return errors.New("the source and target libraries are the same folder")
	}
	if _, err := librarypkg.OpenRoot(local.RootPath); err != nil {
		return err
	}
	rt, err := s.runtimeFor(ctx, *target)
	if err != nil {
		return err
	}
	dbRoot := s.dbRootFor(*target)
	mediaRoot := dbRoot
	if target.Kind == model.LibraryKindSyncedFolder && target.RootPath != "" {
		mediaRoot = target.RootPath
	}
	if err := os.MkdirAll(dbRoot, 0o755); err != nil {
		return err
	}
	snapshot, err := vacuumSnapshot(filepath.Join(local.RootPath, cache.LibraryDatabaseFilename))
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)

	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	active := s.activeLibraryID() == target.ID
	closed := false
	if active && s.library.CloseActive != nil {
		s.library.CloseActive()
		closed = true
	}
	defer func() {
		if closed && s.library.OpenActive != nil {
			if openErr := s.library.OpenActive(); err == nil {
				err = openErr
			}
		}
	}()
	if target.Kind == model.LibraryKindSyncedFolder {
		for _, dir := range []string{"media", "media-g"} {
			if err := copyDirectoryTree(filepath.Join(local.RootPath, dir), filepath.Join(mediaRoot, dir)); err != nil {
				return err
			}
		}
	} else {
		mediaRoot = local.RootPath
	}
	dbPath := liveDBPath(dbRoot)
	tmp := dbPath + ".incoming"
	in, err := os.Open(snapshot)
	if err != nil {
		return err
	}
	out, err := os.Create(tmp)
	if err == nil {
		_, err = io.Copy(out, in)
	}
	closeErrs := []error{in.Close()}
	if out != nil {
		closeErrs = append(closeErrs, out.Sync(), out.Close())
	}
	if err := firstError(append([]error{err}, closeErrs...)...); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := removeSQLiteSidecars(dbPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := syncDir(filepath.Dir(dbPath)); err != nil {
		return err
	}
	rt.mu.Lock()
	rt.state.MediaUploaded = map[string]bool{}
	rt.state.MutationSeq++
	rt.mu.Unlock()
	return s.publishRuntimeFromMediaRoot(ctx, rt, true, mediaRoot)
}

func (s *Service) markRuntimeChoiceNeeded(rt *libraryRuntime) {
	rt.mu.Lock()
	rt.state.ChoiceNeeded = true
	hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
	rt.mu.Unlock()
	invokeStatusHook(hook, libraryID, status, lastError)
}

func (s *Service) publishInitializedLocal(ctx context.Context, rt *libraryRuntime, dbPath string) error {
	db, err := cache.Open(dbPath)
	if err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	s.markRuntimeDirty(rt)
	return s.publishRuntime(ctx, rt, false)
}

func (s *Service) initializeLibrary(ctx context.Context, lib model.RegisteredLibrary, dbPath string) error {
	rt, err := s.runtimeFor(ctx, lib)
	if err != nil {
		return err
	}
	if rev, _, err := rt.store.Stat(ctx, snapshotObject); err == nil {
		return s.adoptRemote(ctx, rt, rev)
	} else if errors.Is(err, ErrChoiceNeeded) {
		s.markRuntimeChoiceNeeded(rt)
		return nil
	} else if err != ErrNotFound {
		return err
	}
	return s.publishInitializedLocal(ctx, rt, dbPath)
}

func (s *Service) initializeLibraryWithRelocation(ctx context.Context, lib model.RegisteredLibrary, dbPath string, plan relocationSnapshotPlan) error {
	rt, err := s.runtimeFor(ctx, lib)
	if err != nil {
		return err
	}
	if plan.choiceNeeded {
		s.markRuntimeChoiceNeeded(rt)
		return nil
	}
	if plan.present {
		return s.adoptRemoteSnapshot(ctx, rt, plan.rev, plan.path)
	}
	return s.publishInitializedLocal(ctx, rt, dbPath)
}
