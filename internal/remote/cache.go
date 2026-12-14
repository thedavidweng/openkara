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

type memBlockKey struct {
	entryKey   string
	blockStart uint64
}

type memBlock struct {
	data []byte
	elem *list.Element
}

type pooledCacheFile struct {
	key       string
	file      *os.File
	refs      int
	idleElem  *list.Element
	evicted   bool
	transient bool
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
func (c *MediaCache) indexPath() string            { return filepath.Join(c.dir, "index.json") }
func (c *MediaCache) dataPath(key string) string   { return filepath.Join(c.dir, key+".cache") }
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
func (c *MediaCache) ensureFile(entry *cacheEntry) (*os.File, error) {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(c.dataPath(entry.Key), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	if statErr == nil && entry.Size != 0 && uint64(info.Size()) != entry.Size {
		statErr = file.Truncate(int64(entry.Size))
	}
	if statErr != nil {
		_ = file.Close()
		return nil, statErr
	}
	return file, nil
}
func (c *MediaCache) evictFilePoolLocked() {
	for len(c.fdPool) > pooledFileLimit {
		elem := c.fdIdle.Back()
		if elem == nil {
			return
		}
		key, _ := elem.Value.(string)
		pf := c.fdPool[key]
		if pf == nil || pf.idleElem != elem || pf.refs != 0 {
			c.fdIdle.Remove(elem)
			continue
		}
		c.closePooledFileLocked(pf)
	}
}

func (c *MediaCache) closePooledFileLocked(pf *pooledCacheFile) {
	if pf.idleElem != nil {
		c.fdIdle.Remove(pf.idleElem)
		pf.idleElem = nil
	}
	if pf.refs == 0 {
		delete(c.fdPool, pf.key)
		_ = pf.file.Close()
		return
	}
	pf.evicted = true
}

func (c *MediaCache) acquireFileLocked(entry *cacheEntry) (*pooledCacheFile, error) {
	if pf := c.fdPool[entry.Key]; pf != nil {
		if !pf.evicted {
			pf.refs++
			if pf.idleElem != nil {
				c.fdIdle.Remove(pf.idleElem)
				pf.idleElem = nil
			}
			return pf, nil
		}
		file, err := c.ensureFile(entry)
		if err != nil {
			return nil, err
		}
		return &pooledCacheFile{key: entry.Key, file: file, refs: 1, transient: true}, nil
	}
	file, err := c.ensureFile(entry)
	if err != nil {
		return nil, err
	}
	c.evictFilePoolLocked()
	if len(c.fdPool) >= pooledFileLimit {
		return &pooledCacheFile{key: entry.Key, file: file, refs: 1, transient: true}, nil
	}
	pf := &pooledCacheFile{key: entry.Key, file: file, refs: 1}
	c.fdPool[entry.Key] = pf
	return pf, nil
}

func (c *MediaCache) releasePooledFile(pf *pooledCacheFile) {
	if pf.transient {
		_ = pf.file.Close()
		return
	}
	c.mu.Lock()
	pf.refs--
	if pf.refs == 0 {
		if pf.evicted {
			delete(c.fdPool, pf.key)
			_ = pf.file.Close()
		} else if pf.idleElem == nil {
			pf.idleElem = c.fdIdle.PushFront(pf.key)
			c.evictFilePoolLocked()
		}
	}
	c.mu.Unlock()
}

func (c *MediaCache) evictFileLocked(key string) {
	if pf := c.fdPool[key]; pf != nil {
		c.closePooledFileLocked(pf)
	}
}

func (c *MediaCache) closeAllFilesLocked() {
	files := make([]*pooledCacheFile, 0, len(c.fdPool))
	for _, pf := range c.fdPool {
		files = append(files, pf)
	}
	for _, pf := range files {
		c.closePooledFileLocked(pf)
	}
}

func (c *MediaCache) putMemBlock(key memBlockKey, data []byte) {
	if len(data) == 0 {
		return
	}
	data = append([]byte(nil), data...)
	c.memMu.Lock()
	if block := c.memBlocks[key]; block != nil {
		c.memBytes -= min(c.memBytes, uint64(len(block.data)))
		c.memBytes += uint64(len(data))
		block.data = data
		c.memLRU.MoveToFront(block.elem)
	} else {
		elem := c.memLRU.PushFront(key)
		c.memBlocks[key] = &memBlock{data: data, elem: elem}
		c.memBytes += uint64(len(data))
	}
	for c.memBytes > memoryCacheBytesLimit && c.memLRU.Len() != 0 {
		elem := c.memLRU.Back()
		oldKey, _ := elem.Value.(memBlockKey)
		old := c.memBlocks[oldKey]
		if old != nil {
			c.memBytes -= min(c.memBytes, uint64(len(old.data)))
			delete(c.memBlocks, oldKey)
		}
		c.memLRU.Remove(elem)
	}
	c.memMu.Unlock()
}

func (c *MediaCache) removeMemBlocksForEntry(entryKey string) {
	c.memMu.Lock()
	for key, block := range c.memBlocks {
		if key.entryKey == entryKey {
			c.memBytes -= min(c.memBytes, uint64(len(block.data)))
			c.memLRU.Remove(block.elem)
			delete(c.memBlocks, key)
		}
	}
	c.memMu.Unlock()
}

func (c *MediaCache) readMemBlocks(key string, offset, length, size uint64) ([]byte, bool) {
	if length == 0 {
		return []byte{}, true
	}
	out := make([]byte, int(length))
	end := offset + length
	c.memMu.Lock()
	defer c.memMu.Unlock()
	for pos := offset; pos < end; {
		blockStart := pos / cacheBlock * cacheBlock
		blockEnd := blockStart + cacheBlock
		if size != 0 && blockEnd > size {
			blockEnd = size
		}
		copyEnd := min(end, blockEnd)
		if copyEnd <= pos {
			return nil, false
		}
		block := c.memBlocks[memBlockKey{entryKey: key, blockStart: blockStart}]
		if block == nil {
			return nil, false
		}
		inside := pos - blockStart
		need := copyEnd - pos
		if uint64(len(block.data)) < inside+need {
			return nil, false
		}
		copy(out[int(pos-offset):int(copyEnd-offset)], block.data[int(inside):int(inside+need)])
		c.memLRU.MoveToFront(block.elem)
		pos = copyEnd
	}
	return out, true
}

func (c *MediaCache) touchEntry(key string) {
	if !c.mu.TryLock() {
		return
	}
	if entry := c.index.Entries[key]; entry != nil {
		entry.LastAccessMS = time.Now().UnixMilli()
	}
	c.mu.Unlock()
}

func (c *MediaCache) readDiskBlocks(key string, offset, length uint64) ([]byte, bool, error) {
	c.mu.Lock()
	entry := c.index.Entries[key]
	if entry == nil || !rangeCovered(entry.Ranges, offset, length) {
		c.mu.Unlock()
		return nil, false, nil
	}
	readStart := offset
	readEnd := offset + length
	spanStart := offset / cacheBlock * cacheBlock
	spanEnd := (readEnd + cacheBlock - 1) / cacheBlock * cacheBlock
	if entry.Size != 0 && spanEnd > entry.Size {
		spanEnd = entry.Size
	}
	aligned := spanEnd > spanStart && rangeCovered(entry.Ranges, spanStart, spanEnd-spanStart)
	if aligned {
		readStart, readEnd = spanStart, spanEnd
	}
	pf, err := c.acquireFileLocked(entry)
	c.mu.Unlock()
	if err != nil {
		return nil, true, err
	}
	data := make([]byte, int(readEnd-readStart))
	n, readErr := pf.file.ReadAt(data, int64(readStart))
	c.releasePooledFile(pf)
	if readErr != nil && !(errors.Is(readErr, io.EOF) && n == len(data)) {
		return nil, true, readErr
	}
	if n != len(data) {
		return nil, true, io.ErrUnexpectedEOF
	}
	if aligned {
		for blockStart := spanStart; blockStart < spanEnd; blockStart += cacheBlock {
			blockEnd := min(blockStart+cacheBlock, spanEnd)
			c.putMemBlock(memBlockKey{entryKey: key, blockStart: blockStart}, data[int(blockStart-spanStart):int(blockEnd-spanStart)])
		}
	}
	c.touchEntry(key)
	return data[int(offset-readStart):int(offset-readStart+length)], true, nil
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

func (c *MediaCache) awaitFlightData(ctx context.Context, flight *cacheFlight, offset, length uint64) ([]byte, bool, error) {
	needEnd := offset + length
	if flight.start > offset || needEnd > flight.end {
		err := c.awaitFlight(ctx, flight)
		return nil, false, err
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
	var data []byte
	if enough {
		start := offset - flight.start
		data = append([]byte(nil), flight.buf[int(start):int(start+length)]...)
	}
	flight.mu.Unlock()

	if enough {
		c.releaseFlight(flight, true)
		return data, true, nil
	}
	c.releaseFlight(flight, false)
	if !finished {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	if flightErr != nil {
		return nil, false, flightErr
	}
	return nil, false, nil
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

func (c *MediaCache) ensureRangeMode(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, key string, offset, length uint64, demand, lowPriority, progressive bool) ([]byte, bool, error) {
	if length == 0 {
		return nil, false, nil
	}
	start := rangeStart(offset)
	end := (offset + length + cacheBlock - 1) / cacheBlock * cacheBlock
	if expectedSize != 0 && end > expectedSize {
		end = expectedSize
	}
	politeWaited := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, false, os.ErrClosed
		}
		entry := c.index.Entries[key]
		if entry != nil && rangeCovered(entry.Ranges, start, end-start) {
			c.mu.Unlock()
			return nil, false, nil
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
				return nil, false, err
			}
			continue
		}
		if flight == nil {
			continue
		}
		if created {
			go c.runFlight(flight, provider, libraryID, relativePath, revision, expectedSize)
		}
		var data []byte
		var early bool
		var err error
		if progressive {
			data, early, err = c.awaitFlightData(ctx, flight, offset, length)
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
			return nil, false, err
		}
		if early {
			return data, true, nil
		}
	}
}

// Read returns cached bytes when they fully cover the request, otherwise it
// fetches and durably caches the aligned blocks around the missing window.
func (c *MediaCache) Read(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, offset, length uint64) ([]byte, error) {
	return c.read(ctx, provider, libraryID, relativePath, revision, expectedSize, offset, length, false)
}

func (c *MediaCache) read(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, offset, length uint64, lowPriority bool) ([]byte, error) {
	if length == 0 {
		return []byte{}, nil
	}
	key := cacheKey(libraryID, relativePath, revision, expectedSize)
	for {
		effectiveSize := expectedSize
		c.mu.Lock()
		entry := c.index.Entries[key]
		if entry != nil && effectiveSize == 0 {
			effectiveSize = entry.Size
		}
		c.mu.Unlock()
		readLength := length
		if effectiveSize != 0 {
			if offset >= effectiveSize {
				return []byte{}, io.EOF
			}
			readLength = min(readLength, effectiveSize-offset)
		}
		if data, ok := c.readMemBlocks(key, offset, readLength, effectiveSize); ok {
			c.touchEntry(key)
			return data, nil
		}
		if data, hit, err := c.readDiskBlocks(key, offset, readLength); err != nil {
			return nil, err
		} else if hit {
			return data, nil
		}
		data, early, err := c.ensureRangeMode(ctx, provider, libraryID, relativePath, revision, effectiveSize, key, offset, readLength, !lowPriority, lowPriority, true)
		if err != nil {
			return nil, err
		}
		if early {
			return data, nil
		}
	}
}

func (c *MediaCache) prefetchRangeMode(ctx context.Context, provider Store, libraryID, relativePath, revision string, size uint64, start, end uint64, lowPriority bool) error {
	if end <= start {
		return nil
	}
	key := cacheKey(libraryID, relativePath, revision, size)
	_, _, err := c.ensureRangeMode(ctx, provider, libraryID, relativePath, revision, size, key, start, end-start, false, lowPriority, false)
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

func (c *MediaCache) newRangeReader(ctx context.Context, provider Store, libraryID, relPath, revision string, size uint64, lowPriority bool) *RangeReader {
	prefetchCtx, prefetchCancel := context.WithCancel(ctx)
	return &RangeReader{ctx: ctx, cache: c, provider: provider, libraryID: libraryID, relativePath: relPath, revision: revision, size: size, lowPriority: lowPriority, prefetchCtx: prefetchCtx, prefetchCancel: prefetchCancel}
}

func (c *MediaCache) backfillCachedRevision(libraryID, relPath, revision string, size uint64) {
	if !isImmutableMediaPath(relPath) {
		return
	}
	key := cacheKey(libraryID, relPath, revision, size)
	c.mu.Lock()
	if entry := c.index.Entries[key]; entry != nil && entry.Revision == "" {
		entry.Revision = revision
		c.markIndexDirtyLocked()
	}
	c.mu.Unlock()
}

func (c *MediaCache) openRangeReaderForPriority(ctx context.Context, provider Store, libraryID, relPath string, expectedSize uint64, lowPriority bool) (*RangeReader, error) {
	if isImmutableMediaPath(relPath) {
		c.mu.Lock()
		var best *cacheEntry
		for _, entry := range c.index.Entries {
			if entry.LibraryID != libraryID || entry.RelativePath != relPath || entry.Revision == "" || entry.Size == 0 {
				continue
			}
			if expectedSize != 0 && entry.Size != expectedSize {
				continue
			}
			if cacheKey(entry.LibraryID, entry.RelativePath, entry.Revision, entry.Size) != entry.Key {
				continue
			}
			_, fileErr := os.Stat(c.dataPath(entry.Key))
			if fileErr != nil {
				continue
			}
			if best == nil || entry.LastAccessMS > best.LastAccessMS {
				best = entry
			}
		}
		if best != nil {
			reader := c.newRangeReader(ctx, provider, libraryID, relPath, best.Revision, best.Size, lowPriority)
			c.mu.Unlock()
			return reader, nil
		}
		c.mu.Unlock()
		if cached, ok := provider.(interface {
			CachedStat(string) (string, int64, bool)
		}); ok {
			if rev, size, found := cached.CachedStat(relPath); found && size >= 0 && (expectedSize == 0 || uint64(size) == expectedSize) {
				c.backfillCachedRevision(libraryID, relPath, rev, uint64(size))
				return c.newRangeReader(ctx, provider, libraryID, relPath, rev, uint64(size), lowPriority), nil
			}
		}
	}
	rev, size, err := provider.Stat(ctx, relPath)
	if err != nil {
		return nil, err
	}
	if expectedSize != 0 && uint64(size) != expectedSize {
		return nil, fmt.Errorf("%w: remote object size changed", ErrIntegrity)
	}
	c.backfillCachedRevision(libraryID, relPath, rev, uint64(size))
	return c.newRangeReader(ctx, provider, libraryID, relPath, rev, uint64(size), lowPriority), nil
}

func needsTailProbe(relPath string) bool {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".ogg", ".oga", ".opus", ".m4a", ".mp4":
		return true
	default:
		return false
	}
}

func (c *MediaCache) prefetchTail(reader *RangeReader) {
	size := reader.size
	if !isImmutableMediaPath(reader.relativePath) || !needsTailProbe(reader.relativePath) || size <= cacheBlock {
		return
	}
	tailStart := rangeStart(size - 1)
	key := cacheKey(reader.libraryID, reader.relativePath, reader.revision, size)
	c.mu.Lock()
	entry := c.index.Entries[key]
	covered := entry != nil && rangeCovered(entry.Ranges, tailStart, size-tailStart)
	c.mu.Unlock()
	if covered {
		return
	}
	reader.mu.Lock()
	reader.tailWarmStarted = true
	reader.mu.Unlock()
	reader.prefetchWG.Add(1)
	if !c.spawnBackground(func() {
		defer reader.prefetchWG.Done()
		_ = c.prefetchRangeMode(reader.prefetchCtx, reader.provider, reader.libraryID, reader.relativePath, reader.revision, size, tailStart, size, false)
	}) {
		reader.prefetchWG.Done()
	}
}

func (c *MediaCache) openRangeReaderMode(ctx context.Context, provider Store, libraryID, relPath string, expectedSize uint64, lowPriority bool) (*RangeReader, error) {
	reader, err := c.openRangeReaderForPriority(ctx, provider, libraryID, relPath, expectedSize, lowPriority)
	if err == nil && !lowPriority {
		c.prefetchTail(reader)
	}
	return reader, err
}

func (c *MediaCache) OpenRangeReader(ctx context.Context, provider Store, libraryID, relPath string, expectedSize uint64) (*RangeReader, error) {
	return c.openRangeReaderMode(ctx, provider, libraryID, relPath, expectedSize, false)
}

func (c *MediaCache) OpenBackgroundRangeReader(ctx context.Context, provider Store, libraryID, relPath string, expectedSize uint64) (*RangeReader, error) {
	return c.openRangeReaderMode(ctx, provider, libraryID, relPath, expectedSize, true)
}

// RangeReader adapts cached ranged reads to ReaderAt/ReadSeekCloser.
type RangeReader struct {
	ctx                               context.Context
	cache                             *MediaCache
	provider                          Store
	libraryID, relativePath, revision string
	size                              uint64
	lowPriority                       bool

	mu                     sync.Mutex
	offset                 uint64
	readsStarted           bool
	lastReadEnd            uint64
	prefetchNext           uint64
	prefetchActive         bool
	prefetchStarted        bool
	prefetchIncludeCurrent bool
	firstBurstDone         bool
	warmUntil              uint64
	tailWarmStarted        bool
	closed                 bool
	prefetchCtx            context.Context
	prefetchCancel         context.CancelFunc
	prefetchWG             sync.WaitGroup
	closeOnce              sync.Once
}

func (r *RangeReader) Size() uint64     { return r.size }
func (r *RangeReader) Revision() string { return r.revision }
func (r *RangeReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("negative remote read offset")
	}
	if uint64(offset) >= r.size {
		return 0, io.EOF
	}
	data, err := r.cache.read(r.ctx, r.provider, r.libraryID, r.relativePath, r.revision, r.size, uint64(offset), min(uint64(len(p)), r.size-uint64(offset)), r.lowPriority)
	if err != nil {
		return 0, err
	}
	copy(p, data)
	if len(data) < len(p) {
		return len(data), io.EOF
	}
	return len(data), nil
}
func (r *RangeReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	offset := r.offset
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return 0, os.ErrClosed
	}
	n, err := r.ReadAt(p, int64(offset))
	r.mu.Lock()
	if r.offset == offset {
		r.offset += uint64(n)
	}
	if n != 0 {
		firstInLeadingBlock := !r.readsStarted && offset < cacheBlock
		sequential := r.readsStarted && offset == r.lastReadEnd
		r.readsStarted = true
		r.lastReadEnd = offset + uint64(n)
		if !r.lowPriority && (firstInLeadingBlock || sequential) {
			r.triggerPrefetchLocked(false)
		}
	}
	r.mu.Unlock()
	return n, err
}
func (r *RangeReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var absolute int64
	switch whence {
	case io.SeekStart:
		absolute = offset
	case io.SeekCurrent:
		absolute = int64(r.offset) + offset
	case io.SeekEnd:
		absolute = int64(r.size) + offset
	default:
		return 0, fmt.Errorf("invalid seek whence")
	}
	if absolute < 0 {
		return 0, fmt.Errorf("negative remote seek position")
	}
	next := uint64(absolute)
	if next != r.offset {
		r.offset = next
		r.lastReadEnd = next
		r.prefetchNext = rangeStart(next) + cacheBlock
	}
	return absolute, nil
}

func (r *RangeReader) triggerPrefetchLocked(force bool) {
	if r.closed || r.prefetchActive {
		return
	}
	nextBlock := rangeStart(r.offset)
	if !force {
		nextBlock += cacheBlock
	}
	if r.prefetchNext < nextBlock {
		r.prefetchNext = nextBlock
	}
	windowEnd := min(r.offset+prefetchWindow, r.size)
	if r.lowPriority {
		windowEnd = min(r.warmUntil, r.size)
	} else if r.warmUntil > windowEnd {
		windowEnd = min(r.warmUntil, r.size)
	}
	if r.prefetchNext >= windowEnd {
		return
	}
	startBoost := !r.prefetchStarted
	if !force && !startBoost && windowEnd-r.prefetchNext < firstPrefetchBytes {
		return
	}
	r.prefetchStarted = true
	r.prefetchIncludeCurrent = force
	r.prefetchActive = true
	r.prefetchWG.Add(1)
	if !r.cache.spawnBackground(func() { r.prefetchWorker() }) {
		r.prefetchActive = false
		r.prefetchWG.Done()
	}
}

func (c *MediaCache) spawnBackground(work func()) bool {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	c.wg.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.wg.Done()
		work()
	}()
	return true
}

