package remote

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

// gatedStore wraps a Store (and optional objectDeleter) so tests can pause
// specific store operations in flight and verify that rt.mu is not held across
// remote I/O.
type gatedStore struct {
	Store

	gateOp   string
	gatePath string
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
}

func newGatedStore(base Store, op, path string) *gatedStore {
	return &gatedStore{
		Store:    base,
		gateOp:   op,
		gatePath: path,
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
	}
}

func (g *gatedStore) maybeGate(ctx context.Context, op, path string) error {
	if g.gateOp != op {
		return nil
	}
	if g.gatePath != "" && g.gatePath != path {
		return nil
	}
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gatedStore) Stat(ctx context.Context, path string) (string, int64, error) {
	if err := g.maybeGate(ctx, "stat", path); err != nil {
		return "", 0, err
	}
	return g.Store.Stat(ctx, path)
}

func (g *gatedStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if err := g.maybeGate(ctx, "put", path); err != nil {
		return "", err
	}
	return g.Store.Put(ctx, path, r, size, ifRev)
}

func (g *gatedStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	if err := g.maybeGate(ctx, "read", path); err != nil {
		return nil, err
	}
	return g.Store.ReadRange(ctx, path, off, n)
}

func (g *gatedStore) Delete(ctx context.Context, path string) error {
	if err := g.maybeGate(ctx, "delete", path); err != nil {
		return err
	}
	deleter, ok := g.Store.(objectDeleter)
	if !ok {
		return errors.New("underlying store does not support deletion")
	}
	return deleter.Delete(ctx, path)
}

