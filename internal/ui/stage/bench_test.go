package stage

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func BenchmarkActiveLyricLineIndex_200Lines(b *testing.B) {
	lines := make([]model.LyricLine, 200)
	for i := range lines {
		lines[i] = model.LyricLine{TimeMS: uint64(i * 1500), Text: fmt.Sprintf("Line %d karaoke lyrics text", i)}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = activeLyricLineIndex(lines, int64((i%200)*1500+500))
	}
}

func BenchmarkKaraokeWordSweep_Frame(b *testing.B) {
	theme := uikit.DarkTheme()
	words := []model.LyricWord{
		{TimeMS: 1000, EndMS: 1300, Text: "Can"},
		{TimeMS: 1300, EndMS: 1600, Text: "you"},
		{TimeMS: 1600, EndMS: 2000, Text: "give"},
		{TimeMS: 2000, EndMS: 2300, Text: "me"},
		{TimeMS: 2300, EndMS: 2700, Text: "one"},
		{TimeMS: 2700, EndMS: 3200, Text: "last"},
		{TimeMS: 3200, EndMS: 4000, Text: "kiss"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pos := int64(1000 + (i%300)*10)
		_ = ui.Render(func() {
			box := ui.Box().Style(style.Width(600), style.Height(80))
			box.DrawOver(func(p *ui.Painter, r ui.Rect) {
				paintKaraokeWordSweep(p, r, theme, words, pos, 32, style.Center)
			})
		}, 600, 80, 1)
	}
}
