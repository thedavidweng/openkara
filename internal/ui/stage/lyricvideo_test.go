package stage

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func videoTestVerses(t *testing.T, lines []model.LyricLine, size ui.Size) []videoVerse {
	t.Helper()
	store, _ := newStageTestStore(nil)
	var verses []videoVerse
	tt := ui.NewTester(func() {
		s := &lyricsSurface{store: store, theme: themeFor(store), key: lyricsViewKey{audience: true}, timeline: newLyricTimeline(lines)}
		verses = s.videoVerses(lines, size)
		ui.Box()
	}, size.Width, size.Height)
	t.Cleanup(tt.Close)
	return verses
}

func TestVideoWordsStayOnTheStageInOrder(t *testing.T) {
	size := ui.Size{Width: 1280, Height: 720}
	verses := videoTestVerses(t, []model.LyricLine{
		{TimeMS: 1000, EndMS: 4000, Text: "Short"},
		{TimeMS: 4000, EndMS: 7000, Text: "a line of the usual length to sing"},
		{TimeMS: 7000, EndMS: 9000, Text: "and one that goes on and on for much longer than any singer could hold a single breath"},
		{TimeMS: 9000, EndMS: 12000, Text: "a line of the usual length to sing"},
	}, size)
	if len(verses) != 4 {
		t.Fatalf("verses = %d, want 4", len(verses))
	}
	for _, verse := range verses {
		line := verse.lines[0]
		left, right := float32(0), float32(0)
		if verse.hide < line.words[len(line.words)-1].start {
			t.Errorf("%q leaves before its last word", verse.text)
		}
		for i, word := range line.words {
			f := line.fontSize
			left, right = min(left, word.x-word.width*word.scale/2), max(right, word.x+word.width*word.scale/2)
			if x := word.x * f; x-word.width*f/2 < -size.Width/2 || x+word.width*f/2 > size.Width/2 {
				t.Errorf("%q is off the side at %v", word.text, x)
			}
			if y := word.y * f; y-f/2 < -size.Height/2 || y+f/2 > size.Height/2 {
				t.Errorf("%q is off the top or bottom at %v", word.text, y)
			}
			if i > 0 && word.start < line.words[i-1].start {
				t.Errorf("%q comes in before the word before it", word.text)
			}
		}
		if off := (left + right) / 2 * line.fontSize; off < -size.Width/50 || off > size.Width/50 {
			t.Errorf("%q is %v off the middle", verse.text, off)
		}
	}
	if verses[1].lines[0].composition != verses[3].lines[0].composition {
		t.Error("a repeated line is set another way")
	}
	if verses[1].lines[0].composition == verses[2].lines[0].composition {
		t.Error("two lines in a row are set the same way")
	}
}

func TestAudienceLyricsStyleIsItsOwn(t *testing.T) {
	store, _ := newStageTestStore(nil)
	store.LyricsStyle.Set(config.LyricsStyleKaraoke)
	if got := lyricsPanelKey(store, true).style; got != config.LyricsStyleKaraoke {
		t.Fatalf("the audience display should follow the main window, got %q", got)
	}
	store.AudienceLyricsStyle.Set(config.LyricsStyleVideo)
	if main, audience := lyricsPanelKey(store, false).style, lyricsPanelKey(store, true).style; main != config.LyricsStyleKaraoke || audience != config.LyricsStyleVideo {
		t.Fatalf("styles = %q, %q", main, audience)
	}
}

func TestCoverAccentIsVivid(t *testing.T) {
	cover := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := range 16 {
		cover.Set(i%4, i/4, color.RGBA{60, 60, 60, 255})
	}
	if got := coverAccent(cover); got != audienceTheme.Accent {
		t.Fatalf("a gray cover gives %v", got)
	}
	cover.Set(1, 1, color.RGBA{120, 20, 20, 255})
	if got := coverAccent(cover); got != style.RGB(255, 90, 90) {
		t.Fatalf("a red cover gives %v", got)
	}
}

func TestVideoRowsKeepLongVowelsOffTheStartOfARow(t *testing.T) {
	var words []videoWord
	for _, text := range []string{"初", "め", "て", "の", "ル", "ー", "ブ", "ル", "は"} {
		words = append(words, videoWord{text: text, width: 1})
	}
	rows := videoRows(words, 0.1, 2)
	if len(rows) != 2 || rows[1][0].text == "ー" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestCoverShadeKeepsWhiteWordsReadable(t *testing.T) {
	for _, level := range []uint8{20, 128, 255} {
		cover := image.NewRGBA(image.Rect(0, 0, 2, 2))
		for i := range 4 {
			cover.Set(i%2, i/2, color.RGBA{level, level, level, 255})
		}
		if shown := float32(level) * (1 - coverShade(cover)); shown > 45 {
			t.Errorf("a cover of %d still shows at %v", level, shown)
		}
	}
}
