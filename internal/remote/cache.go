package remote

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const DefaultCacheBytesLimit uint64 = 2 * 1024 * 1024 * 1024

// cacheBlock is the unit a cache miss fetches. Decoders read small, scattered
// pieces (an Ogg reader walks back from the end in 50-byte steps); fetching
// whole aligned blocks turns hundreds of remote round trips into a few.
const cacheBlock = 256 << 10

const flightStreamChunk = 32 << 10

const (
	memoryCacheBytesLimit = 64 << 20
	pooledFileLimit       = 16
	prefetchWorkers       = 4
	prefetchWindow        = 4 << 20
	firstPrefetchBytes    = 1 << 20
	nextPrefetchBytes     = 2 << 20
	indexFlushDelay       = 250 * time.Millisecond
)

type cacheEntry struct {
	Key          string      `json:"key"`
	LibraryID    string      `json:"library_id"`
	RelativePath string      `json:"relative_path"`
	Revision     string      `json:"revision,omitempty"`
	Size         uint64      `json:"size"`
	Ranges       [][2]uint64 `json:"ranges"`
	LastAccessMS int64       `json:"last_access_ms"`
}

type cacheIndex struct {
	Entries map[string]*cacheEntry `json:"entries"`
	Pins    map[string]bool        `json:"pins"`
}

type cacheFlight struct {
	entryKey string
	start    uint64
	end      uint64
	blocks   []uint64
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	err      error

	mu          sync.Mutex
	cond        *sync.Cond
	buf         []byte
	written     uint64
	finished    bool
	hadConsumer bool
	refs        int
}

// MediaCache is a JSON-indexed sparse-file LRU cache. Pins are path-based so
// pinning before the first read still protects the object when downloaded.
type MediaCache struct {
	mu    sync.Mutex
	dir   string
	limit uint64
	index cacheIndex

	memMu     sync.Mutex
	memBlocks map[memBlockKey]*memBlock
	memLRU    *list.List
	memBytes  uint64

	fdPool map[string]*pooledCacheFile
	fdIdle *list.List

	flights     map[memBlockKey]*cacheFlight
	prefetchSem chan struct{}

	indexDirty bool
	flushTimer *time.Timer
	flushErr   error

	wg        sync.WaitGroup
	closeCh   chan struct{}
	closeOnce sync.Once
	closeErr  error
	closed    bool

	activeDemand atomic.Int32
	demandMu     sync.Mutex
	demandCond   *sync.Cond
}

func NewMediaCache(dir string, limit uint64) *MediaCache {
	if limit == 0 {
		limit = DefaultCacheBytesLimit
	}
	c := &MediaCache{
		dir:         dir,
		limit:       limit,
		index:       cacheIndex{Entries: map[string]*cacheEntry{}, Pins: map[string]bool{}},
		memBlocks:   map[memBlockKey]*memBlock{},
		memLRU:      list.New(),
		fdPool:      map[string]*pooledCacheFile{},
		fdIdle:      list.New(),
		flights:     map[memBlockKey]*cacheFlight{},
		prefetchSem: make(chan struct{}, prefetchWorkers),
		closeCh:     make(chan struct{}),
	}
	c.demandCond = sync.NewCond(&c.demandMu)
	if data, err := os.ReadFile(c.indexPath()); err == nil {
		var index cacheIndex
		if json.Unmarshal(data, &index) == nil && index.Entries != nil && index.Pins != nil {
			c.index = index
		}
	}
	return c
}

func cacheKey(libraryID, relativePath, revision string, size uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", libraryID, relativePath, revision, size)))
	return hex.EncodeToString(sum[:])
}

func pinKey(libraryID, relativePath string) string { return libraryID + "\x00" + relativePath }

func (c *MediaCache) indexPath() string { return filepath.Join(c.dir, "index.json") }

func (c *MediaCache) dataPath(key string) string { return filepath.Join(c.dir, key+".cache") }

