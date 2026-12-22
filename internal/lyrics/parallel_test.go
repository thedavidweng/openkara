package lyrics

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type funcTrackFetcher struct {
	sourceID string
	fn       func(ctx context.Context) (string, bool, error)
}

func (f *funcTrackFetcher) SourceID() string { return f.sourceID }

func (f *funcTrackFetcher) Fetch(ctx context.Context) (string, bool, error) {
	return f.fn(ctx)
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func quotedTestTTML(text string) string {
	ttml := fmt.Sprintf(`<tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:02.000"><span begin="00:01.000" end="00:02.000">%s</span></p></div></body></tt>`, text)
	q := strconv.Quote(ttml)
	return strings.ReplaceAll(q[1:len(q)-1], `\u003c`, `<`)
}

func TestFetchOnlineTimedFallbackLatency(t *testing.T) {
	const hopDelay = 150 * time.Millisecond

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !sleepWithContext(r.Context(), hopDelay) {
			return
		}
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			fmt.Fprint(w, `{"status":200,"data":{"items":[],"pagination":{"page":1,"pageSize":5,"total":0,"totalPages":0,"hasMore":false}}}`)
		case "/api/get":
			http.NotFound(w, r)
		case "/jsonapi":
			fmt.Fprint(w, `[{"id":"1","title":"Song","artist":"Artist","duration":180,"score":0.95,"lrc":"[00:01.00]fallback line"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	track := &funcTrackFetcher{
		sourceID: "mockstream",
		fn: func(ctx context.Context) (string, bool, error) {
			if !sleepWithContext(ctx, hopDelay) {
				return "", false, ctx.Err()
			}
			return "", false, nil
		},
	}

	dur := uint64(180)
	query := LookupQuery{
		TrackName:       "Song",
		ArtistName:      "Artist",
		AlbumName:       "Album",
		DurationSeconds: &dur,
	}

	start := time.Now()
	result, err := fetchOnlineTimed(
		context.Background(),
		query,
		track,
		NewAMLLClient(server.URL),
		NewLRCLIBClient(server.URL),
		NewLrcAPIClient(server.URL),
	)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("fetchOnlineTimed error: %v", err)
	}
	if !result.found || result.source != model.LyricsSourceLRCAPI {
		t.Fatalf("expected lrcapi fallback hit, got %+v", result)
	}
	if result.wordTimedCheckedAt == nil {
		t.Fatalf("expected wordTimedCheckedAt stamped on clean AMLL miss")
	}
	// With parallel providers and parallel AMLL album/album-less searches,
	// a 150ms-per-hop fallback hit should complete in ~150ms (well under 350ms,
	// <= 2 network round trips) instead of ~914ms across 6 serial calls.
	if elapsed >= 350*time.Millisecond {
		t.Fatalf("fallback latency too high: %v (want < 350ms)", elapsed)
	}
	t.Logf("150ms mock fallback to lrcapi completed in %v (%d HTTP calls)", elapsed, calls.Load())
}

func TestServiceLyricsStaleCacheHitReturnsImmediatelyAndUpgradesAsync(t *testing.T) {
	const hopDelay = 150 * time.Millisecond

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sleepWithContext(r.Context(), hopDelay) {
			return
		}
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":77,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"]}],"pagination":{"page":1,"pageSize":5,"total":1,"totalPages":1,"hasMore":false}}}`)
		case "/v1/lyrics/get":
			fmt.Fprintf(w, `{"status":200,"data":{"id":77,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML("Upgraded"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	updates := make(chan Update, 4)
	service, err := New(Options{
		DBPath:      filepath.Join(t.TempDir(), "openkara.db"),
		AMLLBaseURL: server.URL,
		LRCLIBURL:   server.URL,
		LrcAPIURL:   server.URL,
		OnUpdate: func(u Update) {
			updates <- u
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "stale1", "stale1.mp3", "Song", "Artist", 180000); err != nil {
		t.Fatal(err)
	}
	staleProbe := unixNow() - 8*24*60*60
	if err := service.upsert(ctx, "stale1", "[00:01.00]cached line", model.LyricsSourceLRCLib, 0, &staleProbe); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	doc, err := service.Lyrics(ctx, "stale1", nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Lyrics failed: %v", err)
	}
	if doc.Source == nil || *doc.Source != model.LyricsSourceLRCLib || doc.Timing != model.LyricsTimingLine {
		t.Fatalf("expected immediate cached lrclib doc, got %+v", doc)
	}
	if elapsed >= 5*time.Millisecond {
		t.Fatalf("stale cache hit latency too high: %v (want < 5ms)", elapsed)
	}
	t.Logf("8-day-old stale cache hit returned in %v", elapsed)

	select {
	case u := <-updates:
		if u.SongID != "stale1" || u.Lyrics == nil || u.Lyrics.Source == nil || *u.Lyrics.Source != model.LyricsSourceAMLL || u.Lyrics.Timing != model.LyricsTimingWord {
			t.Fatalf("unexpected upgrade update: %+v", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async word-timed upgrade OnUpdate")
	}

	// Verify SQLite was updated with AMLL word-timed lyrics.
	upgradedDoc, err := service.Lyrics(ctx, "stale1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if upgradedDoc.Source == nil || *upgradedDoc.Source != model.LyricsSourceAMLL || upgradedDoc.Timing != model.LyricsTimingWord {
		t.Fatalf("expected persisted AMLL doc, got %+v", upgradedDoc)
	}
}

func TestFetchOnlineTimedStrictPriorityPrecedence(t *testing.T) {
	dur := uint64(180)
	query := LookupQuery{TrackName: "Song", ArtistName: "Artist", DurationSeconds: &dur}

	t.Run("track beats faster amll lrclib lrcapi and cancels slower lower priority", func(t *testing.T) {
		var amllCanceled atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				if !sleepWithContext(r.Context(), 2*time.Second) {
					amllCanceled.Store(true)
					return
				}
				fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":1,"filename":"a.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
			case "/api/get":
				sleepWithContext(r.Context(), 10*time.Millisecond)
				fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":180,"syncedLyrics":"[00:01.00]lrclib"}`)
			case "/jsonapi":
				sleepWithContext(r.Context(), 10*time.Millisecond)
				fmt.Fprint(w, `[{"id":"1","title":"Song","artist":"Artist","duration":180,"score":0.9,"lrc":"[00:01.00]lrcapi"}]`)
			}
		}))
		defer server.Close()

		track := &funcTrackFetcher{
			sourceID: "tidal",
			fn: func(ctx context.Context) (string, bool, error) {
				if !sleepWithContext(ctx, 80*time.Millisecond) {
					return "", false, ctx.Err()
				}
				return "[00:01.00]track wins", true, nil
			},
		}

		start := time.Now()
		res, err := fetchOnlineTimed(context.Background(), query, track, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
		elapsed := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if !res.found || res.source != model.StreamingLyricsSource("tidal") {
			t.Fatalf("expected track winner, got %+v", res)
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("expected early return without waiting for slow AMLL, took %v", elapsed)
		}
		// Give canceled handler a moment to observe context cancellation.
		deadline := time.Now().Add(500 * time.Millisecond)
		for !amllCanceled.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if !amllCanceled.Load() {
			t.Fatal("expected slow AMLL request to be canceled when track won")
		}
	})

	t.Run("amll beats faster lrclib and lrcapi", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				sleepWithContext(r.Context(), 60*time.Millisecond)
				fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":2,"filename":"a.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
			case "/v1/lyrics/get":
				sleepWithContext(r.Context(), 60*time.Millisecond)
				fmt.Fprintf(w, `{"status":200,"data":{"id":2,"filename":"a.ttml","musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML("AMLL"))
			case "/api/get":
				sleepWithContext(r.Context(), 10*time.Millisecond)
				fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":180,"syncedLyrics":"[00:01.00]lrclib"}`)
			case "/jsonapi":
				sleepWithContext(r.Context(), 10*time.Millisecond)
				fmt.Fprint(w, `[{"id":"1","title":"Song","artist":"Artist","duration":180,"score":0.9,"lrc":"[00:01.00]lrcapi"}]`)
			}
		}))
		defer server.Close()

		res, err := fetchOnlineTimed(context.Background(), query, nil, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
		if err != nil {
			t.Fatal(err)
		}
		if !res.found || res.source != model.LyricsSourceAMLL {
			t.Fatalf("expected AMLL winner, got %+v", res)
		}
	})

	t.Run("lrclib beats faster lrcapi", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				sleepWithContext(r.Context(), 20*time.Millisecond)
				fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
			case "/api/get":
				sleepWithContext(r.Context(), 100*time.Millisecond)
				fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":180,"syncedLyrics":"[00:01.00]lrclib"}`)
			case "/jsonapi":
				sleepWithContext(r.Context(), 10*time.Millisecond)
				fmt.Fprint(w, `[{"id":"1","title":"Song","artist":"Artist","duration":180,"score":0.9,"lrc":"[00:01.00]lrcapi"}]`)
			}
		}))
		defer server.Close()

		res, err := fetchOnlineTimed(context.Background(), query, nil, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
		if err != nil {
			t.Fatal(err)
		}
		if !res.found || res.source != model.LyricsSourceLRCLib || res.wordTimedCheckedAt == nil {
			t.Fatalf("expected LRCLIB winner with wordTimedCheckedAt, got %+v", res)
		}
	})
}

