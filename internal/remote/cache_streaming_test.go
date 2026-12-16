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
	data        []byte
	revision    string
	latency     time.Duration
	statCalls   atomic.Int64
	readCalls   atomic.Int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64

	gateOffset  int64
	gateStarted chan struct{}
	gateRelease chan struct{}
	gateOnce    sync.Once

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
	current := s.inFlight.Add(1)
	for {
		maxSeen := s.maxInFlight.Load()
		if current <= maxSeen || s.maxInFlight.CompareAndSwap(maxSeen, current) {
			break
		}
	}
	defer s.inFlight.Add(-1)
	s.rangesMu.Lock()
	s.ranges = append(s.ranges, [2]int64{off, n})
	s.rangesMu.Unlock()
	if s.gateStarted != nil && off == s.gateOffset {
		s.gateOnce.Do(func() { close(s.gateStarted) })
		select {
		case <-s.gateRelease:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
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
	store := newStreamingTestStore(data, 0)
	store.gateOffset = cacheBlock
	store.gateStarted = make(chan struct{})
	store.gateRelease = make(chan struct{})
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
	releasePrefetch := sync.OnceFunc(func() { close(store.gateRelease) })
	defer releasePrefetch()
	buf := make([]byte, 16)
	if _, err := reader.Read(buf); err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.gateStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the read-ahead request to start")
	}
	if _, err := reader.Seek(cacheBlock, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	go func() {
		_, err := reader.Read(buf)
		readDone <- err
	}()
	waitForStreamingTest(t, 10*time.Second, func() bool {
		return cache.activeDemand.Load() != 0
	}, "playback to await the in-flight prefetch")
	releasePrefetch()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("playback did not resume after the prefetch completed")
	}
	// The prefetch worker may legitimately continue with the next chunk after
	// the awaited one, so count only requests that overlap the awaited block.
	awaited := 0
	store.rangesMu.Lock()
	for _, r := range store.ranges {
		if r[0] < int64(cacheBlock)+int64(len(buf)) && r[0]+r[1] > int64(cacheBlock) {
			awaited++
		}
	}
	store.rangesMu.Unlock()
	if awaited != 1 {
		t.Fatalf("playback started a duplicate range request: %d requests overlap the awaited block", awaited)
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

type slowDripReader struct {
	data    []byte
	pos     int
	stallAt int
	stall   time.Duration
	stalled bool
}

func (r *slowDripReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if r.pos >= r.stallAt && !r.stalled {
		time.Sleep(r.stall)
		r.stalled = true
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

func (r *slowDripReader) Close() error { return nil }

type slowDripStore struct {
	*streamingTestStore
	stallAt int
	stall   time.Duration
}

func (s *slowDripStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	s.readCalls.Add(1)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if off >= int64(len(s.data)) {
		return emptyRangeReader(), nil
	}
	end := off + n
	if n < 0 || end > int64(len(s.data)) {
		end = int64(len(s.data))
	}
	return &slowDripReader{data: s.data[off:end], stallAt: s.stallAt, stall: s.stall}, nil
}

func TestProgressiveStreamingReturnsBeforeFullBlock(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock)
	store := &slowDripStore{streamingTestStore: newStreamingTestStore(data, 0), stallAt: flightStreamChunk, stall: 250 * time.Millisecond}
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()

	started := time.Now()
	got, err := cache.Read(ctx, store, "lib", "media/progressive.bin", store.revision, uint64(len(data)), 0, 16<<10)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed >= 50*time.Millisecond {
		t.Fatalf("first 16 KiB took %v while the block dripped for 250ms", elapsed)
	}
	if !bytes.Equal(got, data[:16<<10]) {
		t.Fatal("progressive head bytes differ")
	}
	if got := store.readCalls.Load(); got != 1 {
		t.Fatalf("ReadRange calls = %d, want 1", got)
	}

	key := cacheKey("lib", "media/progressive.bin", store.revision, uint64(len(data)))
	waitForStreamingTest(t, time.Second, func() bool {
		return hasMemoryBlock(cache, key, 0)
	}, "full block to finish caching in the background")
	calls := store.readCalls.Load()
	rest, err := cache.Read(ctx, store, "lib", "media/progressive.bin", store.revision, uint64(len(data)), 16<<10, cacheBlock-16<<10)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rest, data[16<<10:]) {
		t.Fatal("cached remainder bytes differ")
	}
	if got := store.readCalls.Load(); got != calls {
		t.Fatalf("cached remainder made ReadRange calls: %d -> %d", calls, got)
	}
}

func TestOpenRangeReaderPrefetchesOggHeadAndTailInParallel(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(2 << 20)
	store := newStreamingTestStore(data, 80*time.Millisecond)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()

	started := time.Now()
	reader, err := cache.OpenRangeReader(ctx, store, "lib", "stems/song/vocals.ogg", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	head := make([]byte, 16<<10)
	if _, err := reader.ReadAt(head, 0); err != nil {
		t.Fatal(err)
	}
	tail := make([]byte, 16<<10)
	if _, err := reader.ReadAt(tail, int64(len(data)-len(tail))); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)
	if !bytes.Equal(head, data[:len(head)]) || !bytes.Equal(tail, data[len(data)-len(tail):]) {
		t.Fatal("head or tail bytes differ")
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("head+tail reads took %v with an 80ms RTT; tail probe did not overlap", elapsed)
	}
	if got := store.maxInFlight.Load(); got < 2 {
		t.Fatalf("maximum concurrent range requests = %d, want at least 2", got)
	}
	if got := store.readCalls.Load(); got != 2 {
		t.Fatalf("ReadRange calls = %d, want exactly head+tail (2)", got)
	}
}

type qosTestStore struct {
	*streamingTestStore
	foregroundPath string
	foregroundGate <-chan struct{}

	mu    sync.Mutex
	calls map[string]int
}

func (s *qosTestStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	s.mu.Lock()
	s.calls[path]++
	s.mu.Unlock()
	if path == s.foregroundPath {
		select {
		case <-s.foregroundGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.streamingTestStore.ReadRange(ctx, path, off, n)
}

func (s *qosTestStore) callsFor(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[path]
}

func TestBackgroundReaderYieldsToForegroundDemand(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock)
	gate := make(chan struct{})
	store := &qosTestStore{
		streamingTestStore: newStreamingTestStore(data, 0),
		foregroundPath:     "media/active.bin",
		foregroundGate:     gate,
		calls:              map[string]int{},
	}
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()

	foregroundErr := make(chan error, 1)
	go func() {
		_, err := cache.Read(ctx, store, "lib", "media/active.bin", store.revision, uint64(len(data)), 0, 16<<10)
		foregroundErr <- err
	}()
	waitForStreamingTest(t, time.Second, func() bool {
		return cache.activeDemand.Load() > 0
	}, "foreground demand to become active")

	background, err := cache.OpenBackgroundRangeReader(ctx, store, "lib", "media/waveform.bin", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer background.Close()
	backgroundErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 128)
		_, err := background.Read(buf)
		if err == nil && !bytes.Equal(buf, data[:128]) {
			err = io.ErrUnexpectedEOF
		}
		backgroundErr <- err
	}()

	time.Sleep(80 * time.Millisecond)
	if got := store.callsFor("media/waveform.bin"); got != 0 {
		t.Fatalf("background reader started %d network reads while foreground demand was active", got)
	}
	select {
	case err := <-backgroundErr:
		t.Fatalf("background read finished while foreground demand was blocked: %v", err)
	default:
	}

	close(gate)
	if err := <-foregroundErr; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-backgroundErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("background read did not resume after foreground demand finished")
	}
	calls := store.callsFor("media/waveform.bin")
	time.Sleep(50 * time.Millisecond)
	if got := store.callsFor("media/waveform.bin"); got != calls {
		t.Fatalf("low-priority read triggered read-ahead burst: calls %d -> %d", calls, got)
	}
}

func TestBackgroundWarmAheadWarmsHeadAndTailWithoutBurst(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(2 << 20)
	store := newStreamingTestStore(data, 0)
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()
	reader, err := cache.OpenBackgroundRangeReader(ctx, store, "lib", "stems/song/vocals.ogg", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	reader.WarmAhead(cacheBlock)
	key := cacheKey("lib", "stems/song/vocals.ogg", store.revision, uint64(len(data)))
	tailStart := rangeStart(uint64(len(data) - 1))
	waitForStreamingTest(t, time.Second, func() bool {
		return hasMemoryBlock(cache, key, 0) && hasMemoryBlock(cache, key, tailStart)
	}, "low-priority WarmAhead to cache head and tail")
	time.Sleep(30 * time.Millisecond)
	if got := store.readCalls.Load(); got != 2 {
		t.Fatalf("low-priority WarmAhead made %d ReadRange calls, want head+tail only (2)", got)
	}
	want := map[[2]int64]bool{{0, cacheBlock}: true, {int64(tailStart), cacheBlock}: true}
	store.rangesMu.Lock()
	defer store.rangesMu.Unlock()
	for _, actual := range store.ranges {
		if !want[actual] {
			t.Fatalf("unexpected WarmAhead range (%d,%d)", actual[0], actual[1])
		}
		delete(want, actual)
	}
	if len(want) != 0 {
		t.Fatalf("missing WarmAhead ranges: %v", want)
	}
}

func TestBackgroundReaderYieldIsCapped(t *testing.T) {
	ctx := context.Background()
	data := streamingTestData(cacheBlock)
	gate := make(chan struct{})
	store := &qosTestStore{
		streamingTestStore: newStreamingTestStore(data, 0),
		foregroundPath:     "media/active.bin",
		foregroundGate:     gate,
		calls:              map[string]int{},
	}
	cache := NewMediaCache(t.TempDir(), 0)
	defer cache.Close()

	foregroundErr := make(chan error, 1)
	go func() {
		_, err := cache.Read(ctx, store, "lib", "media/active.bin", store.revision, uint64(len(data)), 0, 16<<10)
		foregroundErr <- err
	}()
	waitForStreamingTest(t, time.Second, func() bool {
		return cache.activeDemand.Load() > 0
	}, "foreground demand to become active")

	background, err := cache.OpenBackgroundRangeReader(ctx, store, "lib", "media/waveform.bin", uint64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer background.Close()
	backgroundErr := make(chan error, 1)
	started := time.Now()
	go func() {
		buf := make([]byte, 128)
		_, err := background.Read(buf)
		backgroundErr <- err
	}()

	waitForStreamingTest(t, 1500*time.Millisecond, func() bool {
		return store.callsFor("media/waveform.bin") != 0
	}, "background read to reach the network after the politeness cap")
	if elapsed := time.Since(started); elapsed < 350*time.Millisecond {
		t.Fatalf("background read yielded only %v, want about 400ms", elapsed)
	}
	close(gate)
	if err := <-foregroundErr; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-backgroundErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("background read did not finish")
	}
}
