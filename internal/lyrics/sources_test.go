package lyrics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const testLyricsfile = "version: '1.0'\nlines:\n- text: Hello you\n  start_ms: 1000\n  end_ms: 2000\n  words:\n  - {text: 'Hello ', start_ms: 1000}\n  - {text: you, start_ms: 1500}\n"

// fakeSources answers for LRCLIB, AMLL and LrcAPI, and records who was asked.
type fakeSources struct {
	mu               sync.Mutex
	lrclib           map[string]string
	amll, lrcapi     string
	lrclibDown       bool
	lrclibN, lrcapiN int
	lrcapiDuration   int
	enabled          []string
	server           *httptest.Server
}

func newFakeSources(t *testing.T) *fakeSources {
	t.Helper()
	f := &fakeSources{enabled: DefaultSourceOrder, lrcapiDuration: 180}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/v1/lyrics/search":
			items := ""
			if f.amll != "" {
				items = `{"id":1,"filename":"a.ttml","musicNames":["Song"],"artistNames":["Artist"]}`
			}
			fmt.Fprintf(w, `{"status":200,"data":{"items":[%s]}}`, items)
		case "/v1/lyrics/get":
			fmt.Fprintf(w, `{"status":200,"data":{"id":1,"musicNames":["Song"],"artistNames":["Artist"],"lyrics":"%s"}}`, quotedTestTTML(f.amll))
		case "/api/get":
			f.lrclibN++
			if f.lrclibDown {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			if f.lrclib == nil {
				http.NotFound(w, r)
				return
			}
			record := map[string]any{"trackName": "Song", "artistName": "Artist", "duration": 180}
			for key, value := range f.lrclib {
				record[key] = value
			}
			_ = json.NewEncoder(w).Encode(record)
		case "/jsonapi":
			f.lrcapiN++
			if f.lrcapi == "" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `[{"title":"Song","artist":"Artist","duration":%d,"score":0.9,"lrc":%q}]`, f.lrcapiDuration, f.lrcapi)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeSources) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeSources) service(t *testing.T, root string) *Service {
	t.Helper()
	service, err := New(Options{DBPath: filepath.Join(t.TempDir(), "openkara.db"), LibraryRoot: root, AMLLBaseURL: f.server.URL, LRCLIBURL: f.server.URL, LrcAPIURL: f.server.URL, Sources: func() []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(f.enabled)
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close() })
	if err := EnsureSongForTest(context.Background(), service.DB(), "song", "song.mp3", "Song", "Artist", 180000); err != nil {
		t.Fatal(err)
	}
	return service
}