func TestAMLLParallelSearchPrefersAlbumAndCancelsFallback(t *testing.T) {
	t.Run("prefers slower album-scoped match over faster album-less match", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			if r.URL.Path != "/v1/lyrics/search" {
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("albumName") != "" {
				sleepWithContext(r.Context(), 80*time.Millisecond)
				fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":101,"filename":"album.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
				return
			}
			sleepWithContext(r.Context(), 10*time.Millisecond)
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":202,"filename":"plain.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
		}))
		defer server.Close()

		item, err := NewAMLLClient(server.URL).searchConfidentItem(context.Background(), LookupQuery{
			TrackName:  "Song",
			ArtistName: "Artist",
			AlbumName:  "Special Album",
		})
		if err != nil {
			t.Fatal(err)
		}
		if item == nil || item.ID != 101 {
			t.Fatalf("expected album-scoped item 101, got %+v", item)
		}
	})

	t.Run("cancels slow album-less search when album-scoped search hits", func(t *testing.T) {
		var plainCanceled atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			if r.URL.Path != "/v1/lyrics/search" {
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("albumName") != "" {
				sleepWithContext(r.Context(), 20*time.Millisecond)
				fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":101,"filename":"album.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
				return
			}
			if !sleepWithContext(r.Context(), 2*time.Second) {
				plainCanceled.Store(true)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
		}))
		defer server.Close()

		start := time.Now()
		item, err := NewAMLLClient(server.URL).searchConfidentItem(context.Background(), LookupQuery{
			TrackName:  "Song",
			ArtistName: "Artist",
			AlbumName:  "Special Album",
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if item == nil || item.ID != 101 {
			t.Fatalf("expected album-scoped item 101, got %+v", item)
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("expected fast return without waiting for album-less search, took %v", elapsed)
		}
		deadline := time.Now().Add(500 * time.Millisecond)
		for !plainCanceled.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if !plainCanceled.Load() {
			t.Fatal("expected slow album-less search to be canceled")
		}
	})
}