func (c *MediaCache) saveLocked() error {
	data, err := json.Marshal(c.index)
	if err != nil {
		return err
	}
	return writeFileAtomic(c.indexPath(), data, 0o600)
}

func (c *MediaCache) markIndexDirtyLocked() {
	c.indexDirty = true
	if c.closed {
		return
	}
	if c.flushTimer != nil {
		if c.flushTimer.Stop() {
			c.wg.Done()
		}
	}
	var timer *time.Timer
	c.wg.Add(1)
	timer = time.AfterFunc(indexFlushDelay, func() {
		defer c.wg.Done()
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.flushTimer == timer {
			c.flushTimer = nil
		}
		if c.closed || !c.indexDirty {
			return
		}
		if err := c.saveLocked(); err == nil {
			c.indexDirty = false
			c.flushErr = nil
		} else {
			c.flushErr = err
		}
	})
	c.flushTimer = timer
}

func (c *MediaCache) flushIndexLocked() error {
	if c.flushTimer != nil {
		if c.flushTimer.Stop() {
			c.wg.Done()
		}
		c.flushTimer = nil
	}
	if err := c.saveLocked(); err != nil {
		c.flushErr = err
		return err
	}
	c.indexDirty = false
	c.flushErr = nil
	return nil
}

func normalizeRanges(input [][2]uint64) [][2]uint64 {
	if len(input) == 0 {
		return nil
	}
	ranges := append([][2]uint64(nil), input...)
	sort.Slice(ranges, func(i, j int) bool { return ranges[i][0] < ranges[j][0] })
	out := make([][2]uint64, 0, len(ranges))
	for _, r := range ranges {
		if r[1] <= r[0] {
			continue
		}
		if len(out) == 0 || r[0] > out[len(out)-1][1] {
			out = append(out, r)
		} else if r[1] > out[len(out)-1][1] {
			out[len(out)-1][1] = r[1]
		}
	}
	return out
}

func rangeCovered(ranges [][2]uint64, offset, length uint64) bool {
	end := offset + length
	for _, r := range ranges {
		if r[0] > offset {
			return false
		}
		if r[1] >= end {
			return true
		}
		if r[1] > offset {
			offset = r[1]
		}
	}
	return length == 0
}

func (c *MediaCache) pinnedLocked(entry *cacheEntry) bool {
	return entry != nil && c.index.Pins[pinKey(entry.LibraryID, entry.RelativePath)]
}

func blockEnd(blockStart, size uint64) uint64 {
	end := blockStart + cacheBlock
	if size != 0 && end > size {
		end = size
	}
	return end
}

func (c *MediaCache) planFetchLocked(key string, entry *cacheEntry, start, end, size uint64, yieldNew bool) (*cacheFlight, bool, bool) {
	for blockStart := start; blockStart < end; blockStart += cacheBlock {
		thisEnd := blockEnd(blockStart, size)
		if thisEnd > end {
			thisEnd = end
		}
		if entry != nil && rangeCovered(entry.Ranges, blockStart, thisEnd-blockStart) {
			continue
		}
		flightKey := memBlockKey{entryKey: key, blockStart: blockStart}
		if existing := c.flights[flightKey]; existing != nil {
			existing.mu.Lock()
			existing.refs++
			existing.mu.Unlock()
			return existing, false, false
		}
		if yieldNew {
			return nil, false, true
		}
		blocks := []uint64{blockStart}
		fetchEnd := thisEnd
		for next := blockStart + cacheBlock; next < end; next += cacheBlock {
			nextEnd := blockEnd(next, size)
			if nextEnd > end {
				nextEnd = end
			}
			if entry != nil && rangeCovered(entry.Ranges, next, nextEnd-next) {
				break
			}
			if c.flights[memBlockKey{entryKey: key, blockStart: next}] != nil {
				break
			}
			blocks = append(blocks, next)
			fetchEnd = nextEnd
		}
		ctx, cancel := context.WithCancel(context.Background())
		flight := &cacheFlight{entryKey: key, start: blockStart, end: fetchEnd, blocks: blocks, ctx: ctx, cancel: cancel, done: make(chan struct{}), refs: 1}
		flight.cond = sync.NewCond(&flight.mu)
		for _, block := range blocks {
			c.flights[memBlockKey{entryKey: key, blockStart: block}] = flight
		}
		c.wg.Add(1)
		return flight, true, false
	}
	return nil, false, false
}

