package stage

import (
	"math"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// buildPlainTextPageStartIndices packs measured line heights greedily into
// pages of at most availableHeight, returning the line index each page starts
// at. Direct port of main's plain-text-pages.ts.
func buildPlainTextPageStartIndices(lineHeights []float32, availableHeight, gap float32) []int {
	if len(lineHeights) == 0 {
		return []int{0}
	}
	safeAvailable := max(1, math.Floor(float64(availableHeight)))
	safeGap := max(0, math.Floor(float64(gap)))
	starts := []int{0}
	pageStart := 0
	used := float64(0)
	for index, height := range lineHeights {
		lineHeight := max(1, math.Ceil(float64(height)))
		next := used + safeGap + lineHeight
		if index == pageStart {
			next = lineHeight
		}
		if index != pageStart && next > safeAvailable {
			pageStart = index
			starts = append(starts, index)
			used = lineHeight
			continue
		}
		used = next
	}
	return starts
}

// Plain audience lines show their romanization at plainRomanScale of the
// lyric size, plainRomanGap below it; the renderer and the paging share them.
const (
	plainRomanScale = float32(0.55)
	plainRomanGap   = float32(4)
)

// plainAudiencePageStarts measures every line at the width it renders at and
// packs the pages by cumulative height, as main's measurement layer does:
// wrapped lines count for every row they occupy. width and height are the
// lyrics viewport's; a line with a visible romanization also counts its
// romanization row. 80 is its horizontal padding and 112 the room the page
// controls overlay takes.
func plainAudiencePageStarts(doc *model.LyricsDocument, key lyricsViewKey, width, height, fontSize float32) []int {
	if doc == nil || len(doc.Lines) == 0 {
		return []int{0}
	}
	attrs := style.Of(style.FontSize(fontSize), style.FontWeight(style.Medium), style.LineHeight(1.08))
	romanAttrs := style.Of(style.FontSize(fontSize*plainRomanScale), style.FontWeight(style.Medium), style.LineHeight(1.08))
	measureWidth := max(float32(1), width-80)
	heights := make([]float32, len(doc.Lines))
	for i, line := range doc.Lines {
		heights[i] = ui.ShapeText(line.Text, attrs, measureWidth).Height
		if key.roman {
			if roman := effectiveRoman(line, i, key); roman != nil {
				heights[i] += plainRomanGap + ui.ShapeText(*roman, romanAttrs, measureWidth).Height
			}
		}
	}
	return buildPlainTextPageStartIndices(heights, height-112, 40)
}

// plainPageIndices returns the line indices of page in the paging starts
// describes, clamping page into range.
func plainPageIndices(lineCount, page int, starts []int) []int {
	pages := len(starts)
	page = max(0, min(page, pages-1))
	end := lineCount
	if page+1 < len(starts) {
		end = starts[page+1]
	}
	indices := make([]int, 0, end-starts[page])
	for i := starts[page]; i < end; i++ {
		indices = append(indices, i)
	}
	return indices
}

func setPlainTextPage(store *appstate.Store, page, pages int) {
	store.PlainTextPage.Set(model.PlainTextPageState{PageIndex: max(0, min(page, pages-1)), PageCount: pages})
}
