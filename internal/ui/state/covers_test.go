package state

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/sourcehost"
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
	var notified atomic.Int32
	tt := ui.NewTester(func() {
		ui.Watch(func() *ui.Bitmap {
			return store.CoverBitmap(song, model.CoverArtThumb)
		}, func(bmp, prev *ui.Bitmap) {
			if bmp != nil && prev == nil {
				notified.Add(1)
			}
		})
	}, 64, 64)
	defer tt.Close()
	tt.Frame()

	// CoverBitmap must return immediately before releaseDecode is closed,
	// proving decoding does not run synchronously on the calling goroutine.
	if decodeCalls.Load() != 0 {
		t.Fatalf("decodeCoverBitmap completed before release: calls=%d", decodeCalls.Load())
	}
	close(releaseDecode)

	waitForQueued(t, poster)
	poster.drain()
	tt.Frame()

	if calledOnMainPoster.Load() {
		t.Fatal("decodeCoverBitmap ran inside MainThreadPoster callback")
	}
	if decodeCalls.Load() != 1 {
		t.Fatalf("decodeCalls = %d, want 1", decodeCalls.Load())
	}
	if notified.Load() != 1 {
		t.Fatalf("per-key cover subscriber notifications = %d, want 1", notified.Load())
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
	deadline := time.Now().Add(10 * time.Second)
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

func TestCoverBitmapPerKeyIsolation(t *testing.T) {
	dir := t.TempDir()
	pathA := writeTestCoverFile(t, dir, "a.png", encodeTestCover(t, 32, "png"))
	pathB := writeTestCoverFile(t, dir, "b.png", encodeTestCover(t, 40, "png"))

	gateB := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gateB:
		default:
			close(gateB)
		}
	})
	origDecode := decodeCoverBitmapFn
	dataB, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	decodeCoverBitmapFn = func(data []byte, size model.CoverArtSize) *ui.Bitmap {
		if bytes.Equal(data, dataB) {
			<-gateB
		}
		return origDecode(data, size)
	}
	t.Cleanup(func() { decodeCoverBitmapFn = origDecode })

	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)
	songA := &model.Song{Hash: coverTestHash(t) + "-a", HasCoverArt: true, ArtworkThumbPath: &pathA}
	songB := &model.Song{Hash: coverTestHash(t) + "-b", HasCoverArt: true, ArtworkThumbPath: &pathB}

	var evalA, evalB atomic.Int32
	var gotA, gotB *ui.Bitmap
	tt := ui.NewTester(func() {
		ui.Watch(func() *ui.Bitmap {
			evalA.Add(1)
			return store.CoverBitmap(songA, model.CoverArtThumb)
		}, func(bmp, _ *ui.Bitmap) {
			gotA = bmp
		})
		ui.Watch(func() *ui.Bitmap {
			evalB.Add(1)
			return store.CoverBitmap(songB, model.CoverArtThumb)
		}, func(bmp, _ *ui.Bitmap) {
			gotB = bmp
		})
	}, 64, 64)
	defer tt.Close()
	tt.Frame()

	// Initial mount evaluates each watcher once.
	if evalA.Load() != 1 || evalB.Load() != 1 {
		t.Fatalf("initial evals: A=%d B=%d, want 1, 1", evalA.Load(), evalB.Load())
	}

	// Cover A finishes while Cover B is still blocked.
	waitForQueued(t, poster)
	poster.drain()
	tt.Frame()

	if gotA == nil {
		t.Fatal("cover A watcher did not receive decoded bitmap")
	}
	if gotB != nil {
		t.Fatal("cover B should still be nil while blocked")
	}
	if evalA.Load() != 2 {
		t.Fatalf("cover A evals = %d, want 2", evalA.Load())
	}
	if evalB.Load() != 1 {
		t.Fatalf("cover B watcher woke when cover A decoded: evals = %d, want 1", evalB.Load())
	}

	// Release Cover B and verify Cover A's watcher does not re-run.
	close(gateB)
	waitForQueued(t, poster)
	poster.drain()
	tt.Frame()

	if gotB == nil {
		t.Fatal("cover B watcher did not receive decoded bitmap")
	}
	if evalA.Load() != 2 {
		t.Fatalf("cover A watcher woke when cover B decoded: evals = %d, want 2", evalA.Load())
	}
	if evalB.Load() != 2 {
		t.Fatalf("cover B evals = %d, want 2", evalB.Load())
	}
}

