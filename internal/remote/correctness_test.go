package remote

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

type countingMediaStore struct {
	Store
	mediaPuts atomic.Int64
}

func (s *countingMediaStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if path != snapshotObject {
		s.mediaPuts.Add(1)
	}
	return s.Store.Put(ctx, path, r, size, ifRev)
}

type putControlStore struct {
	Store
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *putControlStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if path == snapshotObject {
		s.once.Do(func() { close(s.started) })
		if path == snapshotObject && s.started != nil && s.release != nil {
			<-s.release
		}
	}
	return s.Store.Put(ctx, path, r, size, ifRev)
}

type delayedStatStore struct {
	Store
	delay time.Duration
	done  chan struct{}
	once  sync.Once
}

func (s *delayedStatStore) Stat(ctx context.Context, path string) (string, int64, error) {
	if path == snapshotObject && s.delay != 0 {
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-time.After(s.delay):
		}
		s.once.Do(func() {
			if s.done != nil {
				close(s.done)
			}
		})
	}
	return s.Store.Stat(ctx, path)
}

type gatedStatStore struct {
	Store
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *gatedStatStore) Stat(ctx context.Context, path string) (string, int64, error) {
	if path == snapshotObject {
		s.once.Do(func() { close(s.entered) })
		select {
		case <-s.release:
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
	}
	return s.Store.Stat(ctx, path)
}

func writeSnapshotFile(t *testing.T, folder string, rows ...string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "snapshot.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE entries (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if _, err := db.Exec(`INSERT INTO entries (id) VALUES (?)`, row); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, snapshotObject), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func tableRows(t *testing.T, dbPath string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q", integrity)
	}
	rows, err := db.Query(`SELECT id FROM entries ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPublishMutationDuringPutStaysDirtyAndNeverAdopts(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	// This test controls every local publish. Stop the debounced background
	// publisher so a slow run cannot republish the dirty library before the
	// other device writes its snapshot.
	a.cancel()
	<-a.loopDone
	lib := register(t, a, folder)
	addSong(t, a.liveRoot(lib.ID), folder, "base", "Base")
	a.MarkDirty(lib.ID)
	if err := publish(t, a, lib, false); err != nil {
		t.Fatal(err)
	}
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	controlled := &putControlStore{Store: rt.store, started: make(chan struct{}), release: make(chan struct{})}
	rt.store = controlled

	addSong(t, a.liveRoot(lib.ID), folder, "before-snapshot", "Before snapshot")
	a.MarkDirty(lib.ID)
	publishDone := make(chan error, 1)
	go func() { publishDone <- a.publishRuntime(ctx, rt, false) }()
	marked := make(chan struct{})
	go func() {
		<-controlled.started
		addSong(t, a.liveRoot(lib.ID), folder, "during-put", "During put")
		a.MarkDirty(lib.ID)
		close(marked)
	}()
	select {
	case <-marked:
	case err := <-publishDone:
		close(controlled.release)
		t.Fatalf("publish ended before the concurrent mutation: %v", err)
	case <-time.After(10 * time.Second):
		close(controlled.release)
		t.Fatal("mutation during publish did not complete")
	}
	close(controlled.release)
	if err := <-publishDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-marked:
	case <-time.After(time.Second):
		t.Fatal("mutation marker did not complete")
	}
	if !stateOf(rt).Dirty {
		t.Fatal("mutation during publish was cleared as if it had been published")
	}

	rev, _, err := controlled.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	remoteDB := filepath.Join(t.TempDir(), "other.db")
	db, err := cache.Open(remoteDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "other-device", FilePath: strptr("media/other-device.mp3"), Title: strptr("Other"), ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(remoteDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controlled.Put(ctx, snapshotObject, bytes.NewReader(data), int64(len(data)), rev); err != nil {
		t.Fatal(err)
	}
	if err := a.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if !stateOf(rt).ChoiceNeeded {
		t.Fatal("dirty library adopted a changed remote instead of requiring a choice")
	}
	if got := songCount(t, filepath.Join(a.liveRoot(lib.ID), "openkara.db")); got != 3 {
		t.Fatalf("local songs after remote check = %d, want unpublished mutation retained (3 songs)", got)
	}
}

func TestPublishAndCheckConcurrentSerialized(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	lib := register(t, a, folder)
	addSong(t, a.liveRoot(lib.ID), folder, "race", "Race")
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rt.store = &delayedStatStore{Store: rt.store, delay: time.Millisecond}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = a.publishRuntime(ctx, rt, false)
		}()
		go func() {
			defer wg.Done()
			_ = a.CheckLibrary(ctx, lib.ID)
		}()
	}
	wg.Wait()
}

func TestAdoptRemovesStaleWAL(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	dbPath := filepath.Join(a.liveRoot(lib.ID), "openkara.db")
	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	for _, query := range []string{
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE entries (id TEXT PRIMARY KEY)`,
		`INSERT INTO entries (id) VALUES ('base')`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
	} {
		if _, err := writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	base, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, snapshotObject), base, 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	tx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(`INSERT INTO entries (id) VALUES ('dirty-wal')`); err != nil {
		t.Fatal(err)
	}
	wal, err := os.Stat(dbPath + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatalf("test setup lacks an uncheckpointed WAL: %v size %d", err, wal.Size())
	}
	walData, err := os.ReadFile(dbPath + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-wal", walData, 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.adoptRemote(ctx, rt, rev); err != nil {
		t.Fatal(err)
	}
	got := tableRows(t, dbPath)
	if len(got) != 1 || got[0] != "base" {
		t.Fatalf("rows after adopt %v, want only remote/base rows without stale WAL", got)
	}
}

