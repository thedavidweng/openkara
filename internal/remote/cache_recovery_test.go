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
)

func newTestMediaCache(t *testing.T, limit uint64) *MediaCache {
	t.Helper()
	return NewMediaCache(filepath.Join(t.TempDir(), "cache"), limit)
}

func cacheObject(t *testing.T, provider StorageProvider, path string, data []byte) ObjectMeta {
	t.Helper()
	meta, err := provider.PutImmutable(context.Background(), path, data)
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

func cachedPaths(cache *MediaCache) map[string]bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	out := map[string]bool{}
	for _, entry := range cache.index.Entries {
		out[entry.RelativePath] = true
	}
	return out
}

func TestMediaCacheRangeReadsHitsAndLRUEviction(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	metaA := cacheObject(t, provider, "media/a.bin", bytes.Repeat([]byte("a"), 10))
	metaB := cacheObject(t, provider, "media/b.bin", bytes.Repeat([]byte("b"), 10))
	metaC := cacheObject(t, provider, "media/c.bin", bytes.Repeat([]byte("c"), 10))
	cache := newTestMediaCache(t, 20)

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
	if err := cache.Pin(ctx, "lib", "media/b.bin"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	_ = read("media/c.bin", metaC, 0, 10)

	present := cachedPaths(cache)
	if present["media/a.bin"] {
		t.Fatalf("least-recently-used unpinned entry was not evicted: %v", present)
	}
	if !present["media/b.bin"] || !present["media/c.bin"] {
		t.Fatalf("pinned/recent entries missing after eviction: %v", present)
	}
	stats, err := cache.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.UsedBytes != 20 || stats.LimitBytes != 20 || stats.PinnedCount != 1 {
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
	cache := newTestMediaCache(t, 1024)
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
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMediaCacheReconcileRemovesCorruptRowsAndOrphanFiles(t *testing.T) {
	ctx := context.Background()
	cache := newTestMediaCache(t, 1024)
	provider := NewMemoryProvider()
	meta := cacheObject(t, provider, "media/a.bin", []byte("1234"))
	if _, err := cache.Read(ctx, provider, "lib", "media/a.bin", meta.Revision, meta.Size, 0, 4); err != nil {
		t.Fatal(err)
	}
	key := cacheKey("lib", "media/a.bin", meta.Revision, meta.Size)
	path := cache.dataPath(key)
	if err := os.Truncate(path, 2); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(cache.dir, "orphan.cache")
	if err := os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cache.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if cachedPaths(cache)["media/a.bin"] {
		t.Fatal("corrupt entry survived reconcile")
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan cache file survived reconcile: %v", err)
	}
}

func TestMediaCachePinBeforeFirstReadSurvivesEviction(t *testing.T) {
	ctx := context.Background()
	provider := NewMemoryProvider()
	metaA := cacheObject(t, provider, "media/pinned.bin", bytes.Repeat([]byte("p"), 10))
	metaB := cacheObject(t, provider, "media/other.bin", bytes.Repeat([]byte("o"), 10))
	cache := newTestMediaCache(t, 15)
	if err := cache.Pin(ctx, "lib", "media/pinned.bin"); err != nil {
		t.Fatal(err)
	}
	if err := cache.Pin(ctx, "lib", "media/pinned.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Read(ctx, provider, "lib", "media/pinned.bin", metaA.Revision, metaA.Size, 0, metaA.Size); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := cache.Read(ctx, provider, "lib", "media/other.bin", metaB.Revision, metaB.Size, 0, metaB.Size); err != nil {
		t.Fatal(err)
	}
	present := cachedPaths(cache)
	if !present["media/pinned.bin"] || present["media/other.bin"] {
		t.Fatalf("pin did not survive eviction: %v", present)
	}
	if !cache.IsPinned("lib", "media/pinned.bin") {
		t.Fatal("path is not marked pinned")
	}
}
