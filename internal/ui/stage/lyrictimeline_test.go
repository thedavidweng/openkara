package stage

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var (
	singer1 = &model.LyricAgent{ID: "v1", Slot: model.LyricAgentSinger1}
	singer2 = &model.LyricAgent{ID: "v2", Slot: model.LyricAgentSinger2}
)

func timedLine(start, end uint64, text string, agent *model.LyricAgent) model.LyricLine {
	return model.LyricLine{TimeMS: start, EndMS: end, Text: text, Agent: agent, Words: []model.LyricWord{{TimeMS: start, EndMS: end, Text: text}}}
}

// activeRows lists what is lit at a time: the texts of lines, "~" for a break.
func activeRows(lines []model.LyricLine, position int64) []string {
	timeline := newLyricTimeline(lines)
	at := timeline.changeAt(position)
	focus, active := timeline.focusAt(at), []string{}
	for i, row := range timeline.rows {
		if timeline.stateAt(i, focus, at) != lyricLineActive {
			continue
		}
		if row.line < 0 {
			active = append(active, "~")
		} else {
			active = append(active, lines[row.line].Text)
		}
	}
	return active
}

func TestLyricTimelineActiveRows(t *testing.T) {
	untimed := []model.LyricLine{{TimeMS: 1000, Text: "a"}, {TimeMS: 3000, Text: "b"}, {TimeMS: 3000, Text: "b2"}, {TimeMS: 5000, Text: "c"}}
	duet := []model.LyricLine{
		timedLine(6000, 7900, "b1", singer2), timedLine(6010, 8000, "a1", singer1),
		timedLine(9000, 11000, "a2", singer1), timedLine(10900, 13000, "b2", singer2),
		timedLine(30000, 40000, "held", singer1), timedLine(31000, 33000, "x", singer2), timedLine(34000, 36000, "y", singer2),
	}
	blank := []model.LyricLine{{TimeMS: 1000, Text: "a"}, {TimeMS: 3000}, {TimeMS: 4000, Text: "b"}, {TimeMS: 6000}, {TimeMS: 20000, Text: "c"}}
	for _, test := range []struct {
		name     string
		lines    []model.LyricLine
		position int64
		want     []string
	}{
		{"a third line under the longest of two", []model.LyricLine{timedLine(1000, 2000, "short", singer1), timedLine(1000, 6000, "long", singer2), timedLine(3000, 4000, "next", singer1)}, 4500, []string{"next", "long"}},
		{"before the first line", untimed, 999, nil},
		{"a line without an end lasts until the next", untimed, 2999, []string{"a"}},
		{"lines at the same time light together", untimed, 3500, []string{"b", "b2"}},
		{"the last line stays", untimed, 90000, []string{"c"}},
		{"the intro is a break", duet, 100, []string{"~"}},
		{"two singers at once", duet, 7000, []string{"a1", "b1"}},
		{"one ending just before the other stays", duet, 7950, []string{"a1", "b1"}},
		{"a short pause keeps the last lines", duet, 8500, []string{"a1", "b1"}},
		{"a last syllable over the next line", duet, 10950, []string{"a2", "b2"}},
		{"and only until it ends", duet, 11500, []string{"b2"}},
		{"an interlude", duet, 20000, []string{"~"}},
		{"a held line under others", duet, 35000, []string{"held", "y"}},
		{"a short blank line lights nothing else", blank, 3500, []string{""}},
		{"a long blank line is a break", blank, 7000, []string{"~"}},
	} {
		if got := activeRows(test.lines, test.position); !slices.Equal(got, test.want) {
			t.Errorf("%s: active at %d = %q, want %q", test.name, test.position, got, test.want)
		}
	}
}

func TestSingerPartsJoinCloseLinesAndSkipSoloSongs(t *testing.T) {
	group := &model.LyricAgent{ID: "v1 v2", Slot: model.LyricAgentGroup}
	lines := []model.LyricLine{timedLine(0, 1000, "a", singer1), timedLine(2000, 3000, "b", singer1), timedLine(4000, 5000, "c", singer2), timedLine(20000, 21000, "d", group)}
	want := []singerPart{
		{model.LyricAgentSinger1, 0, 3000}, {model.LyricAgentSinger1, 20000, 21000},
		{model.LyricAgentSinger2, 4000, 5000}, {model.LyricAgentSinger2, 20000, 21000},
	}
	if got := singerParts(lines); !slices.Equal(got, want) {
		t.Fatalf("parts = %v, want %v", got, want)
	}
	if got := singerParts(lines[:2]); got != nil {
		t.Fatalf("one singer has parts: %v", got)
	}
}

