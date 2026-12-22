package stage

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestHeavyCoverBlurRemovesHighFrequencyDetail(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 48, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 48; x++ {
			i := src.PixOffset(x, y)
			if x%2 == 0 {
				src.Pix[i], src.Pix[i+1], src.Pix[i+2] = 255, 255, 255
			}
			src.Pix[i+3] = 255
		}
	}
	before := meanHorizontalContrast(src)

	blurred := heavyCoverBlur(src)

	if blurred.Bounds().Dx() != ambientBlurSize || blurred.Bounds().Dy() != ambientBlurSize {
		t.Fatalf("blurred size=%v, want %d×%d", blurred.Bounds(), ambientBlurSize, ambientBlurSize)
	}
	after := meanHorizontalContrast(blurred)
	if after > before*0.05 {
		t.Fatalf("high-frequency contrast not removed: before=%v after=%v", before, after)
	}
}

func TestBlurredAmbientBitmapCachesBySongKey(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range src.Pix {
		src.Pix[i] = 200
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatalf("encode test cover: %v", err)
	}
	key := "ambience-cache-test-song"
	first := blurredAmbientBitmap(key, encoded.Bytes())
	second := blurredAmbientBitmap(key, encoded.Bytes())
	if first == nil {
		t.Fatal("cover art did not decode and blur")
	}
	if first != second {
		t.Fatal("blurred cover was recomputed instead of cached by song key")
	}
}

func meanHorizontalContrast(img *image.RGBA) float64 {
	b := img.Bounds()
	var sum, count float64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x+1 < b.Max.X; x++ {
			a := img.PixOffset(x, y)
			next := img.PixOffset(x+1, y)
			d := int(img.Pix[a]) - int(img.Pix[next])
			if d < 0 {
				d = -d
			}
			sum += float64(d)
			count++
		}
	}
	return sum / count
}

func TestBoxBlurSlidingPassesMatchNaive(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 9, 7))
	for i := range src.Pix {
		src.Pix[i] = byte((i*37 + 11) % 251)
	}
	for _, radius := range []int{1, 6} {
		gotH := image.NewRGBA(src.Bounds())
		wantH := image.NewRGBA(src.Bounds())
		boxBlurHorizontal(gotH, src, radius)
		naiveBoxBlurHorizontal(wantH, src, radius)
		if string(gotH.Pix) != string(wantH.Pix) {
			t.Fatalf("horizontal radius %d differs from naive blur", radius)
		}

		gotV := image.NewRGBA(src.Bounds())
		wantV := image.NewRGBA(src.Bounds())
		boxBlurVertical(gotV, gotH, radius)
		naiveBoxBlurVertical(wantV, wantH, radius)
		if string(gotV.Pix) != string(wantV.Pix) {
			t.Fatalf("vertical radius %d differs from naive blur", radius)
		}
	}
}

func naiveBoxBlurHorizontal(dst, src *image.RGBA, radius int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a int32
			for dx := -radius; dx <= radius; dx++ {
				i := src.PixOffset(clampPixelIndex(x+dx, w-1), y)
				r += int32(src.Pix[i])
				g += int32(src.Pix[i+1])
				b += int32(src.Pix[i+2])
				a += int32(src.Pix[i+3])
			}
			writeBoxBlurPixel(dst, x, y, r, g, b, a, count)
		}
	}
}

func naiveBoxBlurVertical(dst, src *image.RGBA, radius int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a int32
			for dy := -radius; dy <= radius; dy++ {
				i := src.PixOffset(x, clampPixelIndex(y+dy, h-1))
				r += int32(src.Pix[i])
				g += int32(src.Pix[i+1])
				b += int32(src.Pix[i+2])
				a += int32(src.Pix[i+3])
			}
			writeBoxBlurPixel(dst, x, y, r, g, b, a, count)
		}
	}
}

type queuedStagePoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *queuedStagePoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *queuedStagePoster) drain() int {
	n := 0
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.mu.Unlock()
			return n
		}
		fn := p.queue[0]
		p.queue = p.queue[1:]
		p.mu.Unlock()
		fn()
		n++
	}
}

func waitForStagePoster(t *testing.T, poster *queuedStagePoster) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if poster.drain() > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for posted ambient UI update")
}

