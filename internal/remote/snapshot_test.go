package remote

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	_ "modernc.org/sqlite"
)

type memoryCreds struct{ values map[string]string }

func newMemoryCreds() *memoryCreds { return &memoryCreds{values: map[string]string{}} }

func (m *memoryCreds) Get(service, account string) (string, error) {
	if v := m.values[service+"/"+account]; v != "" {
		return v, nil
	}
	return "", credentials.ErrNotFound
}

func (m *memoryCreds) Set(service, account, secret string) error {
	m.values[service+"/"+account] = secret
	return nil
}

func (m *memoryCreds) Delete(service, account string) error {
	delete(m.values, service+"/"+account)
	return nil
}

func testService(t *testing.T, appData string) *Service {
	t.Helper()
	cfg, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(appData, cfg, newMemoryCreds())
	if err != nil {
		t.Fatal(err)
	}
	librarySvc, err := librarypkg.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetLibraryHooks(LibraryHooks{CloseActive: librarySvc.CloseActive, OpenActive: librarySvc.OpenActive, SongMediaPath: librarySvc.SongMediaPath})
	t.Cleanup(func() { _ = svc.Close(); _ = librarySvc.Close() })
	return svc
}

func addSong(t *testing.T, dbRoot, mediaRoot, hash, title string) {
	t.Helper()
	media := filepath.Join(mediaRoot, "media", hash+".mp3")
	if err := os.MkdirAll(filepath.Dir(media), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(media, []byte("audio-"+hash), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := cache.Open(filepath.Join(dbRoot, "openkara.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.UpsertSong(context.Background(), &model.Song{Hash: hash, FilePath: strptr("media/" + hash + ".mp3"), Title: strptr(title), ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
}

func strptr(v string) *string { return &v }

func songCount(t *testing.T, dbPath string) int {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM songs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func register(t *testing.T, svc *Service, folder string) model.RegisteredLibrary {
	t.Helper()
	snap, err := svc.RegisterSyncedFolder(context.Background(), folder, "Shared")
	if err != nil {
		t.Fatal(err)
	}
	for _, lib := range snap.Libraries {
		if lib.ID == *snap.ActiveLibraryID {
			return lib
		}
	}
	t.Fatal("registered library missing")
	return model.RegisteredLibrary{}
}

func publish(t *testing.T, svc *Service, lib model.RegisteredLibrary, overwrite bool) error {
	t.Helper()
	rt, err := svc.runtimeFor(context.Background(), lib)
	if err != nil {
		t.Fatal(err)
	}
	return svc.publishRuntime(context.Background(), rt, overwrite)
}

func registerCloud(t *testing.T, svc *Service, folder string) model.RegisteredLibrary {
	t.Helper()
	id := config.LibraryIDForPath("cloud:" + folder)
	root := svc.liveRoot(id)
	if _, err := librarypkg.OpenRoot(root); err != nil {
		if _, err := librarypkg.CreateRoot(root); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(root, cache.LibraryDatabaseFilename)
	provider := model.RemoteProviderDropbox
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: id, DisplayName: "Cloud", Provider: &provider, CachedDBPath: &dbPath}
	if err := svc.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == id {
				c.Libraries[i] = lib
				c.ActiveLibraryID = &c.Libraries[i].ID
				return
			}
		}
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[len(c.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	return lib
}

func TestCloudPlaybackUsesStoredPortableMediaPath(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	factory := func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	a, b := testService(t, t.TempDir()), testService(t, t.TempDir())
	a.factory, b.factory = factory, factory
	libA := registerCloud(t, a, folder)
	const hash, title = "flac-hash", "FLAC song"
	exact := []byte("exact flac bytes \x00\x01")
	mediaRel := "media/" + hash + ".flac"
	mediaPath := filepath.Join(a.liveRoot(libA.ID), filepath.FromSlash(mediaRel))
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, exact, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := cache.Open(filepath.Join(a.liveRoot(libA.ID), "openkara.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: strptr(mediaRel), Title: strptr(title), ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	a.MarkDirty(libA.ID)
	if err := publish(t, a, libA, false); err != nil {
		t.Fatal(err)
	}

	libB := registerCloud(t, b, folder)
	rtB, err := b.runtimeFor(ctx, libB)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rtB.store.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.adoptRemote(ctx, rtB, rev); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.liveRoot(libB.ID), filepath.FromSlash(mediaRel))); !os.IsNotExist(err) {
		t.Fatalf("cloud device unexpectedly has a local media copy: %v", err)
	}
	reader, size, err := b.OpenRangeReader(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(exact) || int64(len(exact)) != size {
		t.Fatalf("read %q size %d, want %q size %d", got, size, exact, len(exact))
	}
	if err := b.PinSong(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if !b.cache.index.Pins[pinKey(libB.ID, mediaRel)] {
		t.Fatalf("pin used wrong object path %q", mediaRel)
	}
}

func TestSnapshotTwoDevicesPublishAndOpen(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	a, b := testService(t, t.TempDir()), testService(t, t.TempDir())
	libA := register(t, a, folder)
	addSong(t, a.liveRoot(libA.ID), folder, "song-a", "Song A")
	a.MarkDirty(libA.ID)
	if err := publish(t, a, libA, false); err != nil {
		t.Fatal(err)
	}
	libB := register(t, b, folder)
	if got := songCount(t, filepath.Join(b.liveRoot(libB.ID), "openkara.db")); got != 1 {
		t.Fatalf("B song count = %d", got)
	}
	rt, err := b.runtimeFor(ctx, libB)
	if err != nil {
		t.Fatal(err)
	}
	if rt.state.PublishedRev == "" {
		t.Fatal("B did not record published revision")
	}
}

func TestSnapshotConflictChoices(t *testing.T) {
	folder := t.TempDir()
	a, b := testService(t, t.TempDir()), testService(t, t.TempDir())
	libA := register(t, a, folder)
	libB := register(t, b, folder)
	addSong(t, a.liveRoot(libA.ID), folder, "a-change", "A change")
	addSong(t, b.liveRoot(libB.ID), folder, "b-change", "B change")
	a.MarkDirty(libA.ID)
	b.MarkDirty(libB.ID)
	if err := publish(t, b, libB, false); err != nil {
		t.Fatal(err)
	}
	if err := publish(t, a, libA, false); err != ErrConflict {
		t.Fatalf("A publish error = %v", err)
	}
	if err := publish(t, a, libA, true); err != nil {
		t.Fatalf("keep mine overwrite: %v", err)
	}
	addSong(t, b.liveRoot(libB.ID), folder, "b-later", "B later")
	b.MarkDirty(libB.ID)
	if err := b.CheckLibrary(context.Background(), libB.ID); err != nil {
		t.Fatal(err)
	}
	rtB, _ := b.runtimeFor(context.Background(), libB)
	if !rtB.state.ChoiceNeeded {
		t.Fatal("B should need a choice because it is dirty and remote changed")
	}

	// Fresh choice-use-other simulation: discard local unpublished rows by adopting remote.
	if err := b.Resolve(context.Background(), libB.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := songCount(t, filepath.Join(b.liveRoot(libB.ID), "openkara.db")); got != 1 {
		t.Fatalf("after use other count = %d", got)
	}
}

func TestSnapshotMediaBeforeDatabase(t *testing.T) {
	folder := t.TempDir()
	a := testService(t, t.TempDir())
	a.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, a, folder)
	addSong(t, a.liveRoot(lib.ID), a.liveRoot(lib.ID), "guarded", "Guarded")
	rt, err := a.runtimeFor(context.Background(), lib)
	if err != nil {
		t.Fatal(err)
	}
	original := rt.store
	rt.store = &orderedFailStore{FileStore: original.(*FileStore)}
	a.MarkDirty(lib.ID)
	if err := a.publishRuntime(context.Background(), rt, false); err == nil {
		t.Fatal("expected media failure")
	}
	if _, err := os.Stat(filepath.Join(folder, "openkara.db")); !os.IsNotExist(err) {
		t.Fatalf("snapshot exists despite media failure: %v", err)
	}
}

type orderedFailStore struct{ *FileStore }

func (f *orderedFailStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if path != "openkara.db" {
		return "", os.ErrPermission
	}
	return f.FileStore.Put(ctx, path, r, size, ifRev)
}

func TestMigrateLegacyManifestFixture(t *testing.T) {
	folder := t.TempDir()
	entries, err := os.ReadDir("testdata/old-manifest-library")
	if err != nil {
		t.Fatal(err)
	}
	copyTree(t, "testdata/old-manifest-library", folder)
	_ = entries
	store := NewFileStore(folder)
	if err := MigrateLegacyManifest(context.Background(), store); err != nil {
		t.Fatal(err)
	}
	if _, size, err := store.Stat(context.Background(), "openkara.db"); err != nil || size == 0 {
		t.Fatalf("snapshot missing: rev size %d err %v", size, err)
	}
	if _, err := os.Stat(filepath.Join(folder, ".openkara-repository.json")); err != nil {
		t.Fatal("old manifest should remain in place")
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	if err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, 0o600)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteSyncedLibraryCanDisconnectOrDeleteRoot(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.TempDir(), cfg, newMemoryCreds())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	root := filepath.Join(t.TempDir(), "shared")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.RegisterSyncedFolder(ctx, root, "Shared")
	if err != nil {
		t.Fatal(err)
	}
	id := *snap.ActiveLibraryID
	result, err := svc.DeleteLibrary(ctx, id, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Registry.Libraries) != 0 {
		t.Fatalf("library remained registered: %#v", result.Registry)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("disconnect deleted synced root: %v", err)
	}

	snap, err = svc.RegisterSyncedFolder(ctx, root, "Shared")
	if err != nil {
		t.Fatal(err)
	}
	result, err = svc.DeleteLibrary(ctx, *snap.ActiveLibraryID, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemoteRepositoryDeleted == nil || !*result.RemoteRepositoryDeleted {
		t.Fatalf("remote deletion flag %#v", result.RemoteRepositoryDeleted)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("synced root remained after delete: %v", err)
	}
}

func TestReauthorizeWebDAVLibraryRenewsCredentials(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(207)
		collection := ""
		if !strings.HasSuffix(r.URL.Path, "openkara.db") {
			collection = "<collection/>"
		}
		_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:"><response><href>`+r.URL.Path+`</href><propstat><prop><displayname>x</displayname><getcontentlength>1</getcontentlength><getetag>e</getetag><resourcetype>`+collection+`</resourcetype></prop></propstat></response></multistatus>`)
	}))
	defer server.Close()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	creds := newMemoryCreds()
	svc, err := NewService(t.TempDir(), cfg, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	provider := model.RemoteProviderWebDAV
	connection := model.RemoteConnectionConfig{Type: provider, ServerURL: server.URL, CredentialKey: "old", WebDAVPassword: "old-pass"}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Cloud", Provider: &provider, AccountID: "old", RemoteRootLocator: "repo", RemotePathDisplay: "repo", ConnectionConfig: &connection}
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[0].ID
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveState(svc.statePath("remote"), libraryState{ObjectIDs: map[string]string{snapshotObject: "picked-under-old-grant"}, OwnedObjectIDs: map[string]string{"media/song.mp3": "owned-upload"}}); err != nil {
		t.Fatal(err)
	}
	auth, err := svc.BeginAuth(ctx, provider, model.RemoteConnectionConfig{Type: provider, ServerURL: server.URL, CredentialKey: "new", WebDAVPassword: "new-pass"})
	if err != nil || auth.SessionID == "" {
		t.Fatalf("begin auth %#v %v", auth, err)
	}
	candidate := model.RemoteLibraryCandidate{Provider: provider, RemoteRootLocator: "repo", RemotePathDisplay: "repo", DisplayName: "Cloud"}
	if _, err := svc.ReauthorizeRemoteLibrary(ctx, "remote", candidate, model.RemoteConnectionConfig{Type: provider, ServerURL: server.URL, CredentialKey: "new", WebDAVPassword: "new-pass"}); err != nil {
		t.Fatal(err)
	}
	secret, err := creds.Get(credentialServiceName, "remote")
	if err != nil || !strings.Contains(secret, "new-pass") {
		t.Fatalf("stored secret %q %v", secret, err)
	}
	updated := cfg.Config().Libraries[0]
	if updated.AccountID != "new" || updated.ConnectionConfig.CredentialKey != "new" {
		t.Fatalf("updated library %#v", updated)
	}
	state := loadState(svc.statePath("remote"))
	if ids := state.ObjectIDs; len(ids) != 0 {
		t.Fatalf("copies remembered under the old grant survived reauthorization: %v", ids)
	}
	if state.OwnedObjectIDs["media/song.mp3"] != "owned-upload" {
		t.Fatalf("ownership ids were forgotten: %#v", state.OwnedObjectIDs)
	}
}

func TestReauthorizeRejectsMovedRepository(t *testing.T) {
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.TempDir(), cfg, newMemoryCreds())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	provider := model.RemoteProviderWebDAV
	connection := model.RemoteConnectionConfig{Type: provider, ServerURL: "https://example.test"}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Cloud", Provider: &provider, RemoteRootLocator: "repo", ConnectionConfig: &connection}
	if err := cfg.Update(func(c *config.AppConfig) { c.Libraries = append(c.Libraries, lib) }); err != nil {
		t.Fatal(err)
	}
	candidate := model.RemoteLibraryCandidate{Provider: provider, RemoteRootLocator: "moved", DisplayName: "Cloud"}
	if _, err := svc.ReauthorizeRemoteLibrary(context.Background(), "remote", candidate, connection); err == nil {
		t.Fatal("moved remote repository accepted as reauthorization")
	}
}

func TestMirrorLocalLibraryPublishesLocalSnapshotAndMedia(t *testing.T) {
	ctx := context.Background()
	appData := t.TempDir()
	svc := testService(t, appData)
	targetFolder := t.TempDir()
	target := register(t, svc, targetFolder)

	localRoot := t.TempDir()
	if _, err := librarypkg.CreateRoot(localRoot); err != nil {
		t.Fatal(err)
	}
	addSong(t, localRoot, localRoot, "mirror-song", "Mirror Song")
	localID := config.LibraryIDForPath(localRoot)
	local := model.RegisteredLibrary{Kind: model.LibraryKindLocal, ID: localID, DisplayName: "Local", RootPath: localRoot}
	if err := svc.cfg.Update(func(c *config.AppConfig) { c.Libraries = append(c.Libraries, local) }); err != nil {
		t.Fatal(err)
	}

	if err := svc.MirrorLocalLibrary(ctx, localID, target.ID); err != nil {
		t.Fatal(err)
	}
	if got := songCount(t, filepath.Join(targetFolder, snapshotObject)); got != 1 {
		t.Fatalf("mirrored remote songs = %d", got)
	}
	media, err := os.ReadFile(filepath.Join(targetFolder, "media", "mirror-song.mp3"))
	if err != nil || string(media) != "audio-mirror-song" {
		t.Fatalf("mirrored media %q err=%v", media, err)
	}
	state := loadState(svc.statePath(target.ID))
	if state.Dirty || state.effectiveStatus() != StateUpToDate {
		t.Fatalf("mirror state = %#v", state)
	}
}

func TestRelocateRemoteLibraryPublishesExistingDatabaseAtNewRoot(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	oldFolder := t.TempDir()
	lib := registerCloud(t, svc, oldFolder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "move-me", "Move Me")
	newFolder := t.TempDir()
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		if lib.RemoteRootLocator == "new-root" {
			return NewFileStore(newFolder), nil
		}
		return NewFileStore(oldFolder), nil
	}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderDropbox, RemoteRootLocator: "new-root", RemotePathDisplay: "New Root", DisplayName: "New Root"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderDropbox, OAuthClientID: "client"}
	if _, err := svc.RelocateRemoteLibrary(ctx, lib.ID, candidate, connection); err != nil {
		t.Fatal(err)
	}
	updated := svc.findLibrary(lib.ID)
	if updated == nil || updated.RemoteRootLocator != "new-root" {
		t.Fatalf("locator was not updated: %#v", updated)
	}
	if got := songCount(t, filepath.Join(newFolder, snapshotObject)); got != 1 {
		t.Fatalf("relocated remote songs = %d", got)
	}
}

func TestCreateRemoteLibraryNamesNewRoot(t *testing.T) {
	svc := testService(t, t.TempDir())
	candidate, err := svc.CreateRemoteLibrary(context.Background(), model.RemoteProviderWebDAV, model.RemoteConnectionConfig{Type: model.RemoteProviderWebDAV, CredentialKey: "user@example.com"}, "My Karaoke")
	if err != nil {
		t.Fatal(err)
	}
	if candidate.RemoteRootLocator != "my-karaoke" || candidate.DisplayName != "My Karaoke" || candidate.AccountID == nil || *candidate.AccountID != "user@example.com" {
		t.Fatalf("candidate = %#v", candidate)
	}
	if _, err := svc.CreateRemoteLibrary(context.Background(), model.RemoteProviderWebDAV, model.RemoteConnectionConfig{Type: model.RemoteProviderWebDAV}, " "); err == nil {
		t.Fatal("empty display name succeeded")
	}
}

func TestMirrorToCloudUploadsWithoutDuplicatingMediaInWorkingCopy(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	cloudFolder := t.TempDir()
	target := registerCloud(t, svc, cloudFolder)
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(cloudFolder), nil }

	localRoot := t.TempDir()
	if _, err := librarypkg.CreateRoot(localRoot); err != nil {
		t.Fatal(err)
	}
	addSong(t, localRoot, localRoot, "cloud-mirror", "Cloud Mirror")
	localID := config.LibraryIDForPath(localRoot)
	if err := svc.cfg.Update(func(c *config.AppConfig) {
		c.Libraries = append(c.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindLocal, ID: localID, DisplayName: "Local", RootPath: localRoot})
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.MirrorLocalLibrary(ctx, localID, target.ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(cloudFolder, "media", "cloud-mirror.mp3")); err != nil || string(data) != "audio-cloud-mirror" {
		t.Fatalf("cloud media %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(svc.liveRoot(target.ID), "media", "cloud-mirror.mp3")); !os.IsNotExist(err) {
		t.Fatalf("working copy duplicated media: %v", err)
	}
}

func TestTauriCachedWorkingCopyRemainsTheSyncDatabase(t *testing.T) {
	ctx := context.Background()
	appData := t.TempDir()
	svc := testService(t, appData)
	remoteFolder := t.TempDir()
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(remoteFolder), nil }
	legacyRoot := filepath.Join(appData, "remote-libraries", "tauri-remote")
	if _, err := librarypkg.CreateRoot(legacyRoot); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(legacyRoot, cache.LibraryDatabaseFilename)
	provider := model.RemoteProviderDropbox
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "tauri-remote", DisplayName: "Tauri Remote", Provider: &provider, RemoteRootLocator: "root", CachedDBPath: &dbPath}
	if err := svc.cfg.Update(func(c *config.AppConfig) { c.Libraries = append(c.Libraries, lib); c.ActiveLibraryID = &lib.ID }); err != nil {
		t.Fatal(err)
	}
	addSong(t, legacyRoot, legacyRoot, "legacy-edit", "Legacy Edit")
	rt, err := svc.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.publishRuntime(ctx, rt, false); err != nil {
		t.Fatal(err)
	}
	if got := songCount(t, filepath.Join(remoteFolder, snapshotObject)); got != 1 {
		t.Fatalf("published remote songs = %d", got)
	}
	if _, err := os.Stat(liveDBPath(svc.liveRoot(lib.ID))); !os.IsNotExist(err) {
		t.Fatalf("Go created a divergent sync database: %v", err)
	}
}

func TestUnprojectedTauriOutboxProtectsCachedWorkingCopy(t *testing.T) {
	ctx := context.Background()
	appData := t.TempDir()
	svc := testService(t, appData)
	remoteFolder := t.TempDir()
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(remoteFolder), nil }
	legacyRoot := filepath.Join(appData, "remote-libraries", "tauri-remote")
	if _, err := librarypkg.CreateRoot(legacyRoot); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(legacyRoot, cache.LibraryDatabaseFilename)
	provider := model.RemoteProviderDropbox
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "tauri-remote", DisplayName: "Tauri Remote", Provider: &provider, RemoteRootLocator: "root", CachedDBPath: &dbPath}
	if err := svc.cfg.Update(func(c *config.AppConfig) { c.Libraries = append(c.Libraries, lib); c.ActiveLibraryID = &lib.ID }); err != nil {
		t.Fatal(err)
	}
	addSong(t, legacyRoot, legacyRoot, "unpushed", "Unpushed")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE remote_publish_outbox (
		operation_id TEXT PRIMARY KEY NOT NULL,
		song_ids_json TEXT NOT NULL,
		whole_repository INTEGER NOT NULL DEFAULT 0,
		expected_generation INTEGER,
		source_db_digest TEXT,
		created_at_ms INTEGER NOT NULL,
		projected_at_ms INTEGER
	);
	INSERT INTO remote_publish_outbox (operation_id, song_ids_json, whole_repository, created_at_ms)
	VALUES ('op-unpushed', '[]', 1, 1)`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("seed outbox: %v %v", err, closeErr)
	}
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	writeSnapshotFile(t, remoteFolder, "remote")
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	state, _ := svc.Status(lib.ID)
	if state != StateChoiceNeeded {
		t.Fatalf("state = %q, want choice_needed", state)
	}
	after, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("cached working copy was overwritten despite an unprojected Tauri outbox row")
	}
}

func TestRemoveCloudLibraryUnregistersAndDropsLocalState(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, svc, folder)
	if err := svc.creds.Set(credentialServiceName, lib.ID, "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.runtimeFor(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(svc.liveRoot(lib.ID), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteLibrary(ctx, lib.ID, false); err != nil {
		t.Fatal(err)
	}
	cfg := svc.cfg.Config()
	for _, item := range cfg.Libraries {
		if item.ID == lib.ID {
			t.Fatalf("library still registered: %#v", cfg.Libraries)
		}
	}
	if cfg.ActiveLibraryID != nil {
		t.Fatalf("active library after removal: %#v", cfg.ActiveLibraryID)
	}
	if _, err := os.Stat(svc.liveRoot(lib.ID)); !os.IsNotExist(err) {
		t.Fatalf("local remote working copy still exists: %v", err)
	}
	if _, err := svc.creds.Get(credentialServiceName, lib.ID); err == nil {
		t.Fatal("remote credential still exists")
	}
	svc.mu.Lock()
	_, runtimeExists := svc.libs[lib.ID]
	svc.mu.Unlock()
	if runtimeExists {
		t.Fatal("sync runtime still exists")
	}
}

func TestDeleteCloudLibraryDeletesRemoteRootAndReportsResult(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "openkara.db"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, svc, folder)
	result, err := svc.DeleteLibrary(ctx, lib.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemoteRepositoryDeleted == nil || !*result.RemoteRepositoryDeleted {
		t.Fatalf("remote deletion result %#v", result.RemoteRepositoryDeleted)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatalf("remote root still exists: %v", err)
	}
	for _, item := range result.Registry.Libraries {
		if item.ID == lib.ID {
			t.Fatalf("library still registered: %#v", result.Registry.Libraries)
		}
	}
}

func TestDeleteCloudLibraryContinuesWhenRemoteDeleteFails(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return nil, os.ErrPermission }
	lib := registerCloud(t, svc, t.TempDir())
	result, err := svc.DeleteLibrary(ctx, lib.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemoteRepositoryDeleted == nil || *result.RemoteRepositoryDeleted {
		t.Fatalf("remote deletion result %#v", result.RemoteRepositoryDeleted)
	}
	for _, item := range result.Registry.Libraries {
		if item.ID == lib.ID {
			t.Fatalf("library still registered: %#v", result.Registry.Libraries)
		}
	}
}

func TestDeleteSyncedLibraryPreservesUnknownFiles(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc := testService(t, t.TempDir())
	snap, err := svc.RegisterSyncedFolder(ctx, root, "Shared")
	if err != nil {
		t.Fatal(err)
	}
	libID := *snap.ActiveLibraryID
	var lib model.RegisteredLibrary
	for _, item := range snap.Libraries {
		if item.ID == libID {
			lib = item
		}
	}
	addSong(t, svc.liveRoot(lib.ID), root, "owned", "Owned")
	svc.MarkDirty(lib.ID)
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("not openkara"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "media", "keep-in-media.txt"), []byte("not openkara"), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := svc.DeleteLibrary(ctx, lib.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemoteRepositoryDeleted == nil || !*result.RemoteRepositoryDeleted {
		t.Fatalf("remote deletion result %#v", result.RemoteRepositoryDeleted)
	}
	for _, rel := range []string{"keep.txt", "media/keep-in-media.txt"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("unknown file %s was deleted: %v", rel, err)
		}
	}
	for _, rel := range []string{"openkara.db", "media/owned.mp3"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("OpenKara file %s remains: %v", rel, err)
		}
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("library root with unknown files was deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "media")); err != nil {
		t.Fatalf("media folder with an unknown file was deleted: %v", err)
	}
}

func TestRelocateRemoteLibraryAdoptsSnapshotAtPopulatedNewRoot(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	oldFolder := t.TempDir()
	lib := registerCloud(t, svc, oldFolder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "local-copy", "Local Copy")
	newFolder := t.TempDir()
	addSong(t, newFolder, newFolder, "destination-song", "Destination Song")
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		if lib.RemoteRootLocator == "populated-root" {
			return NewFileStore(newFolder), nil
		}
		return NewFileStore(oldFolder), nil
	}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderDropbox, RemoteRootLocator: "populated-root", RemotePathDisplay: "Populated Root", DisplayName: "Populated Root"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderDropbox, OAuthClientID: "client"}
	if _, err := svc.RelocateRemoteLibrary(ctx, lib.ID, candidate, connection); err != nil {
		t.Fatal(err)
	}
	state := loadState(svc.statePath(lib.ID))
	if state.ChoiceNeeded || state.Dirty || state.effectiveStatus() != StateUpToDate {
		t.Fatalf("relocated state = %+v", state)
	}
	db, err := cache.Open(liveDBPath(svc.dbRootFor(lib)))
	if err != nil {
		t.Fatal(err)
	}
	destination, err := db.GetSong(ctx, "destination-song")
	local, err2 := db.GetSong(ctx, "local-copy")
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || destination == nil {
		t.Fatalf("destination snapshot song missing after relocation: %+v %v", destination, err)
	}
	if err2 != nil || local != nil {
		t.Fatalf("old working copy survived adoption: %+v %v", local, err2)
	}
}

func TestRelocateRemoteLibraryKeepsPopulatedDestinationChoiceForPendingEdits(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	oldFolder := t.TempDir()
	lib := registerCloud(t, svc, oldFolder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "local-copy", "Local Copy")
	state := loadState(svc.statePath(lib.ID))
	state.Dirty = true
	state.Status = StatePublishing
	state.MutationSeq++
	if err := saveState(svc.statePath(lib.ID), state); err != nil {
		t.Fatal(err)
	}
	newFolder := t.TempDir()
	addSong(t, newFolder, newFolder, "destination-song", "Destination Song")
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		if lib.RemoteRootLocator == "populated-root" {
			return NewFileStore(newFolder), nil
		}
		return NewFileStore(oldFolder), nil
	}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderDropbox, RemoteRootLocator: "populated-root", RemotePathDisplay: "Populated Root", DisplayName: "Populated Root"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderDropbox, OAuthClientID: "client"}
	if _, err := svc.RelocateRemoteLibrary(ctx, lib.ID, candidate, connection); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("relocation error = %v, want ErrChoiceNeeded", err)
	}
	restored := svc.findLibrary(lib.ID)
	if restored == nil || restored.RemoteRootLocator != "populated-root" {
		t.Fatalf("choice relocation did not keep the destination registration: %+v", restored)
	}
	state = loadState(svc.statePath(lib.ID))
	if !state.ChoiceNeeded || !state.Dirty {
		t.Fatalf("relocation did not preserve the destination choice: %+v", state)
	}
	db, err := cache.Open(liveDBPath(svc.dbRootFor(lib)))
	if err != nil {
		t.Fatal(err)
	}
	local, err := db.GetSong(ctx, "local-copy")
	destination, err2 := db.GetSong(ctx, "destination-song")
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || local == nil {
		t.Fatalf("local working copy missing while choice is pending: %+v %v", local, err)
	}
	if err2 == nil && destination != nil {
		t.Fatal("destination snapshot was adopted while choice is pending")
	}
	if _, err := os.Stat(liveDBPath(svc.dbRootFor(lib)) + ".relocation"); !os.IsNotExist(err) {
		t.Fatalf("prepared relocation snapshot was left behind: %v", err)
	}
}

func TestRelocateRemoteLibraryOffersChoiceWhenPublishCompletesDuringMove(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	oldFolder := t.TempDir()
	lib := registerCloud(t, svc, oldFolder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "local-copy", "Local Copy")
	newFolder := t.TempDir()
	addSong(t, newFolder, newFolder, "destination-song", "Destination Song")
	gatedDestination := newGatedStore(NewFileStore(newFolder), "read", snapshotObject)
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		if lib.RemoteRootLocator == "populated-root" {
			return gatedDestination, nil
		}
		return NewFileStore(oldFolder), nil
	}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderDropbox, RemoteRootLocator: "populated-root", RemotePathDisplay: "Populated Root", DisplayName: "Populated Root"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderDropbox, OAuthClientID: "client"}
	relocationDone := make(chan error, 1)
	go func() {
		_, err := svc.RelocateRemoteLibrary(ctx, lib.ID, candidate, connection)
		relocationDone <- err
	}()
	select {
	case <-gatedDestination.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("relocation did not start downloading the destination snapshot")
	}
	svc.MarkDirty(lib.ID)
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	close(gatedDestination.release)
	select {
	case err := <-relocationDone:
		if !errors.Is(err, ErrChoiceNeeded) {
			t.Fatalf("relocation error = %v, want ErrChoiceNeeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("relocation did not finish")
	}
	state := loadState(svc.statePath(lib.ID))
	if !state.ChoiceNeeded || !state.Dirty {
		t.Fatalf("relocation dropped the mid-move publish choice: %+v", state)
	}
	db, err := cache.Open(liveDBPath(svc.dbRootFor(lib)))
	if err != nil {
		t.Fatal(err)
	}
	local, err := db.GetSong(ctx, "local-copy")
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || local == nil {
		t.Fatalf("local working copy missing while choice is pending: %+v %v", local, err)
	}
}

func TestRelocateRemoteLibraryIgnoresOldRemoteAmbiguityWhenClean(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	oldFolder := t.TempDir()
	lib := registerCloud(t, svc, oldFolder)
	state := loadState(svc.statePath(lib.ID))
	state.PublishedRev = "old-rev"
	state.ChoiceNeeded = true
	if err := saveState(svc.statePath(lib.ID), state); err != nil {
		t.Fatal(err)
	}
	newFolder := t.TempDir()
	addSong(t, newFolder, newFolder, "destination-song", "Destination Song")
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		if lib.RemoteRootLocator == "populated-root" {
			return NewFileStore(newFolder), nil
		}
		return NewFileStore(oldFolder), nil
	}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderDropbox, RemoteRootLocator: "populated-root", RemotePathDisplay: "Populated Root", DisplayName: "Populated Root"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderDropbox, OAuthClientID: "client"}
	if _, err := svc.RelocateRemoteLibrary(ctx, lib.ID, candidate, connection); err != nil {
		t.Fatal(err)
	}
	state = loadState(svc.statePath(lib.ID))
	if state.ChoiceNeeded || state.Dirty || state.effectiveStatus() != StateUpToDate {
		t.Fatalf("old remote ambiguity blocked a clean relocation: %+v", state)
	}
	db, err := cache.Open(liveDBPath(svc.dbRootFor(lib)))
	if err != nil {
		t.Fatal(err)
	}
	destination, err := db.GetSong(ctx, "destination-song")
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || destination == nil {
		t.Fatalf("destination snapshot was not adopted: %+v %v", destination, err)
	}
}

func TestRelocateRemoteLibraryRejectsCorruptSnapshotWithoutReplacingWorkingCopy(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	oldFolder := t.TempDir()
	lib := registerCloud(t, svc, oldFolder)
	if err := svc.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == lib.ID {
				c.Libraries[i].RemoteRootLocator = "old-root"
				c.Libraries[i].RemotePathDisplay = "Old Root"
				c.Libraries[i].DisplayName = "Old Root"
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	originalState := libraryState{PublishedRev: "old-rev", ObjectIDs: map[string]string{"openkara.db": "old-object"}, MediaUploaded: map[string]bool{"media/local-copy.mp3": true}}
	if err := saveState(svc.statePath(lib.ID), originalState); err != nil {
		t.Fatal(err)
	}
	if err := saveOAuthSecret(svc.creds, lib.ID, oauthSecret{AccessToken: "old-access", RefreshToken: "old-refresh"}); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.sessions["test-session"] = &authSession{provider: model.RemoteProviderDropbox, state: model.RemoteAuthReady, accessToken: "new-access", refreshToken: "new-refresh"}
	svc.mu.Unlock()
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "local-copy", "Local Copy")
	newFolder := t.TempDir()
	if err := os.WriteFile(filepath.Join(newFolder, snapshotObject), []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		if lib.RemoteRootLocator == "corrupt-root" {
			return NewFileStore(newFolder), nil
		}
		return NewFileStore(oldFolder), nil
	}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderDropbox, RemoteRootLocator: "corrupt-root", RemotePathDisplay: "Corrupt Root", DisplayName: "Corrupt Root"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderDropbox, OAuthClientID: "client"}
	if _, err := svc.RelocateRemoteLibrary(ctx, lib.ID, candidate, connection); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("relocation error = %v, want ErrIntegrity", err)
	}
	restored := svc.findLibrary(lib.ID)
	if restored == nil || restored.RemoteRootLocator != "old-root" || restored.RemotePathDisplay != "Old Root" || restored.DisplayName != "Old Root" {
		t.Fatalf("failed relocation did not restore registration: %+v", restored)
	}
	state := loadState(svc.statePath(lib.ID))
	if state.PublishedRev != "old-rev" || state.ObjectIDs["openkara.db"] != "old-object" || !state.MediaUploaded["media/local-copy.mp3"] {
		t.Fatalf("failed relocation did not restore sync state: %+v", state)
	}
	secret, err := loadOAuthSecret(svc.creds, lib.ID)
	if err != nil || secret.AccessToken != "old-access" || secret.RefreshToken != "old-refresh" {
		t.Fatalf("failed relocation did not restore credentials: %+v %v", secret, err)
	}
	dbPath := liveDBPath(svc.dbRootFor(lib))
	db, err := cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	local, err := db.GetSong(ctx, "local-copy")
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || local == nil {
		t.Fatalf("working copy was replaced by corrupt snapshot: %+v %v", local, err)
	}
	if _, err := os.Stat(dbPath + ".incoming"); !os.IsNotExist(err) {
		t.Fatalf("invalid incoming snapshot was left behind: %v", err)
	}
}
