package stage

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type queuedPoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *queuedPoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *queuedPoster) drain() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.mu.Unlock()
			return
		}
		fn := p.queue[0]
		p.queue = p.queue[1:]
		p.mu.Unlock()
		fn()
	}
}

func (p *queuedPoster) pending() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue) != 0
}

func waitForPost(t *testing.T, poster *queuedPoster) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if poster.pending() {
			poster.drain()
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for UI update")
}

func waitForCondition(t *testing.T, poster *queuedPoster, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	poster.drain()
	if !condition() {
		t.Fatal("timed out waiting for condition")
	}
}

func newStageTestStore(services *app.Services) (*appstate.Store, *queuedPoster) {
	poster := &queuedPoster{}
	if services == nil {
		services = &app.Services{}
	}
	if services.I18n == nil {
		clone := *services
		clone.I18n = i18n.Must("en")
		services = &clone
	}
	return appstate.NewStore(services, poster.post), poster
}

func testSong(id string) *model.Song {
	title, artist := "Test Song", "Test Artist"
	return &model.Song{Hash: id, Title: &title, Artist: &artist}
}

func setPlaying(store *appstate.Store, songID string, position, duration uint64) {
	store.Playback.Set(model.PlaybackSnapshot{
		SongID:      &songID,
		State:       model.PlaybackPlaying,
		IsPlaying:   true,
		PositionMS:  position,
		DurationMS:  &duration,
		Volume:      1,
		StemVolumes: model.DefaultStemLevels(),
		TempoRate:   1,
	})
}

type countingSongResolver struct{ calls atomic.Int32 }

func (r *countingSongResolver) ResolveSong(context.Context, string) (model.Song, error) {
	r.calls.Add(1)
	return model.Song{}, errors.New("missing")
}

func TestPlaybackBarSkipsWaveformLookupForStreamingPreviews(t *testing.T) {
	resolver := &countingSongResolver{}
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(resolver, audio.WithPlayerFactory(factory))
	defer engine.Close()
	store, poster := newStageTestStore(&app.Services{Audio: engine})
	tester := ui.NewTester(func() { PlaybackBar(store) }, 800, 120)
	defer tester.Close()
	tester.Frame()
	streamID := model.StreamingQueueID("source", "remote")
	setPlaying(store, streamID, 0, 5000)
	tester.Frame()
	poster.drain()
	if got := resolver.calls.Load(); got != 0 {
		t.Fatalf("streaming preview waveform looked up a library song %d times", got)
	}
	if got := store.Toasts.Peek(); len(got) != 0 {
		t.Fatalf("streaming preview waveform emitted an error toast: %+v", got)
	}
}

func TestKaraokeSweepMath(t *testing.T) {
	if got := karaokeSweepAlpha(150, 100, 100, 20, 0); got != 0.4 {
		t.Fatalf("unsung alpha=%v", got)
	}
	if got := karaokeSweepAlpha(150, 100, 100, 20, 1); got != 1 {
		t.Fatalf("sung alpha=%v", got)
	}
	if got := karaokeSweepAlpha(100, 100, 100, 20, 0.5); got != 1 {
		t.Fatalf("before sweep alpha=%v", got)
	}
	if got := karaokeSweepAlpha(160, 100, 100, 20, 0.5); got != 0.4 {
		t.Fatalf("after sweep alpha=%v", got)
	}
	if got := karaokeSweepAlpha(150, 100, 100, 20, 0.5); got < 0.69 || got > 0.71 {
		t.Fatalf("middle sweep alpha=%v", got)
	}

	latin := karaokeWordRuneRanges([]model.LyricWord{{Text: "hello"}, {Text: "world"}})
	if len(latin) != 2 || latin[0].start != 0 || latin[0].end != 5 || latin[1].start != 6 || latin[1].end != 11 {
		t.Fatalf("latin ranges=%+v", latin)
	}
	cjk := karaokeWordRuneRanges([]model.LyricWord{{Text: "你"}, {Text: "好"}})
	if len(cjk) != 2 || cjk[0].start != 0 || cjk[0].end != 1 || cjk[1].start != 1 || cjk[1].end != 2 {
		t.Fatalf("cjk ranges=%+v", cjk)
	}
}

func TestKaraokeTimingMath(t *testing.T) {
	word := model.LyricWord{TimeMS: 1000, EndMS: 2000, Text: "la"}
	if got := wordProgress(word, 500); got != 0 {
		t.Fatalf("before word progress=%v", got)
	}
	if got := wordProgress(word, 1500); got < 0.49 || got > 0.51 {
		t.Fatalf("mid word progress=%v", got)
	}
	if got := wordProgress(word, 2500); got != 1 {
		t.Fatalf("after word progress=%v", got)
	}
	zero := model.LyricWord{TimeMS: 1000, EndMS: 1000}
	if wordProgress(zero, 999) != 0 || wordProgress(zero, 1000) != 1 {
		t.Fatal("zero-length word should switch at its start")
	}
	lines := []model.LyricLine{{TimeMS: 1000}, {TimeMS: 3000}, {TimeMS: 5000}}
	if got := activeLyricLineIndex(lines, 999); got != -1 {
		t.Fatalf("before first active=%d", got)
	}
	if got := activeLyricLineIndex(lines, 3500); got != 1 {
		t.Fatalf("middle active=%d", got)
	}
	if got := activeLyricLineIndex(lines, 9000); got != 2 {
		t.Fatalf("last active=%d", got)
	}
	if got := wordTokenGap(model.LyricWord{Text: "hello"}, model.LyricWord{Text: "world"}); got != " " {
		t.Fatalf("latin gap=%q", got)
	}
	if got := wordTokenGap(model.LyricWord{Text: "你"}, model.LyricWord{Text: "好"}); got != "" {
		t.Fatalf("cjk gap=%q", got)
	}
}

func ptrString(s string) *string { return &s }

func TestPlaybackStageSwitching(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-1"
	setPlaying(store, songID, 1500, 10000)
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingWord, Lines: []model.LyricLine{{
		TimeMS: 1000,
		Text:   "hello world",
		Words:  []model.LyricWord{{TimeMS: 1000, EndMS: 2000, Text: "hello"}, {TimeMS: 2000, EndMS: 3000, Text: "world"}},
	}}})
	tt := ui.NewTester(func() {
		PlaybackStage(store, func() ui.Element {
			return ui.Text("youtube slot")
		})
	}, 800, 600)
	if !tt.HasExactText("hello world") {
		t.Fatal("lyrics mode did not render the lyric words")
	}

	rgba := make([]byte, 300*216*4)
	for i := 0; i < len(rgba); i += 4 {
		rgba[i], rgba[i+3] = 255, 255
	}
	store.CdgFrame.Set(&model.CdgFrame{Width: 300, Height: 216, FrameVersion: 1, RGBA: rgba})
	tt.Frame()
	pixel := tt.Image().RGBAAt(400, 300)
	if pixel.R < 180 {
		t.Fatalf("CD+G mode did not draw the red frame at center: %#v", pixel)
	}

	ytID := "yt:video"
	setPlaying(store, ytID, 0, 10000)
	tt.Frame()
	if !tt.HasExactText("youtube slot") {
		t.Fatal("YouTube song did not switch to the YouTube slot")
	}
}

func TestAudienceLyricsPresentationUsesHighContrastScale(t *testing.T) {
	if got := lyricFontSizeForStep(0, true); got != 72 {
		t.Fatalf("audience base font size = %v, want 72", got)
	}
	if got := lyricFontSizeForStep(-2, true); got != 48 {
		t.Fatalf("audience small font size = %v, want 48", got)
	}
	theme := uikit.ThemeForMode(false)
	if got := lyricStateColorFor(theme, lyricLineActive, true); got != style.Hex("#ffffff") {
		t.Fatalf("light-theme audience active color = %#v, want white", got)
	}
	if got := lyricStateColorFor(theme, lyricLinePast, true); got != style.Hex("#48484a") {
		t.Fatalf("audience past color = %#v", got)
	}
	if got := lyricStateColorFor(theme, lyricLineFuture, true); got != style.Hex("#3a3a3c") {
		t.Fatalf("audience future color = %#v", got)
	}
	if got := lyricWordBaseColor(theme, lyricLineActive, true); got.A != 255 {
		t.Fatalf("audience active word base alpha = %#v, want opaque without karaoke mask", got)
	}
}

func TestCenteredWordRomanColumnsExpandWideRomans(t *testing.T) {
	store, _ := newStageTestStore(nil)
	theme := themeFor(store)
	line := model.LyricLine{Words: []model.LyricWord{
		{Text: "君", TimeMS: 0, EndMS: 1000},
		{Text: "の", TimeMS: 1000, EndMS: 1500},
		{Text: "物語", TimeMS: 1500, EndMS: 3000},
		{Text: "を", TimeMS: 3000, EndMS: 3500},
	}}
	romans := []string{"kimi", "no", "monogatari", "o"}
	views := make([]lyricWordRomanColumnElements, 0, len(line.Words))
	tester := ui.NewTester(func() {
		ui.Box().Style(style.Width(500), style.Height(100)).Children(func() {
			ui.RichText(func() {
				for i := range line.Words {
					views = append(views, lyricWordRomanColumn(theme, line.Words[i:i+1], &romans[i], func() lyricLineVisualState { return lyricLineFuture }, lyricsViewKey{}, 32, 19))
				}
			}).Style(style.Width(style.Fill), style.TextAlign(style.Center), karaokeTextAttrs(32))
		})
	}, 500, 100)
	defer tester.Close()
	tester.Frame()
	if len(views) != len(line.Words) {
		t.Fatalf("columns=%d", len(views))
	}
	noRoman := views[1].roman.Bounds()
	monoRoman := views[2].roman.Bounds()
	if noRoman.X+noRoman.W > monoRoman.X+0.5 {
		t.Fatalf("wide romans overlap: no=%+v monogatari=%+v", noRoman, monoRoman)
	}
	monoGlyph := views[2].glyph.Bounds()
	glyphCenter := monoGlyph.X + monoGlyph.W/2
	romanCenter := monoRoman.X + monoRoman.W/2
	if diff := float32(math.Abs(float64(glyphCenter - romanCenter))); diff > 1 {
		t.Fatalf("roman is not centered under its word: glyph=%+v roman=%+v diff=%v", monoGlyph, monoRoman, diff)
	}
}

