package stage

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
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

func newStageTestStore(services *contracts.RuntimeServices) (*uistate.AppStore, *queuedPoster) {
	poster := &queuedPoster{}
	if services == nil {
		services = &contracts.RuntimeServices{}
	}
	return uistate.NewAppStore(services, poster.post), poster
}

type stageAudioStub struct {
	mu       sync.Mutex
	snapshot model.PlaybackSnapshot
	peaks    model.PeakLevels
	waveform model.WaveformData
	queue    []model.QueueItem

	seekCalls    []uint64
	stemCalls    []model.StemLevels
	pitchCalls   []int8
	tempoCalls   []float32
	volumeCalls  []float32
	reorderCalls [][2]any
	removeCalls  []string
	clearCalls   int
	nextCalls    int
	prevCalls    int
}

func (a *stageAudioStub) Snapshot(context.Context) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snapshot, nil
}
func (a *stageAudioStub) Load(_ context.Context, songID string, startMS uint64, autoplay bool) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.SongID = &songID
	a.snapshot.PositionMS = startMS
	a.snapshot.IsPlaying = autoplay
	return a.snapshot, nil
}
func (a *stageAudioStub) Play(context.Context) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.IsPlaying = true
	a.snapshot.State = model.PlaybackPlaying
	return a.snapshot, nil
}
func (a *stageAudioStub) Pause(context.Context) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.IsPlaying = false
	return a.snapshot, nil
}
func (a *stageAudioStub) Stop(context.Context) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.IsPlaying = false
	a.snapshot.State = model.PlaybackIdle
	return a.snapshot, nil
}
func (a *stageAudioStub) Seek(_ context.Context, positionMS uint64) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.PositionMS = positionMS
	a.seekCalls = append(a.seekCalls, positionMS)
	return a.snapshot, nil
}
func (a *stageAudioStub) SetVolume(_ context.Context, volume float32) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.Volume = volume
	a.snapshot.StemVolumes.Master = volume
	a.volumeCalls = append(a.volumeCalls, volume)
	return a.snapshot, nil
}
func (a *stageAudioStub) SetStemLevels(_ context.Context, levels model.StemLevels) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.StemVolumes = levels
	a.snapshot.HasStems = true
	a.stemCalls = append(a.stemCalls, levels)
	return a.snapshot, nil
}
func (a *stageAudioStub) AttachStems(context.Context, string, model.StemPaths) (model.PlaybackSnapshot, error) {
	return a.Snapshot(context.Background())
}
func (a *stageAudioStub) DetachStems(context.Context) (model.PlaybackSnapshot, error) {
	return a.Snapshot(context.Background())
}
func (a *stageAudioStub) SetPitchSemitones(_ context.Context, semitones int8) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.PitchSemitones = semitones
	a.pitchCalls = append(a.pitchCalls, semitones)
	return a.snapshot, nil
}
func (a *stageAudioStub) SetTempoRate(_ context.Context, rate float32) (model.PlaybackSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshot.TempoRate = rate
	a.tempoCalls = append(a.tempoCalls, rate)
	return a.snapshot, nil
}
func (a *stageAudioStub) SetEqEnabled(context.Context, bool) (model.PlaybackSnapshot, error) {
	return a.Snapshot(context.Background())
}
func (a *stageAudioStub) SetEqGains(context.Context, [5]float32) (model.PlaybackSnapshot, error) {
	return a.Snapshot(context.Background())
}
func (a *stageAudioStub) SetCrossfade(context.Context, model.CrossfadeSettings) error { return nil }
func (a *stageAudioStub) PrepareNext(context.Context, *contracts.PlaybackPrepareOptions) error {
	return nil
}
func (a *stageAudioStub) CancelPreparedNext(context.Context, uint64) error       { return nil }
func (a *stageAudioStub) InvalidateDeletedSongs(context.Context, []string) error { return nil }
func (a *stageAudioStub) Enqueue(context.Context, []string, string) ([]model.QueueItem, error) {
	return nil, nil
}
func (a *stageAudioStub) PlayNext(context.Context, []string, string) ([]model.QueueItem, error) {
	return nil, nil
}
func (a *stageAudioStub) RemoveFromQueue(context.Context, string) error            { return nil }
func (a *stageAudioStub) ReorderQueue(context.Context, string, int) error          { return nil }
func (a *stageAudioStub) SetQueueOrder(context.Context, []string) error            { return nil }
func (a *stageAudioStub) ClearQueue(context.Context) error                         { return nil }
func (a *stageAudioStub) AssignSinger(context.Context, string, string) error       { return nil }
func (a *stageAudioStub) PlayStream(context.Context, model.StreamingPreview) error { return nil }
func (a *stageAudioStub) PeakLevels(context.Context) (model.PeakLevels, error)     { return a.peaks, nil }
func (a *stageAudioStub) Waveform(context.Context, string, int) (model.WaveformData, error) {
	return a.waveform, nil
}
func (a *stageAudioStub) Next(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextCalls++
	return nil
}
func (a *stageAudioStub) Prev(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prevCalls++
	return nil
}
func (a *stageAudioStub) Reorder(entryID string, newIndex int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reorderCalls = append(a.reorderCalls, [2]any{entryID, newIndex})
	return true
}
func (a *stageAudioStub) Remove(entryID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.removeCalls = append(a.removeCalls, entryID)
	return true
}
func (a *stageAudioStub) Clear() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.clearCalls++
}