func TestCoverCacheEvictionBoundsSignals(t *testing.T) {
	store := NewStore(nil, func(fn func()) { fn() })
	bmp := decodeCoverBitmap(encodeTestCover(t, 16, "png"), model.CoverArtThumb)
	if bmp == nil {
		t.Fatal("decode test bitmap returned nil")
	}
	hashBase := coverTestHash(t)
	firstSong := &model.Song{Hash: hashBase + "-0", HasCoverArt: true}
	var firstVal *ui.Bitmap
	tt := ui.NewTester(func() {
		ui.Watch(func() *ui.Bitmap {
			return store.CoverBitmap(firstSong, model.CoverArtThumb)
		}, func(v, _ *ui.Bitmap) {
			firstVal = v
		})
	}, 64, 64)
	defer tt.Close()
	tt.Frame()

	store.storeCoverBitmap(coverCacheKey{hash: firstSong.Hash, size: model.CoverArtThumb}, bmp)
	tt.Frame()
	if firstVal != bmp {
		t.Fatal("mounted subscriber did not receive initial bitmap")
	}

	for i := 1; i <= coverCacheLimit+20; i++ {
		store.storeCoverBitmap(coverCacheKey{
			hash: fmt.Sprintf("%s-%d", hashBase, i),
			size: model.CoverArtThumb,
		}, bmp)
	}
	tt.Frame()

	coverCache.Lock()
	itemCount := len(coverCache.items)
	orderCount := len(coverCache.order)
	coverCache.Unlock()

	if itemCount > coverCacheLimit {
		t.Fatalf("coverCache.items leaked past limit: got %d, want <= %d", itemCount, coverCacheLimit)
	}
	if orderCount > coverCacheLimit {
		t.Fatalf("coverCache.order leaked past limit: got %d, want <= %d", orderCount, coverCacheLimit)
	}
	if firstVal != bmp {
		t.Fatal("eviction broke mounted subscriber")
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned writes during eviction: %v", got)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("untracked reads during eviction: %v", got)
	}
}

func TestCoverFanOutLinear(t *testing.T) {
	const (
		sidebarRows  = 30 // M
		browserCards = 20 // N
		loadedCovers = 30 // K
	)
	store := NewStore(nil, func(fn func()) { fn() })
	bmp := decodeCoverBitmap(encodeTestCover(t, 16, "png"), model.CoverArtThumb)
	hashBase := coverTestHash(t)

	sidebarSongs := make([]*model.Song, sidebarRows)
	for i := range sidebarRows {
		sidebarSongs[i] = &model.Song{Hash: fmt.Sprintf("%s-row-%d", hashBase, i), HasCoverArt: true}
	}
	cardSongs := make([]*model.Song, browserCards)
	for i := range browserCards {
		cardSongs[i] = &model.Song{Hash: fmt.Sprintf("%s-card-%d", hashBase, i), HasCoverArt: true}
	}
	nowPlayingSong := &model.Song{Hash: hashBase + "-nowplaying", HasCoverArt: true}
	stageSong := &model.Song{Hash: hashBase + "-stage", HasCoverArt: true}

	var totalEvals atomic.Int32
	tt := ui.NewTester(func() {
		for _, song := range sidebarSongs {
			song := song
			ui.Watch(func() *ui.Bitmap {
				totalEvals.Add(1)
				return store.CoverBitmap(song, model.CoverArtThumb)
			}, func(*ui.Bitmap, *ui.Bitmap) {})
		}
		for _, song := range cardSongs {
			song := song
			ui.Watch(func() *ui.Bitmap {
				totalEvals.Add(1)
				return store.CoverBitmap(song, model.CoverArtCard)
			}, func(*ui.Bitmap, *ui.Bitmap) {})
		}
		ui.Watch(func() *ui.Bitmap {
			totalEvals.Add(1)
			return store.CoverBitmap(nowPlayingSong, model.CoverArtThumb)
		}, func(*ui.Bitmap, *ui.Bitmap) {})
		ui.Watch(func() *ui.Bitmap {
			totalEvals.Add(1)
			return store.CoverBitmap(stageSong, model.CoverArtPreview)
		}, func(*ui.Bitmap, *ui.Bitmap) {})
	}, 64, 64)
	defer tt.Close()
	tt.Frame()

	// Reset counter after initial mount (M + N + 2 initial evaluations).
	totalEvals.Store(0)

	for i := range loadedCovers {
		store.storeCoverBitmap(coverCacheKey{hash: sidebarSongs[i].Hash, size: model.CoverArtThumb}, bmp)
	}
	tt.Frame()

	// With per-key signals, loading K covers causes exactly K reactive evaluations (O(K)),
	// instead of K * (M + N + 2) = 1560.
	if got := totalEvals.Load(); got != loadedCovers {
		t.Fatalf("reactive evaluations for %d cover loads = %d, want %d (O(K))", loadedCovers, got, loadedCovers)
	}
}

