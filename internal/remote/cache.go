package remote

import (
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
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const DefaultCacheBytesLimit uint64 = 2 * 1024 * 1024 * 1024

type cacheEntry struct {
	Key          string      `json:"key"`
	LibraryID    string      `json:"library_id"`
	RelativePath string      `json:"relative_path"`
	Revision     string      `json:"revision"`
	Size         uint64      `json:"size"`
	Ranges       [][2]uint64 `json:"ranges"`
	LastAccessMS int64       `json:"last_access_ms"`
}
type cacheIndex struct {
	Entries map[string]*cacheEntry `json:"entries"`
	Pins    map[string]bool        `json:"pins"`
}

// MediaCache is a JSON-indexed sparse-file LRU cache. Pins are path-based so
// pinning before the first read still protects the object when downloaded.
type MediaCache struct {
	mu    sync.Mutex
	dir   string
	limit uint64
	index cacheIndex
}

func NewMediaCache(dir string, limit uint64) *MediaCache {
	if limit == 0 {
		limit = DefaultCacheBytesLimit
	}
	c := &MediaCache{dir: dir, limit: limit, index: cacheIndex{Entries: map[string]*cacheEntry{}, Pins: map[string]bool{}}}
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
	if length == 0 {
		return true
	}
	end := offset + length
	for _, r := range normalizeRanges(ranges) {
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
	return false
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
	if info, statErr := file.Stat(); statErr != nil || uint64(info.Size()) != entry.Size {
		if statErr == nil {
			statErr = file.Truncate(int64(entry.Size))
		}
		if statErr != nil {
			_ = file.Close()
			return nil, statErr
		}
	}
	return file, nil
}

func readStoreRange(ctx context.Context, store Store, path string, off, n int64) ([]byte, error) {
	r, err := store.ReadRange(ctx, path, off, n)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// Read returns cached bytes when they fully cover the request, otherwise it
// fetches and durably caches the missing window.
func (c *MediaCache) Read(ctx context.Context, provider Store, libraryID, relativePath, revision string, expectedSize uint64, offset, length uint64) ([]byte, error) {
	if length == 0 {
		return []byte{}, nil
	}
	if expectedSize != 0 && offset >= expectedSize {
		return []byte{}, io.EOF
	}
	if expectedSize != 0 && offset+length > expectedSize {
		length = expectedSize - offset
	}
	key := cacheKey(libraryID, relativePath, revision, expectedSize)
	c.mu.Lock()
	if entry := c.index.Entries[key]; entry != nil && rangeCovered(entry.Ranges, offset, length) {
		file, err := c.ensureFile(entry)
		if err == nil {
			data := make([]byte, length)
			n, readErr := file.ReadAt(data, int64(offset))
			_ = file.Close()
			if readErr == nil || errors.Is(readErr, io.EOF) {
				entry.LastAccessMS = time.Now().UnixMilli()
				_ = c.saveLocked()
				c.mu.Unlock()
				return data[:n], nil
			}
			err = readErr
		}
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Unlock()
	chunk, err := readStoreRange(ctx, provider, relativePath, int64(offset), int64(length))
	if err != nil {
		return nil, err
	}
	if uint64(len(chunk)) > length {
		return nil, fmt.Errorf("%w: provider returned too many range bytes", ErrIntegrity)
	}
	if expectedSize == 0 {
		expectedSize = offset + uint64(len(chunk))
		key = cacheKey(libraryID, relativePath, revision, expectedSize)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.index.Entries[key]
	if entry == nil {
		entry = &cacheEntry{Key: key, LibraryID: libraryID, RelativePath: relativePath, Revision: revision, Size: expectedSize}
		c.index.Entries[key] = entry
	}
	file, err := c.ensureFile(entry)
	if err == nil && len(chunk) != 0 {
		_, err = file.WriteAt(chunk, int64(offset))
	}
	if file != nil {
		_ = file.Close()
	}
	if err != nil {
		return nil, err
	}
	entry.Ranges = normalizeRanges(append(entry.Ranges, [2]uint64{offset, offset + uint64(len(chunk))}))
	entry.LastAccessMS = time.Now().UnixMilli()
	if err := c.saveLocked(); err != nil {
		return nil, err
	}
	c.evictLocked()
	return append([]byte(nil), chunk...), nil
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
	err := c.saveLocked()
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
func (c *MediaCache) IsPinned(libraryID, relativePath string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.index.Pins[pinKey(libraryID, relativePath)]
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
func (c *MediaCache) Limit() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit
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
		_ = os.Remove(c.dataPath(key))
		delete(c.index.Entries, key)
	}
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
	for _, entry := range entries {
		if used <= c.limit {
			break
		}
		if !c.pinnedLocked(entry) {
			c.removeEntryLocked(entry.Key)
			used -= min(used, entry.Size)
		}
	}
	_ = c.saveLocked()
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
	return c.saveLocked()
}

// Reconcile drops corrupt entries and files no entry references.
func (c *MediaCache) Reconcile(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	known := map[string]bool{"index.json": true}
	for key, entry := range c.index.Entries {
		known[entry.Key+".cache"] = true
		info, err := os.Stat(c.dataPath(entry.Key))
		if err != nil || uint64(info.Size()) != entry.Size {
			c.removeEntryLocked(key)
		}
	}
	files, readErr := os.ReadDir(c.dir)
	if readErr == nil {
		for _, file := range files {
			if !file.IsDir() && !known[file.Name()] {
				_ = os.Remove(filepath.Join(c.dir, file.Name()))
			}
		}
	}
	return errors.Join(readErr, c.saveLocked())
}
func (c *MediaCache) OpenRangeReader(ctx context.Context, provider Store, libraryID, relPath string, expectedSize uint64) (io.ReadSeekCloser, error) {
	rev, size, err := provider.Stat(ctx, relPath)
	if err != nil {
		return nil, err
	}
	if expectedSize != 0 && uint64(size) != expectedSize {
		return nil, fmt.Errorf("%w: remote object size changed", ErrIntegrity)
	}
	return NewRangeReader(ctx, c, provider, libraryID, relPath, rev, uint64(size)), nil
}

// RangeReader adapts cached ranged reads to ReaderAt/ReadSeekCloser.
type RangeReader struct {
	ctx                               context.Context
	cache                             *MediaCache
	provider                          Store
	libraryID, relativePath, revision string
	size, offset                      uint64
}

func NewRangeReader(ctx context.Context, cache *MediaCache, provider Store, libraryID, relativePath, revision string, size uint64) *RangeReader {
	return &RangeReader{ctx: ctx, cache: cache, provider: provider, libraryID: libraryID, relativePath: relativePath, revision: revision, size: size}
}
func (r *RangeReader) Size() uint64 { return r.size }
func (r *RangeReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("negative remote read offset")
	}
	if uint64(offset) >= r.size {
		return 0, io.EOF
	}
	data, err := r.cache.Read(r.ctx, r.provider, r.libraryID, r.relativePath, r.revision, r.size, uint64(offset), min(uint64(len(p)), r.size-uint64(offset)))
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
	n, err := r.ReadAt(p, int64(r.offset))
	r.offset += uint64(n)
	return n, err
}
func (r *RangeReader) Seek(offset int64, whence int) (int64, error) {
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
	r.offset = uint64(absolute)
	return absolute, nil
}
func (r *RangeReader) Close() error { return nil }