func TestAudienceLyricsPanelStatesPagingAndDialogTrigger(t *testing.T) {
	store, poster := newStageTestStore(nil)
	songID := "song-plain"
	setPlaying(store, songID, 0, 10000)
	lines := make([]model.LyricLine, 10)
	for i := range lines {
		lines[i] = model.LyricLine{TimeMS: uint64(i * 1000), Text: string(rune('a'+i)) + " line"}
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: lines})
	tt := ui.NewTester(func() { lyricsPanel(store, true) }, 900, 520)
	if tt.HasExactText("d line") {
		t.Fatal("audience plain lyrics first page exceeds the measured viewport page")
	}
	tt.Frame()
	next, ok := tt.Find("⌄")
	if !ok {
		t.Fatal("audience next-page button missing")
	}
	tt.ClickAt(next.Center())
	tt.Frame()
	if !tt.HasExactText("d line") || tt.HasExactText("a line") {
		t.Fatal("audience plain lyrics pager did not advance")
	}
	tt.Close()
	tt = ui.NewTester(func() { LyricsPanel(store) }, 900, 520)
	defer tt.Close()
	if err := tt.Click("Edit lyrics"); err != nil {
		t.Fatalf("click edit lyrics: %v", err)
	}
	poster.drain()
	dialog := lyricsEditDialog.Peek()
	if dialog == nil || dialog.songID != songID {
		t.Fatalf("lyrics edit dialog not opened: %+v", dialog)
	}
	lyricsEditDialog.Set(nil)
}

func TestLyricsEditDialogDetectsFormat(t *testing.T) {
	ttml := `<tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:03.000"><span begin="00:01.000" end="00:02.000">Hello</span><span begin="00:02.000" end="00:03.000">world</span></p></div></body></tt>`
	tests := []struct {
		name, raw, want string
	}{
		{"LRC line timed", "[00:01.00]Hello\n[00:02.00]World", "Detected: line-timed LRC"},
		{"LRC word timed", "[00:01.00]<00:01.00>Hel<00:01.25>lo <00:01.50>world", "Detected: word-timed LRC"},
		{"TTML", ttml, "TTML format detected"},
		{"Lyricify Syllable", "[1]Hello(100,500) world(600,500)", "Lyricify Syllable format detected"},
		{"plain text", "hello\nthis is not timed", "Detected: Plain text"},
		{"garbage text", "not lyrics at all $$%", "Detected: Plain text"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := newStageTestStore(nil)
			lyricsEditDialog.Set(&lyricsEditRequest{songID: "song-1", text: tc.raw})
			t.Cleanup(func() { lyricsEditDialog.Set(nil) })
			tt := ui.NewTester(func() { LyricsDialogHost(store) }, 720, 520)
			defer tt.Close()
			tt.Frame()
			if !tt.HasExactText(tc.want) {
				t.Fatalf("missing format label %q; texts: %v", tc.want, tt.Texts())
			}
		})
	}
}

func TestLyricsEditDialogUpdatesFormatAndDisablesInvalidSave(t *testing.T) {
	store, _ := newStageTestStore(nil)
	lyricsEditDialog.Set(&lyricsEditRequest{songID: "song-1", text: "[00:01.00]Hello"})
	t.Cleanup(func() { lyricsEditDialog.Set(nil) })
	tt := ui.NewTester(func() { LyricsDialogHost(store) }, 720, 520)
	defer tt.Close()
	tt.Frame()
	if !tt.HasExactText("Detected: line-timed LRC") {
		t.Fatalf("missing initial LRC label; texts: %v", tt.Texts())
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, "Edit Lyrics")
	if !ok {
		t.Fatalf("lyrics editor field missing; access: %+v", tt.AccessAll())
	}
	tt.ClickAt(field.Bounds.Center())
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("[00:99.00]broken")
	tt.Frame()
	if !tt.HasExactText("These lyrics cannot be parsed. Check the timing tags and try again.") {
		t.Fatalf("missing parse error; texts: %v", tt.Texts())
	}
	save, ok := tt.AccessByRole(ui.RoleButton, "Save")
	if !ok || !save.Disabled {
		t.Fatalf("invalid lyrics should disable Save: %+v", save)
	}
}

func TestLyricsStageEmptyStatesHideToolbar(t *testing.T) {
	store, _ := newStageTestStore(nil)
	tt := ui.NewTester(func() { PlaybackStage(store, nil) }, 800, 600)
	if !tt.HasExactText("Select a song to start") {
		t.Fatal("empty stage missing exact select-a-song message")
	}
	if _, found := tt.Find("Toggle romanization"); found {
		t.Fatal("empty stage must not render the lyrics toolbar")
	}

	songID := "song-no-lyrics"
	setPlaying(store, songID, 0, 10000)
	tt.Frame()
	if !tt.HasExactText("No lyrics available for this track") || !tt.HasExactText("Add Lyrics") {
		t.Fatal("no-lyrics state missing exact message or add action")
	}
	if _, found := tt.Find("Toggle romanization"); found {
		t.Fatal("no-lyrics state must not render the lyrics toolbar")
	}
}

func TestPlaybackBarHasNoStopButton(t *testing.T) {
	store, _, _ := newAudioStore(t)
	songID := "song-controls"
	setPlaying(store, songID, 0, 10000)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	if _, found := tt.Find("Stop"); found {
		t.Fatal("playback bar must not render a Stop button")
	}
	if _, found := tt.Find("Stereo level meter"); found {
		t.Fatal("main playback bar must not render the peak meter")
	}
	if _, found := tt.Find("Queue"); !found {
		t.Fatal("playback bar missing queue control")
	}
}

func TestPlaybackBarLayoutDoesNotOverlapAtCompactWidths(t *testing.T) {
	for _, width := range []float32{960, 1020} {
		t.Run(formatWidthForTest(width), func(t *testing.T) {
			store, _, _ := newAudioStore(t)
			songID := "song-layout"
			setPlaying(store, songID, 0, 46000)
			snapshot := store.Playback.Peek()
			snapshot.HasStems = true
			snapshot.PitchSemitones = 2
			snapshot.TempoRate = 1.05
			mode := model.StemModeFour
			snapshot.StemMode = &mode
			store.Playback.Set(snapshot)
			store.PitchSemitones.Set(2)
			store.TempoRatio.Set(1.05)
			tt := ui.NewTester(func() { PlaybackBar(store) }, width, 120)
			tt.Frame()
			tt.Frame()
			seek, ok := tt.Find("Seek waveform")
			if !ok {
				t.Fatal("seek waveform missing")
			}
			duration, ok := tt.Find("0:46")
			if !ok {
				t.Fatal("duration label missing")
			}
			queue, ok := tt.Find("Queue")
			if !ok {
				t.Fatal("queue control missing")
			}
			key, ok := tt.Find("Key and tempo")
			if !ok {
				t.Fatal("key/tempo control missing")
			}
			stems, ok := tt.Find("Vocals & Accompaniment")
			if !ok {
				t.Fatal("stem mixer popover control missing")
			}
			volume, ok := tt.Find("Volume")
			if !ok {
				t.Fatal("master volume slider missing")
			}

			if seek.X+seek.W > duration.X {
				t.Fatalf("seek waveform overlaps duration: seek=%+v duration=%+v", seek, duration)
			}
			if duration.X+duration.W > queue.X {
				t.Fatalf("duration overlaps right controls: duration=%+v queue=%+v", duration, queue)
			}
			ordered := []struct {
				name string
				rect ui.Rect
			}{
				{"queue", queue},
				{"key/tempo", key},
				{"stem mixer", stems},
				{"volume", volume},
			}
			for i := 1; i < len(ordered); i++ {
				prev, cur := ordered[i-1], ordered[i]
				if prev.rect.X+prev.rect.W > cur.rect.X {
					t.Fatalf("%s overlaps %s: %+v vs %+v", prev.name, cur.name, prev.rect, cur.rect)
				}
			}
			rightLimit := width - playbackOuterPadding
			for _, item := range ordered {
				if item.rect.X < playbackOuterPadding-0.5 || item.rect.X+item.rect.W > rightLimit+0.5 {
					t.Fatalf("%s escapes horizontal padding: rect=%+v limits=%v..%v", item.name, item.rect, playbackOuterPadding, rightLimit)
				}
			}
		})
	}
}

func TestPlaybackBarUsesTwoRowsAtNarrowWidths(t *testing.T) {
	store, _, _ := newAudioStore(t)
	setPlaying(store, "song-narrow", 0, 46000)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 500, 150)
	tt.Frame()
	tt.Frame()
	now, ok := tt.Find("Show lyrics")
	if !ok {
		t.Fatal("now playing missing")
	}
	queue, ok := tt.Find("Queue")
	if !ok {
		t.Fatal("queue control missing")
	}
	seek, ok := tt.Find("Seek waveform")
	if !ok {
		t.Fatal("seek waveform missing")
	}
	if _, found := tt.Find("Volume"); found {
		t.Fatal("narrow playback bar should collapse the volume slider")
	}
	if now.X+now.W > queue.X {
		t.Fatalf("now playing overlaps sound controls: %+v vs %+v", now, queue)
	}
	if seek.Y <= now.Y+now.H-20 {
		t.Fatalf("narrow seek row did not move below now-playing row: now=%+v seek=%+v", now, seek)
	}
	if seek.X+seek.W > 500-16 {
		t.Fatalf("seek escapes narrow bar: %+v", seek)
	}
}

func formatWidthForTest(width float32) string {
	return strconv.Itoa(int(width))
}