func (c *MediaCache) releaseFlight(flight *cacheFlight, consumed bool) {
	flight.mu.Lock()
	if consumed {
		flight.hadConsumer = true
	}
	if flight.refs > 0 {
		flight.refs--
	}
	if flight.refs == 0 && !flight.hadConsumer && !flight.finished {
		flight.cancel()
	}
	flight.mu.Unlock()
}

func (c *MediaCache) awaitFlight(ctx context.Context, flight *cacheFlight) error {
	select {
	case <-flight.done:
		c.releaseFlight(flight, false)
		return flight.err
	case <-ctx.Done():
		c.releaseFlight(flight, false)
		return ctx.Err()
	}
}

func (c *MediaCache) awaitFlightDataInto(ctx context.Context, flight *cacheFlight, offset uint64, dst []byte) (int, bool, error) {
	length := uint64(len(dst))
	needEnd := offset + length
	if flight.start > offset || needEnd > flight.end {
		err := c.awaitFlight(ctx, flight)
		return 0, false, err
	}
	stop := context.AfterFunc(ctx, func() {
		flight.mu.Lock()
		flight.cond.Broadcast()
		flight.mu.Unlock()
	})
	defer stop()

	need := needEnd - flight.start
	flight.mu.Lock()
	for flight.written < need && !flight.finished && ctx.Err() == nil {
		flight.cond.Wait()
	}
	finished := flight.finished
	flightErr := flight.err
	enough := flight.written >= need && (!finished || flightErr == nil)
	if enough {
		start := offset - flight.start
		copy(dst, flight.buf[int(start):int(start+length)])
	}
	flight.mu.Unlock()

	if enough {
		c.releaseFlight(flight, true)
		return len(dst), true, nil
	}
	c.releaseFlight(flight, false)
	if !finished {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		return 0, false, nil
	}
	if flightErr != nil {
		return 0, false, flightErr
	}
	return 0, false, nil
}

