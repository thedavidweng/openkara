package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/thedavidweng/openkara/internal/config"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestGoogleDriveDeleteLibraryKeepsUnknownFiles(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	rootID := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "owned-drive", "Owned")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	fake.addFile(rootID, "keep.txt", []byte("not openkara"), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")

	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.files[rootID] == nil {
		t.Fatal("library root with an unknown file was deleted")
	}
	keepFound, snapshotFound, mediaFound := false, false, false
	for _, file := range fake.files {
		switch file.name {
		case "keep.txt":
			keepFound = true
		case snapshotObject:
			snapshotFound = true
		case "owned-drive.mp3":
			mediaFound = true
		}
	}
	if !keepFound {
		t.Fatal("unknown Drive file was deleted")
	}
	if snapshotFound || mediaFound {
		t.Fatalf("OpenKara objects remain: snapshot=%v media=%v", snapshotFound, mediaFound)
	}
}

func TestGoogleDriveDeleteLibraryKeepsEmptyLibraryRoot(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	rootID := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete-empty")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "owned-empty", "Owned")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	mediaFolderID := driveFileIDByNameParent(fake, "media", rootID)
	mediaFileID := driveFileIDByNameParent(fake, "owned-empty.mp3", mediaFolderID)
	if mediaFileID == "" {
		t.Fatal("nested media file missing before deletion")
	}

	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	// Cloud providers do not expose an atomic empty-folder delete. The service
	// removes every object it owns but leaves the folder itself rather than
	// racing a concurrent upload into that folder.
	if fake.files[rootID] == nil {
		t.Fatal("empty Google Drive library root was deleted")
	}
	if fake.files[mediaFileID] != nil {
		t.Fatal("nested owned media file was not deleted")
	}
	for id, file := range fake.files {
		if id != rootID && id != "root" && file.parent == rootID && file.mimeType != "application/vnd.google-apps.folder" {
			t.Fatalf("library child %q remains", file.name)
		}
	}
}

func setDriveRegistration(t *testing.T, svc *Service, libraryID, locator string) {
	t.Helper()
	provider := model.RemoteProviderGoogleDrive
	if err := svc.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == libraryID {
				c.Libraries[i].Provider = &provider
				c.Libraries[i].RemoteRootLocator = locator
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func driveFileIDByNameParent(fake *fakeDrive, name, parent string) string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for id, file := range fake.files {
		if file.name == name && file.parent == parent {
			return id
		}
	}
	return ""
}

func TestGoogleDriveDeleteLibraryUsesRememberedObjectIDs(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	rootID := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete-remembered")
	setDriveRegistration(t, svc, lib.ID, "OpenKara")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "owned-remembered", "Owned")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	mediaID := driveFileIDByNameParent(fake, "media", rootID)
	if mediaID == "" {
		t.Fatal("media folder missing")
	}
	originalSnapshot := driveFileIDByNameParent(fake, snapshotObject, rootID)
	originalMedia := driveFileIDByNameParent(fake, "owned-remembered.mp3", mediaID)
	if originalSnapshot == "" || originalMedia == "" {
		t.Fatalf("original objects missing snapshot=%q media=%q", originalSnapshot, originalMedia)
	}
	duplicateSnapshot := fake.addFile(rootID, snapshotObject, []byte("duplicate snapshot"), "2024-01-03T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	duplicateMedia := fake.addFile(mediaID, "owned-remembered.mp3", []byte("duplicate media"), "2024-01-03T00:00:00.000Z", "2026-01-01T00:00:00.000Z")

	// Ownership does not resolve ambiguity. Only delete after explicit selection.
	if err := provider.Delete(context.Background(), snapshotObject); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("ambiguous delete: %v", err)
	}
	if err := svc.ChooseSnapshot(context.Background(), lib.ID, originalSnapshot); err != nil {
		t.Fatal(err)
	}
	// Recreate the provider so deletion relies on ownership ids persisted in
	// sync state, not ids still held by the uploading provider process.
	restartedProvider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return restartedProvider, nil }
	svc.resetRuntime(lib.ID)
	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.files[originalSnapshot] != nil || fake.files[originalMedia] != nil {
		t.Fatal("remembered objects were not deleted")
	}
	if fake.files[duplicateSnapshot] == nil || fake.files[duplicateMedia] == nil {
		t.Fatal("unselected duplicate objects were deleted")
	}
}