func writeStageTestWAV(t *testing.T, path string) {
	t.Helper()
	const sampleRate, channels, frames = 8000, 2, 96000
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	dataSize := uint32(frames * channels * 2)
	write := func(v any) {
		if err := binary.Write(file, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = file.WriteString("RIFF")
	write(36 + dataSize)
	_, _ = file.WriteString("WAVEfmt ")
	write(uint32(16))
	write(uint16(1))
	write(uint16(channels))
	write(uint32(sampleRate))
	write(uint32(sampleRate * channels * 2))
	write(uint16(channels * 2))
	write(uint16(16))
	_, _ = file.WriteString("data")
	write(dataSize)
	for range frames * channels {
		write(int16(math.Round(0.1 * 32767)))
	}
}

func newAudioStore(t *testing.T) (*appstate.Store, *queuedPoster, *audio.Engine) {
	dir := t.TempDir()
	resolver := audio.MapSongResolver{}
	for _, id := range []string{"song-1", "song-2", "song-seek"} {
		path := filepath.Join(dir, id+".wav")
		writeStageTestWAV(t, path)
		resolver[id] = model.Song{Hash: id, FilePath: &path, AudioSourceKind: model.AudioSourceOriginal}
	}
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(resolver, audio.WithPlayerFactory(factory))
	t.Cleanup(engine.Close)
	if _, err := engine.Load(context.Background(), "song-seek", 0, true); err != nil {
		t.Fatal(err)
	}
	store, poster := newStageTestStore(&app.Services{Audio: engine})
	return store, poster, engine
}
func TestSeekBarCanvasAndClickSeek(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	songID := "song-seek"
	setPlaying(store, songID, 5000, 10000)
	store.Waveform.Set(&model.WaveformData{Buckets: 4, Peaks: []float32{0.2, 0.8, 0.4, 1}})
	tt := ui.NewTester(func() { SeekBar(store) }, 500, 80)
	img := tt.Image()
	progressPixel := img.RGBAAt(250, 20)
	if progressPixel.R < 150 || progressPixel.G < 150 || progressPixel.B < 150 {
		t.Fatalf("seek progress line not visible: %#v", progressPixel)
	}
	if err := tt.Click("Seek waveform"); err != nil {
		t.Fatalf("click waveform: %v", err)
	}
	waitForPost(t, poster)
	snapshot, err := audio.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PositionMS < 3500 || snapshot.PositionMS > 6500 {
		t.Fatalf("seek position should be near the clicked center, got %d", snapshot.PositionMS)
	}
}

func TestPeakMeterMathAndCanvas(t *testing.T) {
	levels := model.PeakLevels{WriteIndex: 2, Peaks: [][2]float32{{0.2, 0.1}, {0.4, 0.3}, {0.9, 0.8}}}
	peak, rms := latestPeaks(levels)
	if peak[0] != 0.4 || peak[1] != 0.3 {
		t.Fatalf("latest peak=%v", peak)
	}
	if rms[0] <= 0 || rms[0] > 0.9 {
		t.Fatalf("implausible rms=%v", rms)
	}
	store, _ := newStageTestStore(nil)
	store.Peaks.Set(levels)
	tt := ui.NewTester(func() { PeakMeter(store) }, 130, 50)
	foundTint := false
	img := tt.Image()
	for y := 0; y < 50; y++ {
		for x := 0; x < 130; x++ {
			c := img.RGBAAt(x, y)
			if c.G > c.R && c.G > 70 {
				foundTint = true
			}
		}
	}
	if !foundTint {
		t.Fatal("peak meter canvas has no green meter fill")
	}
}

func TestStemMixerPopoverRendersFourStemControls(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	songID := "song-stems"
	setPlaying(store, songID, 0, 10000)
	mode := model.StemModeFour
	snapshot := store.Playback.Peek()
	snapshot.HasStems = true
	snapshot.StemMode = &mode
	store.Playback.Set(snapshot)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Spacer()
			PlaybackBar(store)
		})
	}, 1100, 420)
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatalf("open stem mixer: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Drums"); err != nil {
		t.Fatalf("stem mixer popover did not render the drums slider: %v", err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums < 0.99 })
	if got := store.StemLevels.Peek().Drums; got >= 0.99 {
		t.Fatalf("drums slider did not update stem level: %v", got)
	}
	snapshot, err := audio.Snapshot(context.Background())
	if err != nil || snapshot.StemVolumes.Drums >= 0.99 {
		t.Fatalf("audio service did not receive stem slider update: %+v %v", snapshot.StemVolumes, err)
	}
}

func TestQueuePanelReorderRemoveClear(t *testing.T) {
	store, _, audio := newAudioStore(t)
	store.QueueOpen.Set(true)
	singer := "Aiko"
	store.Queue.Set([]model.QueueItem{
		{ID: "one", SongID: "song-1", Title: ptrString("First"), Artist: ptrString("Artist"), Singer: &singer},
		{ID: "two", SongID: "song-2", Title: ptrString("Second"), Artist: ptrString("Artist")},
	})
	for _, item := range store.Queue.Peek() {
		audio.Add(item)
	}
	tt := ui.NewTester(func() { QueuePanel(store) }, 360, 600)
	if !tt.HasExactText("First") || !tt.HasExactText("Second") || !tt.HasExactText("Aiko") {
		t.Fatal("queue rows or singer badge missing")
	}
	tt.UseScreenReader()
	if err := tt.Click("Reorder First"); err != nil {
		t.Fatalf("lift queue row: %v", err)
	}
	tt.Key(0, ui.KeyDown)
	if got := store.Queue.Get(); len(got) != 2 || got[0].ID != "two" || got[1].ID != "one" {
		t.Fatalf("queue after keyboard move=%+v", got)
	}
	tt.Key(0, ui.KeyEnter)
	if got := strings.Join(tt.Announcements(), "\n"); !strings.Contains(got, "Picked up First") || !strings.Contains(got, "Dropped First") {
		t.Fatalf("queue reorder announcements missing: %q", got)
	}
	backendQueue, _ := audio.QueueCoordinator.Snapshot()
	if len(backendQueue) != 2 || backendQueue[0].ID != "two" || backendQueue[1].ID != "one" {
		t.Fatalf("backend queue after reorder=%+v", backendQueue)
	}
	if err := tt.Click("Remove First from queue"); err != nil {
		t.Fatalf("click remove: %v", err)
	}
	tt.Frame()
	if got := store.Queue.Get(); len(got) != 1 || got[0].ID != "two" {
		t.Fatalf("queue after remove=%+v", got)
	}
	if err := tt.Click("Clear All"); err != nil {
		t.Fatalf("click clear all: %v", err)
	}
	if len(store.Queue.Get()) != 0 {
		t.Fatal("queue was not cleared")
	}
	backendQueue, _ = audio.QueueCoordinator.Snapshot()
	if len(backendQueue) != 0 {
		t.Fatalf("backend queue not cleared: %+v", backendQueue)
	}
}

func TestQueueSingerPillKeepsNameAndRemoveTogether(t *testing.T) {
	store, _ := newStageTestStore(nil)
	rotation := store.Rotation.Peek()
	rotation.SingerNames = []string{"Maya"}
	store.Rotation.Set(rotation)
	store.QueueOpen.Set(true)
	tt := ui.NewTester(func() { QueuePanel(store) }, 360, 500)
	name, ok := tt.Find("Maya")
	if !ok {
		t.Fatal("singer name pill text is missing")
	}
	remove, ok := tt.Find("Remove singer Maya")
	if !ok {
		t.Fatal("singer remove control is missing")
	}
	if gap := remove.X - (name.X + name.W); gap < 0 || gap > 3 {
		t.Fatalf("singer name and remove control are detached: name=%#v remove=%#v gap=%v", name, remove, gap)
	}
	nameCenter := name.Y + name.H/2
	removeCenter := remove.Y + remove.H/2
	if diff := nameCenter - removeCenter; diff < -1 || diff > 1 {
		t.Fatalf("singer pill parts are not vertically aligned: name=%#v remove=%#v", name, remove)
	}
}

func TestQueueAssignSingerDialog(t *testing.T) {
	store, poster := newStageTestStore(nil)
	rotation := store.Rotation.Peek()
	rotation.Active = true
	store.Rotation.Set(rotation)
	store.QueueOpen.Set(true)
	store.Queue.Set([]model.QueueItem{{ID: "entry-1", SongID: "song-1", Title: ptrString("First")}})
	tt := ui.NewTester(func() { QueuePanel(store) }, 360, 500)
	if err := tt.Click("Assign Singer"); err != nil {
		t.Fatalf("click assign singer: %v", err)
	}
	poster.drain()
	dialog := singerDialog.Peek()
	if dialog == nil || dialog.entryID != "entry-1" {
		t.Fatalf("singer picker dialog=%+v", dialog)
	}
	singerDialog.Set(nil)
}

func TestPlaySongWithAnotherSongLoadedQueuesInsteadOfReplacing(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	setPlaying(store, "song-seek", 0, 10000)
	store.PlaySong("song-1")
	waitForCondition(t, poster, func() bool {
		queue, _ := audio.QueueCoordinator.Snapshot()
		return len(queue) == 1 && queue[0].SongID == "song-1"
	})
	snapshot, err := audio.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "song-seek" {
		t.Fatalf("play activation replaced the loaded song: %+v", snapshot)
	}
	waitForCondition(t, poster, func() bool {
		toasts := store.Toasts.Peek()
		return len(toasts) == 1 && toasts[0].Message == store.T("queue.addedToastHint")
	})
	queue, _ := audio.QueueCoordinator.Snapshot()
	store.Queue.Set(queue)
	store.PlaySong("song-1")
	waitForCondition(t, poster, func() bool {
		toasts := store.Toasts.Peek()
		return len(toasts) == 2 && toasts[1].Title == store.T("queue.alreadyQueuedToast", map[string]any{"title": store.T("common.unknownTitle")})
	})
	if queue, _ := audio.QueueCoordinator.Snapshot(); len(queue) != 1 {
		t.Fatalf("activating a queued song queued it again: %+v", queue)
	}
}

func TestQueueAssignSingerDialogUpdatesAudioQueueEntry(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	item := model.QueueItem{SongID: "song-1", Title: ptrString("First")}
	item = audio.Add(item)
	store.Queue.Set([]model.QueueItem{item})
	singerDialog.Set(&singerRequest{entryID: item.ID})
	t.Cleanup(func() { singerDialog.Set(nil) })
	tt := ui.NewTester(func() { QueueDialogHost(store) }, 380, 420)
	defer tt.Close()
	tt.Frame()
	tt.Type("Aiko")
	if err := tt.Click("Save"); err != nil {
		t.Fatalf("save singer assignment: %v", err)
	}
	waitForCondition(t, poster, func() bool {
		queue, _ := audio.QueueCoordinator.Snapshot()
		return len(queue) == 1 && queue[0].Singer != nil && *queue[0].Singer == "Aiko"
	})
}

func TestQueueRowContextMenu(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	store.QueueOpen.Set(true)
	item := model.QueueItem{ID: "entry-1", SongID: "song-1", Title: ptrString("First")}
	audio.Add(item)
	store.Queue.Set([]model.QueueItem{item})
	tt := ui.NewTester(func() { QueuePanel(store) }, 360, 500)
	defer tt.Close()
	tt.Frame()
	if err := tt.RightClick("Queue item First"); err != nil {
		t.Fatalf("open queue item context menu: %v", err)
	}
	labels := tt.Menu()
	if len(labels) == 0 {
		labels = tt.Texts()
	}
	for _, want := range []string{"Play Now", "Assign Singer…", "Remove from Queue"} {
		found := false
		for _, label := range labels {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("queue context menu missing %q in %#v", want, labels)
		}
	}
	if len(tt.Menu()) != 0 {
		if err := tt.ChooseMenuItem("Assign Singer…"); err != nil {
			t.Fatalf("choose Assign Singer: %v", err)
		}
	} else if err := tt.Click("Assign Singer…"); err != nil {
		t.Fatalf("choose Assign Singer: %v", err)
	}
	poster.drain()
	if got := singerDialog.Peek(); got == nil || got.entryID != "entry-1" {
		t.Fatalf("assign singer dialog=%+v", got)
	}
	singerDialog.Set(nil)

	if err := tt.RightClick("Queue item First"); err != nil {
		t.Fatalf("reopen queue item context menu: %v", err)
	}
	if len(tt.Menu()) != 0 {
		if err := tt.ChooseMenuItem("Remove from Queue"); err != nil {
			t.Fatalf("choose Remove from Queue: %v", err)
		}
	} else if err := tt.Click("Remove from Queue"); err != nil {
		t.Fatalf("choose Remove from Queue: %v", err)
	}
	waitForCondition(t, poster, func() bool { return len(store.Queue.Peek()) == 0 })
	backendQueue, _ := audio.QueueCoordinator.Snapshot()
	if len(backendQueue) != 0 {
		t.Fatalf("backend queue after remove=%+v", backendQueue)
	}
}

