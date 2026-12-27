package remote

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

func (c *MediaCache) newRangeReader(ctx context.Context, provider Store, libraryID, relPath, revision string, size uint64, lowPriority bool) *RangeReader {
	prefetchCtx, prefetchCancel := context.WithCancel(ctx)
	return &RangeReader{
		ctx:            ctx,
		cache:          c,
		provider:       provider,
		libraryID:      libraryID,
		relativePath:   relPath,
		revision:       revision,
		size:           size,
		key:            cacheKey(libraryID, relPath, revision, size),
		lowPriority:    lowPriority,
		prefetchCtx:    prefetchCtx,
		prefetchCancel: prefetchCancel,
	}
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
	c.mu.Lock()
	entry := c.index.Entries[reader.key]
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
	key                               string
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

func (r *RangeReader) Size() uint64 { return r.size }

func (r *RangeReader) Revision() string { return r.revision }

func (r *RangeReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("negative remote read offset")
	}
	if uint64(offset) >= r.size {
		return 0, io.EOF
	}
	length := min(uint64(len(p)), r.size-uint64(offset))
	n, err := r.cache.readInto(r.ctx, r.provider, r.libraryID, r.relativePath, r.revision, r.size, r.key, uint64(offset), length, r.lowPriority, p)
	if err != nil {
		return 0, err
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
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
