package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func newTestMediaCache(t *testing.T, limit uint64) (*ControlDB, *MediaCache) {
	t.Helper()
	control, err := OpenControlDB(filepath.Join(t.TempDir(), ControlDBFilename))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.Close() })
	cache := NewMediaCache(filepath.Join(t.TempDir(), "cache"), control, limit)
	return control, cache
}

func cacheObject(t *testing.T, provider StorageProvider, path string, data []byte) ObjectMeta {
	t.Helper()
	meta, err := provider.PutImmutable(context.Background(), path, data)
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

func TestMediaCacheRangeReadsHitsAndLRUEviction(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	metaA := cacheObject(t, provider, "media/a.bin", bytes.Repeat([]byte("a"), 10))
	metaB := cacheObject(t, provider, "media/b.bin", bytes.Repeat([]byte("b"), 10))
	metaC := cacheObject(t, provider, "media/c.bin", bytes.Repeat([]byte("c"), 10))
	_, cache := newTestMediaCache(t, 20)

	read := func(path string, meta ObjectMeta, offset, length uint64) []byte {
		t.Helper()
		data, err := cache.Read(ctx, provider, "lib", path, meta.Revision, meta.Size, offset, length)
		if err != nil {
			t.Fatalf("cache read %s: %v", path, err)
		}
		return data
	}
	if got := read("media/a.bin", metaA, 2, 5); string(got) != "aaaaa" {
		t.Fatalf("range bytes = %q", got)
	}
	time.Sleep(2 * time.Millisecond)
	if got := read("media/b.bin", metaB, 0, 10); string(got) != "bbbbbbbbbb" {
		t.Fatalf("b bytes = %q", got)
	}
	if err := cache.Pin(ctx, "lib", "song-b", "media/b.bin"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	_ = read("media/c.bin", metaC, 0, 10)

	entries, err := cache.control.ListCacheEntries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]bool{}
	for _, entry := range entries {
		present[entry.RelativePath] = true
	}
	if present["media/a.bin"] {
		t.Fatalf("least-recently-used unpinned entry was not evicted: %+v", entries)
	}
	if !present["media/b.bin"] || !present["media/c.bin"] {
		t.Fatalf("pinned/recent entries missing after eviction: %+v", entries)
	}
	stats, err := cache.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.UsedBytes != 20 || stats.LimitBytes != 20 {
		t.Fatalf("cache stats after eviction = %+v", stats)
	}

	// Once a range is durable in the sparse cache it remains usable even when
	// the remote object disappears.
	if err := provider.Delete(ctx, "media/b.bin"); err != nil {
		t.Fatal(err)
	}
	if got := read("media/b.bin", metaB, 0, 10); string(got) != "bbbbbbbbbb" {
		t.Fatalf("offline cached bytes = %q", got)
	}
}

func TestRangeReaderSeekReadAtAndEOF(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	meta := cacheObject(t, provider, "media/audio.bin", []byte("0123456789abcdef"))
	_, cache := newTestMediaCache(t, 1024)
	reader := NewRangeReader(ctx, cache, provider, "lib", "media/audio.bin", meta.Revision, meta.Size)
	buf := make([]byte, 4)
	if n, err := reader.ReadAt(buf, 4); err != nil || n != 4 || string(buf) != "4567" {
		t.Fatalf("ReadAt n=%d err=%v buf=%q", n, err, buf)
	}
	if pos, err := reader.Seek(14, io.SeekStart); err != nil || pos != 14 {
		t.Fatalf("seek pos=%d err=%v", pos, err)
	}
	buf = make([]byte, 8)
	n, err := reader.Read(buf)
	if n != 2 || !errors.Is(err, io.EOF) || string(buf[:n]) != "ef" {
		t.Fatalf("EOF read n=%d err=%v buf=%q", n, err, buf[:n])
	}
	if pos, err := reader.Seek(-2, io.SeekEnd); err != nil || pos != 14 {
		t.Fatalf("seek-end pos=%d err=%v", pos, err)
	}
}

func TestMediaCacheReconcileRemovesCorruptRowsAndOrphanFiles(t *testing.T) {
	ctx := context.Background()
	control, cache := newTestMediaCache(t, 1024)
	provider := NewMemoryProvider()
	meta := cacheObject(t, provider, "media/a.bin", []byte("1234"))
	if _, err := cache.Read(ctx, provider, "lib", "media/a.bin", meta.Revision, meta.Size, 0, 4); err != nil {
		t.Fatal(err)
	}
	key := CacheKey("lib", "media/a.bin", meta.Revision, meta.Size)
	entry, exists, err := control.GetCacheEntry(ctx, key)
	if err != nil || !exists {
		t.Fatalf("cache entry exists=%v err=%v", exists, err)
	}
	if err := os.Truncate(entry.DataPath, 2); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(cache.dir, "orphan.cache")
	if err := os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cache.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := control.GetCacheEntry(ctx, key); err != nil || exists {
		t.Fatalf("corrupt entry survived reconcile exists=%v err=%v", exists, err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan cache file survived reconcile: %v", err)
	}
}

func TestStartupRecoveryCompletesCommittedCASAndRequeuesInterruptedOperation(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	root := testWorkingRoot(t)
	insertTestSong(t, filepath.Join(root, "openkara.db"), "song-a", "Published", "Artist")
	publishForTest(t, provider, root, "op-crash", 0, "", nil, ConflictPolicy{})

	control, err := OpenControlDB(filepath.Join(t.TempDir(), ControlDBFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	payload := OperationPayload{WholeRepository: true}
	encoded, err := payload.JSON()
	if err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	if err := control.CreateOperation(ctx, OperationRow{
		OperationID: "op-crash", LibraryID: "lib", Kind: model.RemoteOperationPublish,
		State: model.RemoteOperationCommitting, ExpectedGeneration: &zero, PayloadJSON: encoded,
	}); err != nil {
		t.Fatal(err)
	}
	if err := control.CreateOperation(ctx, OperationRow{
		OperationID: "op-interrupted", LibraryID: "lib", Kind: model.RemoteOperationPull,
		State: model.RemoteOperationRunning, PayloadJSON: `{}`,
	}); err != nil {
		t.Fatal(err)
	}
	completed := false
	hooks := RecoveryHooks{
		ProviderForOperation: func(context.Context, OperationRow) (StorageProvider, error) { return provider, nil },
		CompletePublication: func(_ context.Context, operation OperationRow, snapshot CommittedSnapshot) error {
			if operation.OperationID != "op-crash" || snapshot.Generation != 1 {
				t.Fatalf("completion operation/snapshot = %s/%+v", operation.OperationID, snapshot)
			}
			operation.State = model.RemoteOperationCompleted
			completed = true
			return control.UpdateOperation(context.Background(), operation)
		},
	}
	if err := ReconcileStartupOperations(ctx, control, hooks); err != nil {
		t.Fatal(err)
	}
	if !completed {
		t.Fatal("committed operation was not completed from manifest evidence")
	}
	committed, _, err := control.GetOperation(ctx, "op-crash")
	if err != nil {
		t.Fatal(err)
	}
	if committed.State != model.RemoteOperationCompleted {
		t.Fatalf("committed state = %s", committed.State)
	}
	interrupted, _, err := control.GetOperation(ctx, "op-interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if interrupted.State != model.RemoteOperationPending {
		t.Fatalf("interrupted operation state = %s", interrupted.State)
	}

	resumed := make([]string, 0)
	if err := ResumePendingOperations(ctx, control, func(_ context.Context, operation OperationRow) error {
		resumed = append(resumed, operation.OperationID)
		operation.State = model.RemoteOperationCompleted
		return control.UpdateOperation(context.Background(), operation)
	}); err != nil {
		t.Fatal(err)
	}
	if len(resumed) != 1 || resumed[0] != "op-interrupted" {
		t.Fatalf("resumed operations = %v", resumed)
	}
}

func TestMediaCachePinBeforeFirstReadSurvivesEviction(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	metaA := cacheObject(t, provider, "media/pinned.bin", bytes.Repeat([]byte("p"), 10))
	metaB := cacheObject(t, provider, "media/other.bin", bytes.Repeat([]byte("o"), 10))
	_, cache := newTestMediaCache(t, 15)
	if err := cache.Pin(ctx, "lib", "song", "media/pinned.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Read(ctx, provider, "lib", "media/pinned.bin", metaA.Revision, metaA.Size, 0, metaA.Size); err != nil {
		t.Fatal(err)
	}
	if err := cache.Pin(ctx, "lib", "song", "media/pinned.bin"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := cache.Read(ctx, provider, "lib", "media/other.bin", metaB.Revision, metaB.Size, 0, metaB.Size); err != nil {
		t.Fatal(err)
	}
	entries, err := cache.control.ListCacheEntries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.RelativePath == "media/pinned.bin" && entry.PinnedCount != 1 {
			t.Fatalf("pinned count = %d after duplicate pin", entry.PinnedCount)
		}
		if entry.RelativePath == "media/other.bin" {
			t.Fatalf("unpinned entry evicted before pinned entry: %+v", entries)
		}
	}
}
