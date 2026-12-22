package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

type reconcileStore struct {
	Store
	snapshotPuts atomic.Int64
	readBytes    atomic.Int64
	readCalls    atomic.Int64
	watchRead    string
}

func (s *reconcileStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if path == snapshotObject {
		s.snapshotPuts.Add(1)
	}
	return s.Store.Put(ctx, path, r, size, ifRev)
}

func (s *reconcileStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	reader, err := s.Store.ReadRange(ctx, path, off, n)
	if err == nil && path == s.watchRead {
		s.readCalls.Add(1)
		s.readBytes.Add(n)
	}
	return reader, err
}

type deleteFailStore struct {
	Store
	failPath string
}

func (s deleteFailStore) Delete(ctx context.Context, objectPath string) error {
	if objectPath == s.failPath {
		return errors.New("delete failed")
	}
	return s.Store.(objectDeleter).Delete(ctx, objectPath)
}

type putNotFoundStore struct {
	Store
	failPath string
}

func (s putNotFoundStore) Put(ctx context.Context, objectPath string, r io.Reader, size int64, ifRev string) (string, error) {
	if objectPath == s.failPath {
		return "", ErrNotFound
	}
	return s.Store.Put(ctx, objectPath, r, size, ifRev)
}

func setupReconcileLibrary(t *testing.T) (*Service, model.RegisteredLibrary, string, *reconcileStore) {
	t.Helper()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	store := &reconcileStore{Store: NewFileStore(folder)}
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return store, nil }
	lib := registerCloud(t, svc, folder)
	return svc, lib, folder, store
}