type fakeCoverBuiltinSource struct {
	id     string
	tracks []map[string]any
	load   func(ctx context.Context, rawURL string) ([]byte, string, error)
}

func (f *fakeCoverBuiltinSource) SourceID() string { return f.id }
func (f *fakeCoverBuiltinSource) Descriptor(context.Context) model.StreamingSource {
	return model.StreamingSource{SourceID: f.id, Name: f.id, Enabled: true, Loaded: true, Running: true, BuiltIn: true}
}
func (f *fakeCoverBuiltinSource) SetEnabled(context.Context, bool) error { return nil }
func (f *fakeCoverBuiltinSource) Session(context.Context) (model.StreamingSession, error) {
	return model.StreamingSession{SourceID: f.id, SignedIn: true}, nil
}
func (f *fakeCoverBuiltinSource) BeginSignIn(context.Context) (model.SignInChallenge, error) {
	return model.SignInChallenge{}, nil
}
func (f *fakeCoverBuiltinSource) CompleteWebSignIn(context.Context, string, map[string]string) (model.StreamingSession, error) {
	return model.StreamingSession{}, nil
}
func (f *fakeCoverBuiltinSource) CancelSignIn(context.Context, string) error { return nil }
func (f *fakeCoverBuiltinSource) SignOut(context.Context) error              { return nil }
func (f *fakeCoverBuiltinSource) Call(_ context.Context, method string, _ any, out any) error {
	if method != "liked_tracks" {
		return fmt.Errorf("unsupported method %q", method)
	}
	raw, err := json.Marshal(map[string]any{"items": f.tracks, "next_cursor": nil})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func (f *fakeCoverBuiltinSource) LoadArtwork(ctx context.Context, rawURL string) ([]byte, string, error) {
	return f.load(ctx, rawURL)
}

func newTestCatalogWithArtworkHandler(t *testing.T, handler http.HandlerFunc) (*catalog.Service, []string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:          filepath.Join(t.TempDir(), "host"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	const total = 100
	prefix := coverTestHash(t)
	tracks := make([]map[string]any, total)
	for i := range total {
		raw := fmt.Sprintf("%s://test-cover-src/%s-item-%d", sourcehost.BuiltinArtworkScheme, prefix, i)
		tracks[i] = map[string]any{
			"id":      fmt.Sprintf("tr-%d", i),
			"title":   fmt.Sprintf("Track %d", i),
			"artists": []string{"Artist"},
			"artwork": map[string]any{"url": raw, "headers": map[string]string{}},
		}
	}
	src := &fakeCoverBuiltinSource{
		id:     "test-cover-src",
		tracks: tracks,
		load: func(ctx context.Context, rawURL string) ([]byte, string, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/"+filepath.Base(rawURL), nil)
			if err != nil {
				return nil, "", err
			}
			res, err := srv.Client().Do(req)
			if err != nil {
				return nil, "", err
			}
			defer res.Body.Close()
			if res.StatusCode < 200 || res.StatusCode >= 300 {
				return nil, "", fmt.Errorf("status %d", res.StatusCode)
			}
			var buf bytes.Buffer
			if _, err := buf.ReadFrom(res.Body); err != nil {
				return nil, "", err
			}
			return buf.Bytes(), res.Header.Get("Content-Type"), nil
		},
	}
	if err := host.RegisterBuiltin(src); err != nil {
		t.Fatal(err)
	}
	svc, err := catalog.New(catalog.Options{
		DataRoot:          t.TempDir(),
		Source:            host,
		Host:              host,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	listing, err := svc.Browse(context.Background(), src.id, nil)
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	urls := make([]string, 0, len(listing.Tracks))
	for _, tr := range listing.Tracks {
		if tr.CoverURL == nil {
			t.Fatalf("missing CoverURL for track %s", tr.RemoteTrackID)
		}
		urls = append(urls, *tr.CoverURL)
	}
	return svc, urls
}

func TestCoverBitmapBoundsRemoteFetchConcurrency100Items(t *testing.T) {
	pngData := encodeTestCover(t, 32, "png")
	var inFlight, maxInFlight, fetched atomic.Int32

	svc, urls := newTestCatalogWithArtworkHandler(t, func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(8 * time.Millisecond)
		inFlight.Add(-1)
		fetched.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	})

	poster := &queuedPoster{}
	var postedCount atomic.Int32
	store := NewStore(&app.Services{Catalog: svc}, func(fn func()) {
		poster.post(func() {
			fn()
			postedCount.Add(1)
		})
	})

	for i := range urls {
		u := urls[i]
		if bmp := store.ArtworkBitmap(&u, model.CoverArtThumb); bmp != nil {
			t.Fatalf("expected nil on initial cache miss for item %d", i)
		}
	}

	deadline := time.Now().Add(15 * time.Second)
	for postedCount.Load() < int32(len(urls)) {
		poster.drain()
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d remote covers: posted=%d fetched=%d", len(urls), postedCount.Load(), fetched.Load())
		}
		time.Sleep(time.Millisecond)
	}
	poster.drain()

	limit := int32(CoverFetchLimit())
	if maxInFlight.Load() < 1 {
		t.Fatalf("maxInFlight = %d, want >= 1", maxInFlight.Load())
	}
	if maxInFlight.Load() > limit {
		t.Fatalf("concurrent remote cover fetches = %d exceeded CoverFetchLimit() = %d", maxInFlight.Load(), limit)
	}
}

func TestCoverBitmapTransientFetchFailureRecovers(t *testing.T) {
	pngData := encodeTestCover(t, 32, "png")
	var failMode atomic.Bool
	failMode.Store(true)
	var attempts atomic.Int32
	firstAttemptDone := make(chan struct{}, 1)

	svc, urls := newTestCatalogWithArtworkHandler(t, func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if failMode.Load() {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			if n == 1 {
				select {
				case firstAttemptDone <- struct{}{}:
				default:
				}
			}
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	})

	poster := &queuedPoster{}
	store := NewStore(&app.Services{Catalog: svc}, poster.post)
	targetURL := urls[0]

	if bmp := store.ArtworkBitmap(&targetURL, model.CoverArtThumb); bmp != nil {
		t.Fatal("expected nil on initial miss")
	}
	select {
	case <-firstAttemptDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial failing fetch")
	}
	// Wait briefly for clearFailedCoverCache to complete after the HTTP 429 returns.
	key := coverCacheKey{hash: targetURL, size: model.CoverArtThumb}
	deadline := time.Now().Add(2 * time.Second)
	for {
		coverCache.Lock()
		_, pinned := coverCache.items[key]
		coverCache.Unlock()
		if !pinned {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transient fetch failure remained pinned in coverCache")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Recover server and revisit the cover: it must retry and load the bitmap.
	failMode.Store(false)
	_ = store.ArtworkBitmap(&targetURL, model.CoverArtThumb)
	waitForQueued(t, poster)
	poster.drain()

	if bmp := store.ArtworkBitmap(&targetURL, model.CoverArtThumb); bmp == nil {
		t.Fatal("expected cover bitmap to load after transient failure recovered")
	}
}

func BenchmarkCoverFanOut(b *testing.B) {
	const (
		sidebarRows  = 30
		browserCards = 20
		loadedCovers = 30
	)
	store := NewStore(nil, func(fn func()) { fn() })
	bmp := decodeCoverBitmap(encodeTestCover(b, 16, "png"), model.CoverArtThumb)
	var seq atomic.Uint64

	var evals int64
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		prefix := fmt.Sprintf("bench-fanout-%d", seq.Add(1))
		sidebarSongs := make([]*model.Song, sidebarRows)
		for i := range sidebarRows {
			sidebarSongs[i] = &model.Song{Hash: fmt.Sprintf("%s-row-%d", prefix, i), HasCoverArt: true}
		}
		cardSongs := make([]*model.Song, browserCards)
		for i := range browserCards {
			cardSongs[i] = &model.Song{Hash: fmt.Sprintf("%s-card-%d", prefix, i), HasCoverArt: true}
		}
		var iterEvals atomic.Int64
		tt := ui.NewTester(func() {
			for _, song := range sidebarSongs {
				song := song
				ui.Watch(func() *ui.Bitmap {
					iterEvals.Add(1)
					return store.CoverBitmap(song, model.CoverArtThumb)
				}, func(*ui.Bitmap, *ui.Bitmap) {})
			}
			for _, song := range cardSongs {
				song := song
				ui.Watch(func() *ui.Bitmap {
					iterEvals.Add(1)
					return store.CoverBitmap(song, model.CoverArtCard)
				}, func(*ui.Bitmap, *ui.Bitmap) {})
			}
		}, 64, 64)
		tt.Frame()
		iterEvals.Store(0)
		b.StartTimer()

		for i := range loadedCovers {
			store.storeCoverBitmap(coverCacheKey{hash: sidebarSongs[i].Hash, size: model.CoverArtThumb}, bmp)
		}

		b.StopTimer()
		evals += iterEvals.Load()
		tt.Close()
		b.StartTimer()
	}
	b.ReportMetric(float64(evals)/float64(b.N*loadedCovers), "evals/cover")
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
