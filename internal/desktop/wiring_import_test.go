package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type desktopFakeSource struct {
	mu       sync.Mutex
	handlers map[string]func(ctx context.Context, params any) (any, error)
}

func (f *desktopFakeSource) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	f.mu.Lock()
	handler := f.handlers[method]
	f.mu.Unlock()
	if handler == nil {
		return errors.New("unexpected method " + method)
	}
	result, err := handler(ctx, params)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(result)
	return json.Unmarshal(data, out)
}

func makeDesktopTestWAV(seed int) []byte {
	const (
		sampleRate = 8000
		numSamples = 800
		dataSize   = numSamples * 2
	)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	freq := 240.0 + float64(seed*13)
	for i := 0; i < numSamples; i++ {
		sample := int16(math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)) * 8000)
		_ = binary.Write(&buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func TestWireEventsCoalescesLibraryRefreshesPerCommitBatch(t *testing.T) {
	const trackCount = 16
	wavs := make([][]byte, trackCount)
	for i := 0; i < trackCount; i++ {
		wavs[i] = makeDesktopTestWAV(i + 1)
	}

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idxStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/audio/"), ".wav")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 || idx >= trackCount {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wavs[idx])
	}))
	defer mediaServer.Close()

	tracks := make([]map[string]any, trackCount)
	for i := 0; i < trackCount; i++ {
		tracks[i] = map[string]any{
			"id":          fmt.Sprintf("w-%02d", i),
			"title":       fmt.Sprintf("Wired Track %02d", i),
			"artists":     []string{"Artist"},
			"duration_ms": 1000,
		}
	}

	source := &desktopFakeSource{handlers: map[string]func(context.Context, any) (any, error){
		"playlist.tracks": func(ctx context.Context, params any) (any, error) {
			return map[string]any{
				"playlist":    map[string]any{"id": "p-wire", "name": "Wired Playlist", "track_count": trackCount},
				"items":       tracks,
				"next_cursor": nil,
			}, nil
		},
		"tracks.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
		},
		"media.resolve": func(ctx context.Context, params any) (any, error) {
			m, _ := params.(map[string]any)
			id, _ := m["track_id"].(string)
			idx, _ := strconv.Atoi(strings.TrimPrefix(id, "w-"))
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            fmt.Sprintf("%s/audio/%d.wav", mediaServer.URL, idx),
					"headers":        map[string]string{},
					"file_extension": "wav",
				},
			}, nil
		},
		"lyrics.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"lyrics": nil}, nil
		},
	}}

	libraryRoot := filepath.Join(t.TempDir(), "library")
	if _, err := library.CreateRoot(libraryRoot); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "wired-lib"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: libraryRoot}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	libSvc, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer libSvc.Close()
	if err := libSvc.OpenActive(); err != nil {
		t.Fatal(err)
	}

	catSvc, err := catalog.New(catalog.Options{
		DataRoot:          t.TempDir(),
		Source:            source,
		Library:           libSvc,
		Config:            cfg,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer catSvc.Close()

	var (
		dispatchMu       sync.Mutex
		refreshCallCount atomic.Int32
	)
	services := &app.Services{
		I18n:    i18n.Must("en"),
		Config:  cfg,
		Library: libSvc,
		Catalog: catSvc,
	}
	var store *appstate.Store
	store = appstate.NewStore(services, func(fn func()) {
		dispatchMu.Lock()
		wasLoading := store.LibraryStatus.Peek().Loading
		fn()
		nowLoading := store.LibraryStatus.Peek().Loading
		dispatchMu.Unlock()
		if !wasLoading && nowLoading {
			refreshCallCount.Add(1)
		}
	})
	wireEvents(store)

	progress, err := catSvc.ImportPlaylist(context.Background(), "fixture", "p-wire")
	if err != nil {
		t.Fatalf("ImportPlaylist failed: %v", err)
	}
	if len(progress.ImportedSongIDs) != trackCount {
		t.Fatalf("imported %d tracks, want %d", len(progress.ImportedSongIDs), trackCount)
	}

	// Wait briefly for the async RefreshLibrary goroutine to settle.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		dispatchMu.Lock()
		songsLen := len(store.Songs.Peek())
		dispatchMu.Unlock()
		if songsLen == trackCount {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 16 tracks with batch size 8 => 2 commit batches => at most 2 RefreshLibrary triggers
	// (previously 2 per track = 32 triggers).
	if got := refreshCallCount.Load(); got == 0 || got > 2 {
		t.Fatalf("RefreshLibrary triggered %d times for %d-track playlist, want 1..2 (per commit batch)", got, trackCount)
	}
}