func writeReconcileSnapshot(t *testing.T, svc *Service, lib model.RegisteredLibrary, folder string) {
	t.Helper()
	dbPath := liveDBPath(svc.dbRootFor(lib))
	data, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, snapshotObject), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func openRuntimeDBForTest(t *testing.T, svc *Service, lib model.RegisteredLibrary) *cache.DB {
	t.Helper()
	db, err := cache.Open(liveDBPath(svc.dbRootFor(lib)))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func seedReconcileSong(t *testing.T, svc *Service, lib model.RegisteredLibrary, hash, path string) {
	t.Helper()
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	if err := db.UpsertSong(context.Background(), &model.Song{Hash: hash, FilePath: strptr(path), AudioSourceKind: model.AudioSourceOriginal, Title: strptr(hash), ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
}

func writeRemoteFile(t *testing.T, folder, rel string, data []byte) {
	t.Helper()
	path := filepath.Join(folder, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteReconcileReportsMissingPrimaryWithoutPublishing(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "missing-song", "media/gone.mp3")
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	progress, report := svc.ReconcileStatus(lib.ID)
	if report == nil || len(report.MissingPrimaryMedia) != 1 {
		t.Fatalf("missing report %#v", report)
	}
	issue := report.MissingPrimaryMedia[0]
	if issue.SongHash != "missing-song" || issue.Path != "media/gone.mp3" || issue.AssetType != "primary_media" {
		t.Fatalf("wrong missing issue %+v", issue)
	}
	if !progress.Finished || progress.MissingEntries != 1 || progress.AddedSongs != 0 {
		t.Fatalf("wrong progress %+v", progress)
	}
	if got := store.snapshotPuts.Load(); got != 0 {
		t.Fatalf("snapshot publishes %d, want 0", got)
	}
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	song, err := db.GetSong(ctx, "missing-song")
	if err != nil {
		t.Fatal(err)
	}
	if song == nil {
		t.Fatal("missing media song was deleted automatically")
	}
}

func TestRemoteReconcileDoesNotImportTombstonedDeletedMedia(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/x.mp3", fixture)
	db := openRuntimeDBForTest(t, svc, lib)
	sum := sha256.Sum256(fixture)
	if err := db.DeleteSongRowExcludingMedia(ctx, hex.EncodeToString(sum[:]), "media/x.mp3"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	db = openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	songs, err := db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 0 {
		t.Fatalf("tombstoned media imported %#v", songs)
	}
	if got := store.snapshotPuts.Load(); got != 0 {
		t.Fatalf("snapshot publishes %d, want 0", got)
	}
	if _, err := os.Stat(filepath.Join(folder, "media", "x.mp3")); err != nil {
		t.Fatalf("unowned remote media removed: %v", err)
	}

	replacement, err := os.ReadFile("testdata/old-manifest-library/media/fixture-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/x.mp3", replacement)
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	songs, err = db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	replacementSum := sha256.Sum256(replacement)
	replacementHash := hex.EncodeToString(replacementSum[:])
	if len(songs) != 1 || songs[0].Hash != replacementHash {
		t.Fatalf("replacement media import %#v, want hash %s", songs, replacementHash)
	}
}

func TestRemoteMissingEntriesCanBeRemoved(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "missing-song", "media/gone.mp3")
	writeReconcileSnapshot(t, svc, lib, folder)
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	_, report := svc.ReconcileStatus(lib.ID)
	if report == nil || len(report.MissingPrimaryMedia) != 1 {
		t.Fatalf("missing report %#v", report)
	}
	writeRemoteFile(t, svc.dbRootFor(lib), "media/gone.mp3", []byte("stale local copy"))
	librarySvc, err := librarypkg.NewService(svc.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer librarySvc.Close()
	librarySvc.SetRemoteObjectExistsHook(svc.ManagedObjectExists)
	result, err := librarySvc.RemoveMissingLibraryEntries(ctx, []string{"missing-song"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.DeletedSongHashes) != 1 || result.DeletedSongHashes[0] != "missing-song" || len(result.SkippedSongHashes) != 0 {
		t.Fatalf("cleanup result %+v", result)
	}
}

func TestRemoteReconcileImportsUnknownAudioOnceAndPublishesOnce(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	db := openRuntimeDBForTest(t, svc, lib)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/x.mp3", fixture)
	writeRemoteFile(t, folder, "media/ignored.txt", []byte("not audio"))
	writeReconcileSnapshot(t, svc, lib, folder)
	store.watchRead = "media/x.mp3"

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if got := store.snapshotPuts.Load(); got != 1 {
		t.Fatalf("snapshot publishes %d, want 1", got)
	}
	if got := store.readCalls.Load(); got != 1 {
		t.Fatalf("media read calls %d, want 1", got)
	}
	if got := store.readBytes.Load(); got != int64(len(fixture)) {
		t.Fatalf("downloaded bytes %d, want %d", got, len(fixture))
	}
	sum := sha256.Sum256(fixture)
	hash := hex.EncodeToString(sum[:])
	db = openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	song, err := db.GetSong(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if song == nil {
		t.Fatal("imported song missing")
	}
	if song.FilePath == nil || *song.FilePath != "media/x.mp3" {
		t.Fatalf("file path %#v", song.FilePath)
	}
	if song.Title == nil || *song.Title != "Reconciled Title" || song.Artist == nil || *song.Artist != "Reconciled Artist" || song.Album == nil || *song.Album != "Reconciled Album" {
		t.Fatalf("wrong tags %+v", song)
	}
	if song.DurationMS < 900 || song.DurationMS > 1100 {
		t.Fatalf("duration %d, want about 1000", song.DurationMS)
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1 {
		t.Fatalf("unsupported media import produced songs %#v", songs)
	}
	progress, _ := svc.ReconcileStatus(lib.ID)
	if !progress.Finished || progress.AddedSongs != 1 || progress.MissingEntries != 0 {
		t.Fatalf("wrong progress %+v", progress)
	}
}

func TestRemoteReconcileRelinksMovedMatchingAudio(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(fixture)
	hash := hex.EncodeToString(sum[:])
	seedReconcileSong(t, svc, lib, hash, "media/old.mp3")
	writeRemoteFile(t, folder, "media/new.mp3", fixture)
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if got := store.snapshotPuts.Load(); got != 1 {
		t.Fatalf("snapshot publishes %d, want 1", got)
	}
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	song, err := db.GetSong(ctx, hash)
	if err != nil || song == nil {
		t.Fatalf("song %#v err %v", song, err)
	}
	if song.FilePath == nil || *song.FilePath != "media/new.mp3" {
		t.Fatalf("moved song path %#v", song.FilePath)
	}
	_, report := svc.ReconcileStatus(lib.ID)
	if report == nil || len(report.MissingPrimaryMedia) != 0 {
		t.Fatalf("relinked song still reported missing %#v", report)
	}
}

func TestRemoteReconcilePublishesAddedSongsDespiteMissingEntries(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "missing-song", "media/gone.mp3")
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/x.mp3", fixture)
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if got := store.snapshotPuts.Load(); got != 1 {
		t.Fatalf("snapshot publishes %d, want 1", got)
	}
	progress, report := svc.ReconcileStatus(lib.ID)
	if progress.AddedSongs != 1 || progress.MissingEntries != 1 || report == nil || len(report.MissingPrimaryMedia) != 1 {
		t.Fatalf("progress %+v report %#v", progress, report)
	}
}

func TestSyncedFolderReconcileImportsUnknownAudio(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	lib := register(t, svc, folder)
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/x.mp3", fixture)
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(fixture)
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	song, err := db.GetSong(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	if song == nil || song.FilePath == nil || *song.FilePath != "media/x.mp3" {
		t.Fatalf("imported synced folder song %+v", song)
	}
	stats, err := svc.CacheStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.UsedBytes < uint64(len(fixture)) {
		t.Fatalf("cached bytes %d, want at least %d", stats.UsedBytes, len(fixture))
	}
}

func TestRemoteReconcileUpdatesAppearingAndDisappearingStems(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	seedReconcileSong(t, svc, lib, "two", "media/two.mp3")
	seedReconcileSong(t, svc, lib, "four", "media/four.mp3")
	db := openRuntimeDBForTest(t, svc, lib)
	vocals, accomp := "stems/two/vocals.wav", "stems/two/accompaniment.wav"
	if err := db.UpsertStems(ctx, cache.StemCacheEntry{SongHash: "two", VocalsPath: vocals, AccompPath: accomp, SeparatedAt: 1, ModelVariant: string(model.ModelVariantHtdemucs)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/one.mp3", []byte("one"))
	writeRemoteFile(t, folder, "media/two.mp3", []byte("two"))
	writeRemoteFile(t, folder, "media/four.mp3", []byte("four"))
	writeRemoteFile(t, folder, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, folder, "stems/one/accompaniment.wav", []byte("accomp"))
	for _, stem := range []string{"vocals", "drums", "bass", "other"} {
		writeRemoteFile(t, folder, "stems/four/"+stem+".ogg", []byte(stem))
	}
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if got := store.snapshotPuts.Load(); got != 1 {
		t.Fatalf("snapshot publishes %d, want 1", got)
	}
	db = openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	one, err := db.GetStems(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if one == nil || one.VocalsPath != "stems/one/vocals.wav" || one.AccompPath != "stems/one/accompaniment.wav" {
		t.Fatalf("appearing stems %#v", one)
	}
	two, err := db.GetStems(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	if two != nil {
		t.Fatalf("disappearing stems still present %#v", two)
	}
	four, err := db.GetStems(ctx, "four")
	if err != nil {
		t.Fatal(err)
	}
	if four == nil || four.AccompPath != "" || four.DrumsPath == nil || *four.DrumsPath != "stems/four/drums.ogg" || four.BassPath == nil || four.OtherPath == nil {
		t.Fatalf("four-stem entry %#v", four)
	}
}

func TestRemoteReconcileStopsProgressWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc, lib, folder, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "stable", "media/x.mp3")
	writeRemoteFile(t, folder, "media/x.mp3", []byte("x"))
	writeReconcileSnapshot(t, svc, lib, folder)
	svc.hooks.Reconcile = func(progress model.RemoteReconcileProgress) {
		if progress.Running && progress.Checked == 1 {
			cancel()
		}
	}

	if err := svc.CheckLibrary(ctx, lib.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconcile error %v, want context cancellation", err)
	}
	progress, _ := svc.ReconcileStatus(lib.ID)
	if progress.Running || progress.Finished {
		t.Fatalf("cancelled progress %+v", progress)
	}
}

func TestRemoteReconcileNoChangesDoesNotPublish(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "stable", "media/stable.mp3")
	writeRemoteFile(t, folder, "media/stable.mp3", []byte("stable"))
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if got := store.snapshotPuts.Load(); got != 0 {
		t.Fatalf("snapshot publishes %d, want 0", got)
	}
	progress, report := svc.ReconcileStatus(lib.ID)
	if !progress.Finished || progress.AddedSongs != 0 || progress.MissingEntries != 0 {
		t.Fatalf("wrong progress %+v", progress)
	}
	if report == nil || len(report.MissingPrimaryMedia) != 0 {
		t.Fatalf("wrong report %#v", report)
	}
}

func TestRemoteReconcileDuplicateAudioConverges(t *testing.T) {
	ctx := context.Background()
	svc, lib, folder, store := setupReconcileLibrary(t)
	db := openRuntimeDBForTest(t, svc, lib)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/a.mp3", fixture)
	writeRemoteFile(t, folder, "media/b.mp3", fixture)
	writeReconcileSnapshot(t, svc, lib, folder)

	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if got := store.snapshotPuts.Load(); got != 1 {
		t.Fatalf("snapshot publishes %d, want 1", got)
	}
	sum := sha256.Sum256(fixture)
	db = openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	song, err := db.GetSong(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	if song == nil || song.FilePath == nil || *song.FilePath != "media/a.mp3" {
		t.Fatalf("duplicate import did not converge on first path: %+v", song)
	}
}

func TestReconcileStemRowsKeepsCompleteLocalRowsAbsentFromRemoteListing(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, root, "stems/one/accompaniment.wav", []byte("accomp"))
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 1, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}

	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, nil, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("local stem completion was treated as a remote deletion")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("complete local stem row was deleted")
	}
}

func TestRemoteReconcilePublishesCommittedImportBeforeReturningCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc, lib, folder, store := setupReconcileLibrary(t)
	db := openRuntimeDBForTest(t, svc, lib)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/tagged-song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	writeRemoteFile(t, folder, "media/x.mp3", fixture)
	writeReconcileSnapshot(t, svc, lib, folder)
	svc.hooks.Reconcile = func(progress model.RemoteReconcileProgress) {
		if progress.Running && progress.Checked == 1 {
			cancel()
		}
	}

	if err := svc.CheckLibrary(ctx, lib.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconcile error %v, want cancellation", err)
	}
	if got := store.snapshotPuts.Load(); got != 1 {
		t.Fatalf("committed import published %d snapshots, want 1", got)
	}
	state := loadState(svc.statePath(lib.ID))
	if state.Dirty {
		t.Fatal("committed import remained dirty after its publish finished")
	}
}

func TestReconcileStemRowsKeepsUnpublishedDowngrade(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, root, "stems/one/accompaniment.wav", []byte("accomp"))
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	order := []string{"stems/one/vocals.wav", "stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"}
	uploaded := map[string]bool{"stems/one/vocals.wav": true}
	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, order, root, uploaded, nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("unpublished downgrade was replaced from a stale remote listing")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil || got == nil {
		t.Fatalf("stems %#v err %v", got, err)
	}
	if got.AccompPath != entry.AccompPath || got.DrumsPath != nil || got.BassPath != nil || got.OtherPath != nil {
		t.Fatalf("downgrade replaced by four-stem row %#v", got)
	}
}

func TestReconcileStemRowsReplacesBrokenTwoStemRowWithCompleteRemoteSet(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	order := []string{"stems/one/vocals.wav", "stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"}
	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, order, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("broken two-stem row was not replaced")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil || got == nil {
		t.Fatalf("stems %#v err %v", got, err)
	}
	if got.DrumsPath == nil || got.BassPath == nil || got.OtherPath == nil || got.AccompPath != "" {
		t.Fatalf("complete remote set not adopted %#v", got)
	}
}

func TestReconcileStemRowsKeepsExactListedAccompanimentWhenAliasSortsFirst(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.ogg", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	order := []string{
		"stems/one/accomp.ogg",
		"stems/one/accompaniment.ogg",
		"stems/one/bass.wav",
		"stems/one/drums.wav",
		"stems/one/other.wav",
		"stems/one/vocals.wav",
	}
	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, order, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("exact listed accompaniment was treated as missing")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil || got == nil {
		t.Fatalf("stems %#v err %v", got, err)
	}
	if got.AccompPath != "stems/one/accompaniment.ogg" || got.DrumsPath != nil {
		t.Fatalf("valid two-stem row was replaced %#v", got)
	}
}

func TestReconcileStemRowsReplacesTwoStemRowWhenVocalsMissing(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.ogg", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	order := []string{
		"stems/one/accompaniment.ogg",
		"stems/one/bass.flac",
		"stems/one/drums.flac",
		"stems/one/other.flac",
		"stems/one/vocals.flac",
	}
	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, order, svc.dbRootFor(lib), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("broken two-stem row with missing vocals was preserved")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil || got == nil {
		t.Fatalf("stems %#v err %v", got, err)
	}
	if got.VocalsPath != "stems/one/vocals.flac" || got.DrumsPath == nil || got.AccompPath != "" {
		t.Fatalf("complete remote set not adopted %#v", got)
	}
}

func TestReconcileStemRowsDoesNotResurrectDowngradedFourStemSet(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, root, "stems/one/accompaniment.wav", []byte("accomp"))
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	order := []string{"stems/one/vocals.wav", "stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"}
	uploaded := map[string]bool{"stems/one/vocals.wav": true, "stems/one/accompaniment.wav": true}
	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, order, root, uploaded, nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("stale optional remote objects resurrected a downgraded row")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil || got == nil || got.DrumsPath != nil || got.BassPath != nil || got.OtherPath != nil {
		t.Fatalf("wrong stem row %#v err %v", got, err)
	}
}

func TestManagedObjectExistsUsesCapturedLibrary(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	firstFolder, secondFolder := t.TempDir(), t.TempDir()
	first := registerCloud(t, svc, firstFolder)
	second := registerCloud(t, svc, secondFolder)
	roots := map[string]string{first.ID: firstFolder, second.ID: secondFolder}
	svc.factory = func(_ context.Context, lib model.RegisteredLibrary) (Store, error) {
		return NewFileStore(roots[lib.ID]), nil
	}
	writeRemoteFile(t, firstFolder, "media/one.mp3", []byte("audio"))
	exists, err := svc.ManagedObjectExists(ctx, first.ID, "media/one.mp3")
	if err != nil || !exists {
		t.Fatalf("captured library exists=%v err=%v", exists, err)
	}
	exists, err = svc.ManagedObjectExists(ctx, second.ID, "media/one.mp3")
	if err != nil || exists {
		t.Fatalf("other library exists=%v err=%v", exists, err)
	}
}

func TestQueueRemoteObjectDeletionUsesCapturedLibrary(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(t.TempDir()), nil }
	first := registerCloud(t, svc, t.TempDir())
	second := registerCloud(t, svc, t.TempDir())
	if svc.activeLibraryID() != second.ID {
		t.Fatalf("active library %q, want second", svc.activeLibraryID())
	}
	if err := svc.QueueRemoteObjectDeletion(ctx, first.ID, []string{"media/one.mp3"}); err != nil {
		t.Fatal(err)
	}
	if got := loadState(svc.statePath(first.ID)).PendingDeletes["media/one.mp3"]; !got {
		t.Fatal("captured library lacks pending deletion")
	}
	if got := loadState(svc.statePath(second.ID)).PendingDeletes["media/one.mp3"]; got {
		t.Fatal("active library received another library's deletion")
	}
}

func TestPublishProcessesQueuedDeletedSongMedia(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, svc, folder)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	writeRemoteFile(t, folder, "media/one.mp3", []byte("audio"))
	if err := svc.QueueRemoteObjectDeletion(ctx, lib.ID, []string{"media/one.mp3"}); err != nil {
		t.Fatal(err)
	}
	db := openRuntimeDBForTest(t, svc, lib)
	if err := db.DeleteSongRow(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(folder, "media", "one.mp3")); !os.IsNotExist(err) {
		t.Fatalf("deleted song media remains: %v", err)
	}
	state := loadState(svc.statePath(lib.ID))
	if len(state.PendingDeletes) != 0 {
		t.Fatalf("pending deletes remain %#v", state.PendingDeletes)
	}
}

