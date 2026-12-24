package stage

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func BenchmarkLyricTimelineFocus_200Lines(b *testing.B) {
	lines := make([]model.LyricLine, 200)
	for i := range lines {
		lines[i] = model.LyricLine{TimeMS: uint64(i * 1500), Text: fmt.Sprintf("Line %d karaoke lyrics text", i)}
	}
	timeline := newLyricTimeline(lines)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = timeline.focusAt(timeline.changeAt(int64((i%200)*1500 + 500)))
	}
}

func BenchmarkLyricsActiveLineTransition_200WordRomanLines(b *testing.B) {
	store, _ := newStageTestStore(nil)
	songID := "bench-word-roman-200"
	setPlaying(store, songID, 0, 400000)
	store.LyricsAlign.Set(config.LyricsAlignmentCenter)
	store.LyricsRomanization.Set(true)
	store.LyricsBlur.Set(true)

	syllables := []struct {
		text  string
		roman string
	}{
		{"君", "kimi"},
		{"の", "no"},
		{"物", "mono"},
		{"語", "gatari"},
		{"を", "o"},
		{"歌", "uta"},
	}
	lines := make([]model.LyricLine, 200)
	for i := range lines {
		start := uint64(i * 1500)
		words := make([]model.LyricWord, len(syllables))
		for j, s := range syllables {
			roman := s.roman
			wStart := start + uint64(j*200)
			words[j] = model.LyricWord{
				TimeMS: wStart,
				EndMS:  wStart + 200,
				Text:   s.text,
				Roman:  &roman,
			}
		}
		lines[i] = model.LyricLine{
			TimeMS: start,
			Text:   "君の物語を歌",
			Words:  words,
		}
	}
	store.Lyrics.Set(&model.LyricsDocument{
		SongID: songID,
		Timing: model.LyricsTimingWord,
		Lines:  lines,
	})
	store.PlaybackPositionMS.Set(100)

	tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 700)
	defer tt.Close()
	tt.SetReduceMotion(true)
	tt.Frame()
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lineIdx := (i + 1) % len(lines)
		store.PlaybackPositionMS.Set(uint64(lineIdx*1500 + 100))
		tt.Frame()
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
				paintKaraokeWordSweep(p, r, theme.LyricsActive, words, pos, 32, style.Center)
			})
		}, 600, 80, 1)
	}
}

func BenchmarkLyricsStylePlayback_200Lines(b *testing.B) {
	for _, lyricsStyle := range config.LyricsStyles {
		b.Run(string(lyricsStyle), func(b *testing.B) {
			store, _ := newStageTestStore(nil)
			setPlaying(store, "bench-style", 0, 400000)
			store.LyricsStyle.Set(lyricsStyle)
			lines := make([]model.LyricLine, 200)
			for i := range lines {
				start := uint64(i * 1500)
				lines[i] = model.LyricLine{TimeMS: start, EndMS: start + 1400, Text: "one two three four"}
				for j, word := range []string{"one", "two", "three", "four"} {
					lines[i].Words = append(lines[i].Words, model.LyricWord{TimeMS: start + uint64(j*350), EndMS: start + uint64(j*350+350), Text: word})
				}
			}
			store.Lyrics.Set(&model.LyricsDocument{SongID: "bench-style", Timing: model.LyricsTimingWord, Lines: lines})
			tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 700)
			defer tt.Close()
			tt.Frame()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				store.PlaybackPositionMS.Set(uint64(i*16) % 300000)
				tt.Frame()
			}
		})
	}
}
