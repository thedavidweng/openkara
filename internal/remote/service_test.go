package remote

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestSyncReinitializesMissingActiveRemoteWorkingCopy(t *testing.T) {
	service, _, _, root := newMemoryBackedService(t)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := service.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, ".openkara-library"), filepath.Join(root, "openkara.db")} {
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			t.Fatalf("remote working copy was not reinitialized at %s: %v", path, err)
		}
	}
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

func TestAddWebDAVLibraryDoesNotPersistPassword(t *testing.T) {
	appData := t.TempDir()
	cfg, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	provider := NewMemoryProvider()
	creds := credentials.NewMemoryStore()
	service, err := NewService(appData, cfg, events.NewBus(), creds, WithProviderFactory(func(context.Context, model.RegisteredLibrary) (StorageProvider, error) {
		return provider, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	password := "webdav plaintext must never be saved"
	accountID := "user@example.test"
	registry, err := service.AddRemoteLibrary(context.Background(), model.RemoteLibraryCandidate{
		Provider: model.RemoteProviderWebDAV, DisplayName: "NAS", AccountID: &accountID, RemoteRootLocator: "memory://repo",
	}, model.RemoteConnectionConfig{
		Type: model.RemoteProviderWebDAV, ServerURL: "https://dav.example.test", OAuthClientID: "user", WebDAVPassword: password,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(appData, config.ConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), password) {
		t.Fatalf("config persisted WebDAV password: %s", data)
	}
	if len(registry.Libraries) != 1 || registry.Libraries[0].ConnectionConfig == nil {
		t.Fatalf("registered webdav library missing: %+v", registry.Libraries)
	}
	connection := registry.Libraries[0].ConnectionConfig
	if connection.CredentialKey != registry.Libraries[0].ID || connection.AppKey != "" || connection.WebDAVPassword != "" {
		t.Fatalf("connection retained or missed credential reference: %+v", connection)
	}
	secret, err := loadWebDAVSecret(creds, registry.Libraries[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if secret.Username != "user" || secret.Password != password {
		t.Fatalf("credential store secret mismatch: %+v", secret)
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

func TestWebDAVLegacyPasswordMigratesToCredentialStore(t *testing.T) {
	appData := t.TempDir()
	password := "legacy plaintext password"
	libraryID := "library-webdav-legacy"
	legacyJSON := `{"libraries":[{"kind":"remote","id":"` + libraryID + `","display_name":"Legacy","provider":"webdav","remote_root_locator":"memory://repo","connection_config":{"type":"webdav","oauth_client_id":"user","app_key":"` + password + `","server_url":"https://dav.example.test"}}],"active_library_id":"` + libraryID + `"}`
	if err := os.WriteFile(filepath.Join(appData, config.ConfigFilename), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	creds := credentials.NewMemoryStore()
	service, err := NewService(appData, cfg, events.NewBus(), creds, WithProviderFactory(func(context.Context, model.RegisteredLibrary) (StorageProvider, error) {
		return NewMemoryProvider(), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	secret, err := loadWebDAVSecret(creds, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	if secret.Username != "user" || secret.Password != password {
		t.Fatalf("migrated secret mismatch: %+v", secret)
	}
	data := mustReadFile(t, filepath.Join(appData, config.ConfigFilename))
	if strings.Contains(string(data), password) {
		t.Fatalf("legacy password still persisted: %s", data)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLibraryMutationTriggersBackgroundSync(t *testing.T) {
	ctx := context.Background()
	service, provider, _, root := newMemoryBackedService(t)
	database := filepath.Join(root, "openkara.db")
	insertTestSong(t, database, "song-sync", "Triggered", "Artist")
	execSQL(t, database, `INSERT INTO remote_publish_outbox(operation_id,song_ids_json,whole_repository,expected_generation,created_at_ms) VALUES('triggered-op','["song-sync"]',0,0,1)`)
	events.Publish(service.bus, events.LibraryUpdated, events.LibraryUpdatedEvent{Reason: "test"})
	deadline := time.Now().Add(3 * time.Second)
	for {
		probe, err := readManifest(ctx, provider)
		if err == nil && probe.Manifest != nil {
			remoteSnapshot, _ := downloadManifestDatabase(t, provider)
			if queryTestSongTitle(t, remoteSnapshot, "song-sync") == "Triggered" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("library mutation did not trigger background sync")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
