package app

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestActiveLibraryRootUsesSyncedFolderForPlayback(t *testing.T) {
	cached := "/tmp/openkara-cached/openkara.db"
	cfg := config.AppConfig{Libraries: []model.RegisteredLibrary{{Kind: model.LibraryKindSyncedFolder, ID: "icloud", RootPath: "/tmp/openkara-icloud", CachedDBPath: &cached}}}
	cfg.ActiveLibraryID = &cfg.Libraries[0].ID
	if got := activeLibraryRoot(cfg); got != "/tmp/openkara-icloud" {
		t.Fatalf("activeLibraryRoot() = %q, want synced library root", got)
	}
}