// assertInteractiveOpsUnblocked verifies that Status, UploadStatuses,
// ReconcileStatus, MarkDirty (optional), and QueueRemoteObjectDeletion
// (optional) complete without waiting for an in-flight gated store operation.
func assertInteractiveOpsUnblocked(t *testing.T, svc *Service, libID string, testMarkDirty bool, deletePath string) {
	t.Helper()
	ctx := context.Background()
	done := make(chan error, 1)
	go func() {
		start := time.Now()
		_, _ = svc.Status(libID)
		if _, err := svc.UploadStatuses(ctx); err != nil {
			done <- err
			return
		}
		_, _ = svc.ReconcileStatus(libID)
		if testMarkDirty {
			svc.MarkDirty(libID)
		}
		if deletePath != "" {
			if err := svc.QueueRemoteObjectDeletion(ctx, libID, []string{deletePath}); err != nil {
				done <- err
				return
			}
		}
		elapsed := time.Since(start)
		t.Logf("interactive ops completed while store I/O blocked in %v", elapsed)
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("interactive ops failed while store I/O blocked: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("interactive ops blocked on rt.mu while remote store I/O was in flight")
	}
}

func TestInteractiveOpsDoNotBlockDuringPublishDeleteAdoptAndMirror(t *testing.T) {
	t.Run("publish_media_and_snapshot", func(t *testing.T) {
		ctx := context.Background()
		folder := t.TempDir()
		svc := testService(t, t.TempDir())
		gated := newGatedStore(NewFileStore(folder), "put", "media/song-a.mp3")
		svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return gated, nil }
		lib := registerCloud(t, svc, folder)
		addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "song-a", "Song A")
		svc.MarkDirty(lib.ID)

		rt, err := svc.runtimeFor(ctx, lib)
		if err != nil {
			t.Fatal(err)
		}
		pubDone := make(chan error, 1)
		go func() { pubDone <- svc.publishRuntime(ctx, rt, false) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("publish did not reach gated media Put")
		}
		assertInteractiveOpsUnblocked(t, svc, lib.ID, true, "media/extra-delete.mp3")
		close(gated.release)

		if err := <-pubDone; err != nil {
			t.Fatalf("publishRuntime: %v", err)
		}
	})

	t.Run("pending_delete", func(t *testing.T) {
		ctx := context.Background()
		folder := t.TempDir()
		svc := testService(t, t.TempDir())
		base := NewFileStore(folder)
		gated := newGatedStore(base, "delete", "media/obsolete.mp3")
		svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return gated, nil }
		lib := registerCloud(t, svc, folder)
		addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "keep", "Keep")
		writeRemoteFile(t, folder, "media/obsolete.mp3", []byte("old"))
		if err := svc.QueueRemoteObjectDeletion(ctx, lib.ID, []string{"media/obsolete.mp3"}); err != nil {
			t.Fatal(err)
		}

		rt, err := svc.runtimeFor(ctx, lib)
		if err != nil {
			t.Fatal(err)
		}
		pubDone := make(chan error, 1)
		go func() { pubDone <- svc.publishRuntime(ctx, rt, false) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("publish did not reach gated Delete")
		}
		assertInteractiveOpsUnblocked(t, svc, lib.ID, true, "media/queued-during-delete.mp3")
		close(gated.release)

		if err := <-pubDone; err != nil {
			t.Fatalf("publishRuntime: %v", err)
		}
		st := stateOf(rt)
		if st.PendingDeletes["media/obsolete.mp3"] {
			t.Fatal("deleted path was not removed from PendingDeletes")
		}
		if !st.PendingDeletes["media/queued-during-delete.mp3"] {
			t.Fatal("path queued concurrently during processPendingDeletes was lost")
		}
	})

	t.Run("adopt_remote", func(t *testing.T) {
		ctx := context.Background()
		folder := t.TempDir()
		publisher := testService(t, t.TempDir())
		publisher.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
		pubLib := registerCloud(t, publisher, folder)
		addSong(t, publisher.liveRoot(pubLib.ID), publisher.liveRoot(pubLib.ID), "remote-1", "Remote 1")
		if err := publish(t, publisher, pubLib, false); err != nil {
			t.Fatal(err)
		}

		svc := testService(t, t.TempDir())
		gated := newGatedStore(NewFileStore(folder), "read", snapshotObject)
		svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return gated, nil }
		lib := registerCloud(t, svc, folder)
		rt, err := svc.runtimeFor(ctx, lib)
		if err != nil {
			t.Fatal(err)
		}
		rev, _, err := gated.Stat(ctx, snapshotObject)
		if err != nil {
			t.Fatal(err)
		}

		adoptDone := make(chan error, 1)
		go func() { adoptDone <- svc.adoptRemote(ctx, rt, rev) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("adoptRemote did not reach gated ReadRange")
		}
		// Do not call MarkDirty here so adoption completes cleanly; concurrent MarkDirty is tested separately.
		assertInteractiveOpsUnblocked(t, svc, lib.ID, false, "media/queued-during-adopt.mp3")
		close(gated.release)

		if err := <-adoptDone; err != nil {
			t.Fatalf("adoptRemote: %v", err)
		}
	})

	t.Run("mirror_local_library", func(t *testing.T) {
		ctx := context.Background()
		folder := t.TempDir()
		svc := testService(t, t.TempDir())
		gated := newGatedStore(NewFileStore(folder), "put", snapshotObject)
		svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return gated, nil }
		target := registerCloud(t, svc, folder)

		localRoot := t.TempDir()
		if _, err := librarypkg.CreateRoot(localRoot); err != nil {
			t.Fatal(err)
		}
		addSong(t, localRoot, localRoot, "mirror-1", "Mirror 1")
		localID := config.LibraryIDForPath(localRoot)
		local := model.RegisteredLibrary{Kind: model.LibraryKindLocal, ID: localID, DisplayName: "Local", RootPath: localRoot}
		if err := svc.cfg.Update(func(c *config.AppConfig) { c.Libraries = append(c.Libraries, local) }); err != nil {
			t.Fatal(err)
		}

		mirrorDone := make(chan error, 1)
		go func() { mirrorDone <- svc.MirrorLocalLibrary(ctx, localID, target.ID) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("MirrorLocalLibrary did not reach gated Put")
		}
		assertInteractiveOpsUnblocked(t, svc, target.ID, true, "media/queued-during-mirror.mp3")
		close(gated.release)

		if err := <-mirrorDone; err != nil {
			t.Fatalf("MirrorLocalLibrary: %v", err)
		}
	})

	t.Run("check_library_stat", func(t *testing.T) {
		ctx := context.Background()
		folder := t.TempDir()
		svc := testService(t, t.TempDir())
		svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
		lib := registerCloud(t, svc, folder)
		rt, err := svc.runtimeFor(ctx, lib)
		if err != nil {
			t.Fatal(err)
		}
		gated := newGatedStore(rt.store, "stat", snapshotObject)
		rt.store = gated

		checkDone := make(chan error, 1)
		go func() { checkDone <- svc.CheckLibrary(ctx, lib.ID) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("CheckLibrary did not reach gated Stat")
		}
		assertInteractiveOpsUnblocked(t, svc, lib.ID, false, "media/queued-during-stat.mp3")
		close(gated.release)

		if err := <-checkDone; err != nil {
			t.Fatalf("CheckLibrary: %v", err)
		}
	})
}

