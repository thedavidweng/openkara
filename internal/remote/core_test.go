package remote

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"

	_ "modernc.org/sqlite"
)

func testWorkingRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "library")
	if err := initializeRemoteLibraryRoot(root); err != nil {
		t.Fatalf("initialize remote working root: %v", err)
	}
	return root
}

func execSQL(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("execute %q: %v", statement, err)
		}
	}
}

func insertTestSong(t *testing.T, database, hash, title, artist string) {
	t.Helper()
	mediaPath := filepath.Join(filepath.Dir(database), "media", hash+".mp3")
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, []byte("audio-"+hash), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO songs(hash,file_path,title,artist,album,duration_ms,imported_at,original_ext,audio_source_kind,instrumental)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, hash, "media/"+hash+".mp3", title, artist, "album", 1000, 1, ".mp3", "original", 0)
	if err != nil {
		t.Fatalf("insert song %s: %v", hash, err)
	}
}

func updateTestSongTitle(t *testing.T, database, hash, title string) {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE songs SET title=? WHERE hash=?`, title, hash); err != nil {
		t.Fatalf("update song title: %v", err)
	}
}

func queryTestSongTitle(t *testing.T, database, hash string) string {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var title sql.NullString
	if err := db.QueryRow(`SELECT title FROM songs WHERE hash=?`, hash).Scan(&title); err != nil {
		t.Fatalf("query song title: %v", err)
	}
	return title.String
}

func countTestSongs(t *testing.T, database string) int {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM songs`).Scan(&count); err != nil {
		t.Fatalf("count songs: %v", err)
	}
	return count
}

func copyDirectory(t *testing.T, source, destination string) {
	t.Helper()
	if err := filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	}); err != nil {
		t.Fatalf("copy %s to %s: %v", source, destination, err)
	}
}

func publishForTest(t *testing.T, provider StorageProvider, root, operationID string, expectedGeneration int64, expectedBaseSHA string, songIDs []string, policy ConflictPolicy) PublishOutcome {
	t.Helper()
	return publishForTestRepository(t, provider, root, operationID, "repository-test", expectedGeneration, expectedBaseSHA, songIDs, policy)
}

func publishForTestRepository(t *testing.T, provider StorageProvider, root, operationID, repositoryID string, expectedGeneration int64, expectedBaseSHA string, songIDs []string, policy ConflictPolicy) PublishOutcome {
	t.Helper()
	outcome, err := PublishChanges(context.Background(), provider, root, filepath.Join(root, "openkara.db"), PublishRequest{
		RepositoryID:       repositoryID,
		WriterID:           "writer-test",
		OperationID:        operationID,
		ExpectedGeneration: expectedGeneration,
		ExpectedBaseSHA256: stringPointerOrNil(expectedBaseSHA),
		Changes:            ChangeSet{SongIDs: songIDs},
		ConflictPolicy:     policy,
	}, nil)
	if err != nil {
		t.Fatalf("publish %s: %v", operationID, err)
	}
	return outcome
}

func downloadManifestDatabase(t *testing.T, provider StorageProvider) (string, model.RemoteManifest) {
	t.Helper()
	probe, err := readManifest(context.Background(), provider)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if probe.Manifest == nil {
		t.Fatal("manifest is absent")
	}
	data, _, err := provider.Get(context.Background(), probe.Manifest.DatabasePath)
	if err != nil {
		t.Fatalf("download manifest database: %v", err)
	}
	path := filepath.Join(t.TempDir(), "remote.sqlite")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, *probe.Manifest
}