func TestRemoveRotationSingerAdjustsIndexAndSyncsEngine(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	initial := model.RotationState{SingerNames: []string{"Aiko", "Ben", "Chen"}, CurrentIndex: 2, Mode: model.RotationRoundRobin, Active: true}
	store.Rotation.Set(initial)
	audio.SetRotationState(initial)
	waitForCondition(t, poster, func() bool {
		rotation := audio.Rotation()
		return len(rotation.SingerNames) == 3 && rotation.CurrentIndex == 2
	})
	removeRotationSinger(store, "Aiko")
	waitForCondition(t, poster, func() bool {
		rotation := audio.Rotation()
		return len(rotation.SingerNames) == 2 && rotation.CurrentIndex == 1
	})
	state := store.Rotation.Peek()
	if len(state.SingerNames) != 2 || state.SingerNames[0] != "Ben" || state.CurrentIndex != 1 {
		t.Fatalf("remove singer state = %+v", state)
	}
}

func TestToggleMuteRestoresPreviousVolume(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	setPlaying(store, "song-seek", 0, 10000)
	store.SetVolume(0.4)
	waitForCondition(t, poster, func() bool {
		snapshot, err := audio.Snapshot(context.Background())
		return err == nil && snapshot.Volume == 0.4
	})
	store.Playback.Set(model.PlaybackSnapshot{SongID: ptrString("song-seek"), Volume: 0.4})
	store.ToggleMute()
	waitForCondition(t, poster, func() bool {
		snapshot, err := audio.Snapshot(context.Background())
		return err == nil && snapshot.Volume == 0
	})
	store.Playback.Set(model.PlaybackSnapshot{SongID: ptrString("song-seek"), Volume: 0})
	store.ToggleMute()
	waitForCondition(t, poster, func() bool {
		snapshot, err := audio.Snapshot(context.Background())
		return err == nil && snapshot.Volume == 0.4
	})
}

func TestKeyTempoActions(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	setPitch(store, 3)
	waitForCondition(t, poster, func() bool { return store.PitchSemitones.Peek() == 3 })
	setTempo(store, 1.25)
	waitForCondition(t, poster, func() bool { return store.TempoRatio.Peek() == 1.25 })
	snapshot, err := audio.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PitchSemitones != 3 || snapshot.TempoRate != 1.25 {
		t.Fatalf("pitch/tempo snapshot=%+v", snapshot)
	}
}

func TestKeyTempoControlsWorkByKeyboard(t *testing.T) {
	store, poster, audio := newAudioStore(t)
	setPlaying(store, "song-seek", 0, 10000)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	if err := tt.Click("Key and tempo"); err != nil {
		t.Fatalf("open key/tempo controls: %v", err)
	}
	tt.Frame()
	if err := tt.Focus("Raise key"); err != nil {
		t.Fatalf("focus raise key: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	waitForCondition(t, poster, func() bool { return store.PitchSemitones.Peek() == 1 })
	tt.Frame()
	if err := tt.Focus("Increase tempo"); err != nil {
		t.Fatalf("focus increase tempo: %v", err)
	}
	if !tt.Focused("Increase tempo") {
		t.Fatal("increase tempo did not take the focus")
	}
	tt.Key(0, ui.KeyEnter)
	waitForCondition(t, poster, func() bool { return store.TempoRatio.Peek() > 1.04 })
	snapshot, err := audio.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PitchSemitones != 1 || snapshot.TempoRate < 1.04 || snapshot.TempoRate > 1.06 {
		t.Fatalf("keyboard pitch/tempo snapshot=%+v", snapshot)
	}
}

func showTooltip(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Hover(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
}

func TestStemMixerTooltipIsShortLabelWithReasonInDescription(t *testing.T) {
	store, _, _ := newAudioStore(t)
	setPlaying(store, "song-1", 0, 10000)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	reason := "Separate this song to adjust vocals and accompaniment"
	access, ok := tt.AccessByRole(ui.RoleButton, "Vocals & Accompaniment")
	if !ok || !access.Disabled {
		t.Fatalf("stem mixer should be disabled without stems: %+v", access)
	}
	if !strings.Contains(access.Description, reason) {
		t.Fatalf("stem mixer description = %q, want it to explain %q", access.Description, reason)
	}
	showTooltip(t, tt, "Vocals & Accompaniment")
	if _, ok := tt.AccessByRole(ui.RoleTooltip, ""); !ok {
		t.Fatal("stem mixer shows no tooltip")
	}
	if tt.HasExactText(reason) {
		t.Fatal("the reason belongs in the accessible description, not the tooltip")
	}
}

func TestPlaybackBarTooltipsShowShortcuts(t *testing.T) {
	store, _, _ := newAudioStore(t)
	setPlaying(store, "song-1", 0, 10000)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	for _, c := range []struct{ label, keys string }{
		{"Pause", ui.ShortcutText(0, ui.KeySpace)},
		{"Queue", ui.ShortcutText(0, ui.KeyQ)},
		{"Mute", ui.ShortcutText(0, ui.KeyM)},
	} {
		showTooltip(t, tt, c.label)
		if !tt.HasExactText(c.keys) {
			t.Errorf("%s tooltip lacks shortcut %q: %v", c.label, c.keys, tt.Texts())
		}
		if access, _ := tt.AccessByRole(ui.RoleButton, c.label); access.KeyShortcuts != c.keys {
			t.Errorf("%s tells assistive technology shortcut %q, want %q", c.label, access.KeyShortcuts, c.keys)
		}
		tt.MoveTo(ui.Point{})
		tt.Advance(time.Second)
	}
}

// iconOffset returns how far the centre of the ink drawn inside r sits from
// the centre of r, on a frame whose background shows at r's left edge.
func iconOffset(img *image.RGBA, r ui.Rect) (dx, dy float32) {
	bg := img.RGBAAt(int(r.X)+2, int(r.Y+r.H/2))
	far := func(c color.RGBA) bool {
		d := func(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }
		return d(c.R, bg.R)+d(c.G, bg.G)+d(c.B, bg.B) > 60
	}
	var ink image.Rectangle
	for y := int(r.Y) + 1; y < int(r.Y+r.H)-1; y++ {
		for x := int(r.X) + 1; x < int(r.X+r.W)-1; x++ {
			if far(img.RGBAAt(x, y)) {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return float32(ink.Min.X+ink.Max.X)/2 - (r.X + r.W/2), float32(ink.Min.Y+ink.Max.Y)/2 - (r.Y + r.H/2)
}

func TestPlaybackBarIconsAreCentredInTheirButtons(t *testing.T) {
	store, _, _ := newAudioStore(t)
	setPlaying(store, "song-1", 0, 10000)
	snapshot := store.Playback.Peek()
	snapshot.HasStems = true
	store.Playback.Set(snapshot)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	tt.Frame()
	for _, label := range []string{"Queue", "Key and tempo", "Vocals & Accompaniment", "Mute"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%s missing", label)
		}
		if dx, dy := iconOffset(tt.Image(), r); max(dx, -dx) > 1 || max(dy, -dy) > 1 {
			t.Errorf("%s icon is %.1f,%.1f off the centre of %+v", label, dx, dy, r)
		}
	}
}

func assertNoReactiveInvariantWarnings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned signal writes: %v", got)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("untracked signal reads: %v", got)
	}
}

func TestQueuePanelHasNoReactiveInvariantWarnings(t *testing.T) {
	store, _, _ := newAudioStore(t)
	store.QueueOpen.Set(true)
	store.Queue.Set([]model.QueueItem{{ID: "one", SongID: "song-1", Title: ptrString("First")}})
	tt := ui.NewTester(func() { QueuePanel(store) }, 360, 500)
	tt.Frame()
	assertNoReactiveInvariantWarnings(t, tt)
}

func TestLineTimedLyricsUseActiveHighlightWithoutWordSweep(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-line"
	setPlaying(store, songID, 1500, 10000)
	store.PlaybackPositionMS.Set(1500)
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 1000, Text: "line timed only"}}})
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	tt.Frame()
	if !tt.HasText("line timed only") {
		t.Fatalf("line-timed lyric missing: %v", tt.Texts())
	}
	// The reference React implementation only attaches karaoke-fill when word
	// tokens exist, so a line-timed line is a plain active-line highlight.
	if len(tt.OwnedWrites()) != 0 || len(tt.Untracked()) != 0 {
		t.Fatalf("reactive warnings while rendering line-timed lyrics: writes=%v reads=%v", tt.OwnedWrites(), tt.Untracked())
	}
}

func TestPlainLyricsPanelRendersAllLinesWithoutAudiencePaging(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-plain"
	setPlaying(store, songID, 0, 10000)
	lines := make([]model.LyricLine, 10)
	for i := range lines {
		lines[i] = model.LyricLine{Text: fmt.Sprintf("plain line %d", i)}
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: lines})
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	for i := range lines {
		if !tt.HasText(fmt.Sprintf("plain line %d", i)) {
			t.Fatalf("standard lyrics panel paged away plain line %d; texts=%v", i, tt.Texts())
		}
	}
	if tt.HasText("Next page") || tt.HasText("Previous page") {
		t.Fatalf("standard lyrics panel exposes audience paging controls")
	}
}

func TestRomanizationRowHiddenWhenItMatchesLatinLyrics(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-latin"
	setPlaying(store, songID, 1500, 10000)
	store.PlaybackPositionMS.Set(1500)
	roman := "  hello   world "
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 1000, Text: "Hello world", Roman: &roman}}})
	store.LyricsRomanization.Set(true)
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	count := 0
	for _, text := range tt.Texts() {
		if text == "Hello world" || text == roman {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("Latin lyric and identical romanization rendered %d rows; texts=%v", count, tt.Texts())
	}
}

func countExactText(tt *ui.Tester, want string) int {
	count := 0
	for _, text := range tt.Texts() {
		if text == want {
			count++
		}
	}
	return count
}

func TestRomanizationRowHiddenWhenOnlyQuotesAndPunctuationMatch(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-smart-quotes"
	setPlaying(store, songID, 1500, 10000)
	store.PlaybackPositionMS.Set(1500)
	roman := "don't stop"
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 1000, Text: "Don’t stop!", Roman: &roman}}})
	store.LyricsRomanization.Set(true)
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	if !tt.HasExactText("Don’t stop!") {
		t.Fatalf("lyric missing: %v", tt.Texts())
	}
	if tt.HasExactText(roman) {
		t.Fatalf("punctuation-only romanization duplicate rendered: %v", tt.Texts())
	}
}