func TestConcurrentMarkDirtyDuringPublishTriggersFollowUpPublish(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	gated := newGatedStore(NewFileStore(folder), "put", snapshotObject)
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return gated, nil }
	lib := registerCloud(t, svc, folder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "first", "First")
	svc.MarkDirty(lib.ID)

	rt, err := svc.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	pubDone := make(chan error, 1)
	go func() { pubDone <- svc.publishRuntime(ctx, rt, false) }()

	select {
	case <-gated.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("publish did not reach snapshot Put")
	}

	// Drain any pending dirty notifications so we can assert publish re-enqueues one.
	for {
		select {
		case <-svc.dirtyCh:
		default:
			goto drained
		}
	}
drained:

	seqBefore := stateOf(rt).MutationSeq
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "second", "Second")
	svc.MarkDirty(lib.ID)
	if stateOf(rt).MutationSeq <= seqBefore {
		t.Fatal("MarkDirty did not advance MutationSeq while publish was in flight")
	}
	// Drain the notification sent by MarkDirty itself; publish must still re-enqueue.
	select {
	case <-svc.dirtyCh:
	default:
	}

	close(gated.release)
	if err := <-pubDone; err != nil {
		t.Fatalf("publishRuntime: %v", err)
	}

	st := stateOf(rt)
	if !st.Dirty {
		t.Fatal("rt.state.Dirty was cleared despite concurrent MarkDirty during publish")
	}
	if status, _ := svc.Status(lib.ID); status != StatePublishing {
		t.Fatalf("status = %q, want %q", status, StatePublishing)
	}
	// Follow-up publish publishes the second song and clears Dirty.
	if err := svc.publishRuntime(ctx, rt, false); err != nil {
		t.Fatalf("follow-up publishRuntime: %v", err)
	}
	if stateOf(rt).Dirty {
		t.Fatal("rt.state.Dirty remained true after follow-up publish")
	}
	if got := songCount(t, filepath.Join(folder, snapshotObject)); got != 2 {
		t.Fatalf("remote snapshot songs = %d, want 2", got)
	}
}