func TestAdoptNonActiveLibrarySkipsLibraryHooks(t *testing.T) {
	ctx := context.Background()
	a := testService(t, t.TempDir())
	folder := t.TempDir()
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	registerCloud(t, a, folder+"other") // the second registration is active; the first is not
	writeSnapshotFile(t, folder)
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	var closes, opens atomic.Int64
	a.SetLibraryHooks(LibraryHooks{CloseActive: func() { closes.Add(1) }, OpenActive: func() error { opens.Add(1); return nil }})
	if err := a.adoptRemote(ctx, rt, rev); err != nil {
		t.Fatal(err)
	}
	if closes.Load() != 0 || opens.Load() != 0 {
		t.Fatalf("non-active adopt called close/open hooks %d/%d times", closes.Load(), opens.Load())
	}
}

func TestSecondPublishAfterMetadataEditUploadsNoMedia(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	addSong(t, a.liveRoot(lib.ID), a.liveRoot(lib.ID), "counted", "Counted")
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	counting := &countingMediaStore{Store: rt.store}
	rt.store = counting
	a.MarkDirty(lib.ID)
	if err := a.publishRuntime(ctx, rt, false); err != nil {
		t.Fatal(err)
	}
	first := counting.mediaPuts.Load()
	if first == 0 {
		t.Fatal("test setup did not upload initial media")
	}
	db, err := cache.Open(filepath.Join(a.liveRoot(lib.ID), "openkara.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE songs SET title = ? WHERE hash = ?`, "Metadata only", "counted"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	a.MarkDirty(lib.ID)
	if err := a.publishRuntime(ctx, rt, false); err != nil {
		t.Fatal(err)
	}
	if got := counting.mediaPuts.Load() - first; got != 0 {
		t.Fatalf("metadata-only publish performed %d media puts", got)
	}
}

func TestTriggerSyncDoesNotBlockCaller(t *testing.T) {
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	lib := register(t, a, folder)
	rt, err := a.runtimeFor(context.Background(), lib)
	if err != nil {
		t.Fatal(err)
	}
	gated := &gatedStatStore{Store: rt.store, entered: make(chan struct{}), release: make(chan struct{})}
	rt.store = gated
	triggerReturned := make(chan struct{})
	go func() {
		a.TriggerSync()
		close(triggerReturned)
	}()
	select {
	case <-gated.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("background sync did not reach the store")
	}
	select {
	case <-triggerReturned:
	case <-time.After(10 * time.Second):
		t.Fatal("TriggerSync blocked while a sync was in flight")
	}
	close(gated.release)
	// entered fires inside the background check's critical section, so this
	// serialized check only returns after that iteration has fully drained.
	_ = a.CheckLibrary(context.Background(), lib.ID)
}

func TestMarkDirtyReportsPublishing(t *testing.T) {
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	lib := register(t, a, folder)
	if _, err := a.runtimeFor(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	a.MarkDirty(lib.ID)
	got, _ := a.Status(lib.ID)
	if got != StatePublishing {
		t.Fatalf("MarkDirty status = %q, want publishing", got)
	}
}

func stateOf(rt *libraryRuntime) libraryState {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.state
}

func TestAdoptReopenFailureIsReturnedInStatus(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	writeSnapshotFile(t, folder, "remote")
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	reopenErr := errors.New("reopen failed")
	a.SetLibraryHooks(LibraryHooks{CloseActive: func() {}, OpenActive: func() error { return reopenErr }})
	if err := a.adoptRemote(ctx, rt, rev); !errors.Is(err, reopenErr) {
		t.Fatalf("adopt error = %v, want reopen error", err)
	}
	state, message := a.Status(lib.ID)
	if state != StateOffline || message != reopenErr.Error() {
		t.Fatalf("status = %q/%q, want offline/%q", state, message, reopenErr)
	}
}

func TestPublishProjectsDurablePerSongUploadStatus(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	addSong(t, a.liveRoot(lib.ID), a.liveRoot(lib.ID), "uploaded-song", "Uploaded")
	var events []model.UploadStatusSnapshot
	a.SetHooks(Hooks{Upload: func(snapshot model.UploadStatusSnapshot) { events = append(events, snapshot) }})
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.publishRuntime(ctx, rt, false); err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 {
		t.Fatalf("upload events = %+v, want running and completed", events)
	}
	first, last := events[0], events[len(events)-1]
	if first.SongID != "uploaded-song" || first.State != model.UploadRunning || first.Percent != 0 {
		t.Fatalf("first upload event = %+v", first)
	}
	if last.SongID != "uploaded-song" || last.State != model.UploadCompleted || last.Percent != 100 || last.RemoteLibraryID == nil || *last.RemoteLibraryID != lib.ID {
		t.Fatalf("last upload event = %+v", last)
	}
	statuses, err := a.UploadStatuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].SongID != "uploaded-song" || statuses[0].State != model.UploadCompleted || statuses[0].Percent != 100 {
		t.Fatalf("stored upload statuses = %+v", statuses)
	}

	events = nil
	if err := a.publishRuntime(ctx, rt, false); err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("already-uploaded media emitted duplicate events %+v", events)
	}
}

type blockingStatStore struct {
	Store
	entered  chan struct{}
	returned atomic.Bool
}

func (s *blockingStatStore) Stat(ctx context.Context, path string) (string, int64, error) {
	if path != snapshotObject {
		return s.Store.Stat(ctx, path)
	}
	close(s.entered)
	<-ctx.Done()
	time.Sleep(20 * time.Millisecond)
	s.returned.Store(true)
	return "", 0, ctx.Err()
}

func TestCloseWaitsForARunningCheck(t *testing.T) {
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	lib := register(t, a, folder)
	rt, err := a.runtimeFor(context.Background(), lib)
	if err != nil {
		t.Fatal(err)
	}
	blocking := &blockingStatStore{Store: rt.store, entered: make(chan struct{})}
	rt.store = blocking
	a.TriggerSync()
	select {
	case <-blocking.entered:
	case <-time.After(time.Second):
		t.Fatal("background check did not start")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if !blocking.returned.Load() {
		t.Fatal("Close returned while a background check was still running")
	}
}

func TestAdoptMutationHookDoesNotDeadlockOrClearDirty(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	writeSnapshotFile(t, folder, "remote")
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	a.SetLibraryHooks(LibraryHooks{CloseActive: func() {}, OpenActive: func() error {
		a.MarkDirty(lib.ID)
		return nil
	}})
	done := make(chan error, 1)
	go func() { done <- a.adoptRemote(ctx, rt, rev) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("adoption deadlocked when reopening marked the library dirty")
	}
	state := stateOf(rt)
	if !state.Dirty {
		t.Fatal("mutation during reopen was cleared by adoption")
	}
}

func TestPublishReportsMissingEverywhereMediaAsSkipped(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	addSong(t, a.liveRoot(lib.ID), a.liveRoot(lib.ID), "missing-upload", "Missing")
	if err := os.Remove(filepath.Join(a.liveRoot(lib.ID), "media", "missing-upload.mp3")); err != nil {
		t.Fatal(err)
	}
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.publishRuntime(ctx, rt, false); err != nil {
		t.Fatal(err)
	}
	if rt.state.MediaUploaded["media/missing-upload.mp3"] {
		t.Fatal("missing media was recorded as uploaded")
	}
	status := rt.state.UploadStatuses["missing-upload"]
	if status.State != model.UploadSkipped || status.Detail == nil || *status.Detail == "" {
		t.Fatalf("missing upload status %+v", status)
	}
}

func TestRetiredRuntimeRejectsLateWork(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	rt, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	a.retireRuntime(lib.ID)
	if err := a.publishRuntime(ctx, rt, false); !errors.Is(err, errRuntimeRetired) {
		t.Fatalf("publish on retired runtime %v", err)
	}
	replacement, err := a.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	a.markRuntimeDirty(rt)
	if stateOf(rt).Dirty {
		t.Fatal("retired runtime accepted a late dirty mark")
	}
	if !stateOf(replacement).Dirty {
		t.Fatal("late dirty mark was not transferred to the replacement runtime")
	}
	if persisted := loadState(a.statePath(lib.ID)); !persisted.Dirty {
		t.Fatal("late dirty mark was not transferred to the replacement runtime state")
	}
}
