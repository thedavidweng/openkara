package stage

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

var phoneSizes = LyricsSizes{Line: 28, Current: 42, CurrentLong: 34, Bold: true, RomanCurrentOnly: true}

// sizedStage shows lines, each sung for two seconds, on a stage the size of a
// phone. The function it returns moves playback and lets the stage settle.
func sizedStage(t *testing.T, width float32, lines []model.LyricLine, view func(*appstate.Store) ui.Element) (*ui.Tester, func(uint64)) {
	t.Helper()
	store, _ := newStageTestStore(nil)
	setPlaying(store, "sized", 0, 120000)
	store.LyricsStyle.Set(config.LyricsStyleScroll)
	// Left-aligned lines are not posed smaller, so their boxes tell their size.
	store.LyricsAlign.Set(config.LyricsAlignmentLeft)
	store.LyricsBlur.Set(false)
	store.LyricsRomanization.Set(true)
	for i := range lines {
		start := uint64(i * 2000)
		lines[i].TimeMS, lines[i].EndMS = start, start+2000
		for j := range lines[i].Words {
			step := uint64(2000 / len(lines[i].Words))
			lines[i].Words[j].TimeMS, lines[i].Words[j].EndMS = start+uint64(j)*step, start+uint64(j+1)*step
		}
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: "sized", Timing: model.LyricsTimingWord, Lines: lines})
	tt := ui.NewTester(func() { view(store) }, width, 874)
	t.Cleanup(tt.Close)
	tt.SetReduceMotion(true)
	at := func(positionMS uint64) {
		store.PlaybackPositionMS.Set(positionMS)
		for range 6 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	at(100)
	return tt, at
}

func withSizes(sizes LyricsSizes) func(*appstate.Store) ui.Element {
	return func(store *appstate.Store) ui.Element {
		return PlaybackStageWith(store, nil, StageOptions{Lyrics: sizes})
	}
}

// wordLine is a line of words, with their romanization after a slash.
func wordLine(words ...string) model.LyricLine {
	var line model.LyricLine
	for _, word := range words {
		text, roman, ok := strings.Cut(word, "/")
		w := model.LyricWord{Text: text}
		if ok {
			w.Roman = &roman
		}
		line.Words = append(line.Words, w)
	}
	line.Text = karaokeWordsDisplayText(line.Words)
	return line
}

func shortLines() []model.LyricLine {
	return []model.LyricLine{wordLine("one", "red"), {Text: "two blue"}, wordLine("six", "tan"), {Text: "ten gray"}}
}

func rowHeight(t *testing.T, tt *ui.Tester, name string) float32 {
	t.Helper()
	return visualBounds(t, tt, name).H
}

// lyricRowHeight is a row of the scrolling lyrics with rows of text.
func lyricRowHeight(size float32, rows int) float32 {
	return 2*lyricLinePaddingEm*lyricFontSizeForStep(0, false) + float32(rows)*size*lyricLineHeight
}

func closeTo(a, b, by float32) bool { return math.Abs(float64(a-b)) <= float64(by) }

func TestZeroLyricsSizesChangeNothing(t *testing.T) {
	lines := func() []model.LyricLine {
		return append(shortLines(), wordLine("空/sora", "色/iro"), wordLine(strings.Fields(strings.Repeat("plain ", 14))...))
	}
	plain, plainAt := sizedStage(t, 402, lines(), func(store *appstate.Store) ui.Element { return PlaybackStage(store, nil) })
	zero, zeroAt := sizedStage(t, 402, lines(), withSizes(LyricsSizes{}))
	for _, position := range []uint64{100, 2900, 4900, 8900, 10900} {
		plainAt(position)
		zeroAt(position)
		for _, line := range lines() {
			if a, b := visualBounds(t, plain, line.Text), visualBounds(t, zero, line.Text); a != b {
				t.Fatalf("at %d %q is at %+v, want %+v", position, line.Text, b, a)
			}
		}
		if !bytes.Equal(plain.Image().Pix, zero.Image().Pix) {
			t.Fatalf("the picture differs at %d", position)
		}
	}
	if a, b := plain.Stats().Made, zero.Stats().Made; a != b {
		t.Fatalf("made %d elements, want %d", b, a)
	}
}

func TestCurrentLyricIsLargerAndReturnsToBase(t *testing.T) {
	tt, at := sizedStage(t, 402, shortLines(), withSizes(phoneSizes))
	names := []string{"one red", "two blue", "six tan", "ten gray"}
	for current, name := range names {
		at(uint64(current*2000 + 500))
		for i, other := range names {
			want := lyricRowHeight(pick(i == current, phoneSizes.Current, phoneSizes.Line), 1)
			if got := rowHeight(t, tt, other); !closeTo(got, want, 1.5) {
				t.Fatalf("while %q is sung %q is %v high, want %v", name, other, got, want)
			}
		}
		r := visualBounds(t, tt, name)
		if middle := r.Y + r.H/2; !closeTo(middle, lyricsOpticalCenterRatio*874, 3) {
			t.Fatalf("%q is centred at %v, want %v", name, middle, lyricsOpticalCenterRatio*874)
		}
	}
}

