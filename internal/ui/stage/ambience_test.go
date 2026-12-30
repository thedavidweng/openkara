package stage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

var ambientTestSequence atomic.Uint64

func ambientTestKey(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%s-%d", t.Name(), ambientTestSequence.Add(1))
}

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

func TestAmbientCoverBitmapOffloadsLocalFileReadAndBlur(t *testing.T) {
	coverPath := writeTestAmbientFile(t, t.TempDir(), "preview.png", encodeTestAmbientCover(t, 64, "png"))
	poster := &queuedPoster{}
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
	renderAmbientBitmapFn = func(data []byte) *image.RGBA {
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
		Hash:               ambientTestKey(t),
		HasCoverArt:        true,
		ArtworkPreviewPath: coverPath,
	}
	var notified atomic.Int32
	tt := ui.NewTester(func() {
		ui.Watch(func() *ui.Bitmap {
			return ambientCoverBitmap(store, song)
		}, func(bmp, prev *ui.Bitmap) {
			if bmp != nil && prev == nil {
				notified.Add(1)
			}
		})
	}, 64, 64)
	defer tt.Close()
	tt.Frame()

	// ambientCoverBitmap must return immediately before releaseRender is closed,
	// proving decoding and blurring do not run synchronously on the calling goroutine.
	if renderCalls.Load() != 0 {
		t.Fatalf("renderAmbientBitmap completed before release: calls=%d", renderCalls.Load())
	}
	close(releaseRender)

	waitForPost(t, poster)
	tt.Frame()

	if calledOnMainPoster.Load() {
		t.Fatal("renderAmbientBitmap ran inside MainThreadPoster callback")
	}
	if renderCalls.Load() != 1 {
		t.Fatalf("renderCalls = %d, want 1", renderCalls.Load())
	}
	if notified.Load() != 1 {
		t.Fatalf("per-key ambient subscriber notifications = %d, want 1", notified.Load())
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
	renderAmbientBitmapFn = func(data []byte) *image.RGBA {
		renderCalls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-gate
		return origRender(data)
	}
	t.Cleanup(func() { renderAmbientBitmapFn = origRender })

	poster := &queuedPoster{}
	store := appstate.NewStore(nil, poster.post)
	song := &model.Song{
		Hash:               ambientTestKey(t),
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
	waitForPost(t, poster)

	if renderCalls.Load() != 1 {
		t.Fatalf("renderCalls = %d, want 1", renderCalls.Load())
	}
	if cached := ambientCoverBitmap(store, song); cached == nil {
		t.Fatal("expected cached ambient bitmap")
	}
}

func TestAmbientCoverBitmapDoesNotRetryFailedLoad(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lib.Close() })
	if _, err := lib.AddLocalLibrary(context.Background(), filepath.Join(t.TempDir(), "library")); err != nil {
		t.Fatal(err)
	}
	db, _, err := lib.ActiveLibraryDatabase()
	if err != nil {
		t.Fatal(err)
	}
	hash := ambientTestKey(t)
	if _, err := db.Exec(`INSERT INTO songs(hash,file_path,imported_at,artwork_thumb_path,artwork_preview_path) VALUES(?,?,1,?,?)`, hash, "media/"+hash+".mp3", "artwork/"+hash+"-thumb.jpg", "artwork/"+hash+"-preview.jpg"); err != nil {
		t.Fatal(err)
	}
	var fetches atomic.Int32
	lib.SetRemoteObjectReader(func(context.Context, string) ([]byte, error) {
		fetches.Add(1)
		return nil, errors.New("offline")
	})
	store, poster := newStageTestStore(&app.Services{Library: lib})
	song := &model.Song{Hash: hash, HasCoverArt: true}

	if bitmap := ambientCoverBitmap(store, song); bitmap != nil {
		t.Fatal("expected nil on ambient cover cache miss")
	}
	waitForCondition(t, poster, func() bool { return len(store.Toasts.Peek()) == 1 })
	if got := fetches.Load(); got != 1 {
		t.Fatalf("fetches after first failure = %d, want 1", got)
	}

	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		if bitmap := ambientCoverBitmap(store, song); bitmap != nil {
			t.Fatal("expected nil after failed ambient cover load")
		}
		poster.drain()
		time.Sleep(time.Millisecond)
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("failed ambient cover was retried: fetches = %d, want 1", got)
	}
	if got := len(store.Toasts.Peek()); got != 1 {
		t.Fatalf("error toasts = %d, want 1", got)
	}
}

