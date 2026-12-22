package state

import (
	"bytes"
	"context"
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
)

var coverTestSequence atomic.Uint64

func coverTestHash(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%s-%d", t.Name(), coverTestSequence.Add(1))
}

func TestCoverLibraryRootUsesSyncedFolderRoot(t *testing.T) {
	id := "synced"
	cfg := config.AppConfig{
		Libraries:       []model.RegisteredLibrary{{Kind: model.LibraryKindSyncedFolder, ID: id, RootPath: "/synced/root"}},
		ActiveLibraryID: &id,
	}
	if got := coverLibraryRoot(cfg); got != "/synced/root" {
		t.Fatalf("synced cover root %q", got)
	}
}

func makeTestCoverImage(side int) *image.RGBA {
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
	return img
}

func encodeTestCover(tb testing.TB, side int, format string) []byte {
	tb.Helper()
	img := makeTestCoverImage(side)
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

func writeTestCoverFile(tb testing.TB, dir, name string, data []byte) string {
	tb.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		tb.Fatalf("write cover file: %v", err)
	}
	return path
}

func TestCoverBitmapDecodesOffMainThread(t *testing.T) {
	coverPath := writeTestCoverFile(t, t.TempDir(), "cover.png", encodeTestCover(t, 64, "png"))
	poster := &queuedPoster{}
	releaseDecode := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseDecode:
		default:
			close(releaseDecode)
		}
	})
	var inMainPoster, calledOnMainPoster atomic.Bool
	var decodeCalls atomic.Int32

	origDecode := decodeCoverBitmapFn
	decodeCoverBitmapFn = func(data []byte, size model.CoverArtSize) *ui.Bitmap {
		<-releaseDecode
		decodeCalls.Add(1)
		if inMainPoster.Load() {
			calledOnMainPoster.Store(true)
		}
		return origDecode(data, size)
	}
	t.Cleanup(func() { decodeCoverBitmapFn = origDecode })

	store := NewStore(nil, func(fn func()) {
		poster.post(func() {
			inMainPoster.Store(true)
			defer inMainPoster.Store(false)
			fn()
		})
	})

	song := &model.Song{
		Hash:             coverTestHash(t),
		HasCoverArt:      true,
		ArtworkThumbPath: &coverPath,
	}
	beforeVersion := CoverArtVersion.Peek()

	// CoverBitmap must return immediately before releaseDecode is closed,
	// proving decoding does not run synchronously on the calling goroutine.
	got := store.CoverBitmap(song, model.CoverArtThumb)
	if got != nil {
		t.Fatal("expected nil on cache miss")
	}
	if decodeCalls.Load() != 0 {
		t.Fatalf("decodeCoverBitmap completed before release: calls=%d", decodeCalls.Load())
	}
	close(releaseDecode)

	waitForQueued(t, poster)
	poster.drain()

	if calledOnMainPoster.Load() {
		t.Fatal("decodeCoverBitmap ran inside MainThreadPoster callback")
	}
	if decodeCalls.Load() != 1 {
		t.Fatalf("decodeCalls = %d, want 1", decodeCalls.Load())
	}
	if CoverArtVersion.Peek() <= beforeVersion {
		t.Fatalf("CoverArtVersion did not increment: before=%d after=%d", beforeVersion, CoverArtVersion.Peek())
	}
	if cached := store.CoverBitmap(song, model.CoverArtThumb); cached == nil {
		t.Fatal("expected cached bitmap on subsequent CoverBitmap call")
	}
}