func encodeTestAmbientCover(tb testing.TB, side int, format string) []byte {
	tb.Helper()
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = byte((x * 255) / max(1, side-1))
			img.Pix[i+1] = byte((y * 255) / max(1, side-1))
			img.Pix[i+2] = byte(((x + y) * 127) / max(1, side-1))
			img.Pix[i+3] = 255
		}
	}
	var buf bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&buf, img)
	case "jpeg":
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	default:
		tb.Fatalf("unsupported format %q", format)
	}
	if err != nil {
		tb.Fatalf("encode %s: %v", format, err)
	}
	return buf.Bytes()
}

func writeTestAmbientFile(tb testing.TB, dir, name string, data []byte) string {
	tb.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		tb.Fatalf("write ambient cover: %v", err)
	}
	return path
}

func waitForAmbientLoadingCleared(t *testing.T, key string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ambientBlurCache.Lock()
		loading := ambientBlurCache.items[key].loading
		ambientBlurCache.Unlock()
		if !loading {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("ambient loading flag for %q was not cleared", key)
}

func TestAmbientCoverBitmapOffloadsLocalFileReadAndBlur(t *testing.T) {
	coverPath := writeTestAmbientFile(t, t.TempDir(), "preview.png", encodeTestAmbientCover(t, 64, "png"))
	poster := &queuedStagePoster{}
	releaseRender := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseRender:
		default:
			close(releaseRender)
		}
	})
	var inMainPoster, calledOnMainPoster atomic.Bool
	var renderCalls atomic.Int32

	origRender := renderAmbientBitmapFn
	renderAmbientBitmapFn = func(data []byte) *ui.Bitmap {
		<-releaseRender
		renderCalls.Add(1)
		if inMainPoster.Load() {
			calledOnMainPoster.Store(true)
		}
		return origRender(data)
	}
	t.Cleanup(func() { renderAmbientBitmapFn = origRender })

	store := appstate.NewStore(nil, func(fn func()) {
		poster.post(func() {
			inMainPoster.Store(true)
			defer inMainPoster.Store(false)
			fn()
		})
	})

	song := &model.Song{
		Hash:               t.Name() + "-" + coverPath,
		HasCoverArt:        true,
		ArtworkPreviewPath: coverPath,
	}
	beforeVersion := appstate.CoverArtVersion.Peek()

	// ambientCoverBitmap must return immediately before releaseRender is closed,
	// proving decoding and blurring do not run synchronously on the calling goroutine.
	got := ambientCoverBitmap(store, song)
	if got != nil {
		t.Fatal("expected nil on cache miss")
	}
	if renderCalls.Load() != 0 {
		t.Fatalf("renderAmbientBitmap completed before release: calls=%d", renderCalls.Load())
	}
	close(releaseRender)

	waitForStagePoster(t, poster)

	if calledOnMainPoster.Load() {
		t.Fatal("renderAmbientBitmap ran inside MainThreadPoster callback")
	}
	if renderCalls.Load() != 1 {
		t.Fatalf("renderCalls = %d, want 1", renderCalls.Load())
	}
	if appstate.CoverArtVersion.Peek() <= beforeVersion {
		t.Fatalf("CoverArtVersion did not increment: before=%d after=%d", beforeVersion, appstate.CoverArtVersion.Peek())
	}
	if cached := ambientCoverBitmap(store, song); cached == nil {
		t.Fatal("expected cached ambient bitmap after worker completed")
	}
}

func TestAmbientCoverBitmapDeduplicatesInFlight(t *testing.T) {
	coverPath := writeTestAmbientFile(t, t.TempDir(), "preview.png", encodeTestAmbientCover(t, 48, "png"))
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	var renderCalls atomic.Int32

	origRender := renderAmbientBitmapFn
	renderAmbientBitmapFn = func(data []byte) *ui.Bitmap {
		renderCalls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-gate
		return origRender(data)
	}
	t.Cleanup(func() { renderAmbientBitmapFn = origRender })

	poster := &queuedStagePoster{}
	store := appstate.NewStore(nil, poster.post)
	song := &model.Song{
		Hash:               t.Name() + "-hash",
		HasCoverArt:        true,
		ArtworkPreviewPath: coverPath,
	}

	for range 5 {
		if bmp := ambientCoverBitmap(store, song); bmp != nil {
			t.Fatal("expected nil while ambient blur is in flight")
		}
	}
	<-started
	close(gate)
	waitForStagePoster(t, poster)

	if renderCalls.Load() != 1 {
		t.Fatalf("renderCalls = %d, want 1", renderCalls.Load())
	}
	if cached := ambientCoverBitmap(store, song); cached == nil {
		t.Fatal("expected cached ambient bitmap")
	}
}