func (r *RangeReader) prefetchWorker() {
	defer r.prefetchWG.Done()
	if !r.lowPriority {
		select {
		case r.cache.prefetchSem <- struct{}{}:
			defer func() { <-r.cache.prefetchSem }()
		case <-r.prefetchCtx.Done():
			r.mu.Lock()
			r.prefetchActive = false
			r.mu.Unlock()
			return
		case <-r.cache.closeCh:
			r.mu.Lock()
			r.prefetchActive = false
			r.mu.Unlock()
			return
		}
	}
	for {
		r.mu.Lock()
		if r.closed {
			r.prefetchActive = false
			r.mu.Unlock()
			return
		}
		nextBlock := (r.offset/cacheBlock + 1) * cacheBlock
		if !r.prefetchIncludeCurrent && r.prefetchNext < nextBlock {
			r.prefetchNext = nextBlock
		}
		windowEnd := min(r.offset+prefetchWindow, r.size)
		if r.lowPriority {
			windowEnd = min(r.warmUntil, r.size)
		} else if r.warmUntil > windowEnd {
			windowEnd = min(r.warmUntil, r.size)
		}
		if r.prefetchNext >= windowEnd {
			r.prefetchActive = false
			r.mu.Unlock()
			return
		}
		start := r.prefetchNext
		r.prefetchIncludeCurrent = false
		chunkBytes := uint64(nextPrefetchBytes)
		if !r.firstBurstDone {
			chunkBytes = firstPrefetchBytes
		}
		end := min(start+chunkBytes, windowEnd)
		r.prefetchNext = end
		if !r.firstBurstDone {
			r.firstBurstDone = true
		}
		r.mu.Unlock()
		if err := r.cache.prefetchRangeMode(r.prefetchCtx, r.provider, r.libraryID, r.relativePath, r.revision, r.size, start, end, r.lowPriority); err != nil {
			r.mu.Lock()
			r.prefetchActive = false
			r.mu.Unlock()
			return
		}
	}
}

