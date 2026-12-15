package state

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestCoverLibraryRootUsesSyncedFolderRoot(t *testing.T) {
	id := "synced"
	cfg := config.AppConfig{
		Libraries:       []model.RegisteredLibrary{{Kind: model.LibraryKindSyncedFolder, ID: id, RootPath: "/synced/root"}},
		ActiveLibraryID: &id,
	}
	if got := coverLibraryRoot(cfg); got != "/synced/root" {
		t.Fatalf("synced cover root %q", got)
	}
}