func TestPublishProcessesPendingStemDeletes(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(folder), nil }
	lib := registerCloud(t, svc, folder)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, root, "stems/one/accompaniment.wav", []byte("accomp"))
	db := openRuntimeDBForTest(t, svc, lib)
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"} {
		writeRemoteFile(t, folder, rel, []byte("old"))
	}
	if err := svc.QueueStemObjectDeletion(ctx, "one", []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"}); err != nil {
		t.Fatal(err)
	}
	rt, err := svc.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	if rt.state.MediaUploaded == nil {
		rt.state.MediaUploaded = map[string]bool{}
	}
	for _, rel := range []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"} {
		rt.state.MediaUploaded[rel] = true
	}
	rt.mu.Unlock()
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"} {
		if _, err := os.Stat(filepath.Join(folder, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("pending remote stem %s remains: %v", rel, err)
		}
	}
	for _, rel := range []string{"stems/one/vocals.wav", "stems/one/accompaniment.wav"} {
		if _, err := os.Stat(filepath.Join(folder, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("referenced remote stem %s missing: %v", rel, err)
		}
	}
	state := loadState(svc.statePath(lib.ID))
	if len(state.PendingDeletes) != 0 {
		t.Fatalf("pending deletes remain %#v", state.PendingDeletes)
	}
	for _, rel := range []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"} {
		if state.MediaUploaded[rel] {
			t.Fatalf("deleted stem remains marked uploaded: %s", rel)
		}
	}
}

