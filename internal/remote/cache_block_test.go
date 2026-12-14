package remote

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

type rangeCountingStore struct {
	Store
	reads atomic.Int64
}

func (s *rangeCountingStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	s.reads.Add(1)
	return s.Store.ReadRange(ctx, path, off, n)
}

func TestScatteredSmallReadsFetchWholeBlocks(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	data := make([]byte, 3*cacheBlock+123)
	for i := range data {
		data[i] = byte(i * 7)
	}
	if err := os.MkdirAll(filepath.Join(root, "stems", "h"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "stems", "h", "vocals.ogg"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	store := &rangeCountingStore{Store: NewFileStore(root)}
	cache := NewMediaCache(t.TempDir(), 0)
	t.Cleanup(func() { _ = cache.Close() })
	reader, err := cache.OpenRangeReader(ctx, store, "lib", "stems/h/vocals.ogg", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	// Walk back from the end in small steps, as an Ogg length probe does.
	buf := make([]byte, 51)
	for off := int64(len(data)) - 51; off > int64(len(data))-200000; off -= 4500 {
		if _, err := reader.ReadAt(buf, off); err != nil && err != io.EOF {
			t.Fatal(err)
		}
		if !bytes.Equal(buf, data[off:off+51]) {
			t.Fatalf("bytes at %d differ", off)
		}
	}
	straddle := make([]byte, 100)
	if _, err := reader.ReadAt(straddle, cacheBlock-50); err != nil || !bytes.Equal(straddle, data[cacheBlock-50:cacheBlock+50]) {
		t.Fatalf("read across a block boundary: %v", err)
	}
	if n := store.reads.Load(); n > 3 {
		t.Fatalf("%d remote reads for scattered small reads, want at most 3", n)
	}
}