func TestCoverBitmapBoundsDecodeWork50Songs(t *testing.T) {
	const totalSongs = 50
	dir := t.TempDir()
	pngData := encodeTestCover(t, 64, "png")

	hashBase := coverTestHash(t)
	songs := make([]*model.Song, totalSongs)
	for i := range totalSongs {
		path := writeTestCoverFile(t, dir, fmt.Sprintf("cover-%02d.png", i), pngData)
		songs[i] = &model.Song{
			Hash:             fmt.Sprintf("%s-song-%02d", hashBase, i),
			HasCoverArt:      true,
			ArtworkThumbPath: &path,
		}
	}

	var inFlight, maxInFlight, decoded atomic.Int32
	origDecode := decodeCoverBitmapFn
	decodeCoverBitmapFn = func(data []byte, size model.CoverArtSize) *ui.Bitmap {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		bmp := origDecode(data, size)
		inFlight.Add(-1)
		decoded.Add(1)
		return bmp
	}
	t.Cleanup(func() { decodeCoverBitmapFn = origDecode })

	poster := &queuedPoster{}
	var postedCount atomic.Int32
	store := NewStore(nil, func(fn func()) {
		poster.post(func() {
			fn()
			postedCount.Add(1)
		})
	})

	for _, song := range songs {
		if bmp := store.CoverBitmap(song, model.CoverArtThumb); bmp != nil {
			t.Fatalf("expected nil on initial cache miss for %s", song.Hash)
		}
	}

	deadline := time.Now().Add(10 * time.Second)
	for postedCount.Load() < totalSongs {
		poster.drain()
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d covers: posted=%d decoded=%d", totalSongs, postedCount.Load(), decoded.Load())
		}
		time.Sleep(time.Millisecond)
	}
	poster.drain()

	limit := int32(CoverWorkerLimit())
	if maxInFlight.Load() < 1 {
		t.Fatalf("maxInFlight = %d, want >= 1", maxInFlight.Load())
	}
	if maxInFlight.Load() > limit {
		t.Fatalf("maxInFlight = %d exceeded worker limit %d", maxInFlight.Load(), limit)
	}
	for _, song := range songs {
		if bmp := store.CoverBitmap(song, model.CoverArtThumb); bmp == nil {
			t.Fatalf("missing cached bitmap for %s", song.Hash)
		}
	}
}

func TestCoverBitmapSlowRemoteFetchDoesNotBlockLocal(t *testing.T) {
	const remoteCount = 5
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
	hashBase := coverTestHash(t)
	remoteHashes := make([]string, remoteCount)
	for i := range remoteCount {
		hash := fmt.Sprintf("%s-remote-%d", hashBase, i)
		remoteHashes[i] = hash
		if _, err := db.Exec(`INSERT INTO songs(hash,file_path,imported_at,artwork_thumb_path,artwork_preview_path) VALUES(?,?,1,?,?)`, hash, "media/"+hash+".mp3", "artwork/"+hash+"-thumb.jpg", "artwork/"+hash+"-preview.jpg"); err != nil {
			t.Fatal(err)
		}
	}

	release := make(chan struct{})
	released := false
	closeRelease := func() {
		if !released {
			close(release)
			released = true
		}
	}
	defer closeRelease()
	started := make(chan struct{}, remoteCount)
	remoteData := encodeTestCover(t, 32, "png")
	lib.SetRemoteObjectReader(func(context.Context, string) ([]byte, error) {
		started <- struct{}{}
		<-release
		return remoteData, nil
	})
	poster := &queuedPoster{}
	var posted atomic.Int32
	store := NewStore(&app.Services{Library: lib}, func(fn func()) {
		poster.post(func() {
			fn()
			posted.Add(1)
		})
	})
	for _, hash := range remoteHashes {
		store.CoverBitmap(&model.Song{Hash: hash, HasCoverArt: true}, model.CoverArtThumb)
	}
	for range remoteCount {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for remote cover fetches to block")
		}
	}

	coverPath := writeTestCoverFile(t, t.TempDir(), "local.png", encodeTestCover(t, 32, "png"))
	localSong := &model.Song{Hash: coverTestHash(t), HasCoverArt: true, ArtworkPreviewPath: coverPath}
	if bitmap := store.CoverBitmap(localSong, model.CoverArtPreview); bitmap != nil {
		t.Fatal("expected nil on local cover cache miss")
	}
	waitForQueued(t, poster)
	poster.drain()
	if bitmap := store.CoverBitmap(localSong, model.CoverArtPreview); bitmap == nil {
		t.Fatal("local cover did not load while remote cover fetches were blocked")
	}

	closeRelease()
	deadline := time.Now().Add(2 * time.Second)
	for posted.Load() < remoteCount+1 {
		poster.drain()
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for remote covers after release: posted=%d", posted.Load())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCoverBitmapDeduplicatesAndNegativeCaches(t *testing.T) {
	dir := t.TempDir()
	validPath := writeTestCoverFile(t, dir, "valid.png", encodeTestCover(t, 32, "png"))
	invalidPath := writeTestCoverFile(t, dir, "invalid.png", []byte("not-an-image"))

	gate := make(chan struct{})
	validStarted := make(chan struct{}, 1)
	invalidDone := make(chan struct{}, 1)
	var validCalls, invalidCalls atomic.Int32

	origDecode := decodeCoverBitmapFn
	decodeCoverBitmapFn = func(data []byte, size model.CoverArtSize) *ui.Bitmap {
		if string(data) == "not-an-image" {
			invalidCalls.Add(1)
			bmp := origDecode(data, size)
			select {
			case invalidDone <- struct{}{}:
			default:
			}
			return bmp
		}
		validCalls.Add(1)
		select {
		case validStarted <- struct{}{}:
		default:
		}
		<-gate
		return origDecode(data, size)
	}
	t.Cleanup(func() { decodeCoverBitmapFn = origDecode })

	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)

	validSong := &model.Song{Hash: coverTestHash(t) + "-valid", HasCoverArt: true, ArtworkThumbPath: &validPath}
	for range 5 {
		if bmp := store.CoverBitmap(validSong, model.CoverArtThumb); bmp != nil {
			t.Fatal("expected nil while valid cover is loading")
		}
	}
	<-validStarted
	close(gate)
	waitForQueued(t, poster)
	poster.drain()
	if validCalls.Load() != 1 {
		t.Fatalf("duplicate in-flight decode calls = %d, want 1", validCalls.Load())
	}

	invalidSong := &model.Song{Hash: coverTestHash(t) + "-invalid", HasCoverArt: true, ArtworkThumbPath: &invalidPath}
	if bmp := store.CoverBitmap(invalidSong, model.CoverArtThumb); bmp != nil {
		t.Fatal("expected nil for invalid cover")
	}
	select {
	case <-invalidDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for invalid cover decode")
	}
	for range 5 {
		if bmp := store.CoverBitmap(invalidSong, model.CoverArtThumb); bmp != nil {
			t.Fatal("expected nil for negatively cached invalid cover")
		}
	}
	time.Sleep(50 * time.Millisecond) // lets a wrongly scheduled retry run
	if invalidCalls.Load() != 1 {
		t.Fatalf("negative-cached invalid cover retried: calls = %d, want 1", invalidCalls.Load())
	}
}