func (c *MediaCache) storeFetchedRange(flight *cacheFlight, libraryID, relativePath, revision string, expectedSize uint64, chunk []byte) error {
	key := flight.entryKey
	actualEnd := flight.start + uint64(len(chunk))
	c.mu.Lock()
	entry := c.index.Entries[key]
	if entry == nil {
		size := expectedSize
		if size == 0 {
			size = actualEnd
		}
		entry = &cacheEntry{Key: key, LibraryID: libraryID, RelativePath: relativePath, Revision: revision, Size: size}
		c.index.Entries[key] = entry
	}
	if entry.Revision == "" {
		entry.Revision = revision
	}
	if expectedSize == 0 && actualEnd > entry.Size {
		entry.Size = actualEnd
	}
	pf, err := c.acquireFileLocked(entry)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	n, writeErr := pf.file.WriteAt(chunk, int64(flight.start))
	c.releasePooledFile(pf)
	if writeErr != nil {
		return writeErr
	}
	if n != len(chunk) {
		return io.ErrShortWrite
	}
	for blockStart := rangeStart(flight.start); blockStart < actualEnd; blockStart += cacheBlock {
		end := min(blockStart+cacheBlock, actualEnd)
		c.putMemBlock(memBlockKey{entryKey: key, blockStart: blockStart}, chunk[int(blockStart-flight.start):int(end-flight.start)])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.index.Entries[key] != entry {
		c.removeMemBlocksForEntry(key)
		return os.ErrClosed
	}
	entry.Ranges = normalizeRanges(append(entry.Ranges, [2]uint64{flight.start, actualEnd}))
	entry.LastAccessMS = time.Now().UnixMilli()
	c.markIndexDirtyLocked()
	c.evictLocked()
	return nil
}

func rangeStart(offset uint64) uint64 { return offset / cacheBlock * cacheBlock }

func (c *MediaCache) finishFlight(flight *cacheFlight, err error) {
	flight.mu.Lock()
	flight.err = err
	flight.finished = true
	flight.cond.Broadcast()
	flight.mu.Unlock()

	c.mu.Lock()
	for _, blockStart := range flight.blocks {
		key := memBlockKey{entryKey: flight.entryKey, blockStart: blockStart}
		if c.flights[key] == flight {
			delete(c.flights, key)
		}
	}
	close(flight.done)
	c.mu.Unlock()
}

func (c *MediaCache) runFlight(flight *cacheFlight, provider Store, libraryID, relativePath, revision string, expectedSize uint64) {
	defer c.wg.Done()
	requested := flight.end - flight.start
	r, err := provider.ReadRange(flight.ctx, relativePath, int64(flight.start), int64(requested))
	var total uint64
	if err == nil {
		limit := requested + 1
		scratch := make([]byte, min(uint64(flightStreamChunk), limit))
		for total < limit {
			want := min(uint64(len(scratch)), limit-total)
			n, readErr := io.ReadFull(r, scratch[:int(want)])
			if n != 0 {
				flight.mu.Lock()
				flight.buf = append(flight.buf, scratch[:n]...)
				flight.written += uint64(n)
				flight.mu.Unlock()
				flight.cond.Broadcast()
				total += uint64(n)
			}
			if readErr == nil {
				continue
			}
			if !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
				err = readErr
			}
			break
		}
		_ = r.Close()
	}
	if err == nil && total > requested {
		err = fmt.Errorf("%w: provider returned too many range bytes", ErrIntegrity)
	}
	if err == nil && total == 0 && requested != 0 {
		err = io.ErrUnexpectedEOF
	}
	if err == nil && expectedSize != 0 && total != requested {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = c.storeFetchedRange(flight, libraryID, relativePath, revision, expectedSize, flight.buf)
	}
	c.finishFlight(flight, err)
}

func (c *MediaCache) beginDemand() {
	c.activeDemand.Add(1)
}

func (c *MediaCache) endDemand() {
	if c.activeDemand.Add(-1) == 0 {
		c.demandMu.Lock()
		c.demandCond.Broadcast()
		c.demandMu.Unlock()
	}
}

func (c *MediaCache) waitForDemand(ctx context.Context) error {
	c.demandMu.Lock()
	if c.activeDemand.Load() == 0 {
		c.demandMu.Unlock()
		return ctx.Err()
	}
	expired := false
	timer := time.AfterFunc(400*time.Millisecond, func() {
		c.demandMu.Lock()
		expired = true
		c.demandCond.Broadcast()
		c.demandMu.Unlock()
	})
	stop := context.AfterFunc(ctx, func() {
		c.demandMu.Lock()
		c.demandCond.Broadcast()
		c.demandMu.Unlock()
	})
	for c.activeDemand.Load() > 0 && ctx.Err() == nil && !expired {
		c.demandCond.Wait()
	}
	timer.Stop()
	stop()
	c.demandMu.Unlock()
	return ctx.Err()
}