func TestMixedLatinAndCJKWordRomansSuppressOnlyLatinEchoes(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-mixed-word-roman"
	setPlaying(store, songID, 1500, 10000)
	store.PlaybackPositionMS.Set(1500)
	roman := "I love ni hao"
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingWord, Lines: []model.LyricLine{{
		TimeMS: 1000,
		Text:   "I love 你好",
		Roman:  &roman,
		Words: []model.LyricWord{
			{TimeMS: 1000, EndMS: 2000, Text: "I"},
			{TimeMS: 2000, EndMS: 2500, Text: "love"},
			{TimeMS: 2500, EndMS: 3000, Text: "你好"},
		},
	}}})
	store.LyricsRomanization.Set(true)
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	store.PlaybackPositionMS.Set(2600)
	tt.Frame()
	if count := countExactText(tt, "I"); count != 1 {
		t.Fatalf("Latin word rendered %d times; texts=%v", count, tt.Texts())
	}
	if count := countExactText(tt, "love"); count != 1 {
		t.Fatalf("Latin word rendered %d times; texts=%v", count, tt.Texts())
	}
	if count := countExactText(tt, "ni hao"); count != 1 {
		t.Fatalf("CJK romanization rendered %d times; texts=%v", count, tt.Texts())
	}
}

func TestPlainLyricsRenderRomanization(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-plain-roman"
	setPlaying(store, songID, 0, 10000)
	roman := "nǐ hǎo"
	duplicate := "don't stop"
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: []model.LyricLine{
		{TimeMS: 0, Text: "你好", Roman: &roman},
		{TimeMS: 0, Text: "Don’t stop!", Roman: &duplicate},
	}})
	store.LyricsRomanization.Set(true)
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	if !tt.HasExactText("你好") || !tt.HasExactText(roman) {
		t.Fatalf("plain lyrics romanization missing: %v", tt.Texts())
	}
	if tt.HasExactText(duplicate) {
		t.Fatalf("duplicate plain lyrics romanization rendered: %v", tt.Texts())
	}
}

func TestAudiencePlainLyricsRenderRomanization(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-audience-plain-roman"
	setPlaying(store, songID, 0, 10000)
	roman := "nǐ hǎo"
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: []model.LyricLine{{TimeMS: 0, Text: "你好", Roman: &roman}}})
	store.LyricsRomanization.Set(true)
	tt := ui.NewTester(func() { lyricsPanel(store, true) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	if !tt.HasExactText("你好") || !tt.HasExactText(roman) {
		t.Fatalf("audience plain lyrics romanization missing: %v", tt.Texts())
	}
}

func TestAudiencePlainLyricsStorePageCount(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-audience-plain-pages"
	setPlaying(store, songID, 0, 10000)
	roman := "nǐ hǎo"
	lines := make([]model.LyricLine, 12)
	for i := range lines {
		lines[i] = model.LyricLine{Text: "你好", Roman: &roman}
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: lines})
	store.LyricsRomanization.Set(false)
	tt := ui.NewTester(func() { lyricsPanel(store, true) }, 800, 500)
	defer tt.Close()
	tt.Frame()
	without := store.PlainTextPage.Peek().PageCount
	store.LyricsRomanization.Set(true)
	tt.Frame()
	with := store.PlainTextPage.Peek().PageCount
	if without < 2 || with <= without {
		t.Fatalf("stored page count = %d without pronunciation and %d with it, want at least 2 and more with it", without, with)
	}
}

func TestNowPlayingReturnsToLyricsWithoutSelectingSong(t *testing.T) {
	store, _ := newStageTestStore(nil)
	setPlaying(store, "song-1", 0, 10000)
	store.CurrentSong.Set(testSong("song-1"))
	store.ActiveView.Set(appstate.ViewStreaming)
	store.SettingsOpen.Set(true)
	store.SelectedSongIDs.Set([]string{"song-other"})

	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	if err := tt.Click("Show lyrics"); err != nil {
		t.Fatalf("click now playing: %v", err)
	}
	if got := store.ActiveView.Peek(); got != appstate.ViewLibrary {
		t.Fatalf("active view = %v, want library lyrics stage", got)
	}
	if store.SettingsOpen.Peek() {
		t.Fatal("settings stayed open")
	}
	if got := store.SelectedSongIDs.Peek(); len(got) != 1 || got[0] != "song-other" {
		t.Fatalf("now playing changed library selection to %v", got)
	}
}

func TestNowPlayingOffersSeparateWhenSongHasNoStems(t *testing.T) {
	store, _, _ := newAudioStore(t)
	setPlaying(store, "song-1", 0, 10000)
	store.CurrentSong.Set(testSong("song-1"))
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	if err := tt.RightClick("Show lyrics"); err != nil {
		t.Fatalf("open now-playing menu: %v", err)
	}
	labels := tt.Menu()
	if len(labels) == 0 {
		labels = tt.Texts()
	}
	found := false
	for _, label := range labels {
		if label == "Separate Stems" {
			found = true
		}
	}
	if !found {
		t.Fatalf("now-playing menu missing Separate Stems: %#v", labels)
	}
}

func TestCenteredLyricsActiveLineUsesOpticalCenter(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-optical-center"
	setPlaying(store, songID, 0, 10000)
	store.PlaybackPositionMS.Set(0)
	store.LyricsAlign.Set(config.LyricsAlignmentCenter)
	lines := make([]model.LyricLine, 0, 5)
	for i, text := range []string{"optical line one", "optical line two", "optical line three", "optical line four", "optical line five"} {
		lines = append(lines, model.LyricLine{TimeMS: uint64(i * 1000), Text: text})
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: lines})
	tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 900)
	defer tt.Close()
	tt.SetReduceMotion(true)
	for range 5 {
		tt.Frame()
	}
	tt.Advance(time.Second)
	access, ok := tt.AccessNamed("optical line one")
	if !ok {
		t.Fatalf("first active lyric missing: %v", tt.Texts())
	}
	centerY := float32(access.Bounds.Y) + float32(access.Bounds.H)/2
	if centerY < 900*0.42 || centerY > 900*0.48 {
		t.Fatalf("first active lyric center y = %v, want optical-center band 378…432 in a 900px stage (bounds %+v)", centerY, access.Bounds)
	}

	store.PlaybackPositionMS.Set(2000)
	tt.Frame()
	tt.Advance(time.Second)
	access, ok = tt.AccessNamed("optical line three")
	if !ok {
		t.Fatalf("active lyric missing: %v", tt.Texts())
	}
	centerY = float32(access.Bounds.Y) + float32(access.Bounds.H)/2
	if centerY < 900*0.42 || centerY > 900*0.48 {
		t.Fatalf("active lyric center y = %v, want optical-center band 378…432 in a 900px stage (bounds %+v)", centerY, access.Bounds)
	}
	previous, previousOK := tt.AccessNamed("optical line two")
	next, nextOK := tt.AccessNamed("optical line four")
	if !previousOK || !nextOK {
		t.Fatalf("neighbor lyrics missing: previous %v next %v", previousOK, nextOK)
	}
	if float32(previous.Bounds.Y) >= float32(access.Bounds.Y) || float32(next.Bounds.Y) <= float32(access.Bounds.Y) {
		t.Fatalf("lyric order around active line is wrong: previous %+v active %+v next %+v", previous.Bounds, access.Bounds, next.Bounds)
	}

	store.PlaybackPositionMS.Set(3000)
	tt.Frame()
	tt.Advance(time.Second)
	access, ok = tt.AccessNamed("optical line four")
	if !ok {
		t.Fatalf("advanced active lyric missing: %v", tt.Texts())
	}
	centerY = float32(access.Bounds.Y) + float32(access.Bounds.H)/2
	if centerY < 900*0.42 || centerY > 900*0.48 {
		t.Fatalf("advanced active lyric center y = %v, want optical-center band 378…432 in a 900px stage (bounds %+v)", centerY, access.Bounds)
	}
}

func TestCenteredLyricsKeepActiveAnchoredWhenLineHeightsChange(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-height-change"
	setPlaying(store, songID, 0, 20000)
	store.PlaybackPositionMS.Set(6000)
	store.LyricsAlign.Set(config.LyricsAlignmentCenter)
	aboveRoman := "shàng miàn de gē cí"
	activeRoman := "huó dòng de gē cí"
	lines := make([]model.LyricLine, 0, 14)
	for i := range 14 {
		line := model.LyricLine{TimeMS: uint64(i * 1000), Text: "height line " + string(rune('a'+i)) + " with enough words to wrap when the panel narrows"}
		if i == 0 {
			line.Roman = &aboveRoman
		}
		if i == 6 {
			line.Roman = &activeRoman
		}
		lines = append(lines, line)
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: lines})
	store.LyricsRomanization.Set(false)
	tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 700)
	defer tt.Close()
	tt.SetReduceMotion(true)
	settle := func() {
		t.Helper()
		for range 4 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	centerY := func(name string) float32 {
		t.Helper()
		access, ok := tt.AccessNamed(name)
		if !ok {
			t.Fatalf("active lyric %q missing: %v", name, tt.Texts())
		}
		return float32(access.Bounds.Y) + float32(access.Bounds.H)/2
	}
	assertAnchored := func(name string) {
		t.Helper()
		if got := centerY(name); got < 700*0.42 || got > 700*0.48 {
			t.Fatalf("%s center y = %v, want optical-center band 294…336", name, got)
		}
	}
	activeName := "height line g with enough words to wrap when the panel narrows"
	nextName := "height line h with enough words to wrap when the panel narrows"
	settle()
	assertAnchored(activeName)
	activeBefore, _ := tt.AccessNamed(activeName)
	nextBefore, _ := tt.AccessNamed(nextName)

	// Romanization can arrive after the first render: one line above the active
	// line and the active line itself grow without any lyric being added.
	store.LyricsRomanization.Set(true)
	settle()
	assertAnchored(activeName)
	activeAfter, _ := tt.AccessNamed(activeName)
	nextAfter, _ := tt.AccessNamed(nextName)
	beforeGap := float32(nextBefore.Bounds.Y) - float32(activeBefore.Bounds.Y)
	afterGap := float32(nextAfter.Bounds.Y) - float32(activeAfter.Bounds.Y)
	if afterGap <= beforeGap {
		t.Fatalf("next line did not move down when the active line grew: before gap %v, after gap %v", beforeGap, afterGap)
	}

	store.LyricsFontSize.Set(40)
	settle()
	assertAnchored(activeName)

	tt.Resize(520, 700)
	settle()
	assertAnchored(activeName)
}

