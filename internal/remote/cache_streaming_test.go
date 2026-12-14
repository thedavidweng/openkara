package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type streamingTestStore struct {
	Store
	data      []byte
	revision  string
	latency   time.Duration
	statCalls atomic.Int64
	readCalls atomic.Int64
	inFlight  atomic.Int64

	rangesMu sync.Mutex
	ranges   [][2]int64
}

func newStreamingTestStore(data []byte, latency time.Duration) *streamingTestStore {
	return &streamingTestStore{data: data, revision: "streaming-rev", latency: latency}
}

func (s *streamingTestStore) Stat(ctx context.Context, path string) (string, int64, error) {
	s.statCalls.Add(1)
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	return s.revision, int64(len(s.data)), nil
}

func (s *streamingTestStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	s.readCalls.Add(1)
	s.inFlight.Add(1)
	defer s.inFlight.Add(-1)
	s.rangesMu.Lock()
	s.ranges = append(s.ranges, [2]int64{off, n})
	s.rangesMu.Unlock()
	if s.latency != 0 {
		timer := time.NewTimer(s.latency)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
	if off >= int64(len(s.data)) {
		return emptyRangeReader(), nil
	}
	end := off + n
	if n < 0 || end > int64(len(s.data)) {
		end = int64(len(s.data))
	}
	return io.NopCloser(bytes.NewReader(s.data[off:end])), nil
}

func (s *streamingTestStore) readRangeAt(index int) (int64, int64) {
	s.rangesMu.Lock()
	defer s.rangesMu.Unlock()
	if len(s.ranges) <= index {
		return -1, -1
	}
	return s.ranges[index][0], s.ranges[index][1]
}

type cachedStatTestStore struct {
	*streamingTestStore
}

func (s *cachedStatTestStore) CachedStat(path string) (string, int64, bool) {
	return s.revision, int64(len(s.data)), true
}

func streamingTestData(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*31 + i/257)
	}
	return data
}

func waitForStreamingTest(t *testing.T, timeout time.Duration, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", message)
}

func hasMemoryBlock(cache *MediaCache, key string, blockStart uint64) bool {
	cache.memMu.Lock()
	defer cache.memMu.Unlock()
	return cache.memBlocks[memBlockKey{entryKey: key, blockStart: blockStart}] != nil
}

func TestOpenRangeReaderZeroRTTWarmDiskCache(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(2*cacheBlock + 123)
	store := newStreamingTestStore(data, 0)
	dir := t.TempDir()

	firstCache := NewMediaCache(dir, 0)
	first, err := firstCache.OpenRangeReader(ctx, store, "lib", "media/song.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.statCalls.Load(); got != 1 {
		t.Fatalf("cold open Stat calls = %d, want 1", got)
	}
	buf := make([]byte, 128)
	if _, err := first.ReadAt(buf, 0); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := firstCache.Close(); err != nil {
		t.Fatal(err)
	}

	store.statCalls.Store(0)
	warmCache := NewMediaCache(dir, 0)
	defer warmCache.Close()
	warm, err := warmCache.OpenRangeReader(ctx, store, "lib", "media/song.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer warm.Close()
	if got := store.statCalls.Load(); got != 0 {
		t.Fatalf("warm immutable open Stat calls = %d, want 0", got)
	}
	if warm.Revision() != store.revision || warm.Size() != uint64(len(data)) {
		t.Fatalf("warm open revision/size = %q/%d, want %q/%d", warm.Revision(), warm.Size(), store.revision, len(data))
	}
	if _, err := warm.ReadAt(buf, 64); err != nil || !bytes.Equal(buf, data[64:192]) {
		t.Fatalf("warm cached read err=%v equal=%v", err, bytes.Equal(buf, data[64:192]))
	}
	key := cacheKey("lib", "media/song.mp3", store.revision, uint64(len(data)))
	if !hasMemoryBlock(warmCache, key, 0) {
		t.Fatal("disk cache hit did not populate the in-memory block cache")
	}
}

func TestOpenRangeReaderBackfillsRevisionForLegacyIndex(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock)
	store := newStreamingTestStore(data, 0)
	dir := t.TempDir()
	cache := NewMediaCache(dir, 0)
	if _, err := cache.Read(ctx, store, "lib", "media/legacy.mp3", store.revision, uint64(len(data)), 0, 8); err != nil {
		t.Fatal(err)
	}
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}

	encoded, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		Entries map[string]map[string]any `json:"entries"`
		Pins    map[string]bool           `json:"pins"`
	}
	if err := json.Unmarshal(encoded, &legacy); err != nil {
		t.Fatal(err)
	}
	for _, entry := range legacy.Entries {
		delete(entry, "revision")
	}
	encoded, err = json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/index.json", encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	migrating := NewMediaCache(dir, 0)
	first, err := migrating.OpenRangeReader(ctx, store, "lib", "media/legacy.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.statCalls.Load(); got != 1 {
		t.Fatalf("legacy open Stat calls = %d, want 1", got)
	}
	_ = first.Close()
	if err := migrating.Close(); err != nil {
		t.Fatal(err)
	}

	store.statCalls.Store(0)
	migrated := NewMediaCache(dir, 0)
	defer migrated.Close()
	second, err := migrated.OpenRangeReader(ctx, store, "lib", "media/legacy.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if got := store.statCalls.Load(); got != 0 {
		t.Fatalf("migrated warm open Stat calls = %d, want 0", got)
	}
}