func BenchmarkCoverBitmapUIThread(b *testing.B) {
	dir := b.TempDir()
	var seq atomic.Uint64
	for _, side := range []int{512, 1000} {
		for _, format := range []string{"jpeg", "png"} {
			data := encodeTestCover(b, side, format)
			path := writeTestCoverFile(b, dir, fmt.Sprintf("cover-%d.%s", side, format), data)

			b.Run(fmt.Sprintf("%dx%d_%s_before_sync_decode_in_poster", side, side, format), func(b *testing.B) {
				store := NewStore(nil, func(fn func()) { fn() })
				b.ResetTimer()
				for range b.N {
					key := coverCacheKey{hash: fmt.Sprintf("bench-before-%d-%s-%d", side, format, seq.Add(1)), size: model.CoverArtPreview}
					if bmp := decodeCoverBitmap(data, model.CoverArtPreview); bmp != nil {
						store.storeCoverBitmap(key, bmp)
					}
				}
			})

			b.Run(fmt.Sprintf("%dx%d_%s_after_async_miss_and_poster", side, side, format), func(b *testing.B) {
				posted := make(chan func(), 1)
				store := NewStore(nil, func(fn func()) { posted <- fn })
				b.ResetTimer()
				for range b.N {
					song := &model.Song{
						Hash:               fmt.Sprintf("bench-after-%d-%s-%d", side, format, seq.Add(1)),
						HasCoverArt:        true,
						ArtworkPreviewPath: path,
					}
					_ = store.CoverBitmap(song, model.CoverArtPreview)
					b.StopTimer()
					fn := <-posted
					b.StartTimer()
					fn()
				}
			})
		}
	}
}