func TestSingerTurnsStayQuietWhileBothSing(t *testing.T) {
	lines := []model.LyricLine{
		timedLine(1000, 2000, "a", singer1), timedLine(1000, 2000, "a", singer2),
		timedLine(3000, 4000, "b", singer1), timedLine(3000, 4000, "b", singer2),
		timedLine(5000, 6000, "c", singer1), timedLine(7000, 8000, "d", singer2),
	}
	if got, want := singerTurns(lines), []bool{true, true, false, false, false, true}; !slices.Equal(got, want) {
		t.Fatalf("turns = %v, want %v", got, want)
	}
}

func duetTester(t *testing.T, positionMS uint64, alignment config.LyricsAlignment, audience bool) *ui.Tester {
	t.Helper()
	store, _ := newStageTestStore(nil)
	setPlaying(store, "duet", positionMS, 60000)
	store.PlaybackPositionMS.Set(positionMS)
	store.LyricsAlign.Set(alignment)
	lines := []model.LyricLine{timedLine(10000, 11000, "opening", singer1)}
	for i := range 6 {
		start := uint64(12000 + i*3000)
		lines = append(lines, timedLine(start, start+2000, fmt.Sprintf("first %d", i), singer1), timedLine(start, start+2000, fmt.Sprintf("second %d", i), singer2))
	}
	tt := ui.NewTester(func() { lyricsPanel(store, audience) }, 760, 480)
	t.Cleanup(tt.Close)
	tt.SetReduceMotion(true)
	// Lyrics arrive after the panel has its size, as they do in the app.
	tt.Frame()
	tt.Frame()
	store.Lyrics.Set(&model.LyricsDocument{SongID: "duet", Timing: model.LyricsTimingWord, Lines: lines})
	for range 60 {
		tt.Frame()
	}
	return tt
}

func TestLinesSungTogetherCentreAsOneAndTakeSides(t *testing.T) {
	bounds := func(tt *ui.Tester, text string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("%q is not on screen", text)
		}
		return r
	}
	tt := duetTester(t, 19000, config.LyricsAlignmentLeft, false)
	first, second := bounds(tt, "first 2"), bounds(tt, "second 2")
	middle := (first.Y + second.Y + second.H) / 2
	if want := lyricsOpticalCenterRatio * 480; middle < want-2 || middle > want+2 {
		t.Fatalf("both lines centre at %v, want %v", middle, want)
	}
	if first.X > 60 || second.X+second.W < 700 {
		t.Fatalf("singers are not on their own sides: %+v %+v", first, second)
	}
	tt = duetTester(t, 19000, config.LyricsAlignmentCenter, true)
	first, second = bounds(tt, "first 2"), bounds(tt, "second 2")
	if diff := first.X + first.W/2 - second.X - second.W/2; diff < -1 || diff > 1 {
		t.Fatalf("audience lines are not centred alike: %+v %+v", first, second)
	}
}

func TestInstrumentalBreakShowsItsProgress(t *testing.T) {
	tt := duetTester(t, 5000, config.LyricsAlignmentCenter, false)
	bar, ok := tt.Find("Instrumental break")
	if !ok {
		t.Fatal("the intro shows no break")
	}
	image := tt.Image()
	y := int(bar.Y + bar.H/2)
	sung, left := image.RGBAAt(int(bar.X+bar.W*0.4), y), image.RGBAAt(int(bar.X+bar.W*0.6), y)
	if sung.R > 100 || left.R < 150 {
		t.Fatalf("half of the bar should be filled: %v then %v", sung, left)
	}
}

func TestLyricVoiceColorsOnlyDuets(t *testing.T) {
	theme := uikit.LightTheme()
	if got := lyricVoiceOf(theme, singer1, false, false).stateColor(theme, lyricLineActive, false); got != theme.LyricsActive {
		t.Fatalf("a solo line = %v, want the lyrics color", got)
	}
	if got := lyricVoiceOf(theme, singer2, true, true).stateColor(theme, lyricLineActive, true); got != audienceTheme.LyricsSinger2 {
		t.Fatalf("an audience line = %v, want the dark theme's", got)
	}
	left := lyricVoiceOf(theme, singer2, true, false)
	if got := left.textAlign(config.LyricsAlignmentLeft, false); got != style.End {
		t.Fatalf("second singer aligns %v", got)
	}
}
