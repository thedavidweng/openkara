package remote

import (
	"context"
	"testing"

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

func TestGoogleDriveDeleteLibraryRemovesEmptyLibraryRoot(t *testing.T) {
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

	if _, err := svc.DeleteLibrary(context.Background(), lib.ID, true); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.files[rootID] != nil {
		t.Fatal("empty Google Drive library root remains")
	}
	for id, file := range fake.files {
		if id != "root" && file.parent == rootID {
			t.Fatalf("library child %q remains", file.name)
		}
	}
}