func (r *RangeReader) warmTailLocked() {
	if r.tailWarmStarted || r.closed || r.size <= cacheBlock || !needsTailProbe(r.relativePath) {
		return
	}
	r.tailWarmStarted = true
	tailStart := rangeStart(r.size - 1)
	r.prefetchWG.Add(1)
	if !r.cache.spawnBackground(func() {
		defer r.prefetchWG.Done()
		_ = r.cache.prefetchRangeMode(r.prefetchCtx, r.provider, r.libraryID, r.relativePath, r.revision, r.size, tailStart, r.size, r.lowPriority)
	}) {
		r.prefetchWG.Done()
	}
}

// WarmAhead starts background caching bytes ahead of the current sequential
// read position. It is safe to call before playback of the next object starts.
func (r *RangeReader) WarmAhead(bytes uint64) {
	r.mu.Lock()
	if !r.closed && bytes != 0 {
		end := r.offset + bytes
		if end < r.offset || end > r.size {
			end = r.size
		}
		if end > r.warmUntil {
			r.warmUntil = end
		}
		if start := rangeStart(r.offset); r.prefetchNext > start {
			r.prefetchNext = start
		}
		r.triggerPrefetchLocked(true)
		r.warmTailLocked()
	}
	r.mu.Unlock()
}

func (r *RangeReader) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		r.prefetchCancel()
		r.prefetchWG.Wait()
	})
	return nil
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