func TestOpenRangeReaderZeroRTTCachedStat(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock + 17)
	store := &cachedStatTestStore{streamingTestStore: newStreamingTestStore(data, 0)}
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()

	reader, err := cache.OpenRangeReader(ctx, store, "lib", "stems/song/vocals.ogg", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if got := store.statCalls.Load(); got != 0 {
		t.Fatalf("CachedStat open Stat calls = %d, want 0", got)
	}
	if reader.Revision() != store.revision || reader.Size() != uint64(len(data)) {
		t.Fatalf("CachedStat open revision/size = %q/%d", reader.Revision(), reader.Size())
	}
}

func TestWarmAheadIncludesCurrentFirstBlock(t *testing.T) {
	data := streamingTestData(2 << 20)
	store := newStreamingTestStore(data, 20*time.Millisecond)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()
	reader, err := cache.OpenRangeReader(context.Background(), store, "lib", "media/warm.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	reader.WarmAhead(firstPrefetchBytes)
	key := cacheKey("lib", "media/warm.mp3", store.revision, uint64(len(data)))
	waitForStreamingTest(t, 2*time.Second, func() bool {
		return hasMemoryBlock(cache, key, 0)
	}, "WarmAhead to cache block 0")
	off, n := store.readRangeAt(0)
	if off != 0 || n != firstPrefetchBytes {
		t.Fatalf("WarmAhead first range = (%d,%d), want (0,%d)", off, n, firstPrefetchBytes)
	}
}

func TestPlaybackAwaitsInFlightPrefetch(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(2 << 20)
	store := newStreamingTestStore(data, 80*time.Millisecond)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()
	if _, err := cache.Read(ctx, store, "lib", "media/song.mp3", store.revision, uint64(len(data)), 0, 16); err != nil {
		t.Fatal(err)
	}
	reader, err := cache.OpenRangeReader(ctx, store, "lib", "media/song.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	buf := make([]byte, 16)
	if _, err := reader.Read(buf); err != nil {
		t.Fatal(err)
	}
	waitForStreamingTest(t, time.Second, func() bool {
		return store.inFlight.Load() != 0
	}, "read-ahead request to start")
	before := store.readCalls.Load()
	if _, err := reader.Seek(cacheBlock, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(buf); err != nil {
		t.Fatal(err)
	}
	if got := store.readCalls.Load(); got != before {
		t.Fatalf("playback started a duplicate range request: calls %d -> %d", before, got)
	}
	if !bytes.Equal(buf, data[cacheBlock:cacheBlock+len(buf)]) {
		t.Fatal("playback bytes from awaited prefetch differ")
	}
}

func TestReadAtDoesNotTriggerReadAhead(t *testing.T) {
	data := streamingTestData(2 << 20)
	store := newStreamingTestStore(data, 0)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()
	reader, err := cache.OpenRangeReader(context.Background(), store, "lib", "media/song.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	buf := make([]byte, 64)
	if _, err := reader.ReadAt(buf, int64(len(data))-64); err != nil {
		t.Fatal(err)
	}
	calls := store.readCalls.Load()
	time.Sleep(30 * time.Millisecond)
	if got := store.readCalls.Load(); got != calls {
		t.Fatalf("ReadAt triggered background read-ahead: calls %d -> %d", calls, got)
	}
}

func TestConcurrentReadersShareSingleFlight(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock)
	store := newStreamingTestStore(data, 40*time.Millisecond)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()

	const readers = 8
	start := make(chan struct{})
	errs := make(chan error, readers)
	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got, err := cache.Read(ctx, store, "lib", "media/shared.mp3", store.revision, uint64(len(data)), 0, cacheBlock)
			if err == nil && !bytes.Equal(got, data) {
				err = io.ErrUnexpectedEOF
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := store.readCalls.Load(); got != 1 {
		t.Fatalf("ReadRange calls for 8 overlapping readers = %d, want 1", got)
	}
}

func TestSequentialReadTriggersCoalescedReadAhead(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(3 << 20)
	store := newStreamingTestStore(data, 60*time.Millisecond)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()
	reader, err := cache.OpenRangeReader(ctx, store, "lib", "media/song.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	buf := make([]byte, 1024)
	if _, err := reader.Read(buf); err != nil {
		t.Fatal(err)
	}
	key := cacheKey("lib", "media/song.mp3", store.revision, uint64(len(data)))
	waitForStreamingTest(t, 3*time.Second, func() bool {
		return hasMemoryBlock(cache, key, cacheBlock)
	}, "first read-ahead block in RAM")

	off, n := store.readRangeAt(1)
	if off != cacheBlock || n != firstPrefetchBytes {
		t.Fatalf("first read-ahead range = (%d,%d), want (%d,%d)", off, n, cacheBlock, firstPrefetchBytes)
	}
	if _, err := reader.Seek(cacheBlock, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	const reads = 24
	started := time.Now()
	for i := 0; i < reads; i++ {
		if _, err := reader.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	average := time.Since(started) / reads
	if average >= time.Millisecond {
		t.Fatalf("average warm RAM read latency = %v, want < 1ms", average)
	}
	for i := range buf {
		want := data[cacheBlock+(reads-1)*len(buf)+i]
		if buf[i] != want {
			t.Fatalf("warm read byte %d = %d, want %d", i, buf[i], want)
		}
	}
}

func TestRangeReaderCloseCancelsReadAhead(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(3 << 20)
	store := newStreamingTestStore(data, 250*time.Millisecond)
	cache := NewMediaCache(t.TempDir(), 0)

	before := runtime.NumGoroutine()
	if _, err := cache.Read(ctx, store, "lib", "media/song.mp3", store.revision, uint64(len(data)), 0, 16); err != nil {
		t.Fatal(err)
	}
	reader, err := cache.OpenRangeReader(ctx, store, "lib", "media/song.mp3", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	if _, err := reader.Read(buf); err != nil {
		t.Fatal(err)
	}
	waitForStreamingTest(t, time.Second, func() bool {
		return store.inFlight.Load() != 0
	}, "read-ahead request to start")
	started := time.Now()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
		t.Fatalf("RangeReader.Close took %v with an in-flight cancellable read-ahead", elapsed)
	}
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	waitForStreamingTest(t, time.Second, func() bool {
		return runtime.NumGoroutine() <= before
	}, "prefetch goroutines to exit")
}

func TestMediaCacheCloseFlushesIndexAndFiles(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock)
	store := newStreamingTestStore(data, 0)
	dir := t.TempDir()
	cache := NewMediaCache(dir, 0)
	if _, err := cache.Read(ctx, store, "lib", "media/song.mp3", store.revision, uint64(len(data)), 0, 32); err != nil {
		t.Fatal(err)
	}
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var index cacheIndex
	if err := json.Unmarshal(encoded, &index); err != nil {
		t.Fatal(err)
	}
	key := cacheKey("lib", "media/song.mp3", store.revision, uint64(len(data)))
	entry := index.Entries[key]
	if entry == nil || entry.Revision != store.revision || !rangeCovered(entry.Ranges, 0, cacheBlock) {
		t.Fatalf("flushed index entry = %#v", entry)
	}
	cache.mu.Lock()
	openFiles := len(cache.fdPool)
	idleFiles := cache.fdIdle.Len()
	cache.mu.Unlock()
	if openFiles != 0 || idleFiles != 0 {
		t.Fatalf("Close left pooled files open: pool=%d idle=%d", openFiles, idleFiles)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
