package stage

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func screensOf(lines ...model.LyricLine) lyricScreens {
	return newLyricScreens(lines, newLyricTimeline(lines))
}

func TestLyricScreensAlwaysShowWhatComesNext(t *testing.T) {
	var lines []model.LyricLine
	for i := range 12 {
		start := uint64(10000 + i*3000)
		lines = append(lines, timedLine(start, start+2500, "line", nil))
	}
	s := screensOf(lines...)
	if len(s.screens) != 6 {
		t.Fatalf("12 lines make %d screens, want 6", len(s.screens))
	}
	for i, screen := range s.screens {
		if screen.show > screen.start || screen.hide < screen.end {
			t.Fatalf("screen %d shows %d-%d but is sung %d-%d", i, screen.show, screen.hide, screen.start, screen.end)
		}
		if i+1 == len(s.screens) {
			break
		}
		// By its last line, the other half shows the next screen.
		last := int64(lines[screen.last-1].TimeMS)
		if got := s.screenAt(1-screen.half, last); got != i+1 {
			t.Fatalf("at the last line of screen %d the other half shows %d", i, got)
		}
	}
}

func TestLyricScreensComeBackBeforeABreakEnds(t *testing.T) {
	s := screensOf(
		timedLine(10000, 12000, "a", nil), timedLine(12000, 14000, "b", nil), timedLine(14000, 16000, "c", nil),
		timedLine(40000, 42000, "d", nil),
	)
	if got := s.breakAt(5000); got != 0 {
		t.Fatalf("intro break = %d", got)
	}
	if s.breakAt(20000) != 1 || s.screenAt(0, 20000) >= 0 || s.screenAt(1, 20000) >= 0 {
		t.Fatal("the interlude should show only its break")
	}
	last := len(s.screens) - 1
	if at := int64(40000) - lyricReadAheadMS; s.breakAt(at) >= 0 || s.screenAt(0, at) != last || !s.screens[last].cue {
		t.Fatalf("the next screen should be cued %d ms ahead: %+v", lyricReadAheadMS, s.screens[last])
	}
}

func TestLyricScreensKeepLinesSungTogether(t *testing.T) {
	s := screensOf(
		timedLine(1000, 3000, "a", singer1),
		timedLine(4000, 6000, "b", singer1), timedLine(4000, 6000, "c", singer2),
		timedLine(7000, 9000, "d", singer2),
	)
	for _, screen := range s.screens {
		if holds := func(row int) bool { return screen.first <= row && row <= screen.last }; holds(1) != holds(2) {
			t.Fatalf("lines sung together are apart: %+v", s.screens)
		}
	}
	if len(s.screens) != 3 {
		t.Fatalf("screens = %+v, want 3", s.screens)
	}
}

func TestVerseAtMovesOnOnceSung(t *testing.T) {
	lines := []model.LyricLine{timedLine(1000, 2000, "a", nil), timedLine(4000, 5000, "b", nil), timedLine(20000, 21000, "c", nil)}
	verses := newLyricVerses(lines, newLyricTimeline(lines))
	for position, want := range map[int64]int{0: 0, 1500: 0, 2000: 1, 4500: 1, 6000: 2, 20500: 3, 90000: 3} {
		if got := verseAt(verses, position); got != want {
			t.Fatalf("verse at %d = %d, want %d of %+v", position, got, want, verses)
		}
	}
}

func styleTester(t *testing.T, lyricsStyle config.LyricsStyle, lines []model.LyricLine, positionMS uint64, w, h float32) *ui.Tester {
	t.Helper()
	store, _ := newStageTestStore(nil)
	setPlaying(store, "styled", positionMS, 60000)
	store.PlaybackPositionMS.Set(positionMS)
	store.LyricsStyle.Set(lyricsStyle)
	store.Lyrics.Set(&model.LyricsDocument{SongID: "styled", Timing: model.LyricsTimingWord, Lines: lines})
	tt := ui.NewTester(func() { LyricsPanel(store) }, w, h)
	t.Cleanup(tt.Close)
	tt.SetReduceMotion(true)
	for range 30 {
		tt.Frame()
	}
	return tt
}

func TestLyricsStylesShowTheirLines(t *testing.T) {
	texts := []string{"alpha", "bravo", "charlie", "delta", "echo"}
	var lines []model.LyricLine
	for i, text := range texts {
		start := uint64(1000 + i*2000)
		lines = append(lines, timedLine(start, start+1800, text, nil))
	}
	for _, c := range []struct {
		style  config.LyricsStyle
		shown  []string
		hidden []string
	}{
		{config.LyricsStyleKaraoke, texts[:4], texts[4:]},
		{config.LyricsStyleLine, texts[:2], texts[2:]},
	} {
		tt := styleTester(t, c.style, lines, 1900, 900, 520)
		for _, text := range c.shown {
			if _, ok := tt.Find(text); !ok {
				t.Errorf("%s: %q is missing", c.style, text)
			}
		}
		for _, text := range c.hidden {
			if _, ok := tt.Find(text); ok {
				t.Errorf("%s: %q shows too early", c.style, text)
			}
		}
	}
}

func TestLyricsStyleMenuSwitches(t *testing.T) {
	store, _ := newStageTestStore(nil)
	setPlaying(store, "styled", 0, 60000)
	store.Lyrics.Set(&model.LyricsDocument{SongID: "styled", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{timedLine(1000, 2000, "alpha", nil)}})
	tt := ui.NewTester(func() { LyricsPanel(store) }, 900, 520)
	t.Cleanup(tt.Close)
	tt.Frame()
	if err := tt.Click("Lyrics style"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Karaoke"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := store.LyricsStyle.Peek(); got != config.LyricsStyleKaraoke {
		t.Fatalf("style = %q", got)
	}
	if _, ok := tt.Find("Follow playing lyric"); ok {
		t.Fatal("the karaoke stage has nothing to follow")
	}
}

// The lyrics can be there before the stage has a size, as when the audience
// window opens during a song.
func TestStageWordsStayOnOneRowWhenTheWindowOpensMidSong(t *testing.T) {
	line := timedLine(1000, 3000, "初めて", nil)
	line.Words = []model.LyricWord{{TimeMS: 1000, EndMS: 1500, Text: "初"}, {TimeMS: 1500, EndMS: 2000, Text: "め"}, {TimeMS: 2000, EndMS: 3000, Text: "て"}}
	for _, lyricsStyle := range []config.LyricsStyle{config.LyricsStyleKaraoke, config.LyricsStyleLine} {
		tt := styleTester(t, lyricsStyle, []model.LyricLine{line}, 1200, 1280, 720)
		first, ok1 := tt.Find("初")
		last, ok2 := tt.Find("て")
		if !ok1 || !ok2 || last.X <= first.X || last.Y-first.Y > first.H/2 {
			t.Fatalf("%s: words wrap: %+v %+v", lyricsStyle, first, last)
		}
	}
}
