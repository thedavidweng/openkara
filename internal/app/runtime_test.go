package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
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

func TestDebugInfoAssemblesSupportSnapshot(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	language := "en"
	provider := model.ExecutionProviderCPU
	if err := cfg.Update(func(c *config.AppConfig) { c.Language = &language; c.ExecutionProvider = &provider }); err != nil {
		t.Fatal(err)
	}
	sep := separator.NewService(separator.ServiceOptions{AppDataDir: dir, BackendFactory: func(context.Context, string, model.ExecutionProvider) (separator.InferenceBackend, error) {
		return nil, errors.New("unused")
	}})
	rt := &Runtime{Services: &Services{Separator: sep, Config: cfg}, appDataDir: dir, appVersion: "1.2.3", buildSHA: "abc123"}
	info, err := rt.DebugInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.AppVersion != "1.2.3" || info.BuildSHA != "abc123" || info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Fatalf("bad identity fields %+v", info)
	}
	if info.CatalogGeneration == 0 || info.CatalogReleaseID == "" {
		t.Fatalf("catalog identity missing %+v", info)
	}
	if info.ModelVariant != string(model.ModelVariantHtdemucs) || info.ModelState != string(model.ModelBootstrapPending) || info.ModelInstalled || info.ModelPinnedVersion == "" || info.ModelPath == "" {
		t.Fatalf("bad model fields %+v", info)
	}
	if info.RuntimeState != string(model.RuntimeMissing) || info.RuntimeTargetTriple == "" || info.ExecutionProvider != string(model.ExecutionProviderCPU) {
		t.Fatalf("bad runtime fields %+v", info)
	}
	if info.Language == nil || *info.Language != "en" || !strings.HasSuffix(info.LogFile, filepath.Join("openkara.<date>.log")) {
		t.Fatalf("bad support fields %+v", info)
	}
}
