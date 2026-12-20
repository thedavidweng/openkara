package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/separator"
)

func TestActiveLibraryRootUsesSyncedFolderForPlayback(t *testing.T) {
	cached := "/tmp/openkara-cached/openkara.db"
	cfg := config.AppConfig{Libraries: []model.RegisteredLibrary{{Kind: model.LibraryKindSyncedFolder, ID: "icloud", RootPath: "/tmp/openkara-icloud", CachedDBPath: &cached}}}
	cfg.ActiveLibraryID = &cfg.Libraries[0].ID
	if got := activeLibraryRoot(cfg); got != "/tmp/openkara-icloud" {
		t.Fatalf("activeLibraryRoot() = %q, want synced library root", got)
	}
}

func TestStartupSchemaMigrationDoesNotBlockRemoteAdoption(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	libraryRoot := filepath.Join(dir, "cached-library")
	if _, err := library.CreateRoot(libraryRoot); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(libraryRoot, cache.LibraryDatabaseFilename)
	db, err := cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA auto_vacuum = NONE; VACUUM; PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	provider := model.RemoteProviderDropbox
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", Provider: &provider, CachedDBPath: &dbPath})
		app.ActiveLibraryID = &app.Libraries[0].ID
	}); err != nil {
		t.Fatal(err)
	}
	remoteRoot := t.TempDir()
	remoteDB, err := cache.Open(filepath.Join(remoteRoot, cache.LibraryDatabaseFilename))
	if err != nil {
		t.Fatal(err)
	}
	title := "remote song"
	if err := remoteDB.UpsertSong(context.Background(), &model.Song{Hash: "remote-song", Title: &title, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := remoteDB.Close(); err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(context.Background(), RuntimeOptions{
		AppDataDir: dir, Credentials: credentials.NewMemoryStore(), PlayerFactory: nil, AllowLoopbackHTTP: true,
		RemoteProviderFactory: func(context.Context, model.RegisteredLibrary) (remote.Store, error) {
			return remote.NewFileStore(remoteRoot), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.Services.Remote.CheckLibrary(context.Background(), "remote"); err != nil {
		t.Fatal(err)
	}
	state, lastError := rt.Services.Remote.Status("remote")
	if state == remote.StateChoiceNeeded {
		t.Fatalf("schema migration caused a sync conflict: %s", lastError)
	}
	song, err := rt.Services.Library.GetSong(context.Background(), "remote-song")
	if err != nil || song == nil {
		t.Fatalf("remote snapshot was not adopted: %#v %v", song, err)
	}
}

func TestStartDeferredServicesPublishesStartupBootstrapStatus(t *testing.T) {
	dir := t.TempDir()
	modelsDir := filepath.Join(dir, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	contents := []byte("verified startup model")
	path := filepath.Join(modelsDir, "htdemucs.onnx")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(contents)
	meta := map[string]any{"artifact_id": "artifact", "sha256": hex.EncodeToString(sum[:]), "size": len(contents), "version": "v1"}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".meta.json", data, 0o644); err != nil {
		t.Fatal(err)
	}

	rt, err := NewRuntime(context.Background(), RuntimeOptions{AppDataDir: dir, Credentials: credentials.NewMemoryStore(), PlayerFactory: nil, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	modelEvents := make(chan model.ModelBootstrapStatus, 2)
	rt.Services.Separator.SetHooks(separator.Hooks{Model: func(status model.ModelBootstrapStatus) { modelEvents <- status }})
	rt.StartDeferredServices()
	select {
	case status := <-modelEvents:
		if status.State != model.ModelBootstrapReady {
			t.Fatalf("startup model state = %q, want ready", status.State)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("startup bootstrap status was not published")
	}
}

type lyricPreviewSource struct{}

func (lyricPreviewSource) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	switch method {
	case "tracks.get":
		data := []byte(`{"items":[{"id":"42:/夜","title":"Snow","artists":["Artist"],"album":"Album","duration_ms":61000}],"missing_ids":[]}`)
		return json.Unmarshal(data, out)
	case "lyrics.get":
		data := []byte(`{"lyrics":{"format":"lrc","text":"[00:01.00]hello"}}`)
		return json.Unmarshal(data, out)
	default:
		return errors.New("unexpected source method " + method)
	}
}

func TestLyricsServiceFetchesStreamingPreviewLyrics(t *testing.T) {
	catalogSvc, err := catalog.New(catalog.Options{DataRoot: t.TempDir(), Source: lyricPreviewSource{}})
	if err != nil {
		t.Fatal(err)
	}
	svc := &LyricsService{catalog: catalogSvc}
	doc, err := svc.Lyrics(context.Background(), model.StreamingQueueID("fixture", "42:/夜"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Lines) != 1 || doc.Lines[0].Text != "hello" || doc.Source == nil || *doc.Source != model.StreamingLyricsSource("fixture") {
		t.Fatalf("bad preview lyrics document %+v", doc)
	}
}

func TestLyricsServiceMutationHookMarksOwningLibrary(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rootA := filepath.Join(dir, "library-a")
	rootB := filepath.Join(dir, "library-b")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = []model.RegisteredLibrary{
			{Kind: model.LibraryKindLocal, ID: "lib-a", RootPath: rootA},
			{Kind: model.LibraryKindLocal, ID: "lib-b", RootPath: rootB},
		}
		app.ActiveLibraryID = &app.Libraries[0].ID
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	marked := []string{}
	d := &LyricsService{config: cfg, onMutation: func(libraryID *string) {
		mu.Lock()
		defer mu.Unlock()
		if libraryID != nil {
			marked = append(marked, *libraryID)
		} else {
			marked = append(marked, "")
		}
	}}

	svcA, err := d.active()
	if err != nil {
		t.Fatal(err)
	}
	defer svcA.Close()

	// Switch the active library before the write lands, simulating a
	// background upgrade that commits after the user moved to library B.
	if err := cfg.Update(func(app *config.AppConfig) {
		app.ActiveLibraryID = &app.Libraries[1].ID
	}); err != nil {
		t.Fatal(err)
	}

	if err := svcA.Delete(context.Background(), "song-a"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(marked) != 1 || marked[0] != "lib-a" {
		t.Fatalf("mutation must mark the database's owning library lib-a, got %v", marked)
	}
}

func TestLyricsServiceVersionChangesWhenConfiguredLibrarySwitches(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rootA := filepath.Join(dir, "library-a")
	rootB := filepath.Join(dir, "library-b")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = []model.RegisteredLibrary{
			{Kind: model.LibraryKindLocal, ID: "library-a", RootPath: rootA},
			{Kind: model.LibraryKindLocal, ID: "library-b", RootPath: rootB},
		}
		app.ActiveLibraryID = &app.Libraries[0].ID
	}); err != nil {
		t.Fatal(err)
	}
	svc := &LyricsService{config: cfg}
	first := svc.Version()
	if err := cfg.Update(func(app *config.AppConfig) {
		app.ActiveLibraryID = &app.Libraries[1].ID
	}); err != nil {
		t.Fatal(err)
	}
	if second := svc.Version(); second == first {
		t.Fatalf("version did not change across library switch: %d", first)
	}
}