func TestFetchOnlineTimedWordTimedCheckedAtAndDefiniteMissing(t *testing.T) {
	dur := uint64(180)
	query := LookupQuery{TrackName: "Song", ArtistName: "Artist", DurationSeconds: &dur}

	t.Run("does not stamp wordTimedCheckedAt when AMLL errors", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				http.Error(w, "boom", http.StatusInternalServerError)
			case "/api/get":
				fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":180,"syncedLyrics":"[00:01.00]lrclib"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		res, err := fetchOnlineTimed(context.Background(), query, nil, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.found || res.source != model.LyricsSourceLRCLib {
			t.Fatalf("expected lrclib hit, got %+v", res)
		}
		if res.wordTimedCheckedAt != nil {
			t.Fatalf("expected nil wordTimedCheckedAt when AMLL errored, got %v", *res.wordTimedCheckedAt)
		}
	})

	t.Run("does not set definiteMissing when any provider errors", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
			case "/api/get":
				http.Error(w, "lrclib unavailable", http.StatusServiceUnavailable)
			case "/jsonapi":
				fmt.Fprint(w, `{"message":"未找到歌词"}`)
			}
		}))
		defer server.Close()

		res, err := fetchOnlineTimed(context.Background(), query, nil, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
		if err == nil {
			t.Fatalf("expected error when lrclib failed, got %+v", res)
		}
		if res.definiteMissing {
			t.Fatal("definiteMissing must be false when a provider errors")
		}
	})

	t.Run("sets definiteMissing when all providers cleanly miss", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
			case "/api/get":
				http.NotFound(w, r)
			case "/jsonapi":
				fmt.Fprint(w, `{"message":"未找到歌词"}`)
			}
		}))
		defer server.Close()

		res, err := fetchOnlineTimed(context.Background(), query, nil, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.found || !res.definiteMissing {
			t.Fatalf("expected definiteMissing=true, got %+v", res)
		}
	})
}

