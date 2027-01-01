package stage

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestMobileLyricsTypography(t *testing.T) {
	for i, want := range [][4]float32{{34, 26, 30, 22}, {40, 29, 36, 25}, {48, 33, 42, 28}, {52, 37, 46, 32}, {56, 42, 50, 36}} {
		k := lyricsViewKey{fontStep: i - 2}
		if k.fontSize(false) != float32(24+4*i) || k.fontSize(true) != k.fontSize(false) || k.lineGap() != 16 {
			t.Fatalf("desktop defaults changed at %d", i)
		}
		k.mobile = true
		if k.lineGap() <= 16 {
			t.Fatal("portrait needs extra spacing")
		}
		got := [4]float32{k.fontSize(true), k.fontSize(false)}
		k.landscape = true
		got[2], got[3] = k.fontSize(true), k.fontSize(false)
		if got != want {
			t.Fatalf("step %d: %v, want %v", i, got, want)
		}
	}
}

func TestMobilePlaybackStageControlsAndFollow(t *testing.T) {
	store, _ := newStageTestStore(nil)
	setPlaying(store, "mobile", 10000, 60000)
	store.PlaybackPositionMS.Set(10000)
	doc := &model.LyricsDocument{SongID: "mobile", Timing: model.LyricsTimingLine}
	for i, text := range numberedLyrics(30) {
		doc.Lines = append(doc.Lines, model.LyricLine{Text: text, TimeMS: uint64(i * 1000)})
	}
	store.Lyrics.Set(doc)
	desktop := ui.NewTester(func() { PlaybackStage(store, nil) }, 800, 600)
	desktop.Frame()
	desktop.Advance(time.Second)
	lyricsToolbarBox(t, desktop)
	desktop.Close()
	request := ui.NewSignal(0)
	landscape := ui.NewSignal(false)
	tt := ui.NewTester(func() { MobilePlaybackStage(store, landscape.Get, request) }, 390, 800)
	defer tt.Close()
	tt.SetReduceMotion(true)
	settle := func() {
		for range 8 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()
	accesstest.Check(t, tt)
	current := "numbered lyric 10"
	check := func(height float32) {
		t.Helper()
		r := accessBounds(t, tt, current)
		if d := r.Center().Y - height*0.45; d < -2 || d > 2 {
			t.Fatalf("playing lyric not centered: %v", r)
		}
	}
	check(800)
	previous := accessBounds(t, tt, current)
	store.PlaybackPositionMS.Set(11000)
	settle()
	if accessBounds(t, tt, current).H >= previous.H {
		t.Fatal("previous line did not switch to inactive typography")
	}
	current = "numbered lyric 11"
	check(800)
	for i := 1; i <= 3; i++ {
		tt.Scroll(ui.Point{X: 190, Y: 400}, 0, 180)
		settle()
		if accessBounds(t, tt, current).Center().Y > 300 {
			t.Fatal("manual browsing did not suspend follow")
		}
		for _, name := range []string{"Lyrics controls", "Edit lyrics", "Follow playing lyric"} {
			if _, ok := tt.Find(name); ok {
				t.Fatalf("mobile exposes %q", name)
			}
		}
		if i < 3 {
			request.Set(i)
			settle()
			check(800)
		} else {
			landscape.Set(true)
			tt.Resize(800, 390)
			settle()
			check(390)
		}
	}
}