func TestConcurrentMarkDirtyDuringAdoptRemoteEntersChoiceNeeded(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()

	// Seed remote with one song.
	remoteSvc := testService(t, t.TempDir())
	remoteSvc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	remoteLib := registerCloud(t, remoteSvc, folder)
	addSong(t, remoteSvc.liveRoot(remoteLib.ID), remoteSvc.liveRoot(remoteLib.ID), "remote-song", "Remote Song")
	if err := publish(t, remoteSvc, remoteLib, false); err != nil {
		t.Fatal(err)
	}

	// Local device starts clean and synced to an older (empty) state, then starts adopting.
	localSvc := testService(t, t.TempDir())
	gated := newGatedStore(NewFileStore(folder), "read", snapshotObject)
	localSvc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return gated, nil }
	localLib := registerCloud(t, localSvc, folder)
	localDBPath := liveDBPath(localSvc.dbRootFor(localLib))
	db, err := cache.Open(localDBPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	rt, err := localSvc.runtimeFor(ctx, localLib)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := gated.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}

	adoptDone := make(chan error, 1)
	go func() { adoptDone <- localSvc.adoptRemote(ctx, rt, rev) }()

	select {
	case <-gated.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("adoptRemote did not reach gated ReadRange")
	}

	// Concurrent local write while remote DB is downloading.
	addSong(t, localSvc.liveRoot(localLib.ID), localSvc.liveRoot(localLib.ID), "local-edit", "Local Edit")
	localSvc.MarkDirty(localLib.ID)

	close(gated.release)
	adoptErr := <-adoptDone
	if !errors.Is(adoptErr, ErrChoiceNeeded) {
		t.Fatalf("adoptRemote err = %v, want ErrChoiceNeeded", adoptErr)
	}

	status, _ := localSvc.Status(localLib.ID)
	if status != StateChoiceNeeded {
		t.Fatalf("status = %q, want %q", status, StateChoiceNeeded)
	}
	if !stateOf(rt).ChoiceNeeded {
		t.Fatal("expected rt.state.ChoiceNeeded = true")
	}
	if _, err := os.Stat(localDBPath + ".incoming"); !os.IsNotExist(err) {
		t.Fatalf("expected temporary incoming DB to be removed, stat err = %v", err)
	}

	// Verify local edit was NOT silently overwritten by the remote snapshot.
	checkDB, err := cache.Open(localDBPath)
	if err != nil {
		t.Fatal(err)
	}
	localSong, err := checkDB.GetSong(ctx, "local-edit")
	if err != nil || localSong == nil {
		_ = checkDB.Close()
		t.Fatalf("local edit was lost during concurrent adoptRemote: song=%v err=%v", localSong, err)
	}
	remoteSong, err := checkDB.GetSong(ctx, "remote-song")
	if closeErr := checkDB.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if remoteSong != nil {
		t.Fatal("remote snapshot unexpectedly overwrote local database despite concurrent MarkDirty")
	}

	// Verify Resolve(keepLocal=false) still succeeds when user explicitly chooses remote.
	rt.store = NewFileStore(folder)
	if err := localSvc.Resolve(ctx, localLib.ID, false); err != nil {
		t.Fatalf("Resolve(keepLocal=false): %v", err)
	}
	if status, _ := localSvc.Status(localLib.ID); status != StateUpToDate {
		t.Fatalf("status after Resolve = %q, want %q", status, StateUpToDate)
	}
	afterDB, err := cache.Open(localDBPath)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRemote, err := afterDB.GetSong(ctx, "remote-song")
	resolvedLocal, err2 := afterDB.GetSong(ctx, "local-edit")
	if closeErr := afterDB.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || resolvedRemote == nil {
		t.Fatalf("expected remote-song after explicit Keep Remote: song=%v err=%v", resolvedRemote, err)
	}
	if err2 != nil || resolvedLocal != nil {
		t.Fatalf("expected local-edit to be replaced after explicit Keep Remote: song=%v err=%v", resolvedLocal, err2)
	}
}

