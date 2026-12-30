package stage

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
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
