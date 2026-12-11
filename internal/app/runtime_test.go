package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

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