func TestAudienceLyricsAlwaysUseCenteredFocusStage(t *testing.T) {
	if got := lyricTextAlign(config.LyricsAlignmentLeft, true); got != style.Center {
		t.Fatalf("audience lyrics alignment = %v, want center", got)
	}
	if got := lyricTextAlign(config.LyricsAlignmentLeft, false); got != style.Start {
		t.Fatalf("main lyrics alignment = %v, want start", got)
	}
}

func TestAudienceLyricsColumnCentersWithinWideStage(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-audience-center"
	setPlaying(store, songID, 0, 10000)
	store.LyricsAlign.Set(config.LyricsAlignmentLeft)
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 0, Text: "audience centered lyric"}}})
	tt := ui.NewTester(func() { AudiencePlaybackStage(store, nil) }, 1000, 600)
	tt.Frame()
	access, ok := tt.AccessNamed("audience centered lyric")
	if !ok {
		t.Fatalf("audience lyric missing: %v", tt.Texts())
	}
	if access.Bounds.X < 100 {
		t.Fatalf("audience lyric column is not centered in the stage: %+v", access.Bounds)
	}
}

func timedLyricsStage(t *testing.T, align config.LyricsAlignment, texts []string, positionMS uint64) (*appstate.Store, *ui.Tester, func()) {
	t.Helper()
	store, _ := newStageTestStore(nil)
	songID := "song-timed-stage"
	setPlaying(store, songID, positionMS, 120000)
	store.PlaybackPositionMS.Set(positionMS)
	store.LyricsAlign.Set(align)
	lines := make([]model.LyricLine, 0, len(texts))
	for i, text := range texts {
		lines = append(lines, model.LyricLine{TimeMS: uint64(i * 1000), Text: text})
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: lines})
	tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 700)
	tt.SetReduceMotion(true)
	settle := func() {
		for range 4 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()
	return store, tt, settle
}

func numberedLyrics(n int) []string {
	texts := make([]string, n)
	for i := range texts {
		texts[i] = fmt.Sprintf("numbered lyric %02d", i)
	}
	return texts
}

func accessBounds(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	access, ok := tt.AccessNamed(name)
	if !ok {
		t.Fatalf("lyric %q missing: %v", name, tt.Texts())
	}
	return ui.Rect{X: float32(access.Bounds.X), Y: float32(access.Bounds.Y), W: float32(access.Bounds.W), H: float32(access.Bounds.H)}
}

func visualBounds(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("lyric %q missing: %v", name, tt.Texts())
	}
	return r
}

func TestLyricsUserScrollHoldsUntilFollowInBothAlignments(t *testing.T) {
	for _, align := range []config.LyricsAlignment{config.LyricsAlignmentCenter, config.LyricsAlignmentLeft} {
		t.Run(string(align), func(t *testing.T) {
			store, tt, settle := timedLyricsStage(t, align, numberedLyrics(30), 5000)
			defer tt.Close()
			tt.Scroll(ui.Point{X: 500, Y: 350}, 0, 250)
			settle()
			left := accessBounds(t, tt, "numbered lyric 05").Y

			// A layout change (the stage resizing) and position ticks must not
			// take the view back while the singer browses.
			tt.Resize(1000, 690)
			settle()
			store.PlaybackPositionMS.Set(6000)
			settle()
			store.PlaybackPositionMS.Set(6100)
			settle()
			if got := accessBounds(t, tt, "numbered lyric 05").Y; math.Abs(float64(got-left)) > 6 {
				t.Fatalf("view moved from %v to %v after the user scrolled", left, got)
			}

			if err := tt.Click("Follow playing lyric"); err != nil {
				t.Fatal(err)
			}
			settle()
			active := accessBounds(t, tt, "numbered lyric 06")
			if center := active.Y + active.H/2; center < 690*0.42 || center > 690*0.48 {
				t.Fatalf("follow did not bring the active line back to the optical centre: %v", center)
			}
		})
	}
}

func TestPlainLyricsScrollResetsForNextSong(t *testing.T) {
	plainDoc := func(songID, prefix string) *model.LyricsDocument {
		lines := make([]model.LyricLine, 40)
		for i := range lines {
			lines[i] = model.LyricLine{Text: fmt.Sprintf("%s %02d", prefix, i)}
		}
		return &model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: lines}
	}
	store, _ := newStageTestStore(nil)
	setPlaying(store, "song-plain-one", 0, 10000)
	store.Lyrics.Set(plainDoc("song-plain-one", "first plain"))
	tt := ui.NewTester(func() { LyricsPanel(store) }, 800, 500)
	defer tt.Close()
	tt.SetReduceMotion(true)
	settle := func() {
		for range 4 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()
	startY := accessBounds(t, tt, "first plain 00").Y
	tt.Scroll(ui.Point{X: 400, Y: 250}, 0, 400)
	settle()
	scrolledY := accessBounds(t, tt, "first plain 00").Y
	if startY-scrolledY < 100 {
		t.Fatalf("plain lyrics did not scroll down: start y %v, scrolled y %v", startY, scrolledY)
	}

	setPlaying(store, "song-plain-two", 0, 10000)
	store.Lyrics.Set(plainDoc("song-plain-two", "second plain"))
	settle()
	if got := accessBounds(t, tt, "second plain 00").Y; math.Abs(float64(got-startY)) > 1 {
		t.Fatalf("next plain lyric kept the old scroll position: first line y %v, want %v", got, startY)
	}
}

func TestLyricsFollowResetsForNextSong(t *testing.T) {
	texts := numberedLyrics(30)
	store, tt, settle := timedLyricsStage(t, config.LyricsAlignmentCenter, texts, 5000)
	defer tt.Close()
	tt.Scroll(ui.Point{X: 500, Y: 350}, 0, 250)
	settle()

	lines := make([]model.LyricLine, 0, len(texts))
	for i, text := range texts {
		lines = append(lines, model.LyricLine{TimeMS: uint64(i * 1000), Text: text})
	}
	setPlaying(store, "song-next", 6000, 120000)
	store.PlaybackPositionMS.Set(6000)
	store.Lyrics.Set(&model.LyricsDocument{SongID: "song-next", Timing: model.LyricsTimingLine, Lines: lines})
	settle()

	active := accessBounds(t, tt, "numbered lyric 06")
	if center := active.Y + active.H/2; center < 700*0.42 || center > 700*0.48 {
		t.Fatalf("next song did not start by following its active line: centre %v in %+v", center, active)
	}
}

func TestLyricsAlignmentSwitchKeepsEveryLineHeight(t *testing.T) {
	texts := append(numberedLyrics(8), "a much longer lyric line that has to wrap onto a second row in this narrow column of the stage", "", "numbered lyric after")
	store, tt, settle := timedLyricsStage(t, config.LyricsAlignmentCenter, texts, 6000)
	defer tt.Close()
	tt.SetReduceMotion(false)
	names := []string{"numbered lyric 03", "numbered lyric 06", "numbered lyric 07", texts[8], "numbered lyric after"}
	before := make([]ui.Rect, len(names))
	for i, name := range names {
		before[i] = visualBounds(t, tt, name)
	}
	store.ToggleLyricsAlignment()
	tt.Frame()
	tt.Advance(lyricAlignGlideTime / 2)
	mid := visualBounds(t, tt, names[1])
	settle()
	for i, name := range names {
		after := visualBounds(t, tt, name)
		// Inactive lines are posed smaller around their centre in centred mode.
		if math.Abs(float64(after.Y+after.H/2-before[i].Y-before[i].H/2)) > 0.01 {
			t.Fatalf("%q moved vertically on the alignment switch: %+v -> %+v", name, before[i], after)
		}
	}
	if !tt.Checked("Switch to centered lyrics") {
		t.Fatal("alignment toggle does not show left alignment as on")
	}
	after := visualBounds(t, tt, names[1])
	if !(after.X < mid.X && mid.X < before[1].X) {
		t.Fatalf("active line does not glide sideways: x %v -> %v -> %v", before[1].X, mid.X, after.X)
	}
}

func TestBlankLyricLineKeepsOnlyItsPadding(t *testing.T) {
	_, tt, _ := timedLyricsStage(t, config.LyricsAlignmentCenter, []string{"first lyric", "second lyric", "", "third lyric"}, 0)
	defer tt.Close()
	centerY := func(name string) float32 { r := accessBounds(t, tt, name); return r.Y + r.H/2 }
	pitch := centerY("second lyric") - centerY("first lyric")
	overBlank := centerY("third lyric") - centerY("second lyric")
	// v0.23.1: a blank line is a box of 0.42em padding above and below,
	// 16 px from its neighbours (32 px type at the default size).
	if want := float32(2*0.42*32 + 16); math.Abs(float64(overBlank-pitch-want)) > 0.5 {
		t.Fatalf("blank line adds %v, want %v", overBlank-pitch, want)
	}
}

func cropPixels(img *image.RGBA, r ui.Rect) []byte {
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(r.X))))
	y0 := max(b.Min.Y, int(math.Floor(float64(r.Y))))
	x1 := min(b.Max.X, int(math.Ceil(float64(r.X+r.W))))
	y1 := min(b.Max.Y, int(math.Ceil(float64(r.Y+r.H))))
	if x1 <= x0 || y1 <= y0 {
		return nil
	}
	out := make([]byte, 0, (x1-x0)*(y1-y0)*4)
	for y := y0; y < y1; y++ {
		off := img.PixOffset(x0, y)
		out = append(out, img.Pix[off:off+(x1-x0)*4]...)
	}
	return out
}

