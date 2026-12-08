package lyrics

import (
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

func ParsePlainText(text string) []model.LyricLine {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	parts := strings.Split(text, "\n")
	lines := make([]model.LyricLine, 0, len(parts))
	for i, part := range parts {
		lines = append(lines, model.LyricLine{TimeMS: uint64(i), Text: strings.TrimSpace(part)})
	}
	return lines
}

func BuildPlainTextPageStartIndices(lineHeights []int, availableHeight, gap int) []int {
	if len(lineHeights) == 0 {
		return []int{0}
	}
	if availableHeight < 1 {
		availableHeight = 1
	}
	if gap < 0 {
		gap = 0
	}
	starts := []int{0}
	currentStart := 0
	usedHeight := 0
	for index, height := range lineHeights {
		if height < 1 {
			height = 1
		}
		nextUsed := height
		if index != currentStart {
			nextUsed = usedHeight + gap + height
		}
		if index != currentStart && nextUsed > availableHeight {
			currentStart = index
			starts = append(starts, index)
			usedHeight = height
			continue
		}
		usedHeight = nextUsed
	}
	return starts
}

func PlainTextPageState(lineCount int, starts []int, pageIndex int) model.PlainTextPageState {
	if len(starts) == 0 {
		starts = []int{0}
	}
	if pageIndex < 0 {
		pageIndex = 0
	}
	if pageIndex >= len(starts) {
		pageIndex = len(starts) - 1
	}
	start := starts[pageIndex]
	end := lineCount
	if pageIndex+1 < len(starts) {
		end = starts[pageIndex+1]
	}
	visible := make([]int, 0, max(0, end-start))
	for i := start; i < end && i < lineCount; i++ {
		visible = append(visible, i)
	}
	active := start
	if len(visible) > 0 {
		active = visible[0]
	}
	return model.PlainTextPageState{
		PageIndex:        pageIndex,
		PageCount:        len(starts),
		PageStartIndices: append([]int(nil), starts...),
		VisibleLines:     visible,
		ActiveLineIndex:  active,
	}
}