func TestPublishAttemptsRemainingPendingStemDeletesAfterFailure(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	store := deleteFailStore{Store: NewFileStore(folder), failPath: "stems/one/drums.wav"}
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return store, nil }
	lib := registerCloud(t, svc, folder)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, root, "stems/one/accompaniment.wav", []byte("accomp"))
	db := openRuntimeDBForTest(t, svc, lib)
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"} {
		writeRemoteFile(t, folder, rel, []byte("old"))
	}
	if err := svc.QueueStemObjectDeletion(ctx, "one", []string{"stems/one/drums.wav", "stems/one/bass.wav", "stems/one/other.wav"}); err != nil {
		t.Fatal(err)
	}
	if err := publish(t, svc, lib, false); err == nil {
		t.Fatal("publish succeeded despite a queued deletion failure")
	}
	if _, err := os.Stat(filepath.Join(folder, "stems/one/drums.wav")); err != nil {
		t.Fatalf("failed object missing after delete attempt: %v", err)
	}
	for _, rel := range []string{"stems/one/bass.wav", "stems/one/other.wav"} {
		if _, err := os.Stat(filepath.Join(folder, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("independent deletion %s was not attempted", rel)
		}
	}
	state := loadState(svc.statePath(lib.ID))
	if !state.PendingDeletes["stems/one/drums.wav"] || len(state.PendingDeletes) != 1 {
		t.Fatalf("remaining deletion queue %#v", state.PendingDeletes)
	}
}