func TestLyricsTransitionsKeepScrollMountedAndUpdateInPlace(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-mounted-transitions"
	setPlaying(store, songID, 0, 30000)
	store.PlaybackPositionMS.Set(0)
	store.LyricsAlign.Set(config.LyricsAlignmentCenter)
	store.LyricsBlur.Set(true)
	store.LyricsRomanization.Set(false)

	lines := []model.LyricLine{
		{
			TimeMS: 1000,
			Text:   "first swept lyric",
			Words: []model.LyricWord{
				{TimeMS: 1000, EndMS: 1300, Text: "first"},
				{TimeMS: 1300, EndMS: 1650, Text: "swept"},
				{TimeMS: 1650, EndMS: 2000, Text: "lyric"},
			},
		},
		{
			TimeMS: 2000,
			Text:   "second backed lyric",
			Words: []model.LyricWord{
				{TimeMS: 2000, EndMS: 2300, Text: "second"},
				{TimeMS: 2300, EndMS: 2650, Text: "backed"},
				{TimeMS: 2650, EndMS: 3000, Text: "lyric"},
			},
			BgWords: []model.LyricWord{
				{TimeMS: 2100, EndMS: 2400, Text: "echo"},
				{TimeMS: 2400, EndMS: 2800, Text: "backing"},
			},
		},
		{TimeMS: 3000, Text: "third plain timed lyric"},
		{TimeMS: 4000, Text: "fourth plain timed lyric"},
		{TimeMS: 5000, Text: "fifth plain timed lyric"},
		{TimeMS: 6000, Text: "sixth plain timed lyric"},
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingWord, Lines: lines})

	tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 700)
	defer tt.Close()
	tt.SetReduceMotion(true)
	settle := func() {
		t.Helper()
		for range 4 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()

	// Before first timed line (active == -1): no background words mounted and line 0 is inactive (scaled 0.97).
	if tt.HasExactText("echo backing") {
		t.Fatal("background words mounted before any line is active")
	}
	line0FutureWidth := visualBounds(t, tt, "first swept lyric").W

	// Transition -1 -> 0: scroll container and line widgets stay mounted (0 new nodes).
	madeBefore := tt.Stats().Made
	store.PlaybackPositionMS.Set(1050)
	settle()
	if got := tt.Stats().Made; got != madeBefore {
		t.Fatalf("line transition -1 -> 0 rebuilt widgets: made %d -> %d", madeBefore, got)
	}
	line0Active := visualBounds(t, tt, "first swept lyric")
	if line0Active.W <= line0FutureWidth*1.01 {
		t.Fatalf("active line did not scale up from inactive 0.97: future width %v, active width %v", line0FutureWidth, line0Active.W)
	}
	if center := line0Active.Y + line0Active.H/2; center < 700*0.42 || center > 700*0.48 {
		t.Fatalf("line 0 active center y = %v, want optical-center band 294…336", center)
	}

	// Word sweep updates line 0 pixels in place without creating nodes.
	sweepStartPixels := cropPixels(tt.Image(), line0Active)
	store.PlaybackPositionMS.Set(1950)
	tt.Frame()
	if got := tt.Stats().Made; got != madeBefore {
		t.Fatalf("word sweep tick created nodes: made %d -> %d", madeBefore, got)
	}
	sweepEndPixels := cropPixels(tt.Image(), line0Active)
	if string(sweepStartPixels) == string(sweepEndPixels) {
		t.Fatal("active word-timed line did not update pixels during karaoke word sweep")
	}

	// Transition 0 -> 1 (line 1 has BgWords): only the single BgWords text node mounts.
	madeBeforeBg := tt.Stats().Made
	layersBefore := tt.Stats().Layers
	store.PlaybackPositionMS.Set(2050)
	settle()
	if !tt.HasExactText("echo backing") {
		t.Fatal("background words did not mount when line 1 became active")
	}
	if delta := tt.Stats().Made - madeBeforeBg; delta > 2 {
		t.Fatalf("line transition 0 -> 1 rebuilt scroll/lines instead of only mounting BgWords: made delta %d", delta)
	}
	if tt.Stats().Layers <= layersBefore {
		t.Fatalf("expected blur layers to update on active line transition: layers %d -> %d", layersBefore, tt.Stats().Layers)
	}
	line0Past := visualBounds(t, tt, "first swept lyric")
	if line0Past.W >= line0Active.W*0.99 {
		t.Fatalf("past line 0 did not scale back down: active width %v, past width %v", line0Active.W, line0Past.W)
	}
	line1Active := visualBounds(t, tt, "second backed lyric")
	if center := line1Active.Y + line1Active.H/2; center < 700*0.42 || center > 700*0.48 {
		t.Fatalf("line 1 active center y = %v, want optical-center band 294…336", center)
	}

	// Advancing playback within line 1 updates line 1's sweep, while past line 0 stays static (DrawOver cleared).
	line0PastBefore := cropPixels(tt.Image(), line0Past)
	line1Before := cropPixels(tt.Image(), line1Active)
	store.PlaybackPositionMS.Set(2950)
	tt.Frame()
	line0PastAfter := cropPixels(tt.Image(), line0Past)
	line1After := cropPixels(tt.Image(), line1Active)
	if string(line0PastBefore) != string(line0PastAfter) {
		t.Fatal("past line 0 repainted during line 1 playback (stale DrawOver or repaint subscription)")
	}
	if string(line1Before) == string(line1After) {
		t.Fatal("active line 1 did not update pixels during karaoke word sweep")
	}

	// Transition 1 -> 2: BgWords unmount and zero new nodes are created.
	madeBefore2 := tt.Stats().Made
	store.PlaybackPositionMS.Set(3100)
	settle()
	if tt.HasExactText("echo backing") {
		t.Fatal("background words stayed mounted after line 1 left active state")
	}
	if got := tt.Stats().Made; got != madeBefore2 {
		t.Fatalf("line transition 1 -> 2 created nodes: made %d -> %d", madeBefore2, got)
	}
	line2Active := accessBounds(t, tt, "third plain timed lyric")
	if center := line2Active.Y + line2Active.H/2; center < 700*0.42 || center > 700*0.48 {
		t.Fatalf("line 2 active center y = %v, want optical-center band 294…336", center)
	}

	// User scroll holds until "Follow playing lyric" is clicked, and follow preserves the scroll container.
	tt.Scroll(ui.Point{X: 500, Y: 350}, 0, 220)
	settle()
	scrolledY := accessBounds(t, tt, "third plain timed lyric").Y
	store.PlaybackPositionMS.Set(4100)
	settle()
	if got := accessBounds(t, tt, "third plain timed lyric").Y; math.Abs(float64(got-scrolledY)) > 6 {
		t.Fatalf("view moved from %v to %v while user scroll was held", scrolledY, got)
	}
	madeBeforeFollow := tt.Stats().Made
	if err := tt.Click("Follow playing lyric"); err != nil {
		t.Fatalf("click follow playing lyric: %v", err)
	}
	settle()
	if got := tt.Stats().Made; got != madeBeforeFollow {
		t.Fatalf("follow action rebuilt scroll container: made %d -> %d", madeBeforeFollow, got)
	}
	line3Active := accessBounds(t, tt, "fourth plain timed lyric")
	if center := line3Active.Y + line3Active.H/2; center < 700*0.42 || center > 700*0.48 {
		t.Fatalf("follow did not restore line 3 to optical center: %v", center)
	}

	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected owned writes: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected static effects: %v", got)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected untracked reads: %v", got)
	}
}

func TestLyricsWordRomanTransitionsKeepScrollMounted(t *testing.T) {
	store, _ := newStageTestStore(nil)
	songID := "song-word-roman-mounted"
	setPlaying(store, songID, 0, 20000)
	store.PlaybackPositionMS.Set(1050)
	store.LyricsAlign.Set(config.LyricsAlignmentCenter)
	store.LyricsRomanization.Set(true)
	store.LyricsBlur.Set(true)

	r1, r2, r3, r4 := "nait", "sawng", "lait", "vois"
	lines := []model.LyricLine{
		{
			TimeMS: 1000,
			Text:   "night song",
			Words: []model.LyricWord{
				{TimeMS: 1000, EndMS: 1500, Text: "night", Roman: &r1},
				{TimeMS: 1500, EndMS: 2000, Text: "song", Roman: &r2},
			},
		},
		{
			TimeMS: 2000,
			Text:   "light voice",
			Words: []model.LyricWord{
				{TimeMS: 2000, EndMS: 2500, Text: "light", Roman: &r3},
				{TimeMS: 2500, EndMS: 3000, Text: "voice", Roman: &r4},
			},
		},
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingWord, Lines: lines})

	tt := ui.NewTester(func() { LyricsPanel(store) }, 1000, 700)
	defer tt.Close()
	tt.SetReduceMotion(true)
	settle := func() {
		t.Helper()
		for range 4 {
			tt.Frame()
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()

	madeBefore := tt.Stats().Made
	word0Bounds := visualBounds(t, tt, "night")
	roman0Bounds := visualBounds(t, tt, "nait")
	word0Start := cropPixels(tt.Image(), word0Bounds)
	roman0Start := cropPixels(tt.Image(), roman0Bounds)

	store.PlaybackPositionMS.Set(1950)
	tt.Frame()
	if got := tt.Stats().Made; got != madeBefore {
		t.Fatalf("word-roman sweep tick created nodes: made %d -> %d", madeBefore, got)
	}
	if string(word0Start) == string(cropPixels(tt.Image(), word0Bounds)) {
		t.Fatal("active word-roman glyph did not update during karaoke sweep")
	}
	if string(roman0Start) == string(cropPixels(tt.Image(), roman0Bounds)) {
		t.Fatal("active word-roman pronunciation did not update during karaoke sweep")
	}

	// Transition line 0 -> line 1: zero nodes created, line 0 stops sweeping, line 1 sweeps.
	store.PlaybackPositionMS.Set(2050)
	settle()
	if got := tt.Stats().Made; got != madeBefore {
		t.Fatalf("word-roman line transition rebuilt widgets: made %d -> %d", madeBefore, got)
	}
	word0PastBounds := visualBounds(t, tt, "night")
	roman0PastBounds := visualBounds(t, tt, "nait")
	word1ActiveBounds := visualBounds(t, tt, "light")
	roman1ActiveBounds := visualBounds(t, tt, "lait")
	word0PastBefore := cropPixels(tt.Image(), word0PastBounds)
	roman0PastBefore := cropPixels(tt.Image(), roman0PastBounds)
	word1Before := cropPixels(tt.Image(), word1ActiveBounds)
	roman1Before := cropPixels(tt.Image(), roman1ActiveBounds)

	store.PlaybackPositionMS.Set(2950)
	tt.Frame()
	if string(word0PastBefore) != string(cropPixels(tt.Image(), word0PastBounds)) {
		t.Fatal("past word-roman line repainted during next line playback (stale DrawOver)")
	}
	if string(roman0PastBefore) != string(cropPixels(tt.Image(), roman0PastBounds)) {
		t.Fatal("past word-roman pronunciation repainted during next line playback (stale DrawOver)")
	}
	if string(word1Before) == string(cropPixels(tt.Image(), word1ActiveBounds)) {
		t.Fatal("newly active word-roman line did not update during karaoke sweep")
	}
	if string(roman1Before) == string(cropPixels(tt.Image(), roman1ActiveBounds)) {
		t.Fatal("newly active word-roman pronunciation did not update during karaoke sweep")
	}

	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected owned writes: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected static effects: %v", got)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected untracked reads: %v", got)
	}
}

func openStemMixer(t *testing.T, mode model.StemMode, levels model.StemLevels) (*appstate.Store, *queuedPoster, *ui.Tester) {
	t.Helper()
	store, poster := newStageTestStore(nil)
	setPlaying(store, "song-stems", 0, 10000)
	snapshot := store.Playback.Peek()
	snapshot.HasStems = true
	snapshot.StemMode = &mode
	store.Playback.Set(snapshot)
	store.StemLevels.Set(levels)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Spacer()
			PlaybackBar(store)
		})
	}, 1100, 480)
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatalf("open stem mixer: %v", err)
	}
	tt.Frame()
	return store, poster, tt
}