func mustLyrics(t *testing.T, service *Service) (model.LyricsSource, model.LyricsTimingKind) {
	t.Helper()
	doc, err := service.Lyrics(context.Background(), "song", nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Source == nil {
		return "", doc.Timing
	}
	return *doc.Source, doc.Timing
}

func waitForLyrics(t *testing.T, service *Service, source model.LyricsSource) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got, _ := mustLyrics(t, service)
		if got == source {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("lyrics source = %q, want %q", got, source)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitForUpgrades(service *Service) {
	for {
		service.mu.Lock()
		busy := len(service.upgrading)
		service.mu.Unlock()
		if busy == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTimingLevelBeatsSourceOrder(t *testing.T) {
	synced, plain := "[00:01.00]line", "just text"
	for _, tc := range []struct {
		name    string
		setup   func(*fakeSources)
		source  model.LyricsSource
		timing  model.LyricsTimingKind
		skipped bool
	}{
		{"word-timed LRCLIB beats line-timed LrcAPI placed first", func(f *fakeSources) {
			f.enabled = []string{SourceLrcAPI, SourceLRCLIB}
			f.lrcapi, f.lrclib = synced, map[string]string{"lyricsfile": testLyricsfile, "syncedLyrics": synced}
		}, model.LyricsSourceLRCLib, model.LyricsTimingWord, false},
		{"order settles equal levels", func(f *fakeSources) {
			f.enabled = []string{SourceLRCLIB, SourceAMLL}
			f.amll, f.lrclib = "Hello", map[string]string{"lyricsfile": testLyricsfile}
		}, model.LyricsSourceLRCLib, model.LyricsTimingWord, true},
		{"line-timed beats plain", func(f *fakeSources) {
			f.lrcapi, f.lrclib = synced, map[string]string{"plainLyrics": plain}
		}, model.LyricsSourceLRCAPI, model.LyricsTimingLine, false},
		{"plain is better than nothing", func(f *fakeSources) {
			f.lrclib = map[string]string{"plainLyrics": plain}
		}, model.LyricsSourceLRCLib, model.LyricsTimingPlain, false},
		{"a broken Lyricsfile falls back to synced lyrics", func(f *fakeSources) {
			f.lrclib = map[string]string{"lyricsfile": "lines: [", "syncedLyrics": synced}
		}, model.LyricsSourceLRCLib, model.LyricsTimingLine, false},
		{"one word for each line is not word timing", func(f *fakeSources) {
			f.lrclib = map[string]string{"lyricsfile": "lines:\n- {text: one line, start_ms: 1000, words: [{text: one line, start_ms: 1000}]}\n", "syncedLyrics": synced}
		}, model.LyricsSourceLRCLib, model.LyricsTimingLine, false},
		{"LrcAPI lyrics for another version are skipped", func(f *fakeSources) {
			f.lrcapi, f.lrcapiDuration, f.lrclib = synced, 200, map[string]string{"plainLyrics": plain}
		}, model.LyricsSourceLRCLib, model.LyricsTimingPlain, false},
		{"a source that is off is not asked", func(f *fakeSources) {
			f.enabled = []string{SourceLRCLIB}
			f.lrcapi, f.lrclib = synced, map[string]string{"plainLyrics": plain}
		}, model.LyricsSourceLRCLib, model.LyricsTimingPlain, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSources(t)
			tc.setup(f)
			source, timing := mustLyrics(t, f.service(t, ""))
			if source != tc.source || timing != tc.timing {
				t.Fatalf("got %s/%s, want %s/%s", source, timing, tc.source, tc.timing)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if tc.skipped && f.lrcapiN != 0 {
				t.Fatal("asked a source that is off")
			}
		})
	}
}

func TestSlowSourceDoesNotHoldUsableLyrics(t *testing.T) {
	old := betterSourceGrace
	betterSourceGrace = 50 * time.Millisecond
	defer func() { betterSourceGrace = old }()
	release := make(chan struct{})
	result := fetchOnline(context.Background(), LookupQuery{}, []onlineSource{
		{id: SourceAMLL, fetch: func(ctx context.Context, _ LookupQuery) (*timedLyrics, error) { <-release; return nil, nil }},
		{id: SourceLRCLIB, fetch: func(context.Context, LookupQuery) (*timedLyrics, error) {
			return newTimedLyrics("[00:01.00]line", model.LyricsSourceLRCLib), nil
		}},
	}, betterSourceGrace)
	close(release)
	if result.best == nil || !result.unfinished || result.settled() {
		t.Fatalf("result = %+v, want LRCLIB lyrics with a source still running", result)
	}
}

func TestSidecarLyricsGiveWayToWordTimedOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "song.lrc"), []byte("[00:01.00]mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFakeSources(t)
	f.lrclib = map[string]string{"syncedLyrics": "[00:01.00]line"}
	service := f.service(t, root)
	mustLyrics(t, service)
	waitForUpgrades(service)
	if source, _ := mustLyrics(t, service); source != model.LyricsSourceSidecar {
		t.Fatalf("line-timed online lyrics replaced the sidecar file: %s", source)
	}
	// A library from before the candidate table has no row for the file.
	if err := service.SetOffset(context.Background(), "song", 750); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DB().Exec(`DELETE FROM lyrics_candidates`); err != nil {
		t.Fatal(err)
	}
	f.set(func() { f.lrclib = map[string]string{"lyricsfile": testLyricsfile} })
	if err := service.SourcesChanged(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForLyrics(t, service, model.LyricsSourceLRCLib)
	waitForUpgrades(service)
	if doc, err := service.UseSource(context.Background(), "song", model.LyricsSourceSidecar); err != nil || doc.OffsetMS != 750 {
		t.Fatalf("sidecar after the upgrade: offset=%d err=%v", doc.OffsetMS, err)
	}
}

func TestChosenSourceGetsItsOwnFinerLyrics(t *testing.T) {
	ctx := context.Background()
	f := newFakeSources(t)
	f.lrclib = map[string]string{"syncedLyrics": "[00:01.00]line"}
	service := f.service(t, "")
	mustLyrics(t, service)
	if _, err := service.UseSource(ctx, "song", model.LyricsSourceLRCLib); err != nil {
		t.Fatal(err)
	}
	f.set(func() { f.lrclib = map[string]string{"lyricsfile": testLyricsfile} })
	options, err := service.RefreshSourceOptions(ctx, "song")
	if err != nil || options.Automatic || len(options.Options) != 1 || options.Options[0].Timing != model.LyricsTimingWord {
		t.Fatalf("options = %+v err=%v", options, err)
	}
	if source, timing := mustLyrics(t, service); source != model.LyricsSourceLRCLib || timing != model.LyricsTimingWord {
		t.Fatalf("lyrics in use = %s %s", source, timing)
	}
}

func TestLookupKeepsLyricsWrittenWhileItRan(t *testing.T) {
	ctx := context.Background()
	f := newFakeSources(t)
	service := f.service(t, "")
	service.providers = providers{track: trackFunc(func(ctx context.Context) (string, bool, error) {
		return "[00:01.00]online", true, service.Save(ctx, "song", "[00:01.00]mine")
	})}
	doc, err := service.Lyrics(ctx, "song", nil)
	if err != nil || !strings.Contains(doc.RawLRC, "mine") {
		t.Fatalf("lyrics = %q err=%v", doc.RawLRC, err)
	}
}

type trackFunc func(context.Context) (string, bool, error)

func (trackFunc) SourceID() string                                  { return "test" }
func (f trackFunc) Fetch(ctx context.Context) (string, bool, error) { return f(ctx) }

func TestSidecarFormatsKeepTheirOrder(t *testing.T) {
	found := []timedLyrics{{source: model.LyricsSourceSidecar}, {source: model.LyricsSourceSidecarLYS}, {source: model.LyricsSourceSidecarTTML}}
	if best := bestLyrics(found, nil); best.source != model.LyricsSourceSidecarTTML {
		t.Fatalf("best = %s", best.source)
	}
}

func TestUserChoosesSource(t *testing.T) {
	ctx := context.Background()
	f := newFakeSources(t)
	f.lrcapi, f.lrclib = "[00:01.00]other", map[string]string{"syncedLyrics": "[00:01.00]line"}
	service := f.service(t, "")
	waitForLyrics(t, service, model.LyricsSourceLRCLib)
	if err := service.SetOffset(ctx, "song", 500); err != nil {
		t.Fatal(err)
	}
	options, err := service.RefreshSourceOptions(ctx, "song")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.LyricsOption{
		{Source: model.LyricsSourceLRCLib, Timing: model.LyricsTimingLine, Current: true},
		{Source: model.LyricsSourceLRCAPI, Timing: model.LyricsTimingLine},
	}
	if !options.Automatic || !slices.Equal(options.Options, want) || len(options.Failed) != 0 {
		t.Fatalf("options = %+v", options)
	}

	if _, err := service.UseSource(ctx, "song", model.LyricsSourceLRCAPI); err != nil {
		t.Fatal(err)
	}
	// Word-timed lyrics that appear later must not replace the user's choice.
	f.set(func() { f.amll = "Hello" })
	if err := service.SourcesChanged(ctx); err != nil {
		t.Fatal(err)
	}
	mustLyrics(t, service)
	waitForUpgrades(service)
	if source, _ := mustLyrics(t, service); source != model.LyricsSourceLRCAPI {
		t.Fatalf("automatic lookup replaced the chosen source with %s", source)
	}
	if options, err = service.RefreshSourceOptions(ctx, "song"); err != nil || options.Automatic || options.Options[0].Source != model.LyricsSourceAMLL {
		t.Fatalf("options = %+v err=%v", options, err)
	}

	doc, err := service.UseSource(ctx, "song", model.LyricsSourceLRCLib)
	if err != nil || doc.OffsetMS != 500 {
		t.Fatalf("offset = %d err=%v, want the one set for this source", doc.OffsetMS, err)
	}
	if doc, err = service.UseSource(ctx, "song", ""); err != nil || *doc.Source != model.LyricsSourceAMLL {
		t.Fatalf("automatic choice = %+v err=%v", doc.Source, err)
	}
	if options, _ = service.SourceOptions(ctx, "song"); !options.Automatic {
		t.Fatal("the choice stayed with the user")
	}
}

func TestManualLyricsStayAvailableAfterSwitch(t *testing.T) {
	ctx := context.Background()
	f := newFakeSources(t)
	f.lrclib = map[string]string{"syncedLyrics": "[00:01.00]line"}
	service := f.service(t, "")
	mustLyrics(t, service)
	if err := service.Save(ctx, "song", "[00:01.00]mine"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UseSource(ctx, "song", model.LyricsSourceLRCLib); err != nil {
		t.Fatal(err)
	}
	doc, err := service.UseSource(ctx, "song", model.LyricsSourceManual)
	if err != nil || !strings.Contains(doc.RawLRC, "mine") {
		t.Fatalf("manual lyrics = %q err=%v", doc.RawLRC, err)
	}
}

func TestAutomaticLeavesTheLyricsOfASourceTurnedOff(t *testing.T) {
	ctx := context.Background()
	f := newFakeSources(t)
	f.lrclib, f.lrcapi = map[string]string{"syncedLyrics": "[00:01.00]lrclib"}, "[00:01.00]lrcapi"
	service := f.service(t, "")
	if _, err := service.RefreshSourceOptions(ctx, "song"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		enabled []string
		want    model.LyricsSource
	}{{DefaultSourceOrder, model.LyricsSourceLRCLib}, {[]string{SourceLrcAPI}, model.LyricsSourceLRCAPI}, {nil, model.LyricsSourceLRCAPI}} {
		f.set(func() { f.enabled = step.enabled })
		doc, err := service.UseSource(ctx, "song", "")
		if err != nil || doc.Source == nil || *doc.Source != step.want {
			t.Fatalf("enabled %v: source = %v err=%v, want %s", step.enabled, doc.Source, err, step.want)
		}
	}
}

func TestFailedUpgradeIsNotRepeatedAtEveryPlayback(t *testing.T) {
	f := newFakeSources(t)
	f.lrclibDown, f.lrcapi = true, "[00:01.00]line"
	service := f.service(t, "")
	for range 4 {
		mustLyrics(t, service)
		waitForUpgrades(service)
	}
	f.set(func() {
		if f.lrclibN != 2 {
			t.Errorf("asked the failing source %d times, want the first lookup and one retry", f.lrclibN)
		}
	})
	if options, err := service.SourceOptions(context.Background(), "song"); err != nil || len(options.Options) != 1 {
		t.Fatalf("options = %+v err=%v", options, err)
	}
}

func TestStoreAlignedUsesTheWordsUnlessTheLyricsChanged(t *testing.T) {
	ctx := context.Background()
	f := newFakeSources(t)
	f.lrcapi, f.lrclib = "[00:01.00]other", map[string]string{"syncedLyrics": "[00:01.00]Tom & I\n[00:03.00]rest"}
	service := f.service(t, "")
	waitForLyrics(t, service, model.LyricsSourceLRCLib)
	if err := service.SetOffset(ctx, "song", 500); err != nil {
		t.Fatal(err)
	}
	base, err := service.Lyrics(ctx, "song", nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := []model.LyricLine{
		{TimeMS: 1100, EndMS: 2000, Text: "Tom & I", Words: []model.LyricWord{{TimeMS: 1100, EndMS: 1300, Text: "Tom "}, {TimeMS: 1300, EndMS: 1500, Text: "& "}, {TimeMS: 1500, EndMS: 2000, Text: "I"}}},
		{TimeMS: 3000, Text: "rest"},
	}
	if err := service.StoreAligned(ctx, base, lines); err != nil {
		t.Fatal(err)
	}
	doc, err := service.Lyrics(ctx, "song", nil)
	if err != nil || *doc.Source != model.LyricsSourceAligned || doc.OffsetMS != 500 || doc.Lines[0].Text != "Tom & I" || len(doc.Lines) != 2 {
		t.Fatalf("lyrics = %+v err=%v", doc, err)
	}
	if words := doc.Lines[0].Words; words[len(words)-1].TimeMS != 1500 || words[len(words)-1].EndMS != 2000 {
		t.Fatalf("words = %+v", words)
	}

	// The user takes other lyrics while the words of the old ones are timed.
	if _, err := service.UseSource(ctx, "song", model.LyricsSourceLRCLib); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(ctx, "song", "[00:01.00]mine"); err != nil {
		t.Fatal(err)
	}
	if err := service.StoreAligned(ctx, base, lines); err != nil {
		t.Fatal(err)
	}
	if source, _ := mustLyrics(t, service); source != model.LyricsSourceManual {
		t.Fatalf("lyrics from %s replaced the user's", source)
	}
}