func TestMemoryProviderConformance(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	if err := provider.EnsureDir(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.PutImmutable(ctx, "media/a.bin", []byte("abcdef")); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.PutImmutable(ctx, "media/a.bin", []byte("changed")); !errors.Is(err, ErrConflict) {
		t.Fatalf("immutable overwrite error = %v, want ErrConflict", err)
	}
	data, meta, err := provider.GetRange(ctx, "media/a.bin", 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "cde" || meta.Size != 6 || meta.Revision == "" {
		t.Fatalf("range data=%q meta=%+v", data, meta)
	}
	if _, err := provider.PutCAS(ctx, "manifest", []byte("one"), nil); err != nil {
		t.Fatal(err)
	}
	_, oneMeta, err := provider.Get(ctx, "manifest")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.PutCAS(ctx, "manifest", []byte("bad"), &oneMeta.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.PutCAS(ctx, "manifest", []byte("bad"), stringPointerOrNil("wrong")); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale CAS error = %v, want ErrConflict", err)
	}
	if err := provider.Delete(ctx, "media/a.bin"); err != nil {
		t.Fatal(err)
	}
	if err := provider.TestConnection(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.PutImmutable(ctx, "../escape", []byte("x")); err == nil {
		t.Fatal("path traversal was accepted")
	}
}

func TestPublishInitialCreatesImmutableSnapshotManifestAndBase(t *testing.T) {
	root := testWorkingRoot(t)
	database := filepath.Join(root, "openkara.db")
	insertTestSong(t, database, "song-a", "Base", "Artist")
	if err := os.WriteFile(filepath.Join(root, "media", "song-a.mp3"), []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	provider := NewMemoryProvider()
	outcome := publishForTest(t, provider, root, "op-initial", 0, "", []string{"song-a"}, ConflictPolicy{})
	if outcome.Kind != PublishCommitted {
		t.Fatalf("publish kind = %v", outcome.Kind)
	}
	if outcome.Snapshot == nil || outcome.Snapshot.Generation != 1 {
		t.Fatalf("snapshot = %+v", outcome.Snapshot)
	}
	if _, err := os.Stat(filepath.Join(root, ".openkara", "base", "1.sqlite")); err != nil {
		t.Fatalf("generation-1 base was not retained: %v", err)
	}
	remoteDB, manifest := downloadManifestDatabase(t, provider)
	if manifest.OperationID != "op-initial" || manifest.Generation != 1 {
		t.Fatalf("manifest identity = %+v", manifest)
	}
	if got := queryTestSongTitle(t, remoteDB, "song-a"); got != "Base" {
		t.Fatalf("remote title = %q", got)
	}
	db, err := sql.Open("sqlite", remoteDB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var outboxRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM remote_publish_outbox`).Scan(&outboxRows); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxRows != 0 {
		t.Fatalf("machine-local outbox rows leaked into immutable snapshot")
	}

}

func TestPublishRebaseMergesNonOverlappingSongGroups(t *testing.T) {
	provider := NewMemoryProvider()
	seed := testWorkingRoot(t)
	seedDB := filepath.Join(seed, "openkara.db")
	insertTestSong(t, seedDB, "song-a", "A base", "Artist")
	insertTestSong(t, seedDB, "song-b", "B base", "Artist")
	first := publishForTest(t, provider, seed, "op-seed", 0, "", []string{"song-a", "song-b"}, ConflictPolicy{})
	baseSHA := first.Snapshot.DatabaseSHA256

	rootA := filepath.Join(t.TempDir(), "a")
	rootB := filepath.Join(t.TempDir(), "b")
	copyDirectory(t, seed, rootA)
	copyDirectory(t, seed, rootB)
	dbA := filepath.Join(rootA, "openkara.db")
	dbB := filepath.Join(rootB, "openkara.db")
	updateTestSongTitle(t, dbA, "song-a", "A local")
	updateTestSongTitle(t, dbB, "song-b", "B remote")

	remotePublish := publishForTest(t, provider, rootB, "op-remote", 1, baseSHA, []string{"song-b"}, ConflictPolicy{})
	if remotePublish.Snapshot.Generation != 2 {
		t.Fatalf("remote generation = %d", remotePublish.Snapshot.Generation)
	}
	localPublish := publishForTest(t, provider, rootA, "op-local", 1, baseSHA, []string{"song-a"}, ConflictPolicy{})
	if localPublish.Kind != PublishCommitted || localPublish.Snapshot.Generation != 3 {
		t.Fatalf("local publish outcome = %+v", localPublish)
	}
	remoteDB, _ := downloadManifestDatabase(t, provider)
	if got := queryTestSongTitle(t, remoteDB, "song-a"); got != "A local" {
		t.Fatalf("merged local title = %q", got)
	}
	if got := queryTestSongTitle(t, remoteDB, "song-b"); got != "B remote" {
		t.Fatalf("merged remote title = %q", got)
	}
	if got := countTestSongs(t, dbA); got != 2 {
		t.Fatalf("working copy not replaced with merged snapshot, songs=%d", got)
	}
	if got := queryTestSongTitle(t, dbA, "song-b"); got != "B remote" {
		t.Fatalf("working copy reverted remote change: %q", got)
	}
}

func TestPublishConflictAndKeepLocalApproval(t *testing.T) {
	provider := NewMemoryProvider()
	seed := testWorkingRoot(t)
	seedDB := filepath.Join(seed, "openkara.db")
	insertTestSong(t, seedDB, "song-a", "A base", "Artist")
	insertTestSong(t, seedDB, "song-b", "B base", "Artist")
	first := publishForTest(t, provider, seed, "op-seed", 0, "", nil, ConflictPolicy{})
	baseSHA := first.Snapshot.DatabaseSHA256

	rootA := filepath.Join(t.TempDir(), "a")
	rootB := filepath.Join(t.TempDir(), "b")
	copyDirectory(t, seed, rootA)
	copyDirectory(t, seed, rootB)
	dbA := filepath.Join(rootA, "openkara.db")
	dbB := filepath.Join(rootB, "openkara.db")
	updateTestSongTitle(t, dbA, "song-a", "A local")
	updateTestSongTitle(t, dbB, "song-a", "A remote")
	updateTestSongTitle(t, dbB, "song-b", "B remote")
	publishForTest(t, provider, rootB, "op-remote", 1, baseSHA, []string{"song-a", "song-b"}, ConflictPolicy{})

	conflicted := publishForTest(t, provider, rootA, "op-conflict", 1, baseSHA, []string{"song-a"}, ConflictPolicy{})
	if conflicted.Kind != PublishConflicted {
		t.Fatalf("publish kind = %v, want conflict", conflicted.Kind)
	}
	if conflicted.Conflict == nil || len(conflicted.Conflict.Songs) != 1 || conflicted.Conflict.Songs[0].SongID != "song-a" {
		t.Fatalf("conflict detail = %+v", conflicted.Conflict)
	}
	if conflicted.Conflict.RemoteGeneration != 2 {
		t.Fatalf("conflict generation = %d", conflicted.Conflict.RemoteGeneration)
	}

	approved := publishForTest(t, provider, rootA, "op-approved", 1, baseSHA, []string{"song-a"}, ConflictPolicy{
		KeepLocal: &ApprovedConflict{RemoteGeneration: 2, SongIDs: []string{"song-a"}},
	})
	if approved.Kind != PublishCommitted || approved.Snapshot.Generation != 3 {
		t.Fatalf("approved publish = %+v", approved)
	}
	remoteDB, _ := downloadManifestDatabase(t, provider)
	if got := queryTestSongTitle(t, remoteDB, "song-a"); got != "A local" {
		t.Fatalf("keep-local winner = %q", got)
	}
	if got := queryTestSongTitle(t, remoteDB, "song-b"); got != "B remote" {
		t.Fatalf("non-conflicting remote winner = %q", got)
	}
}

func TestAlreadyCommittedOperationIsIdempotent(t *testing.T) {
	provider := NewMemoryProvider()
	root := testWorkingRoot(t)
	database := filepath.Join(root, "openkara.db")
	insertTestSong(t, database, "song-a", "Base", "Artist")
	first := publishForTest(t, provider, root, "op-replayed", 0, "", nil, ConflictPolicy{})
	second := publishForTest(t, provider, root, "op-replayed", 0, "", nil, ConflictPolicy{})
	if second.Kind != PublishAlreadyCommitted {
		t.Fatalf("second publish kind = %v", second.Kind)
	}
	if second.Snapshot == nil || second.Snapshot.Generation != first.Snapshot.Generation {
		t.Fatalf("idempotent snapshots differ: %+v vs %+v", first.Snapshot, second.Snapshot)
	}
	probe, err := readManifest(context.Background(), provider)
	if err != nil {
		t.Fatal(err)
	}
	if probe.Manifest.Generation != 1 {
		t.Fatalf("idempotent replay advanced generation to %d", probe.Manifest.Generation)
	}
}

func TestPullRemoteSnapshotInstallsAtomicallyAndRetainsBase(t *testing.T) {
	provider := NewMemoryProvider()
	source := testWorkingRoot(t)
	sourceDB := filepath.Join(source, "openkara.db")
	insertTestSong(t, sourceDB, "song-a", "Published", "Artist")
	publishForTest(t, provider, source, "op-source", 0, "", nil, ConflictPolicy{})

	destinationRoot := testWorkingRoot(t)
	destinationDB := filepath.Join(destinationRoot, "openkara.db")
	insertTestSong(t, destinationDB, "local-only", "Local", "Artist")
	result, err := PullRemoteSnapshot(context.Background(), provider, destinationRoot, destinationDB)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if !result.Changed || result.Generation != 1 || result.DatabaseSHA256 == "" {
		t.Fatalf("pull result = %+v", result)
	}
	if got := queryTestSongTitle(t, destinationDB, "song-a"); got != "Published" {
		t.Fatalf("installed title = %q", got)
	}
	if _, err := os.Stat(filepath.Join(destinationRoot, ".openkara", "base", "1.sqlite")); err != nil {
		t.Fatalf("pulled base not retained: %v", err)
	}
	db, err := sql.Open("sqlite", destinationDB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM songs WHERE hash='local-only'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("pull did not replace the working copy atomically")
	}
}

func TestMissingVerifiedBaseDegradesToWholeRepositoryConflict(t *testing.T) {
	provider := NewMemoryProvider()
	seed := testWorkingRoot(t)
	seedDB := filepath.Join(seed, "openkara.db")
	insertTestSong(t, seedDB, "song-a", "A base", "Artist")
	first := publishForTest(t, provider, seed, "op-seed", 0, "", nil, ConflictPolicy{})
	baseSHA := first.Snapshot.DatabaseSHA256

	rootA := filepath.Join(t.TempDir(), "a")
	rootB := filepath.Join(t.TempDir(), "b")
	copyDirectory(t, seed, rootA)
	copyDirectory(t, seed, rootB)
	dbA := filepath.Join(rootA, "openkara.db")
	dbB := filepath.Join(rootB, "openkara.db")
	updateTestSongTitle(t, dbA, "song-a", "A local")
	updateTestSongTitle(t, dbB, "song-a", "A remote")
	publishForTest(t, provider, rootB, "op-remote", 1, baseSHA, []string{"song-a"}, ConflictPolicy{})

	if err := os.Remove(filepath.Join(rootA, ".openkara", "base", "1.sqlite")); err != nil {
		t.Fatal(err)
	}
	outcome := publishForTest(t, provider, rootA, "op-no-base", 1, baseSHA, []string{"song-a"}, ConflictPolicy{})
	if outcome.Kind != PublishConflicted {
		t.Fatalf("publish kind = %v, want conflict", outcome.Kind)
	}
	if outcome.Conflict == nil || !outcome.Conflict.WholeRepository {
		t.Fatalf("missing base proof did not degrade to whole-repository conflict: %+v", outcome.Conflict)
	}
}

func copyFileForTest(t *testing.T, source, destination string) {
	t.Helper()
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestControlDBDurableOperationAndCacheCatalog(t *testing.T) {
	control, err := OpenControlDB(filepath.Join(t.TempDir(), ControlDBFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	ctx := context.Background()
	if err := control.CreateOperation(ctx, OperationRow{
		OperationID: "op", LibraryID: "lib", Kind: model.RemoteOperationPublish, State: model.RemoteOperationPending, PayloadJSON: `{"song_ids":["a"],"whole_repository":false}`,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := control.ListRecoverableOperations(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("recoverable rows=%d err=%v", len(rows), err)
	}
	rows[0].State = model.RemoteOperationRunning
	rows[0].AttemptCount = 1
	if err := control.UpdateOperation(ctx, rows[0]); err != nil {
		t.Fatal(err)
	}
	got, exists, err := control.GetOperation(ctx, "op")
	if err != nil || !exists {
		t.Fatalf("operation exists=%v err=%v", exists, err)
	}
	if got.AttemptCount != 1 || got.State != model.RemoteOperationRunning {
		t.Fatalf("update did not journal attempt fields: %+v", got)
	}
	key := CacheKey("lib", "media/a", "rev", 4)
	if err := control.UpsertCacheEntry(ctx, CacheEntryRow{CacheKey: key, LibraryID: "lib", RelativePath: "media/a", ExpectedSize: 4, DownloadedRangesJSON: "[[0,4]]", Complete: true, DataPath: filepath.Join(t.TempDir(), "a.cache")}); err != nil {
		t.Fatal(err)
	}
	entries, err := control.ListCacheEntries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !entries[0].Complete || entries[0].ExpectedSize != 4 {
		t.Fatalf("cache entries = %+v", entries)
	}
}