func TestAmbientCoverBitmapClearsLoadingOnFailureAndEmpty(t *testing.T) {
	dir := t.TempDir()
	validData := encodeTestAmbientCover(t, 48, "png")
	poster := &queuedStagePoster{}
	store := appstate.NewStore(nil, poster.post)

	// Missing file (empty data) must clear loading so a subsequent retry succeeds.
	missingPath := filepath.Join(dir, "missing.png")
	missingSong := &model.Song{
		Hash:               t.Name() + "-missing",
		HasCoverArt:        true,
		ArtworkPreviewPath: missingPath,
	}
	if bmp := ambientCoverBitmap(store, missingSong); bmp != nil {
		t.Fatal("expected nil for missing preview file")
	}
	waitForAmbientLoadingCleared(t, missingSong.Hash)
	if err := os.WriteFile(missingPath, validData, 0o600); err != nil {
		t.Fatal(err)
	}
	if bmp := ambientCoverBitmap(store, missingSong); bmp != nil {
		t.Fatal("expected nil on retry cache miss")
	}
	waitForStagePoster(t, poster)
	if cached := ambientCoverBitmap(store, missingSong); cached == nil {
		t.Fatal("expected cached ambient bitmap after retry on previously missing file")
	}

	// Corrupt image bytes must also clear loading so a subsequent retry succeeds.
	corruptPath := writeTestAmbientFile(t, dir, "corrupt.png", []byte("corrupt-image-bytes"))
	corruptSong := &model.Song{
		Hash:               t.Name() + "-corrupt",
		HasCoverArt:        true,
		ArtworkPreviewPath: corruptPath,
	}
	if bmp := ambientCoverBitmap(store, corruptSong); bmp != nil {
		t.Fatal("expected nil for corrupt preview file")
	}
	waitForAmbientLoadingCleared(t, corruptSong.Hash)
	if err := os.WriteFile(corruptPath, validData, 0o600); err != nil {
		t.Fatal(err)
	}
	if bmp := ambientCoverBitmap(store, corruptSong); bmp != nil {
		t.Fatal("expected nil on retry cache miss after corrupt file")
	}
	waitForStagePoster(t, poster)
	if cached := ambientCoverBitmap(store, corruptSong); cached == nil {
		t.Fatal("expected cached ambient bitmap after retry on previously corrupt file")
	}
}

func BenchmarkAmbientCoverBitmapUIThread(b *testing.B) {
	dir := b.TempDir()
	var seq atomic.Uint64
	for _, side := range []int{512, 1000} {
		for _, format := range []string{"jpeg", "png"} {
			data := encodeTestAmbientCover(b, side, format)
			path := writeTestAmbientFile(b, dir, fmt.Sprintf("ambient-%d.%s", side, format), data)

			b.Run(fmt.Sprintf("%dx%d_%s_before_sync_read_and_blur", side, side, format), func(b *testing.B) {
				store := appstate.NewStore(nil, func(fn func()) { fn() })
				b.ResetTimer()
				for range b.N {
					song := &model.Song{
						Hash:               fmt.Sprintf("bench-ambient-before-%d-%s-%d", side, format, seq.Add(1)),
						HasCoverArt:        true,
						ArtworkPreviewPath: path,
					}
					bytesData := appstate.CoverBytesFromSong(store, song, model.CoverArtPreview)
					_ = blurredAmbientBitmap(song.Hash, bytesData)
				}
			})

			b.Run(fmt.Sprintf("%dx%d_%s_after_async_miss_and_poster", side, side, format), func(b *testing.B) {
				posted := make(chan func(), 1)
				store := appstate.NewStore(nil, func(fn func()) { posted <- fn })
				b.ResetTimer()
				for range b.N {
					song := &model.Song{
						Hash:               fmt.Sprintf("bench-ambient-after-%d-%s-%d", side, format, seq.Add(1)),
						HasCoverArt:        true,
						ArtworkPreviewPath: path,
					}
					_ = ambientCoverBitmap(store, song)
					b.StopTimer()
					fn := <-posted
					b.StartTimer()
					fn()
				}
			})
		}
	}
}