func TestAmbientCoverBitmapLoadsNewArtworkAfterFailure(t *testing.T) {
	dir := t.TempDir()
	poster := &queuedPoster{}
	store := appstate.NewStore(nil, poster.post)
	song := &model.Song{Hash: ambientTestKey(t), HasCoverArt: true, ArtworkPreviewPath: writeTestAmbientFile(t, dir, "corrupt.png", []byte("corrupt"))}
	ambientCoverBitmap(store, song)

	song.ArtworkPreviewPath = writeTestAmbientFile(t, dir, "extracted.png", encodeTestAmbientCover(t, 48, "png"))
	ambientCoverBitmap(store, song)
	waitForPost(t, poster)
	if ambientCoverBitmap(store, song) == nil {
		t.Fatal("re-extracted artwork did not load after an earlier failure")
	}
}

func TestAmbientCoverBitmapPerKeyIsolation(t *testing.T) {
	dir := t.TempDir()
	pathA := writeTestAmbientFile(t, dir, "a.png", encodeTestAmbientCover(t, 48, "png"))
	pathB := writeTestAmbientFile(t, dir, "b.png", encodeTestAmbientCover(t, 56, "png"))

	gateB := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gateB:
		default:
			close(gateB)
		}
	})
	dataB, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	origRender := renderAmbientBitmapFn
	renderAmbientBitmapFn = func(data []byte) *image.RGBA {
		if bytes.Equal(data, dataB) {
			<-gateB
		}
		return origRender(data)
	}
	t.Cleanup(func() { renderAmbientBitmapFn = origRender })

	poster := &queuedPoster{}
	store := appstate.NewStore(nil, poster.post)
	songA := &model.Song{Hash: ambientTestKey(t) + "-a", HasCoverArt: true, ArtworkPreviewPath: pathA}
	songB := &model.Song{Hash: ambientTestKey(t) + "-b", HasCoverArt: true, ArtworkPreviewPath: pathB}
	thumbSong := &model.Song{Hash: ambientTestKey(t) + "-thumb", HasCoverArt: true}

	var ambientEvalsA, ambientEvalsB, thumbEvals atomic.Int32
	var gotA *ui.Bitmap
	tt := ui.NewTester(func() {
		ui.Watch(func() *ui.Bitmap {
			ambientEvalsA.Add(1)
			return ambientCoverBitmap(store, songA)
		}, func(bmp, _ *ui.Bitmap) {
			gotA = bmp
		})
		ui.Watch(func() *ui.Bitmap {
			ambientEvalsB.Add(1)
			return ambientCoverBitmap(store, songB)
		}, func(*ui.Bitmap, *ui.Bitmap) {})
		ui.Watch(func() *ui.Bitmap {
			thumbEvals.Add(1)
			return store.CoverBitmap(thumbSong, model.CoverArtThumb)
		}, func(*ui.Bitmap, *ui.Bitmap) {})
	}, 64, 64)
	defer tt.Close()
	tt.Frame()

	waitForPost(t, poster)
	tt.Frame()

	if gotA == nil {
		t.Fatal("song A ambient watcher did not receive blurred bitmap")
	}
	if ambientEvalsA.Load() != 2 {
		t.Fatalf("song A ambient evals = %d, want 2", ambientEvalsA.Load())
	}
	if ambientEvalsB.Load() != 1 {
		t.Fatalf("song B ambient watcher woke when song A finished: evals = %d, want 1", ambientEvalsB.Load())
	}
	if thumbEvals.Load() != 1 {
		t.Fatalf("cover thumbnail watcher woke when ambient blur finished: evals = %d, want 1", thumbEvals.Load())
	}

	close(gateB)
	waitForPost(t, poster)
	tt.Frame()

	if ambientEvalsA.Load() != 2 {
		t.Fatalf("song A ambient watcher woke when song B finished: evals = %d, want 2", ambientEvalsA.Load())
	}
	if ambientEvalsB.Load() != 2 {
		t.Fatalf("song B ambient evals = %d, want 2", ambientEvalsB.Load())
	}
	if thumbEvals.Load() != 1 {
		t.Fatalf("cover thumbnail watcher woke when song B ambient blur finished: evals = %d, want 1", thumbEvals.Load())
	}
}

func TestAmbientCacheEvictionBoundsSignals(t *testing.T) {
	pixels := image.NewRGBA(image.Rect(0, 0, ambientBlurSize, ambientBlurSize))
	prefix := ambientTestKey(t)
	for i := range ambientCacheLimit + 10 {
		storeAmbientBitmap(fmt.Sprintf("%s-%d", prefix, i), pixels)
	}
	ambientBlurCache.Lock()
	itemCount := len(ambientBlurCache.items)
	orderCount := len(ambientBlurCache.order)
	ambientBlurCache.Unlock()
	if itemCount > ambientCacheLimit {
		t.Fatalf("ambientBlurCache.items leaked past limit: got %d, want <= %d", itemCount, ambientCacheLimit)
	}
	if orderCount > ambientCacheLimit {
		t.Fatalf("ambientBlurCache.order leaked past limit: got %d, want <= %d", orderCount, ambientCacheLimit)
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
					storeAmbientBitmap(song.Hash, renderAmbientBitmap(bytesData))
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