func TestLongCurrentLyricTakesTheSmallerSizeThroughout(t *testing.T) {
	long := wordLine(strings.Fields(strings.Repeat("paper ", 14))...)
	noStep := phoneSizes
	noStep.CurrentLong = 0
	tt, at := sizedStage(t, 402, []model.LyricLine{wordLine("one", "red"), long}, withSizes(phoneSizes))
	full, fullAt := sizedStage(t, 402, []model.LyricLine{wordLine("one", "red"), long}, withSizes(noStep))
	at(2000)
	fullAt(2000)
	start := rowHeight(t, tt, long.Text)
	if large := rowHeight(t, full, long.Text); start >= large {
		t.Fatalf("a line of more than two rows is %v high, want less than %v", start, large)
	}
	rows := int(math.Round(float64((start - lyricRowHeight(0, 0)) / (phoneSizes.CurrentLong * lyricLineHeight))))
	if want := lyricRowHeight(phoneSizes.CurrentLong, rows); rows < 2 || !closeTo(start, want, 2) {
		t.Fatalf("the long line is %v high, want %d rows at %v", start, rows, phoneSizes.CurrentLong)
	}
	for _, position := range []uint64{2100, 3000, 3990} {
		at(position)
		if got := rowHeight(t, tt, long.Text); got != start {
			t.Fatalf("the line changed from %v to %v high while sung", start, got)
		}
	}
}

func TestCurrentLyricStaysInsideTheWidth(t *testing.T) {
	cjk := strings.Repeat("山川空海", 8)
	latin := strings.TrimSpace(strings.Repeat("window ", 16))
	romans := make([]string, 0, 24)
	for range 8 {
		romans = append(romans, "山/yama", "川/kawa", "志/kokorozashi")
	}
	for name, line := range map[string]model.LyricLine{
		"CJK":             {Text: cjk},
		"CJK words":       wordLine(strings.Split(cjk, "")...),
		"Latin":           {Text: latin},
		"Latin words":     wordLine(strings.Fields(latin)...),
		"romanized words": wordLine(romans...),
	} {
		for _, width := range []float32{320, 402, 700} {
			t.Run(name+" "+formatWidthForTest(width), func(t *testing.T) {
				tt, at := sizedStage(t, width, []model.LyricLine{wordLine("one", "red"), line}, withSizes(phoneSizes))
				at(3990)
				r, img := visualBounds(t, tt, line.Text), tt.Image()
				ground := img.RGBAAt(1, int(r.Y))
				left, right, bottom := img.Bounds().Dx(), -1, -1
				for y := max(0, int(r.Y)); y < min(img.Bounds().Dy(), int(r.Y+r.H)); y++ {
					for x := range img.Bounds().Dx() {
						if img.RGBAAt(x, y) != ground {
							left, right, bottom = min(left, x), max(right, x), y
						}
					}
				}
				// Glyphs may reach a little past their advance.
				if left < int(lyricsSideInset)-3 || right > int(width-lyricsSideInset)+3 {
					t.Fatalf("the line's ink spans x %d to %d of %v", left, right, width)
				}
				// Only the sweep paints the words of the line being sung: its
				// ink reaches the last row.
				if float32(bottom) < r.Y+r.H-lyricRowHeight(phoneSizes.Current, 1) {
					t.Fatalf("the line's ink ends at y %d in %+v", bottom, r)
				}
			})
		}
	}
}

func TestRomanizationOnlyUnderTheCurrentLyric(t *testing.T) {
	first, second := "hitotsu", "futatsu"
	lines := func() []model.LyricLine {
		return []model.LyricLine{{Text: "一つ", Roman: &first}, {Text: "二つ", Roman: &second}, wordLine("空/sora", "色/iro")}
	}
	for _, only := range []bool{false, true} {
		tt, at := sizedStage(t, 402, lines(), withSizes(LyricsSizes{RomanCurrentOnly: only}))
		for current, position := range []uint64{500, 2500, 4500} {
			at(position)
			for i, roman := range []string{first, second, "sora"} {
				if got, want := tt.HasExactText(roman), !only || i == current; got != want {
					t.Fatalf("current only %v, line %d sung: %q shown %v, want %v", only, current, roman, got, want)
				}
			}
		}
	}
}

func TestBoldLyricsKeepTheirSize(t *testing.T) {
	regular, _ := sizedStage(t, 402, shortLines(), withSizes(LyricsSizes{}))
	bold, _ := sizedStage(t, 402, shortLines(), withSizes(LyricsSizes{Bold: true}))
	for _, name := range []string{"one red", "two blue", "six tan"} {
		a, b := visualBounds(t, regular, name), visualBounds(t, bold, name)
		if !closeTo(a.H, b.H, 1) {
			t.Fatalf("%q is %v high in bold, want %v", name, b.H, a.H)
		}
		if bytes.Equal(cropPixels(regular.Image(), a), cropPixels(bold.Image(), b)) {
			t.Fatalf("%q looks the same in bold", name)
		}
	}
}