func TestBackgroundUpgradeRespectsProtectedSources(t *testing.T) {
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			select {
			case <-probeStarted:
			default:
				close(probeStarted)
			}
			select {
			case <-releaseProbe:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":88,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
		case "/v1/lyrics/get":
			fmt.Fprintf(w, `{"status":200,"data":{"id":88,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML("Auto"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "prot1", "prot1.mp3", "Song", "Artist", 180000); err != nil {
		t.Fatal(err)
	}
	staleProbe := unixNow() - 8*24*60*60
	if err := service.upsert(ctx, "prot1", "[00:01.00]old", model.LyricsSourceLRCLib, 0, &staleProbe); err != nil {
		t.Fatal(err)
	}

	// Trigger background upgrade.
	if _, err := service.Lyrics(ctx, "prot1", nil); err != nil {
		t.Fatal(err)
	}
	<-probeStarted

	// User saves manual lyrics while probe is in flight.
	if err := service.Save(ctx, "prot1", "[00:01.00]manual lyrics"); err != nil {
		t.Fatal(err)
	}
	close(releaseProbe)

	// Wait for background upgrade goroutine to finish.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		service.mu.Lock()
		_, busy := service.upgrading["prot1"]
		service.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	doc, err := service.Lyrics(ctx, "prot1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Source == nil || *doc.Source != model.LyricsSourceManual {
		t.Fatalf("manual lyrics were overwritten: %+v", doc)
	}
}

func TestBackgroundUpgradeDiscardedWhenLyricsCleared(t *testing.T) {
	runCase := func(t *testing.T, songID string, clearFn func(ctx context.Context, s *Service) error) {
		t.Helper()

		probeStarted := make(chan struct{})
		releaseProbe := make(chan struct{})
		var startOnce sync.Once

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				startOnce.Do(func() { close(probeStarted) })
				select {
				case <-releaseProbe:
				case <-r.Context().Done():
					return
				}
				fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":91,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
			case "/v1/lyrics/get":
				fmt.Fprintf(w, `{"status":200,"data":{"id":91,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML("Resurrected"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		updates := make(chan Update, 8)
		var mutations atomic.Int32
		service, err := New(Options{
			DBPath:      filepath.Join(t.TempDir(), "openkara.db"),
			AMLLBaseURL: server.URL,
			LRCLIBURL:   server.URL,
			LrcAPIURL:   server.URL,
			OnUpdate: func(u Update) {
				updates <- u
			},
			OnMutation: func() {
				mutations.Add(1)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = service.Close() })

		ctx := context.Background()
		if err := EnsureSongForTest(ctx, service.DB(), songID, songID+".mp3", "Song", "Artist", 180000); err != nil {
			t.Fatal(err)
		}
		staleProbe := unixNow() - 8*24*60*60
		if err := service.upsert(ctx, songID, "[00:01.00]cached line", model.LyricsSourceLRCLib, 0, &staleProbe); err != nil {
			t.Fatal(err)
		}

		// Render cached lyrics and trigger the background upgrade.
		doc, err := service.Lyrics(ctx, songID, nil)
		if err != nil {
			t.Fatalf("Lyrics failed: %v", err)
		}
		if doc.Source == nil || *doc.Source != model.LyricsSourceLRCLib {
			t.Fatalf("expected cached lrclib doc, got %+v", doc)
		}

		// Wait until the provider request is paused in flight.
		<-probeStarted

		// Clear lyrics while the background upgrade is paused.
		if err := clearFn(ctx, service); err != nil {
			t.Fatalf("clear lyrics failed: %v", err)
		}

		// Drain the nil-lyrics notification emitted by the clear operation itself.
		select {
		case u := <-updates:
			if u.SongID != songID || u.Lyrics != nil {
				t.Fatalf("expected nil-lyrics clear update for %s, got %+v", songID, u)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for clear update notification")
		}
		mutationsAfterClear := mutations.Load()

		// Resume the provider and wait deterministically for the background upgrade goroutine to finish.
		close(releaseProbe)
		service.bgWG.Wait()

		// Cleared lyrics must remain absent in SQLite.
		entry, err := service.cacheEntry(ctx, songID)
		if err != nil {
			t.Fatalf("cacheEntry failed: %v", err)
		}
		if entry != nil {
			t.Fatalf("cleared lyrics were resurrected in cache: %+v", entry)
		}

		// No update or mutation notification should be emitted when the write is discarded.
		select {
		case u := <-updates:
			t.Fatalf("unexpected update notification after discarded upgrade: %+v", u)
		default:
		}
		if got := mutations.Load(); got != mutationsAfterClear {
			t.Fatalf("unexpected mutation notification after discarded upgrade: before=%d after=%d", mutationsAfterClear, got)
		}
	}

	t.Run("clearing one song via Delete", func(t *testing.T) {
		runCase(t, "clear-one", func(ctx context.Context, s *Service) error {
			return s.Delete(ctx, "clear-one")
		})
	})

	t.Run("clearing all lyrics via DeleteAll", func(t *testing.T) {
		runCase(t, "clear-all", func(ctx context.Context, s *Service) error {
			count, err := s.DeleteAll(ctx)
			if err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("expected DeleteAll count 1, got %d", count)
			}
			return nil
		})
	})
}

func TestRetryWordTimedRemainsSynchronous(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sleepWithContext(r.Context(), 50*time.Millisecond)
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":99,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
		case "/v1/lyrics/get":
			fmt.Fprintf(w, `{"status":200,"data":{"id":99,"filename":"song.ttml","musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML("SyncUpgrade"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "retry1", "retry1.mp3", "Song", "Artist", 180000); err != nil {
		t.Fatal(err)
	}
	staleProbe := unixNow() - 8*24*60*60
	if err := service.upsert(ctx, "retry1", "[00:01.00]old", model.LyricsSourceLRCLib, 0, &staleProbe); err != nil {
		t.Fatal(err)
	}

	res, err := service.RetryWordTimed(ctx, "retry1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Document.Source == nil || *res.Document.Source != model.LyricsSourceAMLL || res.Document.Timing != model.LyricsTimingWord {
		t.Fatalf("expected synchronous AMLL word-timed result, got %+v", res)
	}
}

func TestConcurrencyDeduplicationCoalescingAndCleanClose(t *testing.T) {
	t.Run("deduplicates concurrent background upgrades", func(t *testing.T) {
		var amllSearchCalls atomic.Int32
		gate := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				amllSearchCalls.Add(1)
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
				fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		service := newLyricsService(t, server.URL)
		ctx := context.Background()
		if err := EnsureSongForTest(ctx, service.DB(), "dedup1", "dedup1.mp3", "Song", "Artist", 180000); err != nil {
			t.Fatal(err)
		}
		staleProbe := unixNow() - 8*24*60*60
		if err := service.upsert(ctx, "dedup1", "[00:01.00]cached", model.LyricsSourceLRCLib, 0, &staleProbe); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := service.Lyrics(ctx, "dedup1", nil); err != nil {
					t.Errorf("Lyrics error: %v", err)
				}
			}()
		}
		wg.Wait()
		close(gate)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			service.mu.Lock()
			_, busy := service.upgrading["dedup1"]
			service.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		if got := amllSearchCalls.Load(); got != 1 {
			t.Fatalf("expected exactly 1 deduplicated AMLL search call, got %d", got)
		}
	})

	t.Run("coalesces concurrent cache-miss lookups and tolerates partial cancellation", func(t *testing.T) {
		var lrclibCalls atomic.Int32
		started := make(chan struct{})
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			switch r.URL.Path {
			case "/v1/lyrics/search":
				fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
			case "/api/get":
				lrclibCalls.Add(1)
				select {
				case <-started:
				default:
					close(started)
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":180,"syncedLyrics":"[00:01.00]shared"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		service := newLyricsService(t, server.URL)
		ctx := context.Background()
		if err := EnsureSongForTest(ctx, service.DB(), "coal1", "coal1.mp3", "Song", "Artist", 180000); err != nil {
			t.Fatal(err)
		}

		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		type outcome struct {
			doc model.LyricsDocument
			err error
		}
		chCanceled := make(chan outcome, 1)
		chPrimary := make(chan outcome, 1)
		chSecondary := make(chan outcome, 1)

		go func() {
			doc, err := service.Lyrics(cancelCtx, "coal1", nil)
			chCanceled <- outcome{doc, err}
		}()
		<-started

		go func() {
			doc, err := service.Lyrics(ctx, "coal1", nil)
			chPrimary <- outcome{doc, err}
		}()
		go func() {
			doc, err := service.Lyrics(ctx, "coal1", nil)
			chSecondary <- outcome{doc, err}
		}()

		// Wait until all 3 callers are joined on the same inflight entry.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			service.mu.Lock()
			call := service.inflight["coal1"]
			waiters := 0
			if call != nil {
				waiters = call.waiters
			}
			service.mu.Unlock()
			if waiters == 3 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Cancel the first caller; the remaining two should still succeed.
		cancel()
		if res := <-chCanceled; res.err == nil {
			t.Fatalf("expected canceled caller to get error, got %+v", res)
		}

		close(release)
		for _, ch := range []chan outcome{chPrimary, chSecondary} {
			res := <-ch
			if res.err != nil {
				t.Fatalf("coalesced caller failed: %v", res.err)
			}
			if res.doc.Source == nil || *res.doc.Source != model.LyricsSourceLRCLib {
				t.Fatalf("unexpected doc: %+v", res.doc)
			}
		}

		if got := lrclibCalls.Load(); got != 1 {
			t.Fatalf("expected 1 coalesced LRCLIB fetch, got %d", got)
		}
	})

	t.Run("Service.Close cancels background upgrades and waits without goroutine leaks", func(t *testing.T) {
		probeStarted := make(chan struct{})
		probeCanceled := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/lyrics/search" {
				select {
				case <-probeStarted:
				default:
					close(probeStarted)
				}
				<-r.Context().Done()
				select {
				case <-probeCanceled:
				default:
					close(probeCanceled)
				}
				return
			}
			http.NotFound(w, r)
		}))
		defer server.Close()

		beforeGoroutines := runtime.NumGoroutine()

		service, err := New(Options{
			DBPath:      filepath.Join(t.TempDir(), "openkara.db"),
			AMLLBaseURL: server.URL,
			LRCLIBURL:   server.URL,
			LrcAPIURL:   server.URL,
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if err := EnsureSongForTest(ctx, service.DB(), "close1", "close1.mp3", "Song", "Artist", 180000); err != nil {
			t.Fatal(err)
		}
		staleProbe := unixNow() - 8*24*60*60
		if err := service.upsert(ctx, "close1", "[00:01.00]cached", model.LyricsSourceLRCLib, 0, &staleProbe); err != nil {
			t.Fatal(err)
		}

		if _, err := service.Lyrics(ctx, "close1", nil); err != nil {
			t.Fatal(err)
		}
		<-probeStarted

		if err := service.Close(); err != nil {
			t.Fatalf("Close returned error: %v", err)
		}

		select {
		case <-probeCanceled:
		case <-time.After(time.Second):
			t.Fatal("background upgrade was not canceled on Service.Close")
		}

		// Close server and allow HTTP transport idle goroutines to settle.
		server.Close()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if runtime.NumGoroutine() <= beforeGoroutines+4 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if after := runtime.NumGoroutine(); after > beforeGoroutines+4 {
			t.Fatalf("possible goroutine leak: before=%d after=%d", beforeGoroutines, after)
		}
	})
}

func TestFetchOnlineTimedDeadlineStopsWaitingForTrackFetch(t *testing.T) {
	old := onlineFetchTimeout
	// The other providers must answer within this, also on a busy machine.
	onlineFetchTimeout = 500 * time.Millisecond
	defer func() { onlineFetchTimeout = old }()

	release := make(chan struct{})
	var cancelled atomic.Bool
	track := &funcTrackFetcher{sourceID: "fixture", fn: func(ctx context.Context) (string, bool, error) {
		select {
		case <-release:
			return "", false, nil
		case <-ctx.Done():
			cancelled.Store(true)
			return "", false, ctx.Err()
		}
	}}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
		case "/api/get":
			fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":180}`)
		case "/jsonapi":
			fmt.Fprint(w, `[]`)
		}
	}))
	defer server.Close()

	query := LookupQuery{TrackName: "Song", ArtistName: "Artist"}
	start := time.Now()
	res, err := fetchOnlineTimed(context.Background(), query, track, NewAMLLClient(server.URL), NewLRCLIBClient(server.URL), NewLrcAPIClient(server.URL))
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if res.found {
		t.Fatalf("expected no winner with a blocked track fetcher, got %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("selection must stop waiting for the plugin at the deadline, took %v", elapsed)
	}
	// Cancelling the plugin call at the lyrics deadline is safe: the host
	// finishes the call caller-side without aborting the shared instance
	// (covered by the sourcehost conformance suite), so either outcome is
	// acceptable here — what matters is that selection is not blocked.
	_ = cancelled.Load()
}

func TestAMLLAmbiguousAlbumSearchBlocksAlbumlessOverride(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		if r.URL.Path != "/v1/lyrics/search" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("albumName") != "" {
			// Two exact title+artist matches inside the album search: ambiguous.
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":101,"filename":"a.ttml","musicNames":["Song"],"artistNames":["Artist"]},{"id":102,"filename":"b.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
			return
		}
		// The album-less search has one exact match from a different release.
		fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":202,"filename":"plain.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
	}))
	defer server.Close()

	item, err := NewAMLLClient(server.URL).searchConfidentItem(context.Background(), LookupQuery{
		TrackName:  "Song",
		ArtistName: "Artist",
		AlbumName:  "Special Album",
	})
	if err != nil {
		t.Fatal(err)
	}
	if item != nil {
		t.Fatalf("ambiguous album search must stay a miss, got item %+v", item)
	}
}