func TestPublishDoesNotTreatProviderPutNotFoundAsMissingLocalMedia(t *testing.T) {
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	store := putNotFoundStore{Store: NewFileStore(folder), failPath: "media/song.mp3"}
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return store, nil }
	lib := registerCloud(t, svc, folder)
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "song", "Song")
	svc.MarkDirty(lib.ID)

	err := publish(t, svc, lib, false)
	if !errors.Is(err, ErrNotFound) || errors.Is(err, errLocalMediaNotFound) {
		t.Fatalf("publish error %v, want provider not-found", err)
	}
	state := loadState(svc.statePath(lib.ID))
	if !state.Dirty {
		t.Fatal("provider upload failure cleared dirty state")
	}
	status := state.UploadStatuses["song"]
	if status.State == model.UploadSkipped {
		t.Fatalf("provider failure was classified as skipped %#v", status)
	}
	if _, err := os.Stat(filepath.Join(folder, snapshotObject)); !os.IsNotExist(err) {
		t.Fatalf("snapshot published after media upload failure: %v", err)
	}
}

func TestReconcileStemRowsDeletesUploadedRowsAbsentFromRemoteListing(t *testing.T) {
	ctx := context.Background()
	svc, lib, _, _ := setupReconcileLibrary(t)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	root := svc.dbRootFor(lib)
	writeRemoteFile(t, root, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, root, "stems/one/accompaniment.wav", []byte("accomp"))
	db := openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	entry := cache.StemCacheEntry{SongHash: "one", VocalsPath: "stems/one/vocals.wav", AccompPath: "stems/one/accompaniment.wav", SeparatedAt: 1, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, entry); err != nil {
		t.Fatal(err)
	}
	uploaded := map[string]bool{"stems/one/vocals.wav": true, "stems/one/accompaniment.wav": true}
	changed, err := reconcileStemRows(ctx, db, []model.Song{{Hash: "one"}}, nil, root, uploaded, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("uploaded remote-deleted stem row was preserved")
	}
	got, err := db.GetStems(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("uploaded remote-deleted stem row remains %#v", got)
	}
}

