package remote

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

func newMemoryBackedService(t *testing.T) (*Service, *MemoryProvider, string, string) {
	t.Helper()
	appData := t.TempDir()
	cfg, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	provider := NewMemoryProvider()
	service, err := NewService(appData, cfg, events.NewBus(), credentials.NewMemoryStore(), WithProviderFactory(func(context.Context, model.RegisteredLibrary) (StorageProvider, error) {
		return provider, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })

	libraryID := "library-remote-test"
	root := filepath.Join(appData, "remote-libraries", libraryID)
	if err := initializeRemoteLibraryRoot(root); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(root, "openkara.db")
	providerKind := model.RemoteProviderWebDAV
	connection := model.RemoteConnectionConfig{Type: providerKind}
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = []model.RegisteredLibrary{{
			Kind: model.LibraryKindRemote, ID: libraryID, DisplayName: "Remote", Provider: &providerKind,
			AccountID: "memory", RemoteRootLocator: "memory://repo", RemotePathDisplay: "Memory",
			ConnectionConfig: &connection, CachedDBPath: &database,
		}}
		app.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	return service, provider, libraryID, root
}

func waitUploadComplete(t *testing.T, ch <-chan model.RemoteSyncStatus) model.RemoteSyncStatus {
	t.Helper()
	select {
	case status := <-ch:
		return status
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for upload completion event")
		return model.RemoteSyncStatus{}
	}
}

func TestServicePublishConflictKeepLocalAndUseRemote(t *testing.T) {
	ctx := context.Background()
	service, provider, libraryID, root := newMemoryBackedService(t)
	database := filepath.Join(root, "openkara.db")
	insertTestSong(t, database, "song-a", "Base", "Artist")

	completions := make(chan model.RemoteSyncStatus, 8)
	unsubscribe := events.Subscribe(service.bus, events.RemoteUploadComplete, func(status model.RemoteSyncStatus) { completions <- status })
	defer unsubscribe()
	if err := service.UploadSong(ctx, "song-a"); err != nil {
		t.Fatalf("initial service upload: %v", err)
	}
	completed := waitUploadComplete(t, completions)
	if completed.State != model.UploadCompleted || completed.Percent != 100 || completed.RemoteLibraryID == nil || *completed.RemoteLibraryID != libraryID {
		t.Fatalf("completion event = %+v", completed)
	}
	diagnostics, err := service.Diagnostics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !diagnostics.HasActiveRemote || diagnostics.CommittedGeneration != 1 || diagnostics.LocalBaseGeneration != 1 || diagnostics.LocalState != string(LocalStateClean) {
		t.Fatalf("diagnostics after initial upload = %+v", diagnostics)
	}

	// A competing writer based on generation 1 moves the remote to generation 2.
	remoteRoot := filepath.Join(t.TempDir(), "competing")
	copyDirectory(t, root, remoteRoot)
	remoteDB := filepath.Join(remoteRoot, "openkara.db")
	updateTestSongTitle(t, remoteDB, "song-a", "Remote generation 2")
	publishForTestRepository(t, provider, remoteRoot, "remote-op-2", *diagnostics.RepositoryID, 1, *diagnostics.LocalDBDigest, []string{"song-a"}, ConflictPolicy{})

	// The service's working copy changes the same row, producing a pre-publish
	// conflict instead of a blind overwrite.
	updateTestSongTitle(t, database, "song-a", "Local generation 3")
	err = service.UploadSong(ctx, "song-a")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting upload error = %v", err)
	}
	diagnostics, err = service.Diagnostics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostics.Conflict == nil || diagnostics.Conflict.RemoteGeneration != 2 || len(diagnostics.Conflict.Songs) != 1 {
		t.Fatalf("conflict diagnostics = %+v", diagnostics.Conflict)
	}
	if diagnostics.LocalState != string(LocalStateConflicted) {
		t.Fatalf("conflicted local state = %q", diagnostics.LocalState)
	}
	if err := service.ResolveConflict(ctx, diagnostics.Conflict.OperationID, model.RemoteConflictKeepLocal, nil); err != nil {
		t.Fatalf("resolve keep_local: %v", err)
	}
	remoteSnapshot, _ := downloadManifestDatabase(t, provider)
	if got := queryTestSongTitle(t, remoteSnapshot, "song-a"); got != "Local generation 3" {
		t.Fatalf("keep_local did not win remote generation: %q", got)
	}
	diagnostics, err = service.Diagnostics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostics.CommittedGeneration != 3 || diagnostics.LocalState != string(LocalStateClean) {
		t.Fatalf("diagnostics after keep_local = %+v", diagnostics)
	}

	// Repeat the race and choose use_remote; the winning remote snapshot must
	// replace the working copy and clear the operation.
	copyDirectory(t, root, remoteRoot)
	remoteDB = filepath.Join(remoteRoot, "openkara.db")
	updateTestSongTitle(t, remoteDB, "song-a", "Remote generation 4")
	publishForTestRepository(t, provider, remoteRoot, "remote-op-4", *diagnostics.RepositoryID, 3, *diagnostics.LocalDBDigest, []string{"song-a"}, ConflictPolicy{})
	updateTestSongTitle(t, database, "song-a", "Local discarded")
	err = service.UploadSong(ctx, "song-a")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("second conflicting upload error = %v", err)
	}
	diagnostics, err = service.Diagnostics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostics.Conflict == nil {
		t.Fatal("second conflict missing")
	}
	if err := service.ResolveConflict(ctx, diagnostics.Conflict.OperationID, model.RemoteConflictUseRemote, nil); err != nil {
		t.Fatalf("resolve use_remote: %v", err)
	}
	if got := queryTestSongTitle(t, database, "song-a"); got != "Remote generation 4" {
		t.Fatalf("use_remote working title = %q", got)
	}
	diagnostics, err = service.Diagnostics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostics.CommittedGeneration != 4 || diagnostics.LocalBaseGeneration != 4 || diagnostics.LocalState != string(LocalStateClean) || diagnostics.Conflict != nil {
		t.Fatalf("diagnostics after use_remote = %+v", diagnostics)
	}
}

func TestServiceSyncProjectsLibraryOutbox(t *testing.T) {
	ctx := context.Background()
	service, provider, _, root := newMemoryBackedService(t)
	database := filepath.Join(root, "openkara.db")
	insertTestSong(t, database, "song-a", "Outbox", "Artist")
	execSQL(t, database, `INSERT INTO remote_publish_outbox(operation_id,song_ids_json,whole_repository,expected_generation,created_at_ms) VALUES('outbox-op','["song-a"]',0,0,1)`)
	if err := service.Sync(ctx); err != nil {
		t.Fatalf("sync outbox: %v", err)
	}
	remoteSnapshot, _ := downloadManifestDatabase(t, provider)
	if got := queryTestSongTitle(t, remoteSnapshot, "song-a"); got != "Outbox" {
		t.Fatalf("outbox song was not published: %q", got)
	}
	operation, exists, err := service.control.GetOperation(ctx, "outbox-op")
	if err != nil || !exists {
		t.Fatalf("projected operation exists=%v err=%v", exists, err)
	}
	if operation.State != model.RemoteOperationCompleted {
		t.Fatalf("projected operation state = %s", operation.State)
	}
	var remaining int
	db := openTestDBForService(t, database)
	defer db.Close()
	if err := db.QueryRow(`SELECT COUNT(*) FROM remote_publish_outbox`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatal("projected outbox row remained in portable database")
	}
}

func openTestDBForService(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}