func (c *MediaCache) ensureRangeMode(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, key string, offset, length uint64, demand, lowPriority, progressive bool, dst []byte) (int, bool, error) {
	if length == 0 {
		return 0, false, nil
	}
	start := rangeStart(offset)
	end := (offset + length + cacheBlock - 1) / cacheBlock * cacheBlock
	if expectedSize != 0 && end > expectedSize {
		end = expectedSize
	}
	politeWaited := false
	for {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return 0, false, os.ErrClosed
		}
		entry := c.index.Entries[key]
		if entry != nil && rangeCovered(entry.Ranges, start, end-start) {
			c.mu.Unlock()
			return 0, false, nil
		}
		yieldNew := lowPriority && !politeWaited && c.activeDemand.Load() > 0
		flight, created, yield := c.planFetchLocked(key, entry, start, end, expectedSize, yieldNew)
		demandWaiting := demand && flight != nil && !yield
		if demandWaiting {
			c.beginDemand()
		}
		c.mu.Unlock()
		if yield {
			politeWaited = true
			if err := c.waitForDemand(ctx); err != nil {
				return 0, false, err
			}
			continue
		}
		if flight == nil {
			continue
		}
		if created {
			go c.runFlight(flight, provider, libraryID, relativePath, revision, expectedSize)
		}
		var n int
		var early bool
		var err error
		if progressive {
			n, early, err = c.awaitFlightDataInto(ctx, flight, offset, dst)
		} else {
			err = c.awaitFlight(ctx, flight)
		}
		if demandWaiting {
			c.endDemand()
		}
		if err != nil {
			if ctx.Err() == nil && flight.ctx.Err() != nil {
				continue
			}
			return 0, false, err
		}
		if early {
			return n, true, nil
		}
	}
}

// Read returns cached bytes when they fully cover the request, otherwise it
// fetches and durably caches the aligned blocks around the missing window.
func (c *MediaCache) Read(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, offset, length uint64) ([]byte, error) {
	return c.read(ctx, provider, libraryID, relativePath, revision, expectedSize, offset, length, false)
}

