package stage

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func withOptions(options StageOptions) func(*appstate.Store) ui.Element {
	return func(store *appstate.Store) ui.Element { return PlaybackStageWith(store, nil, options) }
}

func TestTransparentStageShowsWhatIsBehind(t *testing.T) {
	behind := style.Hex("#ff0000")
	for _, transparent := range []bool{false, true} {
		tt, _ := sizedStage(t, 402, shortLines(), func(store *appstate.Store) ui.Element {
			return ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(behind)).Children(func() {
				PlaybackStageWith(store, nil, StageOptions{Transparent: transparent})
			})
		})
		corner := tt.Image().RGBAAt(2, 2)
		if red := corner.R > 250 && corner.G < 5 && corner.B < 5; red != transparent {
			t.Fatalf("transparent %v shows %v in the corner", transparent, corner)
		}
	}
}

func TestStageWithoutToolbar(t *testing.T) {
	for _, without := range []bool{false, true} {
		tt, _ := sizedStage(t, 402, shortLines(), withOptions(StageOptions{NoToolbar: without}))
		if _, shown := tt.Find("Romanized lyrics"); shown == without {
			t.Fatalf("NoToolbar %v shows the toolbar: %v", without, shown)
		}
	}
}

func TestEightCharactersFitARowOfAPhone(t *testing.T) {
	sizes := phoneSizes
	sizes.NarrowBelow = 384
	for width, size := range map[float32]float32{402: 42, 384: 42, 375: 327.0 / 8, 320: 272.0 / 8} {
		tt, _ := sizedStage(t, width, []model.LyricLine{{Text: "山川空海花鳥風月"}, {Text: "next"}}, withOptions(StageOptions{Lyrics: sizes, SideInset: 24}))
		if got, want := rowHeight(t, tt, "山川空海花鳥風月"), lyricRowHeight(size, 1); !closeTo(got, want, 1.5) {
			t.Fatalf("at %v wide the line is %v high, want one row, %v", width, got, want)
		}
	}
}

func TestRomanizationHasItsOwnLook(t *testing.T) {
	sizes := LyricsSizes{Current: 42, RomanCurrentOnly: true, RomanSize: 17, RomanGap: 8, RomanColor: style.Hex("#ff0000")}
	whole := "sora"
	for name, line := range map[string]model.LyricLine{"line": {Text: "空", Roman: &whole}, "words": wordLine("空/sora")} {
		t.Run(name, func(t *testing.T) {
			tt, _ := sizedStage(t, 402, []model.LyricLine{line, {Text: "next"}}, withOptions(StageOptions{Lyrics: sizes}))
			roman := visualBounds(t, tt, "sora")
			if want := lyricRowHeight(sizes.Current, 1) + sizes.RomanGap + roman.H; !closeTo(rowHeight(t, tt, "空"), want, 4) {
				t.Fatalf("the line is %v high, want %v", rowHeight(t, tt, "空"), want)
			}
			img, red := tt.Image(), false
			for y := int(roman.Y); y < int(roman.Y+roman.H); y++ {
				for x := int(roman.X); x < int(roman.X+roman.W); x++ {
					c := img.RGBAAt(x, y)
					red = red || c.R > 200 && c.G < 60 && c.B < 60
				}
			}
			if !red {
				t.Fatal("the romanization is not in its color")
			}
		})
	}
}

func TestLyricsReturnToTheSongAfterAScrollByHand(t *testing.T) {
	names := numberedLyrics(20)
	pan := func(t *testing.T) (*ui.Tester, func(uint64), func(string) bool) {
		t.Helper()
		lines := make([]model.LyricLine, len(names))
		for i, name := range names {
			lines[i].Text = name
		}
		tt, at := sizedStage(t, 402, lines, withOptions(StageOptions{Lyrics: phoneSizes, SideInset: 24, NoToolbar: true, ReturnAfter: 4 * time.Second}))
		centred := func(name string) bool {
			r := visualBounds(t, tt, name)
			return closeTo(r.Y+r.H/2, lyricsOpticalCenterRatio*874, 3)
		}
		at(16500)
		if !centred(names[8]) {
			t.Fatal("the line being sung is not centred to begin with")
		}
		// From the margin beside the lyrics, which scrolls them too.
		tt.FingerDown(ui.Point{X: 10, Y: 600})
		for y := float32(580); y >= 300; y -= 20 {
			tt.FingerMove(ui.Point{X: 10, Y: y})
			tt.Frame()
		}
		tt.FingerUp(ui.Point{X: 10, Y: 300})
		return tt, at, centred
	}
	t.Run("after a while", func(t *testing.T) {
		tt, at, centred := pan(t)
		at(18500)
		if centred(names[9]) {
			t.Fatal("the lyrics went on following the song under the finger's scroll")
		}
		tt.Advance(6 * time.Second)
		at(18600)
		if !centred(names[9]) {
			t.Fatal("the lyrics did not return to the song")
		}
	})
	t.Run("selecting a line", func(t *testing.T) {
		tt, _, centred := pan(t)
		tt.Advance(time.Second)
		if centred(names[8]) {
			t.Fatal("the scroll moved nothing")
		}
		// No audio engine is there to seek: only the return shows.
		tt.ClickAt(visualBounds(t, tt, names[11]).Center())
		tt.Advance(time.Second)
		tt.Frame()
		if !centred(names[8]) {
			t.Fatal("selecting a line did not return to the song")
		}
	})
}

func TestMobileUntimedLyrics(t *testing.T) {
	store, _ := newStageTestStore(nil)
	setPlaying(store, "plain", 0, 60000)
	store.LyricsRomanization.Set(false)
	store.Lyrics.Set(&model.LyricsDocument{SongID: "plain", Timing: model.LyricsTimingPlain, Lines: []model.LyricLine{{Text: "first"}, {Text: "second"}}})
	tt := ui.NewTester(func() { PlaybackStageWith(store, nil, StageOptions{SideInset: 24, MobileText: true}) }, 402, 874)
	defer tt.Close()
	tt.SetReduceMotion(true)
	tt.Frame()
	tt.Advance(time.Second)
	first, second := visualBounds(t, tt, "first"), visualBounds(t, tt, "second")
	if !closeTo(first.X, 24, 0.5) || !closeTo(first.Y, 24, 0.5) || !closeTo(first.W, 354, 0.5) || !closeTo(first.H, 22*1.35, 1) {
		t.Fatalf("the first paragraph is at %+v", first)
	}
	if gap := second.Y - first.Y - first.H; !closeTo(gap, 14, 0.5) {
		t.Fatalf("paragraphs are %v apart, want 14", gap)
	}
}

func TestMobileMessagesInPlaceOfLyrics(t *testing.T) {
	store, _ := newStageTestStore(nil)
	tt := ui.NewTester(func() { PlaybackStageWith(store, nil, StageOptions{MobileText: true}) }, 402, 874)
	defer tt.Close()
	tt.SetReduceMotion(true)
	check := func(message string) {
		t.Helper()
		tt.Frame()
		tt.Advance(2 * time.Second)
		r := visualBounds(t, tt, message)
		if !closeTo(r.X+r.W/2, 201, 1) || !closeTo(r.Y+r.H/2, 437, 1) {
			t.Fatalf("%q is not centred: %+v", message, r)
		}
	}
	check("Nothing is playing")
	store.LyricsLoading.Set(true)
	setPlaying(store, "song", 0, 60000)
	check("Loading lyrics...")
	store.LyricsLoading.Set(false)
	check("No lyrics available for this track")
	if tt.HasExactText("Add Lyrics") {
		t.Fatal("phones offer to add lyrics")
	}
}
