package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoaudio "github.com/egoist/mygo/audio"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type blockingCredStore struct {
	inner   credentials.Store
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingCredStore) Get(service, account string) (string, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return b.inner.Get(service, account)
}

func (b *blockingCredStore) Set(service, account, secret string) error {
	return b.inner.Set(service, account, secret)
}

func (b *blockingCredStore) Delete(service, account string) error {
	return b.inner.Delete(service, account)
}

type fakePlayerHandle struct {
	mu      sync.Mutex
	playing bool
	pos     time.Duration
}

func (p *fakePlayerHandle) Play() {
	p.mu.Lock()
	p.playing = true
	p.mu.Unlock()
}

func (p *fakePlayerHandle) Pause() {
	p.mu.Lock()
	p.playing = false
	p.mu.Unlock()
}

func (p *fakePlayerHandle) Stop() {
	p.mu.Lock()
	p.playing = false
	p.mu.Unlock()
}

func (p *fakePlayerHandle) Seek(position time.Duration) {
	p.mu.Lock()
	p.pos = position
	p.mu.Unlock()
}

func (p *fakePlayerHandle) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos += 33 * time.Millisecond
	return p.pos
}

func (p *fakePlayerHandle) Close()            {}
func (p *fakePlayerHandle) SetVolume(float64) {}
func (p *fakePlayerHandle) OnEnd(func()) func() {
	return func() {}
}

func (p *fakePlayerHandle) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing
}

type testLoopbackMediaClient struct{ client *http.Client }

func (c testLoopbackMediaClient) MediaClient(string) (*http.Client, error) { return c.client, nil }
func (c testLoopbackMediaClient) ValidateMediaRequest(string, string, map[string]string) error {
	return nil
}

func TestHooksPositionUpdatesPlaybackPositionBeforeOfflineIO(t *testing.T) {
	wav := makeDesktopTestWAV(1)
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	}))
	defer mediaServer.Close()

	dataRoot := t.TempDir()
	// Seed an offline index file on disk so Catalog.ObservePlayback's cold open
	// invokes credentials.Store.Get.
	sum := sha256.Sum256([]byte("songs"))
	offlineDir := filepath.Join(dataRoot, "offline-songs", hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(offlineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(offlineDir, "index"), []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}

	creds := &blockingCredStore{
		inner:   credentials.NewMemoryStore(),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	defer func() {
		select {
		case <-creds.release:
		default:
			close(creds.release)
		}
	}()

	source := &desktopFakeSource{handlers: map[string]func(context.Context, any) (any, error){}}
	catSvc, err := catalog.New(catalog.Options{
		DataRoot:          dataRoot,
		Source:            source,
		Credentials:       creds,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer catSvc.Close()

	engine := audio.NewEngine(
		audio.MapSongResolver{},
		audio.WithPlayerFactory(func(mygoaudio.Decoder) audio.PlayerHandle { return &fakePlayerHandle{} }),
		audio.WithStreamingMediaClientProvider(testLoopbackMediaClient{client: mediaServer.Client()}),
	)
	defer engine.Close()

	services := &app.Services{
		I18n:    i18n.Must("en"),
		Audio:   engine,
		Catalog: catSvc,
	}

	positionUpdated := make(chan uint64, 1)
	var store *appstate.Store
	store = appstate.NewStore(services, func(fn func()) {
		fn()
		if pos := store.PlaybackPositionMS.Peek(); pos > 0 {
			select {
			case positionUpdated <- pos:
			default:
			}
		}
	})
	wireEvents(store)

	if err := engine.PlayStream(context.Background(), model.StreamingPreview{
		SourceID:      "songs",
		RemoteTrackID: "1",
		Title:         "Streamed Song",
		Artist:        "Artist",
		StreamURL:     mediaServer.URL + "/song.wav",
		DurationMs:    60000,
	}); err != nil {
		t.Fatalf("PlayStream failed: %v", err)
	}

	// Verify PlaybackPositionMS is dispatched BEFORE releasing the blocked keychain call.
	select {
	case pos := <-positionUpdated:
		if pos == 0 {
			t.Fatal("expected positive playback position")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("PlaybackPositionMS did not update while offline keychain I/O was blocked")
	}

	// Confirm ObservePlayback actually reached the blocked keychain call.
	select {
	case <-creds.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("expected Catalog.ObservePlayback to invoke credentials.Store.Get")
	}

	close(creds.release)
}