func (c *MediaCache) effectiveSize(key string, expectedSize uint64) uint64 {
	if expectedSize != 0 {
		return expectedSize
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.index.Entries[key]; entry != nil {
		return entry.Size
	}
	return 0
}

func (c *MediaCache) read(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, offset, length uint64, lowPriority bool) ([]byte, error) {
	if length == 0 {
		return []byte{}, nil
	}
	key := cacheKey(libraryID, relativePath, revision, expectedSize)
	effectiveSize := c.effectiveSize(key, expectedSize)
	if effectiveSize != 0 {
		if offset >= effectiveSize {
			return []byte{}, io.EOF
		}
		length = min(length, effectiveSize-offset)
	}
	data := make([]byte, int(length))
	n, err := c.readInto(ctx, provider, libraryID, relativePath, revision, expectedSize, key, offset, length, lowPriority, data)
	if err != nil {
		if errors.Is(err, io.EOF) && n == 0 {
			return data[:0], err
		}
		return nil, err
	}
	return data[:n], nil
}

func (c *MediaCache) readInto(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, key string, offset, length uint64, lowPriority bool, dst []byte) (int, error) {
	if length == 0 {
		return 0, nil
	}
	if uint64(len(dst)) < length {
		length = uint64(len(dst))
	}
	for {
		effectiveSize := c.effectiveSize(key, expectedSize)
		readLength := length
		if effectiveSize != 0 {
			if offset >= effectiveSize {
				return 0, io.EOF
			}
			readLength = min(readLength, effectiveSize-offset)
		}
		out := dst[:int(readLength)]
		if c.readMemBlocksInto(key, offset, effectiveSize, out) {
			c.touchEntry(key)
			return len(out), nil
		}
		if hit, err := c.readDiskBlocksInto(key, offset, out); err != nil {
			return 0, err
		} else if hit {
			return len(out), nil
		}
		n, early, err := c.ensureRangeMode(ctx, provider, libraryID, relativePath, revision, effectiveSize, key, offset, readLength, !lowPriority, lowPriority, true, out)
		if err != nil {
			return 0, err
		}
		if early {
			return n, nil
		}
	}
}

func (c *MediaCache) prefetchRangeMode(ctx context.Context, provider Store, libraryID, relativePath, revision string, size uint64, start, end uint64, lowPriority bool) error {
	if end <= start {
		return nil
	}
	key := cacheKey(libraryID, relativePath, revision, size)
	_, _, err := c.ensureRangeMode(ctx, provider, libraryID, relativePath, revision, size, key, start, end-start, false, lowPriority, false, nil)
	return err
}

func (c *MediaCache) setPinned(ctx context.Context, libraryID, relativePath string, pinned bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := pinKey(libraryID, relativePath)
	if pinned {
		c.index.Pins[key] = true
	} else {
		delete(c.index.Pins, key)
	}
	err := c.flushIndexLocked()
	if !pinned {
		c.evictLocked()
	}
	return err
}

func (c *MediaCache) Pin(ctx context.Context, libraryID, relativePath string) error {
	return c.setPinned(ctx, libraryID, relativePath, true)
}

func (c *MediaCache) Unpin(ctx context.Context, libraryID, relativePath string) error {
	return c.setPinned(ctx, libraryID, relativePath, false)
}

func (c *MediaCache) SetLimit(bytes uint64) {
	if bytes == 0 {
		bytes = DefaultCacheBytesLimit
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.limit = bytes
	c.evictLocked()
}

func (c *MediaCache) Stats(ctx context.Context) (model.RemoteCacheStats, error) {
	if err := ctx.Err(); err != nil {
		return model.RemoteCacheStats{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := model.RemoteCacheStats{LimitBytes: c.limit, EntryCount: len(c.index.Entries)}
	for _, entry := range c.index.Entries {
		stats.UsedBytes += entry.Size
		if c.pinnedLocked(entry) {
			stats.PinnedCount++
		}
	}
	return stats, nil
}

func (c *MediaCache) removeEntryLocked(key string) {
	if entry := c.index.Entries[key]; entry != nil {
		c.evictFileLocked(key)
		_ = os.Remove(c.dataPath(key))
		delete(c.index.Entries, key)
		c.removeMemBlocksForEntry(key)
	}
}

func (c *MediaCache) entryHasFlightLocked(key string) bool {
	for flightKey := range c.flights {
		if flightKey.entryKey == key {
			return true
		}
	}
	return false
}

func (c *MediaCache) evictLocked() {
	used := uint64(0)
	entries := make([]*cacheEntry, 0, len(c.index.Entries))
	for _, entry := range c.index.Entries {
		used += entry.Size
		entries = append(entries, entry)
	}
	if used <= c.limit {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].LastAccessMS < entries[j].LastAccessMS })
	evicted := false
	for _, entry := range entries {
		if used <= c.limit {
			break
		}
		if !c.pinnedLocked(entry) && !c.entryHasFlightLocked(entry.Key) {
			c.removeEntryLocked(entry.Key)
			used -= min(used, entry.Size)
			evicted = true
		}
	}
	if evicted {
		_ = c.flushIndexLocked()
	}
}

func (c *MediaCache) Clear(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.index.Entries {
		if !c.pinnedLocked(entry) {
			c.removeEntryLocked(key)
		}
	}
	return c.flushIndexLocked()
}

func isImmutableMediaPath(relPath string) bool {
	return strings.HasPrefix(relPath, "media/") || strings.HasPrefix(relPath, "media-g/") || strings.HasPrefix(relPath, "stems/") || strings.HasPrefix(relPath, "artwork/")
}

// Close stops background work, persists the index, and releases pooled files.
func (c *MediaCache) Close() error {
	c.closeOnce.Do(func() {
		close(c.closeCh)
		c.mu.Lock()
		c.closed = true
		if c.flushTimer != nil {
			if c.flushTimer.Stop() {
				c.wg.Done()
			}
			c.flushTimer = nil
		}
		cancelled := map[*cacheFlight]bool{}
		for _, flight := range c.flights {
			if !cancelled[flight] {
				flight.cancel()
				cancelled[flight] = true
			}
		}
		c.mu.Unlock()
		c.wg.Wait()
		c.mu.Lock()
		c.closeAllFilesLocked()
		if c.indexDirty {
			c.closeErr = c.flushIndexLocked()
		} else if c.flushErr != nil {
			c.closeErr = c.flushErr
		}
		c.mu.Unlock()
	})
	return c.closeErr
}