func testSong(id string) *model.Song {
	title, artist := "Test Song", "Test Artist"
	return &model.Song{Hash: id, Title: &title, Artist: &artist}
}

func setPlaying(store *uistate.AppStore, songID string, position, duration uint64) {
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
	if got := effectiveLyricsPosition(model.PlaybackSnapshot{PositionMS: 1000}, -250); got != 750 {
		t.Fatalf("offset position=%d", got)
	}
	if got := wordTokenGap("hello", ptrString("world")); got != " " {
		t.Fatalf("latin gap=%q", got)
	}
	if got := wordTokenGap("你", ptrString("好")); got != "" {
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

func TestLyricsPanelStatesPagingAndDialogTrigger(t *testing.T) {
	store, poster := newStageTestStore(nil)
	songID := "song-plain"
	setPlaying(store, songID, 0, 10000)
	lines := make([]model.LyricLine, 10)
	for i := range lines {
		lines[i] = model.LyricLine{TimeMS: uint64(i * 1000), Text: string(rune('a'+i)) + " line"}
	}
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingPlain, Lines: lines})
	tt := ui.NewTester(func() { LyricsPanel(store) }, 900, 520)
	if !tt.HasExactText("Page 1 / 2") {
		t.Fatal("plain lyrics pager missing initial page indicator")
	}
	if tt.HasExactText("i line") {
		t.Fatal("plain lyrics first page shows a second-page line")
	}
	if err := tt.Click("Next page"); err != nil {
		t.Fatalf("click next page: %v", err)
	}
	tt.Frame()
	if !tt.HasExactText("Page 2 / 2") || !tt.HasExactText("i line") {
		t.Fatal("plain lyrics pager did not advance")
	}
	if err := tt.Click("Edit lyrics"); err != nil {
		t.Fatalf("click edit lyrics: %v", err)
	}
	poster.drain()
	dialog := store.ActiveDialog.Get()
	if dialog.Kind != uistate.DialogLyricsEdit || dialog.LyricsEdit == nil || dialog.LyricsEdit.SongID != songID {
		t.Fatalf("lyrics edit dialog not opened: %+v", dialog)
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
	store, _, _ := newAudioStore()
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

func TestPlaybackBarFixedWidthArithmetic(t *testing.T) {
	if got := playbackTransportWidth(); got != 118 {
		t.Fatalf("transport width=%v, want 33+8+36+8+33=118", got)
	}
	if got := playbackCenterMinWidth(); got != 238 {
		t.Fatalf("center minimum=%v, want transport 118+gap 10+seek 110=238", got)
	}
	if got := playbackSoundControlsWidth(); got != 450 {
		t.Fatalf("sound controls width=%v, want queue/key 88+stems 236+master 114+gaps 12=450", got)
	}
	if got := playbackBarFixedMinWidth(); got != 892 {
		t.Fatalf("fixed playback bar minimum=%v, want padding 32+left 152+zone gaps 20+center 238+right 450=892", got)
	}
	if got := playbackBarFixedMinWidth(); got > 960 {
		t.Fatalf("fixed playback bar minimum overflows 960px: %v", got)
	}
}

func TestPlaybackBarLayoutDoesNotOverlapAtCompactWidths(t *testing.T) {
	for _, width := range []float32{960, 1020} {
		t.Run(formatWidthForTest(width), func(t *testing.T) {
			store, _, _ := newAudioStore()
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
			vocals, ok := tt.Find("Vocals")
			if !ok {
				t.Fatal("vocals slider missing")
			}
			accompaniment, ok := tt.Find("Accompaniment")
			if !ok {
				t.Fatal("accompaniment slider missing")
			}
			expand, ok := tt.Find("Expand stems")
			if !ok {
				t.Fatal("four-stem expand control missing")
			}
			volume, ok := tt.Find("Master volume")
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
				{"vocals", vocals},
				{"accompaniment", accompaniment},
				{"expand stems", expand},
				{"master volume", volume},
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

func formatWidthForTest(width float32) string {
	return strconv.Itoa(int(width))
}

func newAudioStore() (*uistate.AppStore, *queuedPoster, *stageAudioStub) {
	duration := uint64(10000)
	audio := &stageAudioStub{
		snapshot: model.PlaybackSnapshot{State: model.PlaybackPlaying, IsPlaying: true, DurationMS: &duration, Volume: 1, StemVolumes: model.DefaultStemLevels(), TempoRate: 1},
		waveform: model.WaveformData{Buckets: 4, Peaks: []float32{0.2, 0.8, 0.4, 1}},
	}
	store, poster := newStageTestStore(&contracts.RuntimeServices{Audio: audio})
	return store, poster, audio
}

func TestSeekBarCanvasAndClickSeek(t *testing.T) {
	store, poster, audio := newAudioStore()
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
	audio.mu.Lock()
	calls := append([]uint64(nil), audio.seekCalls...)
	audio.mu.Unlock()
	if len(calls) == 0 {
		t.Fatal("waveform click did not call audio seek")
	}
	if calls[0] < 3500 || calls[0] > 6500 {
		t.Fatalf("seek position should be near the clicked center, got %d", calls[0])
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

func TestStemMixerPresetAppliesToAudio(t *testing.T) {
	store, poster, audio := newAudioStore()
	applyStemPreset(store, false)
	waitForPost(t, poster)
	audio.mu.Lock()
	defer audio.mu.Unlock()
	if len(audio.stemCalls) != 1 {
		t.Fatalf("stem calls=%d", len(audio.stemCalls))
	}
	levels := audio.stemCalls[0]
	if levels.Vocals != 0 || levels.Accompaniment != 1 || levels.Drums != 1 || levels.Bass != 1 || levels.Other != 1 {
		t.Fatalf("karaoke preset=%+v", levels)
	}
}

func TestStemMixerPopoverRendersFourStemControls(t *testing.T) {
	store, poster, audio := newAudioStore()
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
	if err := tt.Click("Expand stems"); err != nil {
		t.Fatalf("open stems: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Drums"); err != nil {
		t.Fatalf("stem mixer popover did not render the drums slider: %v", err)
	}
	waitForCondition(t, poster, func() bool { return store.StemLevels.Peek().Drums < 0.99 })
	if got := store.StemLevels.Peek().Drums; got >= 0.99 {
		t.Fatalf("drums slider did not update stem level: %v", got)
	}
	audio.mu.Lock()
	calls := len(audio.stemCalls)
	audio.mu.Unlock()
	if calls == 0 {
		t.Fatal("audio service did not receive stem slider update")
	}
}

func TestQueuePanelReorderRemoveClear(t *testing.T) {
	store, _, audio := newAudioStore()
	store.QueueOpen.Set(true)
	singer := "Aiko"
	store.Queue.Set([]model.QueueItem{
		{ID: "one", SongID: "song-1", Title: ptrString("First"), Artist: ptrString("Artist"), Singer: &singer},
		{ID: "two", SongID: "song-2", Title: ptrString("Second"), Artist: ptrString("Artist")},
	})
	audio.queue = append([]model.QueueItem(nil), store.Queue.Peek()...)
	tt := ui.NewTester(func() { QueuePanel(store) }, 360, 600)
	if !tt.HasExactText("First") || !tt.HasExactText("Second") || !tt.HasExactText("Aiko") {
		t.Fatal("queue rows or singer badge missing")
	}
	if err := tt.Click("Move down"); err != nil {
		t.Fatalf("click move down: %v", err)
	}
	tt.Frame()
	if got := store.Queue.Get(); len(got) != 2 || got[0].ID != "two" || got[1].ID != "one" {
		t.Fatalf("queue after move=%+v", got)
	}
	audio.mu.Lock()
	if len(audio.reorderCalls) != 1 || audio.reorderCalls[0][0] != "one" || audio.reorderCalls[0][1] != 1 {
		t.Fatalf("backend reorder calls=%v", audio.reorderCalls)
	}
	audio.mu.Unlock()
	if err := tt.Click("Remove from queue"); err != nil {
		t.Fatalf("click remove: %v", err)
	}
	tt.Frame()
	if got := store.Queue.Get(); len(got) != 1 || got[0].ID != "one" {
		t.Fatalf("queue after remove=%+v", got)
	}
	if err := tt.Click("Clear all"); err != nil {
		t.Fatalf("click clear all: %v", err)
	}
	if len(store.Queue.Get()) != 0 {
		t.Fatal("queue was not cleared")
	}
	audio.mu.Lock()
	defer audio.mu.Unlock()
	if len(audio.removeCalls) == 0 || audio.clearCalls == 0 {
		t.Fatalf("backend remove/clear not called: removes=%v clears=%d", audio.removeCalls, audio.clearCalls)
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
	dialog := store.ActiveDialog.Get()
	if dialog.Kind != uistate.DialogSingerPicker || dialog.SingerPicker == nil || dialog.SingerPicker.QueueEntryID != "entry-1" {
		t.Fatalf("singer picker dialog=%+v", dialog)
	}
}

func TestQueueRowContextMenu(t *testing.T) {
	store, poster, audio := newAudioStore()
	store.QueueOpen.Set(true)
	store.Queue.Set([]model.QueueItem{{ID: "entry-1", SongID: "song-1", Title: ptrString("First")}})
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
	if got := store.ActiveDialog.Peek(); got.Kind != uistate.DialogSingerPicker || got.SingerPicker == nil || got.SingerPicker.QueueEntryID != "entry-1" {
		t.Fatalf("assign singer dialog=%+v", got)
	}
	store.CloseDialog()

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
	audio.mu.Lock()
	defer audio.mu.Unlock()
	if len(audio.removeCalls) != 1 || audio.removeCalls[0] != "entry-1" {
		t.Fatalf("remove calls=%v", audio.removeCalls)
	}
}

func TestKeyTempoActions(t *testing.T) {
	store, poster, audio := newAudioStore()
	setPitch(store, 3)
	waitForPost(t, poster)
	setTempo(store, 1.25)
	waitForPost(t, poster)
	audio.mu.Lock()
	defer audio.mu.Unlock()
	if len(audio.pitchCalls) != 1 || audio.pitchCalls[0] != 3 {
		t.Fatalf("pitch calls=%v", audio.pitchCalls)
	}
	if len(audio.tempoCalls) != 1 || audio.tempoCalls[0] != 1.25 {
		t.Fatalf("tempo calls=%v", audio.tempoCalls)
	}
}
