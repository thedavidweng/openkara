package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type latencyDriveMetrics struct {
	metaRequests  atomic.Int64
	mediaRequests atomic.Int64
	mediaBytes    atomic.Int64
}

func newLatencyDrive(t *testing.T, rtt time.Duration, bytesPerSec float64) (*fakeDrive, *GoogleDriveProvider, *latencyDriveMetrics) {
	t.Helper()
	fake := newFakeDrive()
	metrics := &latencyDriveMetrics{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rtt > 0 {
			select {
			case <-time.After(rtt):
			case <-r.Context().Done():
				return
			}
		}
		if r.URL.Query().Get("alt") == "media" && strings.HasPrefix(r.URL.Path, "/drive/v3/files/") {
			metrics.mediaRequests.Add(1)
			id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/drive/v3/files/"))
			fake.mu.Lock()
			file := fake.files[id]
			fake.mu.Unlock()
			if file == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rec := &countingResponseWriter{ResponseWriter: w}
			http.ServeContent(rec, r, file.name, time.Time{}, bytes.NewReader(file.data))
			if rec.bytes > 0 {
				metrics.mediaBytes.Add(rec.bytes)
				if bytesPerSec > 0 {
					xfer := time.Duration(float64(rec.bytes) / bytesPerSec * float64(time.Second))
					select {
					case <-time.After(xfer):
					case <-r.Context().Done():
					}
				}
			}
			return
		}
		metrics.metaRequests.Add(1)
		fake.serveHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	provider := NewGoogleDriveProvider("OpenKara/Library", staticTokenProvider("token"), server.Client())
	provider.apiBase = server.URL
	provider.uploadBase = server.URL
	return fake, provider, metrics
}

type countingResponseWriter struct {
	http.ResponseWriter
	bytes int64
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

func cacheRangeCovered(cache *MediaCache, key string, offset, length uint64) bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry := cache.index.Entries[key]
	return entry != nil && rangeCovered(entry.Ranges, offset, length)
}

func TestGoogleDriveStreamingEndToEndLatencyAndStalls(t *testing.T) {
	// Realistic Google Drive API latency: 60ms RTT per HTTP request, 10 MB/s media throughput.
	const rtt = 60 * time.Millisecond
	const bw = 10 * 1024 * 1024 // 10 MB/s

	fake, provider, metrics := newLatencyDrive(t, rtt, bw)
	root := fake.addFolder("root", "OpenKara", "2025-01-01T00:00:00Z")
	libFolder := fake.addFolder(root, "Library", "2025-01-01T00:00:00Z")
	media := fake.addFolder(libFolder, "media", "2025-01-01T00:00:00Z")

	const fileSize = 4 << 20
	payload := make([]byte, fileSize)
	for i := range payload {
		payload[i] = byte((i * 31) & 0xff)
	}
	fake.addFile(media, "deadbeef.flac", payload, "2025-01-01T00:00:00Z", "2025-01-01T00:00:00Z")

	ctx := context.Background()
	mc := NewMediaCache(t.TempDir(), 0)
	t.Cleanup(func() { _ = mc.Close() })

	// Simulate library startup index warmup.
	provider.WarmMediaIndex(ctx)

	// 1. Cold-start first audio (warmed Drive index -> 0 meta reqs, 1 fast-start 256 KiB media req).
	metrics.metaRequests.Store(0)
	metrics.mediaRequests.Store(0)
	reader, err := mc.OpenRangeReader(ctx, provider, "lib1", "media/deadbeef.flac", 0)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 64<<10)
	if _, err := io.ReadFull(reader, head); err != nil {
		t.Fatal(err)
	}
	coldMeta := metrics.metaRequests.Load()
	coldMedia := metrics.mediaRequests.Load()
	key := cacheKey("lib1", "media/deadbeef.flac", reader.Revision(), reader.Size())

	// 2. Mid-playback sequential streaming of the remaining file. Every read
	// must already be backed by the cache; if read-ahead stops running in front
	// of playback, the bounded wait fails before the read can demand-fetch.
	buf := make([]byte, 64<<10)
	offset := len(head)
	for offset < fileSize {
		need := min(len(buf), fileSize-offset)
		// The extra block keeps playback from catching the prefetch frontier at a block boundary.
		aheadNeed := min(len(buf)+cacheBlock, fileSize-offset)
		waitForStreamingTest(t, 10*time.Second, func() bool {
			return cacheRangeCovered(mc, key, uint64(offset), uint64(aheadNeed))
		}, fmt.Sprintf("prefetch to run ahead of playback at offset %d", offset))
		n, rerr := reader.Read(buf[:need])
		if rerr != nil {
			t.Fatal(rerr)
		}
		if n != need {
			t.Fatalf("read %d bytes at offset %d, want %d", n, offset, need)
		}
		if !bytes.Equal(buf[:n], payload[offset:offset+n]) {
			t.Fatalf("streamed bytes corrupted at offset %d", offset)
		}
		offset += n
	}
	_ = reader.Close()
	totalMeta := metrics.metaRequests.Load()
	totalMedia := metrics.mediaRequests.Load()

	// 3. Warm-cache replay startup (0 network calls).
	metrics.metaRequests.Store(0)
	metrics.mediaRequests.Store(0)
	warmReader, err := mc.OpenRangeReader(ctx, provider, "lib1", "media/deadbeef.flac", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(warmReader, head); err != nil {
		t.Fatal(err)
	}
	warmMeta := metrics.metaRequests.Load()
	warmMedia := metrics.mediaRequests.Load()
	_ = warmReader.Close()

	t.Logf("COLD first audio: meta_reqs=%d, media_reqs=%d", coldMeta, coldMedia)
	t.Logf("STREAMING 4MiB: total_meta=%d, total_media=%d", totalMeta, totalMedia)
	t.Logf("WARM REPLAY: meta_reqs=%d, media_reqs=%d", warmMeta, warmMedia)

	if coldMeta != 0 {
		t.Fatalf("warmed Drive index cold open made %d metadata requests, want 0", coldMeta)
	}
	if coldMedia != 1 {
		t.Fatalf("cold first audio made %d media requests, want 1", coldMedia)
	}
	if totalMeta != 0 {
		t.Fatalf("4 MiB streaming made %d metadata requests, want 0", totalMeta)
	}
	if warmMeta != 0 || warmMedia != 0 {
		t.Fatalf("warm replay made meta=%d media=%d network requests, want 0/0", warmMeta, warmMedia)
	}
}

// Exercise the original playback budget independently of the host scheduler.
// The Drive integration test above checks real HTTP and cache coverage. This
// in-memory transport also charges for each chunk before returning its bytes.
type pacedStreamingStore struct{ *streamingTestStore }

func (s pacedStreamingStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	body, err := s.streamingTestStore.ReadRange(ctx, path, off, n)
	if err != nil {
		return nil, err
	}
	return pacedStreamingBody{body}, nil
}

type pacedStreamingBody struct{ io.ReadCloser }

func (b pacedStreamingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	time.Sleep(time.Duration(n) * time.Second / (10 << 20)) // 10 MiB/s
	return n, err
}

func TestStreamingReadStallBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := streamingTestData(4 << 20)
		store := pacedStreamingStore{newStreamingTestStore(data, 60*time.Millisecond)}
		cache := NewMediaCache(t.TempDir(), 0)
		defer cache.Close()
		reader, err := cache.OpenRangeReader(t.Context(), store, "lib", "media/song.flac", uint64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		buf := make([]byte, 64<<10)
		for offset := 0; offset < len(data); offset += len(buf) {
			if offset != 0 {
				time.Sleep(25 * time.Millisecond)
			}
			start := time.Now()
			if _, err := io.ReadFull(reader, buf); err != nil {
				t.Fatal(err)
			}
			if stall := time.Since(start); offset != 0 && stall > 100*time.Millisecond {
				t.Fatalf("playback stalled %v at offset %d, want <= 100ms", stall, offset)
			}
			if !bytes.Equal(buf, data[offset:offset+len(buf)]) {
				t.Fatalf("incorrect playback bytes at offset %d", offset)
			}
		}
	})
}