func TestAMLLCleanEmptyAlbumSearchAllowsAlbumlessFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		if r.URL.Path != "/v1/lyrics/search" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("albumName") != "" {
			fmt.Fprint(w, `{"status":200,"data":{"items":[]}}`)
			return
		}
		fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":202,"filename":"plain.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
	}))
	defer server.Close()

	item, err := NewAMLLClient(server.URL).searchConfidentItem(context.Background(), LookupQuery{
		TrackName:  "Song",
		ArtistName: "Artist",
		AlbumName:  "Special Album",
	})
	if err != nil {
		t.Fatal(err)
	}
	if item == nil || item.ID != 202 {
		t.Fatalf("clean empty album search should allow the album-less match, got %+v", item)
	}
}

func TestUpgradePublishesCurrentOffsetAfterConcurrentEdit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":1,"filename":"a.ttml","musicNames":["Song"],"artistNames":["Artist"]}]}}`)
		case "/v1/lyrics/get":
			fmt.Fprintf(w, `{"status":200,"data":{"id":1,"musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML("hello"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "song1", "x.mp3", "Song", "Artist", 180000); err != nil {
		t.Fatal(err)
	}
	if err := service.upsert(ctx, "song1", "[00:01.00]hello", model.LyricsSourceLRCLib, 0, nil); err != nil {
		t.Fatal(err)
	}

	var publishedMu sync.Mutex
	var published []model.LyricsDocument
	service.onUpdate = func(update Update) {
		if update.Lyrics == nil {
			return
		}
		publishedMu.Lock()
		published = append(published, *update.Lyrics)
		publishedMu.Unlock()
	}
	// A timing edit lands inside the upgrade's own mutation notification —
	// after the write commits but before it publishes.
	var editDone atomic.Bool
	service.onMutation = func() {
		if editDone.CompareAndSwap(false, true) {
			if err := service.SetOffset(ctx, "song1", 500); err != nil {
				t.Errorf("concurrent SetOffset: %v", err)
			}
		}
	}

	entry, err := service.cacheEntry(ctx, "song1")
	if err != nil || entry == nil {
		t.Fatalf("missing cache entry: %+v err=%v", entry, err)
	}
	song, err := service.song(ctx, "song1")
	if err != nil {
		t.Fatal(err)
	}
	upgraded, _, err := service.upgradeWordTimed(ctx, song, entry)
	if err != nil {
		t.Fatal(err)
	}
	if upgraded == nil {
		t.Fatal("upgrade did not produce word-timed lyrics")
	}

	publishedMu.Lock()
	defer publishedMu.Unlock()
	if len(published) == 0 {
		t.Fatal("upgrade published nothing")
	}
	last := published[len(published)-1]
	if last.OffsetMS != 500 {
		t.Fatalf("published document offset = %d, want the concurrent edit's 500", last.OffsetMS)
	}
}