func TestGoogleDriveDeleteLibraryDoesNotDeleteReadOnlyReplacement(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	rootID := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete-replacement")
	setDriveRegistration(t, svc, lib.ID, "OpenKara")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "owned-replaced", "Owned")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	mediaFolderID := driveFileIDByNameParent(fake, "media", rootID)
	originalMediaID := driveFileIDByNameParent(fake, "owned-replaced.mp3", mediaFolderID)
	if originalMediaID == "" {
		t.Fatal("original media object missing")
	}
	fake.mu.Lock()
	delete(fake.files, originalMediaID)
	fake.mu.Unlock()
	replacementID := fake.addFile(mediaFolderID, "owned-replaced.mp3", []byte("replacement"), "2024-01-03T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	if _, _, err := provider.Stat(context.Background(), "media/owned-replaced.mp3"); err != nil {
		t.Fatal(err)
	}
	if provider.RememberedObjectIDs()["media/owned-replaced.mp3"] != replacementID {
		t.Fatal("test setup did not pin the replacement for reads")
	}

	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.files[replacementID] == nil {
		t.Fatal("read-only replacement object was deleted")
	}
}

func TestGoogleDriveDeleteLibraryKeepsOwnedFileMovedOutOfLibrary(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	rootID := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete-moved")
	setDriveRegistration(t, svc, lib.ID, "OpenKara")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "owned-moved", "Owned")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	mediaFolderID := driveFileIDByNameParent(fake, "media", rootID)
	mediaFileID := driveFileIDByNameParent(fake, "owned-moved.mp3", mediaFolderID)
	if mediaFileID == "" {
		t.Fatal("uploaded media file missing")
	}
	archiveID := fake.addFolder("root", "Archive", "2024-01-03T00:00:00.000Z")
	fake.mu.Lock()
	fake.files[mediaFileID].parent = archiveID
	fake.mu.Unlock()

	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.files[mediaFileID] == nil {
		t.Fatal("owned file moved outside the library was deleted")
	}
}

func TestGoogleDriveDeleteLibraryDoesNotRecreateRenamedRoot(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete-renamed-root")
	setDriveRegistration(t, svc, lib.ID, "OpenKara")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "song", "Song")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	rootID := driveFileIDByNameParent(fake, "OpenKara", "root")
	if rootID == "" {
		t.Fatal("library root missing")
	}
	fake.mu.Lock()
	fake.files[rootID].name = "Archive"
	fake.mu.Unlock()

	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := driveFileIDByNameParent(fake, "OpenKara", "root"); got != "" {
		t.Fatal("permanent deletion recreated the renamed library root")
	}
	if got := driveFileIDByNameParent(fake, "Archive", "root"); got == "" {
		t.Fatal("renamed library root disappeared")
	}
}

func TestGoogleDriveDeleteLibraryRejectsMyDriveRootAlias(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	rootID := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-delete-root-alias")
	setDriveRegistration(t, svc, lib.ID, "root")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "owned-root", "Owned")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}

	result, err := svc.DeleteLibrary(context.Background(), lib.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemoteRepositoryDeleted == nil || *result.RemoteRepositoryDeleted {
		t.Fatalf("root-alias delete result %+v", result.RemoteRepositoryDeleted)
	}
	snapshotID := driveFileIDByNameParent(fake, snapshotObject, rootID)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.files[rootID] == nil {
		t.Fatal("root folder was deleted")
	}
	if snapshotID == "" || fake.files[snapshotID] == nil {
		t.Fatal("owned objects under a root-alias library were deleted")
	}
}