func TestGoogleDriveWarmMediaEnablesZeroRTTStemClickToPlay(t *testing.T) {
	const rtt = 60 * time.Millisecond
	const bw = 10 * 1024 * 1024

	fake, provider, metrics := newLatencyDrive(t, rtt, bw)
	root := fake.addFolder("root", "OpenKara", "2025-01-01T00:00:00Z")
	libFolder := fake.addFolder(root, "Library", "2025-01-01T00:00:00Z")
	stemsRoot := fake.addFolder(libFolder, "stems", "2025-01-01T00:00:00Z")
	songStems := fake.addFolder(stemsRoot, "song1", "2025-01-01T00:00:00Z")

	payload := make([]byte, 1<<20) // 1 MiB Ogg stem
	for i := range payload {
		payload[i] = byte((i * 19) & 0xff)
	}
	fake.addFile(songStems, "vocals.ogg", payload, "2025-01-01T00:00:00Z", "2025-01-01T00:00:00Z")
	fake.addFile(songStems, "accompaniment.ogg", payload, "2025-01-01T00:00:00Z", "2025-01-01T00:00:00Z")

	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-warm-click")
	setDriveRegistration(t, svc, lib.ID, "OpenKara/Library")

	ctx := context.Background()
	provider.WarmMediaIndex(ctx)

	stemPaths := []string{"stems/song1/vocals.ogg", "stems/song1/accompaniment.ogg"}
	svc.WarmMedia(ctx, "song1", stemPaths, cacheBlock)

	// Clicking Play after selection warm-up must hit RAM for both head and OGG tail with 0 HTTP requests.
	metrics.metaRequests.Store(0)
	metrics.mediaRequests.Store(0)
	start := time.Now()
	head := make([]byte, 32<<10)
	tail := make([]byte, 128)
	for _, p := range stemPaths {
		r, err := svc.OpenObject(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(r, head); err != nil {
			_ = r.Close()
			t.Fatal(err)
		}
		if _, err := r.ReadAt(tail, int64(len(payload)-len(tail))); err != nil {
			_ = r.Close()
			t.Fatal(err)
		}
		_ = r.Close()
	}
	clickTTFA := time.Since(start)
	t.Logf("SELECTION-WARMED 2-STEM OGG CLICK-TO-PLAY TTFA: %v (meta=%d, media=%d)", clickTTFA, metrics.metaRequests.Load(), metrics.mediaRequests.Load())
	if metrics.metaRequests.Load() != 0 || metrics.mediaRequests.Load() != 0 {
		t.Fatalf("click-to-play after WarmMedia made meta=%d media=%d requests, want 0/0", metrics.metaRequests.Load(), metrics.mediaRequests.Load())
	}
}