func TestConditionalStemWritesDoNotOverwriteConcurrentRows(t *testing.T) {
	ctx := context.Background()
	db, err := cache.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	filePath := "media/concurrent.mp3"
	if err := db.UpsertSong(ctx, &model.Song{Hash: "concurrent", FilePath: &filePath, ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal}); err != nil {
		t.Fatal(err)
	}
	current := cache.StemCacheEntry{SongHash: "concurrent", VocalsPath: "stems/concurrent/new-vocals.wav", AccompPath: "stems/concurrent/new-accomp.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}
	if err := db.UpsertStems(ctx, current); err != nil {
		t.Fatal(err)
	}
	stale := cache.StemCacheEntry{SongHash: "concurrent", VocalsPath: "stems/concurrent/old-vocals.wav", AccompPath: "stems/concurrent/old-accomp.wav", SeparatedAt: 1, ModelVariant: string(model.ModelVariantHtdemucs)}
	upserted, err := upsertStemIfUnchanged(ctx, db, stale, nil)
	if err != nil {
		t.Fatal(err)
	}
	if upserted {
		t.Fatal("stale insert-only snapshot replaced a concurrent stem row")
	}
	got, err := db.GetStems(ctx, "concurrent")
	if err != nil {
		t.Fatal(err)
	}
	if !sameStemEntry(got, &current) {
		t.Fatalf("concurrent row changed to %#v", got)
	}

	deleteSnapshot := current
	newer := current
	newer.VocalsPath = "stems/concurrent/newer-vocals.wav"
	if err := db.UpsertStems(ctx, newer); err != nil {
		t.Fatal(err)
	}
	deleted, err := deleteStemIfUnchanged(ctx, db, "concurrent", &deleteSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if deleted {
		t.Fatal("stale snapshot deleted a concurrent stem row")
	}
	got, err = db.GetStems(ctx, "concurrent")
	if err != nil {
		t.Fatal(err)
	}
	if !sameStemEntry(got, &newer) {
		t.Fatalf("concurrent row changed after stale delete to %#v", got)
	}
}

func TestReconcileStemRowsBatchesMutationsAndZeroChangeDoesNoWrites(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := cache.Open(filepath.Join(root, cache.LibraryDatabaseFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const (
		upsertCount = 300
		deleteCount = 207
		totalCount  = upsertCount + deleteCount
	)
	songs := make([]model.Song, 0, totalCount)
	order := make([]string, 0, upsertCount*2)
	uploaded := make(map[string]bool, deleteCount*2)

	for i := 0; i < totalCount; i++ {
		hash := fmt.Sprintf("song-%04d", i)
		filePath := fmt.Sprintf("media/%s.mp3", hash)
		songs = append(songs, model.Song{Hash: hash, FilePath: &filePath})
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &filePath, ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal}); err != nil {
			t.Fatal(err)
		}
		vocals := fmt.Sprintf("stems/%s/vocals.wav", hash)
		accomp := fmt.Sprintf("stems/%s/accomp.wav", hash)
		if i < upsertCount {
			order = append(order, vocals, accomp)
		} else {
			if err := db.UpsertStems(ctx, cache.StemCacheEntry{
				SongHash:     hash,
				VocalsPath:   vocals,
				AccompPath:   accomp,
				SeparatedAt:  1,
				ModelVariant: string(model.ModelVariantHtdemucs),
			}); err != nil {
				t.Fatal(err)
			}
			uploaded[vocals] = true
			uploaded[accomp] = true
		}
	}

	mutationCalls := 0
	changed, err := reconcileStemRows(ctx, db, songs, order, root, uploaded, func() { mutationCalls++ })
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected changed stem rows")
	}
	wantBatches := (totalCount + stemReconcileBatchSize - 1) / stemReconcileBatchSize
	if mutationCalls != wantBatches {
		t.Fatalf("mutation callback invoked %d times, want %d batched commits", mutationCalls, wantBatches)
	}

	rows, err := db.ListStems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != upsertCount {
		t.Fatalf("got %d stem rows after reconcile, want %d", len(rows), upsertCount)
	}
	for i := 0; i < totalCount; i++ {
		hash := fmt.Sprintf("song-%04d", i)
		got, err := db.GetStems(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if i < upsertCount && got == nil {
			t.Fatalf("expected upserted stem row for %s", hash)
		}
		if i >= upsertCount && got != nil {
			t.Fatalf("expected deleted stem row for %s, got %#v", hash, got)
		}
	}

	// Second pass with identical state must perform zero writes and zero mutation callbacks.
	changed, err = reconcileStemRows(ctx, db, songs, order, root, uploaded, func() {
		t.Fatal("unexpected mutation callback on zero-change reconcile")
	})
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("expected changed=false on zero-change reconcile")
	}
}

func TestReconcileStemRowsBatchSkipsMutationWhenAllRowsConcurrentlyModified(t *testing.T) {
	ctx := context.Background()
	db, err := cache.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	filePath := "media/race.mp3"
	if err := db.UpsertSong(ctx, &model.Song{Hash: "race", FilePath: &filePath, ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal}); err != nil {
		t.Fatal(err)
	}
	current := cache.StemCacheEntry{
		SongHash:     "race",
		VocalsPath:   "stems/race/new-vocals.wav",
		AccompPath:   "stems/race/new-accomp.wav",
		SeparatedAt:  2,
		ModelVariant: string(model.ModelVariantHtdemucs),
	}
	if err := db.UpsertStems(ctx, current); err != nil {
		t.Fatal(err)
	}
	staleDesired := cache.StemCacheEntry{
		SongHash:     "race",
		VocalsPath:   "stems/race/old-vocals.wav",
		AccompPath:   "stems/race/old-accomp.wav",
		SeparatedAt:  1,
		ModelVariant: string(model.ModelVariantHtdemucs),
	}
	batchChanged, err := applyStemReconcileBatch(ctx, db, []stemReconcileOp{
		{hash: "race", desired: &staleDesired, snapshot: nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	if batchChanged {
		t.Fatal("expected batchChanged=false when all rows were skipped by concurrency guard")
	}
	got, err := db.GetStems(ctx, "race")
	if err != nil {
		t.Fatal(err)
	}
	if !sameStemEntry(got, &current) {
		t.Fatalf("concurrent row overwritten: got %#v, want %#v", got, current)
	}
}

func TestMarkRuntimeLocalMutationCoalescesStateJournalWrites(t *testing.T) {
	svc := testService(t, t.TempDir())
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "coalesce-lib"}
	rt := &libraryRuntime{
		library: lib,
		state: libraryState{
			PublishedRev:  "rev-1",
			MediaUploaded: map[string]bool{"media/a.mp3": true},
			ObjectIDs:     map[string]string{"media/a.mp3": "obj-a"},
		},
	}

	// First transition Dirty: false -> true must write the state journal synchronously.
	svc.markRuntimeLocalMutation(rt)
	if !rt.state.Dirty || rt.state.MutationSeq != 1 {
		t.Fatalf("after first mutation: dirty=%v seq=%d, want true/1", rt.state.Dirty, rt.state.MutationSeq)
	}
	persisted := loadState(svc.statePath(lib.ID))
	if !persisted.Dirty || persisted.MutationSeq != 1 {
		t.Fatalf("persisted after first mutation: dirty=%v seq=%d, want true/1", persisted.Dirty, persisted.MutationSeq)
	}

	// Subsequent mutations while Dirty is already true and stateJournalDirty is false
	// must increment MutationSeq without rewriting the state journal.
	for i := 0; i < 99; i++ {
		svc.markRuntimeLocalMutation(rt)
	}
	if !rt.state.Dirty || rt.state.MutationSeq != 100 {
		t.Fatalf("after 100 mutations: dirty=%v seq=%d, want true/100", rt.state.Dirty, rt.state.MutationSeq)
	}
	persisted = loadState(svc.statePath(lib.ID))
	if !persisted.Dirty || persisted.MutationSeq != 1 {
		t.Fatalf("expected coalesced journal write (disk seq=1), got dirty=%v seq=%d", persisted.Dirty, persisted.MutationSeq)
	}

	// If stateJournalDirty is true (e.g. deferred progress write), markRuntimeLocalMutation
	// must flush synchronously and clear stateJournalDirty.
	rt.mu.Lock()
	rt.stateJournalDirty = true
	rt.mu.Unlock()
	svc.markRuntimeLocalMutation(rt)
	if rt.state.MutationSeq != 101 || rt.stateJournalDirty {
		t.Fatalf("after dirty flush: seq=%d journalDirty=%v, want 101/false", rt.state.MutationSeq, rt.stateJournalDirty)
	}
	persisted = loadState(svc.statePath(lib.ID))
	if !persisted.Dirty || persisted.MutationSeq != 101 {
		t.Fatalf("persisted after dirty flush: dirty=%v seq=%d, want true/101", persisted.Dirty, persisted.MutationSeq)
	}
}

func TestReconcileRuntimePersistsDirtyJournalOnError(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	svc := testService(t, t.TempDir())
	store := putNotFoundStore{Store: NewFileStore(folder), failPath: snapshotObject}
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return store, nil }
	lib := registerCloud(t, svc, folder)
	seedReconcileSong(t, svc, lib, "one", "media/one.mp3")
	writeRemoteFile(t, folder, "media/one.mp3", []byte("audio"))
	writeRemoteFile(t, folder, "stems/one/vocals.wav", []byte("vocals"))
	writeRemoteFile(t, folder, "stems/one/accompaniment.wav", []byte("accomp"))

	rt, err := svc.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	// Mark stateJournalDirty to verify error return flushes the journal with Dirty=true.
	rt.mu.Lock()
	rt.state.Dirty = false
	rt.stateJournalDirty = false
	rt.mu.Unlock()

	err = svc.reconcileRuntime(ctx, rt)
	if err == nil {
		t.Fatal("expected reconcileRuntime to fail when snapshot Put fails")
	}
	persisted := loadState(svc.statePath(lib.ID))
	if !persisted.Dirty {
		t.Fatalf("expected Dirty=true on disk after failed reconcile publish, got %+v", persisted)
	}
}
