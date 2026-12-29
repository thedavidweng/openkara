package stage

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	lyricengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

// LyricsSizes makes the line being sung larger than the others in the
// scrolling lyrics. Sizes are those at the default lyrics size, which the
// user's own setting scales; zero leaves each as it is without options.
type LyricsSizes struct {
	// Line is the size of every line but the one being sung.
	Line float32
	// Current is the size of the line being sung, and CurrentLong its size
	// when it would take more than two rows at Current.
	Current, CurrentLong float32
	// Bold sets every line in bold.
	Bold bool
	// RomanCurrentOnly shows romanization only under the line being sung.
	RomanCurrentOnly bool
	// NarrowBelow is the stage width under which the line being sung is no
	// larger than lets eight Chinese characters fit in a row.
	NarrowBelow float32
	// RomanSize and RomanGap are the size of romanization and its distance
	// from the text above it.
	RomanSize, RomanGap float32
	// RomanColor is the color of romanization, which then no longer lights up
	// word by word.
	RomanColor style.Color
}

// atStep scales a size of LyricsSizes by the user's lyrics size.
func (k lyricsViewKey) atStep(size float32) float32 {
	return size * lyricFontSizeForStep(k.fontStep, false) / lyricFontSizeForStep(0, false)
}

func (k lyricsViewKey) lineSize() float32 {
	if k.options.Lyrics.Line <= 0 {
		return lyricFontSizeForStep(k.fontStep, k.audience)
	}
	return k.atStep(k.options.Lyrics.Line)
}

func (k lyricsViewKey) romanSize() float32 {
	if k.options.Lyrics.RomanSize > 0 {
		return k.atStep(k.options.Lyrics.RomanSize)
	}
	return pick(k.audience, k.lineSize()*0.55, 19+float32(k.fontStep)*3)
}

// romanGap moves romanization down from the text above it, where the layout
// already leaves some room.
func (k lyricsViewKey) romanGap(room float32) style.Attr {
	if k.options.Lyrics.RomanGap <= room {
		return style.Attr{}
	}
	return style.MarginTop(k.options.Lyrics.RomanGap - room)
}

// romanColor is the color of romanization beside text in the color given.
func (k lyricsViewKey) romanColor(text style.Color) style.Color {
	if k.options.Lyrics.RomanColor.IsSet() {
		return k.options.Lyrics.RomanColor
	}
	return text
}

// sungSize is the size of a line while it is sung, or nil for that of the
// others. It depends only on the line and the stage's width, so it holds
// from the line's start to its end.
func (s *lyricsSurface) sungSize(line model.LyricLine, wordRomans []*string, romanSize float32) ui.Reader[float32] {
	sizes := s.key.options.Lyrics
	if sizes.Current <= 0 {
		return nil
	}
	return ui.NewMemo(func() float32 {
		size, stage := s.key.atStep(sizes.Current), s.stage.Size().Get().Width
		width := min(stage-2*s.key.options.sideInset(), lyricsColumnMaxWidth)
		if width <= 0 {
			return size
		}
		if stage < sizes.NarrowBelow {
			size = min(size, width/8)
		}
		if sizes.CurrentLong > 0 && lyricRows(line, wordRomans, lyricFont{size: size, bold: sizes.Bold}, romanSize, width) > 2 {
			return min(size, s.key.atStep(sizes.CurrentLong))
		}
		return size
	})
}

// lyricRows is how many rows a line wraps to within width.
func lyricRows(line model.LyricLine, wordRomans []*string, font lyricFont, romanSize, width float32) int {
	c := ui.Current()
	if len(line.Words) == 0 {
		return len(c.ShapeText(line.Text, font.lineAttrs(font.size), width).Lines)
	}
	if wordRomans == nil {
		return len(c.ShapeText(karaokeWordsDisplayText(line.Words), font.attrs(font.size), width).Lines)
	}
	// Each word is a box as wide as it or its romanization (lyricWordRomanColumns).
	spans := make([]ui.Span, 0, 2*len(line.Words))
	for i, word := range line.Words {
		box := c.ShapeText(displayWordText(word.Text), font.attrs(font.size), width).Width
		if i < len(wordRomans) {
			if roman := lyricengine.VisibleRomanization(word.Text, wordRomans[i]); roman != nil {
				box = max(box, c.ShapeText(*roman, centeredRomanTextAttrs(romanSize), 0).Width)
			}
		}
		spans = append(spans, ui.Span{Text: "\ufffc", ObjectWidth: max(1, box), ObjectHeight: font.size})
		if i+1 < len(line.Words) {
			if gap := lyricengine.WordTokenGap(word, line.Words[i+1]); gap != "" {
				spans = append(spans, ui.Span{Text: gap})
			}
		}
	}
	return len(c.ShapeRichText(spans, romanColumnsTextAttrs(font.size), width).Lines)
}

// lyricFont is how large and heavy the text of a line is.
type lyricFont struct {
	size float32
	bold bool
	// sung is the size while the line is sung, nil when it stays the same.
	sung ui.Reader[float32]
}

func (f lyricFont) attrs(size float32) style.Attr { return lyricTextAttrs(size, f.bold) }

// lineAttrs is attrs for a line without word times.
func (f lyricFont) lineAttrs(size float32) style.Attr {
	return style.Of(karaokeTextAttrs(size), style.FontWeight(pick(f.bold, style.Bold, style.Semibold)))
}

func (f lyricFont) sizeIn(state lyricLineVisualState) float32 {
	if f.sung == nil || state != lyricLineActive {
		return f.size
	}
	return f.sung.Get()
}

// sungSize is the size to paint the line being sung at, read without following it.
func (f lyricFont) sungSize() float32 {
	if f.sung == nil {
		return f.size
	}
	return f.sung.Peek()
}

// follow is attrs at the size the line has in its state. A line whose size
// stays the same gets them once.
func (f lyricFont) follow(state func() lyricLineVisualState, attrs func(float32) style.Attr) style.Attr {
	if f.sung == nil {
		return attrs(f.size)
	}
	return style.Dynamic(func() style.Attr { return attrs(f.sizeIn(state())) })
}