func TestStemMixerClosesWhenStemsBecomeUnavailable(t *testing.T) {
	store, _, tt := openStemMixer(t, model.StemModeTwo, model.DefaultStemLevels())
	defer tt.Close()
	snapshot := store.Playback.Peek()
	snapshot.HasStems = false
	store.Playback.Set(snapshot)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleSlider, "Accompaniment"); ok {
		t.Fatal("stem mixer stayed open after stems became unavailable")
	}
}

func TestStemMixerMutesAccompanimentInTwoStemMode(t *testing.T) {
	store, poster, tt := openStemMixer(t, model.StemModeTwo, model.StemLevels{Vocals: 1, Accompaniment: 0.8, Drums: 1, Bass: 1, Other: 1})
	defer tt.Close()
	if err := tt.Click("Mute Accompaniment"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment == 0 })
	if got := store.StemLevels.Peek().Accompaniment; got != 0 {
		t.Fatalf("accompaniment after mute = %v, want 0", got)
	}
	tt.Frame()
	if err := tt.Click("Unmute Accompaniment"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment > 0 })
	if got := store.StemLevels.Peek().Accompaniment; got != 0.8 {
		t.Fatalf("accompaniment after unmute = %v, want 0.8", got)
	}
	vocals, ok1 := tt.AccessByRole(ui.RoleSlider, "Vocals")
	accompaniment, ok2 := tt.AccessByRole(ui.RoleSlider, "Accompaniment")
	if !ok1 || !ok2 || vocals.Bounds.X != accompaniment.Bounds.X || vocals.Bounds.W != accompaniment.Bounds.W {
		t.Fatalf("stem sliders are not aligned: vocals %+v accompaniment %+v", vocals.Bounds, accompaniment.Bounds)
	}
}

func TestStemMixerUnmuteRestoresLevelAfterReopen(t *testing.T) {
	store, poster, tt := openStemMixer(t, model.StemModeTwo, model.StemLevels{Vocals: 1, Accompaniment: 0.3, Drums: 1, Bass: 1, Other: 1})
	defer tt.Close()
	if err := tt.Click("Mute Accompaniment"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment == 0 })
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatalf("close stem mixer: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatalf("reopen stem mixer: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Unmute Accompaniment"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment > 0 })
	if got := store.StemLevels.Peek().Accompaniment; got != 0.3 {
		t.Fatalf("accompaniment after reopen and unmute = %v, want 0.3", got)
	}
}

func TestStemMixerSliderEditSupersedesMuteSnapshot(t *testing.T) {
	store, poster, tt := openStemMixer(t, model.StemModeTwo, model.StemLevels{Vocals: 1, Accompaniment: 0.3, Drums: 1, Bass: 1, Other: 1})
	defer tt.Close()
	if err := tt.Click("Mute Accompaniment"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment == 0 })
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatalf("close stem mixer: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatalf("reopen stem mixer: %v", err)
	}
	tt.Frame()
	access, ok := tt.AccessByRole(ui.RoleSlider, "Accompaniment")
	if !ok {
		t.Fatal("accompaniment slider missing")
	}
	x, y, w := float32(access.Bounds.X), float32(access.Bounds.Y), float32(access.Bounds.W)
	tt.ClickAt(ui.Point{X: x + w - 1, Y: y + 10})
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment > 0.5 })
	tt.ClickAt(ui.Point{X: x + 1, Y: y + 10})
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment == 0 })
	if err := tt.Click("Unmute Accompaniment"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Accompaniment > 0 })
	if got := store.StemLevels.Peek().Accompaniment; got != 1 {
		t.Fatalf("unmute after manual slider edits = %v, want the 1 fallback", got)
	}
}

func newStemMixerRowTest(t *testing.T, levels model.StemLevels) (*appstate.Store, *queuedPoster, *ui.Tester, map[string]model.StemLevels) {
	t.Helper()
	store, poster := newStageTestStore(nil)
	mode := model.StemModeFour
	snapshot := store.Playback.Peek()
	snapshot.StemMode = &mode
	store.Playback.Set(snapshot)
	store.StemLevels.Set(levels)
	unmutedStems := map[string]model.StemLevels{}
	theme := uikit.ThemeForMode(false)
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			stemChannelRow(store, theme, accompanimentStem(store), unmutedStems)
			stemChannelRow(store, theme, singleStem("stems.drums", lucideDrum, func(l *model.StemLevels) *float32 { return &l.Drums }), unmutedStems)
		})
	}, 400, 100)
	return store, poster, tt, unmutedStems
}

func clickStemSliderRight(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	access, ok := tt.AccessByRole(ui.RoleSlider, label)
	if !ok {
		t.Fatalf("%s slider missing", label)
	}
	x, y, w := float32(access.Bounds.X), float32(access.Bounds.Y), float32(access.Bounds.W)
	tt.ClickAt(ui.Point{X: x + w - 1, Y: y + 10})
}

func TestStemMixerSliderEditSupersedesOverlappingMuteSnapshots(t *testing.T) {
	t.Run("drums edit supersedes accompaniment", func(t *testing.T) {
		store, poster, tt, unmutedStems := newStemMixerRowTest(t, model.StemLevels{Vocals: 1, Accompaniment: 1, Drums: 0.7, Bass: 0.6, Other: 0.5})
		defer tt.Close()
		if err := tt.Click("Mute Accompaniment"); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums == 0 })
		key := accompanimentStem(store).muteKey(store)
		if _, ok := unmutedStems[key]; !ok {
			t.Fatal("muting accompaniment did not save a snapshot")
		}
		tt.Frame()
		clickStemSliderRight(t, tt, "Drums")
		waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums > 0.5 })
		if _, ok := unmutedStems[key]; ok {
			t.Fatal("editing drums left the overlapping accompaniment snapshot in place")
		}
	})

	t.Run("accompaniment edit supersedes drums", func(t *testing.T) {
		store, poster, tt, unmutedStems := newStemMixerRowTest(t, model.StemLevels{Vocals: 1, Accompaniment: 1, Drums: 0.7})
		defer tt.Close()
		if err := tt.Click("Mute Drums"); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums == 0 })
		if _, ok := unmutedStems["stems.drums"]; !ok {
			t.Fatal("muting drums did not save a snapshot")
		}
		tt.Frame()
		clickStemSliderRight(t, tt, "Accompaniment")
		waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums > 0.5 })
		if _, ok := unmutedStems["stems.drums"]; ok {
			t.Fatal("editing accompaniment left the overlapping drums snapshot in place")
		}
	})
}

func TestStemMixerAccompanimentEditKeepsUntouchedMuteSnapshot(t *testing.T) {
	store, poster, tt, unmutedStems := newStemMixerRowTest(t, model.StemLevels{Vocals: 1, Accompaniment: 1, Drums: 0.3, Bass: 0.6, Other: 0.5})
	defer tt.Close()
	if err := tt.Click("Mute Drums"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums == 0 })
	if _, ok := unmutedStems["stems.drums"]; !ok {
		t.Fatal("muting drums did not save a snapshot")
	}
	tt.Frame()
	clickStemSliderRight(t, tt, "Accompaniment")
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Bass > 0.9 })
	if err := tt.Click("Unmute Drums"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums > 0 })
	if got := store.StemLevels.Peek().Drums; got != 0.3 {
		t.Fatalf("unmute after untouched accompaniment edit = %v, want the saved 0.3", got)
	}
}

func TestAccompanimentChannelRestoresTheFourStemMix(t *testing.T) {
	store := appstate.NewStore(nil, func(fn func()) { fn() }, func() bool { return true })
	mode := model.StemModeFour
	snapshot := store.Playback.Peek()
	snapshot.StemMode = &mode
	store.Playback.Set(snapshot)
	ch := accompanimentStem(store)
	mix := model.StemLevels{Vocals: 1, Accompaniment: 1, Drums: 0.9, Bass: 0.5, Other: 0.3}
	levels := mix
	ch.write(&levels, 0)
	if levels.Drums != 0 || levels.Bass != 0 || levels.Other != 0 || ch.read(levels) != 0 {
		t.Fatalf("muting accompaniment left %+v", levels)
	}
	ch.restore(&levels, mix)
	if levels != mix {
		t.Fatalf("unmute gave %+v, want the mix back %+v", levels, mix)
	}
}

func TestAccompanimentRestoreLeavesOtherStemModeFieldsAlone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   model.StemMode
		levels model.StemLevels
	}{
		{name: "two stem", mode: model.StemModeTwo, levels: model.StemLevels{Accompaniment: 0, Drums: 0.7, Bass: 0.6, Other: 0.5}},
		{name: "four stem", mode: model.StemModeFour, levels: model.StemLevels{Accompaniment: 0.4, Drums: 0, Bass: 0, Other: 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := appstate.NewStore(nil, func(fn func()) { fn() }, func() bool { return true })
			snapshot := store.Playback.Peek()
			snapshot.StemMode = &tc.mode
			store.Playback.Set(snapshot)
			levels := tc.levels
			accompanimentStem(store).restore(&levels, model.StemLevels{})
			if levels != tc.levels {
				t.Fatalf("restore touched fields outside the current stem mode: %+v -> %+v", tc.levels, levels)
			}
		})
	}
}

// The lyrics stage lives on from no song to a song and across songs, so
// its backdrop and lyrics can fade; a YouTube video starts it over.
func TestLyricsStageOutlivesSongChanges(t *testing.T) {
	store, _ := newStageTestStore(&app.Services{})
	idle := currentStageKey(store)
	setPlaying(store, "song-1", 0, 10000)
	first := currentStageKey(store)
	setPlaying(store, "song-2", 0, 10000)
	if second := currentStageKey(store); idle != first || first != second {
		t.Fatalf("stage keys %+v → %+v → %+v rebuild the lyrics stage", idle, first, second)
	}
	setPlaying(store, "yt:a", 0, 10000)
	a := currentStageKey(store)
	setPlaying(store, "yt:b", 0, 10000)
	if a == currentStageKey(store) {
		t.Fatal("a new YouTube video should start the stage over")
	}
}

func TestSingerTurnsLabelOnlyChangesBetweenSingers(t *testing.T) {
	a, b := &model.LyricAgent{ID: "v1"}, &model.LyricAgent{ID: "v2"}
	lines := func(agents ...*model.LyricAgent) []model.LyricLine {
		out := make([]model.LyricLine, len(agents))
		for i, agent := range agents {
			out[i].Agent = agent
		}
		return out
	}
	if got := singerTurns(lines(a, a, a)); slices.Contains(got, true) {
		t.Fatalf("one singer needs no labels: %v", got)
	}
	if got, want := singerTurns(lines(a, a, nil, a, b, b, a)), []bool{true, false, false, false, true, false, true}; !slices.Equal(got, want) {
		t.Fatalf("turns = %v, want %v", got, want)
	}
}