func TestAutomaticSyncDoesNotDiscardLocalEditDuringCheck(t *testing.T) {
	seedRemote := func(t *testing.T) string {
		t.Helper()
		folder := t.TempDir()
		remoteSvc := testService(t, t.TempDir())
		remoteSvc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
		remoteLib := registerCloud(t, remoteSvc, folder)
		addSong(t, remoteSvc.liveRoot(remoteLib.ID), remoteSvc.liveRoot(remoteLib.ID), "remote-song", "Remote Song")
		if err := publish(t, remoteSvc, remoteLib, false); err != nil {
			t.Fatal(err)
		}
		return folder
	}

	assertLocalPreservedAndKeepRemoteWorks := func(t *testing.T, localSvc *Service, localLib model.RegisteredLibrary, rt *libraryRuntime, folder string) {
		t.Helper()
		ctx := context.Background()
		localDBPath := liveDBPath(localSvc.dbRootFor(localLib))

		if status, _ := localSvc.Status(localLib.ID); status != StateChoiceNeeded {
			t.Fatalf("status = %q, want %q", status, StateChoiceNeeded)
		}
		st := stateOf(rt)
		if !st.ChoiceNeeded || !st.Dirty {
			t.Fatalf("expected ChoiceNeeded=true and Dirty=true, got %+v", st)
		}
		if _, err := os.Stat(localDBPath + ".incoming"); !os.IsNotExist(err) {
			t.Fatalf("expected temporary incoming DB to be removed, stat err = %v", err)
		}

		checkDB, err := cache.Open(localDBPath)
		if err != nil {
			t.Fatal(err)
		}
		localSong, err := checkDB.GetSong(ctx, "local-edit")
		remoteSong, err2 := checkDB.GetSong(ctx, "remote-song")
		if closeErr := checkDB.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || localSong == nil {
			t.Fatalf("local edit was discarded during automatic sync: song=%v err=%v", localSong, err)
		}
		if err2 != nil {
			t.Fatal(err2)
		}
		if remoteSong != nil {
			t.Fatal("remote snapshot overwrote local edit during automatic sync")
		}

		// Explicit "Keep Remote" remains separate and replaces the local DB.
		rt.store = NewFileStore(folder)
		if err := localSvc.Resolve(ctx, localLib.ID, false); err != nil {
			t.Fatalf("Resolve(keepLocal=false): %v", err)
		}
		if status, _ := localSvc.Status(localLib.ID); status != StateUpToDate {
			t.Fatalf("status after Keep Remote = %q, want %q", status, StateUpToDate)
		}
		afterDB, err := cache.Open(localDBPath)
		if err != nil {
			t.Fatal(err)
		}
		resolvedRemote, err := afterDB.GetSong(ctx, "remote-song")
		resolvedLocal, err2 := afterDB.GetSong(ctx, "local-edit")
		if closeErr := afterDB.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || resolvedRemote == nil {
			t.Fatalf("expected remote-song after Keep Remote: song=%v err=%v", resolvedRemote, err)
		}
		if err2 != nil || resolvedLocal != nil {
			t.Fatalf("expected local-edit to be replaced after Keep Remote: song=%v err=%v", resolvedLocal, err2)
		}
	}

	t.Run("edit_during_remote_stat", func(t *testing.T) {
		ctx := context.Background()
		folder := seedRemote(t)

		localSvc := testService(t, t.TempDir())
		localSvc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
		localLib := registerCloud(t, localSvc, folder)
		localDBPath := liveDBPath(localSvc.dbRootFor(localLib))
		db, err := cache.Open(localDBPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		rt, err := localSvc.runtimeFor(ctx, localLib)
		if err != nil {
			t.Fatal(err)
		}
		gated := newGatedStore(rt.store, "stat", snapshotObject)
		rt.store = gated

		checkDone := make(chan error, 1)
		go func() { checkDone <- localSvc.CheckLibrary(ctx, localLib.ID) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("CheckLibrary did not reach gated Stat")
		}

		// Local edit arrives while automatic sync is checking the remote library.
		addSong(t, localSvc.liveRoot(localLib.ID), localSvc.liveRoot(localLib.ID), "local-edit", "Local Edit")
		localSvc.MarkDirty(localLib.ID)

		close(gated.release)
		if err := <-checkDone; err != nil {
			t.Fatalf("CheckLibrary: %v", err)
		}

		assertLocalPreservedAndKeepRemoteWorks(t, localSvc, localLib, rt, folder)
	})

	t.Run("edit_during_remote_download", func(t *testing.T) {
		ctx := context.Background()
		folder := seedRemote(t)

		localSvc := testService(t, t.TempDir())
		localSvc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
		localLib := registerCloud(t, localSvc, folder)
		localDBPath := liveDBPath(localSvc.dbRootFor(localLib))
		db, err := cache.Open(localDBPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		rt, err := localSvc.runtimeFor(ctx, localLib)
		if err != nil {
			t.Fatal(err)
		}
		gated := newGatedStore(rt.store, "read", snapshotObject)
		rt.store = gated

		checkDone := make(chan error, 1)
		go func() { checkDone <- localSvc.CheckLibrary(ctx, localLib.ID) }()

		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("CheckLibrary did not reach gated ReadRange")
		}

		// Local edit arrives while automatic sync is downloading the remote snapshot outside rt.mu.
		addSong(t, localSvc.liveRoot(localLib.ID), localSvc.liveRoot(localLib.ID), "local-edit", "Local Edit")
		assertInteractiveOpsUnblocked(t, localSvc, localLib.ID, true, "")

		close(gated.release)
		if err := <-checkDone; err != nil {
			t.Fatalf("CheckLibrary: %v", err)
		}

		assertLocalPreservedAndKeepRemoteWorks(t, localSvc, localLib, rt, folder)
	})

	t.Run("swap_serialized_with_local_edit", func(t *testing.T) {
		ctx := context.Background()
		folder := seedRemote(t)

		localSvc := testService(t, t.TempDir())
		localSvc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
		localLib := registerCloud(t, localSvc, folder)
		rt, err := localSvc.runtimeFor(ctx, localLib)
		if err != nil {
			t.Fatal(err)
		}
		rev, _, err := rt.store.Stat(ctx, snapshotObject)
		if err != nil {
			t.Fatal(err)
		}

		inCloseActive := make(chan struct{})
		releaseCloseActive := make(chan struct{})
		var closeOnce sync.Once
		localSvc.SetLibraryHooks(LibraryHooks{
			CloseActive: func() {
				closeOnce.Do(func() { close(inCloseActive) })
				<-releaseCloseActive
			},
			OpenActive: func() error { return nil },
		})

		adoptDone := make(chan error, 1)
		go func() { adoptDone <- localSvc.adoptRemote(ctx, rt, rev) }()

		select {
		case <-inCloseActive:
		case <-time.After(2 * time.Second):
			t.Fatal("adoptRemote did not reach CloseActive")
		}

		// MarkDirty must wait for the serialized swap rather than racing with os.Rename.
		markDone := make(chan struct{})
		go func() {
			localSvc.MarkDirty(localLib.ID)
			close(markDone)
		}()

		select {
		case <-markDone:
			t.Fatal("MarkDirty completed while final DB swap was still in progress")
		case <-time.After(25 * time.Millisecond):
		}

		close(releaseCloseActive)

		select {
		case err := <-adoptDone:
			if err != nil {
				t.Fatalf("adoptRemote: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("adoptRemote did not finish after releasing CloseActive")
		}
		select {
		case <-markDone:
		case <-time.After(2 * time.Second):
			t.Fatal("MarkDirty did not complete after final DB swap finished")
		}

		if !stateOf(rt).Dirty {
			t.Fatal("MarkDirty arriving during swap was discarded instead of remaining dirty")
		}
	})
}

func TestHooksAreInvokedWithoutHoldingRuntimeMutex(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }

	var statusCalls, uploadCalls, adoptedCalls atomic.Int64
	svc.SetHooks(Hooks{
		Status: func(libraryID string, _ State, _ string) {
			statusCalls.Add(1)
			// Re-entrantly acquiring rt.mu inside the hook would deadlock if rt.mu were held.
			_, _ = svc.Status(libraryID)
			_, _ = svc.UploadStatuses(ctx)
			_, _ = svc.ReconcileStatus(libraryID)
		},
		Upload: func(_ model.UploadStatusSnapshot) {
			uploadCalls.Add(1)
			_, _ = svc.UploadStatuses(ctx)
		},
		Adopted: func(libraryID string) {
			adoptedCalls.Add(1)
			_, _ = svc.Status(libraryID)
		},
	})

	lib := registerCloud(t, svc, folder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "hook-song", "Hook Song")
	svc.MarkDirty(lib.ID)
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	if statusCalls.Load() == 0 {
		t.Fatal("expected Status hook to be invoked")
	}
	if uploadCalls.Load() == 0 {
		t.Fatal("expected Upload hook to be invoked")
	}

	// Trigger Adopted hook on a second service adopting the published snapshot.
	svc2 := testService(t, t.TempDir())
	svc2.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	svc2.SetHooks(Hooks{
		Status: func(libraryID string, _ State, _ string) {
			_, _ = svc2.Status(libraryID)
		},
		Adopted: func(libraryID string) {
			adoptedCalls.Add(1)
			_, _ = svc2.Status(libraryID)
			_, _ = svc2.UploadStatuses(ctx)
			_, _ = svc2.ReconcileStatus(libraryID)
		},
	})
	lib2 := registerCloud(t, svc2, folder)
	rt2, err := svc2.runtimeFor(ctx, lib2)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rt2.store.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc2.adoptRemote(ctx, rt2, rev); err != nil {
		t.Fatal(err)
	}
	if adoptedCalls.Load() == 0 {
		t.Fatal("expected Adopted hook to be invoked")
	}
}
