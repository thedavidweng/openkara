package remote

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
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

// CacheKey is the exact compatibility tuple framing used by remote-state.db.
func CacheKey(libraryID, relativePath, providerRevision string, expectedSize uint64) string {
	var framed []byte
	framed = append(framed, "library_id="...)
	framed = append(framed, libraryID...)
	framed = append(framed, '\n')
	framed = append(framed, "relative_path="...)
	framed = append(framed, relativePath...)
	framed = append(framed, '\n')
	framed = append(framed, "provider_revision="...)
	framed = append(framed, providerRevision...)
	framed = append(framed, '\n')
	framed = append(framed, "expected_size="...)
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], expectedSize)
	framed = append(framed, size[:]...)
	sum := sha256.Sum256(framed)
	return hex.EncodeToString(sum[:])
}

type byteRanges [][2]uint64

func parseRanges(raw string) (byteRanges, error) {
	if raw == "" {
		return byteRanges{}, nil
	}
	var ranges byteRanges
	if err := json.Unmarshal([]byte(raw), &ranges); err != nil {
		return nil, err
	}
	return normalizeRanges(ranges), nil
}

func rangesJSON(ranges byteRanges) string {
	data, _ := json.Marshal(normalizeRanges(ranges))
	return string(data)
}

func normalizeRanges(input byteRanges) byteRanges {
	if len(input) == 0 {
		return byteRanges{}
	}
	ranges := append(byteRanges(nil), input...)
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i][0] == ranges[j][0] {
			return ranges[i][1] < ranges[j][1]
		}
		return ranges[i][0] < ranges[j][0]
	})
	out := make(byteRanges, 0, len(ranges))
	for _, r := range ranges {
		if r[1] == 0 {
			continue
		}
		if len(out) == 0 {
			out = append(out, r)
			continue
		}
		last := &out[len(out)-1]
		lastEnd := (*last)[0] + (*last)[1]
		if r[0] <= lastEnd {
			end := r[0] + r[1]
			if end > lastEnd {
				(*last)[1] = end - (*last)[0]
			}
		} else {
			out = append(out, r)
		}
	}
	return out
}

func rangeCovered(ranges byteRanges, offset, length uint64) bool {
	if length == 0 {
		return true
	}
	end := offset + length
	for _, r := range normalizeRanges(ranges) {
		if r[0] > offset {
			return false
		}
		coveredEnd := r[0] + r[1]
		if coveredEnd >= end {
			return true
		}
		if coveredEnd > offset {
			offset = coveredEnd
		}
	}
	return false
}

// MediaCache stores sparse remote object bytes in <app-data>/remote-cache and
// their catalog in remote-state.db. Catalog entries are authoritative;
// startup reconciliation deletes mismatched or orphan bytes.
type MediaCache struct {
	mu      sync.Mutex
	dir     string
	control *ControlDB
	limit   uint64
}

func NewMediaCache(dir string, control *ControlDB, limit uint64) *MediaCache {
	if limit == 0 {
		limit = DefaultCacheBytesLimit
	}
	return &MediaCache{dir: dir, control: control, limit: limit}
}

func (c *MediaCache) SetLimit(bytes uint64) {
	c.mu.Lock()
	c.limit = bytes
	c.mu.Unlock()
}

func (c *MediaCache) Limit() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit
}

func (c *MediaCache) dataPath(key string) string {
	return filepath.Join(c.dir, key+".cache")
}

func (c *MediaCache) entry(ctx context.Context, libraryID, relativePath, revision string, expectedSize uint64) (CacheEntryRow, error) {
	key := CacheKey(libraryID, relativePath, revision, expectedSize)
	entry, exists, err := c.control.GetCacheEntry(ctx, key)
	if err != nil {
		return CacheEntryRow{}, err
	}
	if !exists {
		entry = CacheEntryRow{
			CacheKey:             key,
			LibraryID:            libraryID,
			RelativePath:         relativePath,
			ProviderRevision:     stringPointerOrNil(revision),
			ExpectedSize:         expectedSize,
			DownloadedRangesJSON: "[]",
			DataPath:             c.dataPath(key),
		}
		if count, countErr := c.control.CountCachePins(ctx, libraryID, relativePath); countErr == nil {
			entry.PinnedCount = count
		}
	}
	return entry, nil
}

func stringPointerOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (c *MediaCache) ensureFile(entry CacheEntryRow) (*os.File, error) {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(entry.DataPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if uint64(info.Size()) != entry.ExpectedSize {
		if err := file.Truncate(int64(entry.ExpectedSize)); err != nil {
			_ = file.Close()
			return nil, err
		}
	}
	return file, nil
}

// Read returns exactly length bytes unless the remote object ends first. It
// serves covered bytes locally and otherwise fetches the requested window
// through the provider before caching it atomically in the sparse file.
func (c *MediaCache) Read(ctx context.Context, provider StorageProvider, libraryID, relativePath, revision string, expectedSize uint64, offset, length uint64) ([]byte, error) {
	if length == 0 {
		return []byte{}, nil
	}
	if expectedSize != 0 && offset >= expectedSize {
		return []byte{}, io.EOF
	}
	if expectedSize != 0 && offset+length > expectedSize {
		length = expectedSize - offset
	}
	c.mu.Lock()
	entry, err := c.entry(ctx, libraryID, relativePath, revision, expectedSize)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	file, err := c.ensureFile(entry)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	ranges, err := parseRanges(entry.DownloadedRangesJSON)
	if err != nil {
		ranges = nil
	}
	covered := entry.Complete || rangeCovered(ranges, offset, length)
	c.mu.Unlock()

	if !covered {
		chunk, meta, err := provider.GetRange(ctx, relativePath, offset, length)
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		if uint64(len(chunk)) > length {
			_ = file.Close()
			return nil, fmt.Errorf("%w: provider returned too many range bytes", ErrIntegrity)
		}
		if expectedSize == 0 {
			expectedSize = meta.Size
			if expectedSize < offset+uint64(len(chunk)) {
				expectedSize = offset + uint64(len(chunk))
			}
		}
		c.mu.Lock()
		entry, err = c.entry(ctx, libraryID, relativePath, revision, expectedSize)
		if err == nil {
			if uint64(len(chunk)) != 0 {
				if _, writeErr := file.WriteAt(chunk, int64(offset)); writeErr != nil {
					err = writeErr
				}
			}
			if err == nil {
				ranges, _ = parseRanges(entry.DownloadedRangesJSON)
				ranges = normalizeRanges(append(ranges, [2]uint64{offset, uint64(len(chunk))}))
				entry.DownloadedRangesJSON = rangesJSON(ranges)
				entry.ExpectedSize = expectedSize
				entry.Complete = expectedSize != 0 && rangeCovered(ranges, 0, expectedSize)
				entry.LastAccessAtMS = time.Now().UnixMilli()
				if entry.Complete {
					now := time.Now().UnixMilli()
					entry.VerifiedAtMS = &now
				}
				err = c.control.UpsertCacheEntry(ctx, entry)
			}
		}
		c.mu.Unlock()
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		defer func() { _ = c.evictIfNeeded(context.Background()) }()
		return append([]byte(nil), chunk...), nil
	}
	defer file.Close()
	data := make([]byte, length)
	n, err := file.ReadAt(data, int64(offset))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	data = data[:n]
	c.mu.Lock()
	entry.LastAccessAtMS = time.Now().UnixMilli()
	_ = c.control.UpsertCacheEntry(ctx, entry)
	c.mu.Unlock()
	return data, nil
}

func (c *MediaCache) Pin(ctx context.Context, libraryID, songID, relativePath string) error {
	return c.control.AddCachePin(ctx, libraryID, songID, relativePath)
}

func (c *MediaCache) Unpin(ctx context.Context, libraryID, songID, relativePath string) error {
	return c.control.RemoveCachePin(ctx, libraryID, songID, relativePath)
}

func (c *MediaCache) Stats(ctx context.Context) (model.RemoteCacheStats, error) {
	entries, err := c.control.ListCacheEntries(ctx)
	if err != nil {
		return model.RemoteCacheStats{}, err
	}
	stats := model.RemoteCacheStats{LimitBytes: c.Limit(), EntryCount: len(entries)}
	for _, entry := range entries {
		info, err := os.Stat(entry.DataPath)
		if err == nil {
			stats.UsedBytes += uint64(info.Size())
		}
		if entry.PinnedCount > 0 {
			stats.PinnedCount++
		}
	}
	return stats, nil
}

func (c *MediaCache) Clear(ctx context.Context) error {
	entries, err := c.control.ListCacheEntries(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.PinnedCount != 0 {
			continue
		}
		_ = os.Remove(entry.DataPath)
		if err := c.control.DeleteCacheEntry(ctx, entry.CacheKey); err != nil {
			return err
		}
	}
	return nil
}

func (c *MediaCache) evictIfNeeded(ctx context.Context) error {
	stats, err := c.Stats(ctx)
	if err != nil || stats.UsedBytes <= c.Limit() {
		return err
	}
	entries, err := c.control.ListCacheEntries(ctx)
	if err != nil {
		return err
	}
	used := stats.UsedBytes
	for _, entry := range entries {
		if used <= c.Limit() {
			break
		}
		if entry.PinnedCount != 0 {
			continue
		}
		info, statErr := os.Stat(entry.DataPath)
		if statErr != nil {
			_ = c.control.DeleteCacheEntry(ctx, entry.CacheKey)
			continue
		}
		if err := os.Remove(entry.DataPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := c.control.DeleteCacheEntry(ctx, entry.CacheKey); err != nil {
			return err
		}
		used -= minUint64(used, uint64(info.Size()))
	}
	return nil
}

func minUint64(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}

// Reconcile startup state: rows whose files are absent or wrong-length are
// removed, and cache files without catalog rows are deleted.
func (c *MediaCache) Reconcile(ctx context.Context) error {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	entries, err := c.control.ListCacheEntries(ctx)
	if err != nil {
		return err
	}
	known := make(map[string]bool)
	for _, entry := range entries {
		known[filepath.Base(entry.DataPath)] = true
		info, err := os.Stat(entry.DataPath)
		if err != nil || uint64(info.Size()) != entry.ExpectedSize {
			_ = os.Remove(entry.DataPath)
			if err := c.control.DeleteCacheEntry(ctx, entry.CacheKey); err != nil {
				return err
			}
		}
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".cache" {
			continue
		}
		if !known[file.Name()] {
			_ = os.Remove(filepath.Join(c.dir, file.Name()))
		}
	}
	return nil
}

// RangeReader is a read/seek/reader-at adapter suitable for direct streaming
// playback. Every miss goes through MediaCache, so sequential playback
// naturally populates the offline cache.
type RangeReader struct {
	ctx          context.Context
	cache        *MediaCache
	provider     StorageProvider
	libraryID    string
	relativePath string
	revision     string
	size         uint64
	offset       uint64
	chunkSize    uint64
}

func NewRangeReader(ctx context.Context, cache *MediaCache, provider StorageProvider, libraryID, relativePath, revision string, size uint64) *RangeReader {
	return &RangeReader{ctx: ctx, cache: cache, provider: provider, libraryID: libraryID, relativePath: relativePath, revision: revision, size: size, chunkSize: 8 << 20}
}

func (r *RangeReader) Size() uint64 { return r.size }

func (r *RangeReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("negative remote read offset")
	}
	if uint64(offset) >= r.size {
		return 0, io.EOF
	}
	want := uint64(len(p))
	if uint64(offset)+want > r.size {
		want = r.size - uint64(offset)
	}
	data, err := r.cache.Read(r.ctx, r.provider, r.libraryID, r.relativePath, r.revision, r.size, uint64(offset), want)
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
