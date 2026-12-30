package stage

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/align"
	"github.com/thedavidweng/openkara/internal/model"
)

type fakeLyricsSources struct {
	mu      sync.Mutex
	options model.LyricsOptions
	failed  []string
	fetches int
	used    []model.LyricsSource
}

func (f *fakeLyricsSources) SourceOptions(context.Context, string) (model.LyricsOptions, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.options, nil
}

func (f *fakeLyricsSources) RefreshSourceOptions(context.Context, string) (model.LyricsOptions, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetches++
	f.options.Options = []model.LyricsOption{
		{Source: model.LyricsSourceLRCLib, Timing: model.LyricsTimingWord},
		{Source: model.LyricsSourceLRCAPI, Timing: model.LyricsTimingLine, Current: true},
	}
	out := f.options
	out.Failed = f.failed
	return out, nil
}

func (f *fakeLyricsSources) UseSource(_ context.Context, _ string, source model.LyricsSource) (model.LyricsDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = append(f.used, source)
	f.options.Automatic = source == ""
	options := append([]model.LyricsOption(nil), f.options.Options...)
	for i := range options {
		options[i].Current = options[i].Source == source
	}
	f.options.Options = options
	return model.LyricsDocument{}, nil
}

func TestLyricsSourcePanelShowsLevelsAndSwitches(t *testing.T) {
	store, poster := newStageTestStore(nil)
	fake := &fakeLyricsSources{failed: []string{"musixmatch"}, options: model.LyricsOptions{
		Automatic: true, Options: []model.LyricsOption{{Source: model.LyricsSourceLRCAPI, Timing: model.LyricsTimingLine, Current: true}},
	}}
	panel := newLyricsSourcePanel(store, fake)
	tt := ui.NewTester(func() { ui.Column().Label("Lyrics source").Children(func() { panel.build(themeFor(store)) }) }, 264, 400)
	defer tt.Close()
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); !done(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %v", what, tt.Texts())
			}
			poster.drain()
			tt.Frame()
		}
	}
	panel.load("song")
	tt.Frame()
	if !tt.HasText("Checking sources…") {
		t.Fatalf("no progress shown: %v", tt.Texts())
	}
	waitFor("sources", func() bool {
		return tt.HasText("Word-timed") && tt.HasText("Could not reach Musixmatch. Open this list again to retry.")
	})
	if !tt.Checked("Automatic LrcAPI") {
		t.Fatal("the automatic choice is not checked, or does not name the source in use")
	}
	accesstest.Check(t, tt)

	if err := tt.Click("LRCLIB Word-timed"); err != nil {
		t.Fatal(err)
	}
	waitFor("switch", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return slices.Equal(fake.used, []model.LyricsSource{model.LyricsSourceLRCLib}) &&
			tt.Checked("LRCLIB Word-timed") && !tt.Checked("Automatic")
	})

	// A failed source is asked again at the next opening; an answered one is not.
	fake.mu.Lock()
	fake.failed = nil
	fake.mu.Unlock()
	for range 2 {
		panel.load("song")
		waitFor("reopen", func() bool { return !panel.checking.Peek() && len(panel.options.Peek().Options) == 2 })
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.fetches != 2 {
		t.Fatalf("asked the sources %d times, want 2", fake.fetches)
	}
}

type fakeWordTimer struct {
	plan   align.Plan
	report func(align.Status)
	result chan error
}

func (f *fakeWordTimer) Plan(context.Context, string) (align.Plan, error) { return f.plan, nil }
func (f *fakeWordTimer) Create(_ context.Context, songID string, report func(align.Status)) error {
	report(align.Status{SongID: songID, Phase: align.PhaseDownloading, Done: 1, Total: 4})
	return <-f.result
}
func (f *fakeWordTimer) Cancel() { f.result <- context.Canceled }

func TestLyricsSourcePanelCreatesWordTiming(t *testing.T) {
	store, poster := newStageTestStore(nil)
	timer := &fakeWordTimer{plan: align.Plan{Available: true, Download: 122_434_510}, result: make(chan error)}
	panel := newLyricsSourcePanel(store, &fakeLyricsSources{options: model.LyricsOptions{Automatic: true}})
	panel.timer = timer
	tt := ui.NewTester(func() { ui.Column().Label("Lyrics source").Children(func() { panel.build(themeFor(store)) }) }, 264, 400)
	defer tt.Close()
	waitForText := func(text string) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); !tt.HasText(text); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no %q: %v", text, tt.Texts())
			}
			poster.drain()
			tt.Frame()
		}
	}
	start := func() {
		t.Helper()
		waitForText("Downloads 123 MB the first time")
		if err := tt.Click("Create word timing"); err != nil {
			t.Fatal(err)
		}
		waitForText("Downloading the word timing model… 25%")
	}
	panel.load("song")
	waitForText("Create word timing")
	accesstest.Check(t, tt)
	start()
	accesstest.Check(t, tt)

	// Another song only sees that the timer is in use.
	panel.load("other")
	waitForText("Timing the words of another song…")
	if err := tt.Click("Cancel word timing"); err != nil {
		t.Fatal(err)
	}
	waitForText("Create word timing")
	if toasts := store.Toasts.Peek(); len(toasts) != 0 {
		t.Fatalf("canceling reports %+v", toasts)
	}

	start()
	timer.result <- align.ErrMismatch
	waitForText("Downloads 123 MB the first time")
	if toasts := store.Toasts.Peek(); len(toasts) != 1 || !strings.HasPrefix(toasts[0].Message, "These lyrics do not match the song.") {
		t.Fatalf("toasts %+v", toasts)
	}
}
