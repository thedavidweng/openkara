package stage

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestPlayButtonDisabledWhenEmptyAndEnabledWithTrackOrQueue(t *testing.T) {
	store, _, _ := newAudioStore(t)
	store.DarkMode.Set(true)
	tt := ui.NewTester(func() {
		appstate.InstallNativeTheme(store)
		PlaybackBar(store)
	}, 1100, 120)
	defer tt.Close()
	tt.Frame()

	play, ok := tt.AccessByRole(ui.RoleButton, "Play")
	if !ok {
		t.Fatalf("empty playback bar missing Play button; access=%+v", tt.AccessAll())
	}
	if !play.Disabled {
		t.Fatalf("Play button should be disabled when no track is loaded and queue is empty: %+v", play)
	}

	// Verify the disabled empty-state button background is dimmed (not glaring white ControlPrimary).
	img := tt.Image()
	bgPixel := img.RGBAAt(int(play.Bounds.X+4), int(play.Bounds.Y+play.Bounds.H/2))
	if bgPixel.R > 120 || bgPixel.G > 120 || bgPixel.B > 120 {
		t.Fatalf("disabled empty Play button should be dimmed, got bright pixel %+v", bgPixel)
	}

	// Clicking disabled Play must be a safe no-op.
	tt.ClickAt(play.Bounds.Center())
	tt.Frame()
	if toasts := store.Toasts.Peek(); len(toasts) != 0 {
		t.Fatalf("clicking disabled Play emitted toasts: %+v", toasts)
	}

	// Non-empty queue enables Play even before a track is loaded.
	store.Queue.Set([]model.QueueItem{{ID: "q-1", SongID: "song-1"}})
	tt.Frame()
	play, ok = tt.AccessByRole(ui.RoleButton, "Play")
	if !ok || play.Disabled {
		t.Fatalf("Play button should be enabled when queue has items: ok=%v play=%+v", ok, play)
	}

	// Clearing queue disables Play again.
	store.Queue.Set(nil)
	tt.Frame()
	if play, ok := tt.AccessByRole(ui.RoleButton, "Play"); !ok || !play.Disabled {
		t.Fatalf("Play button should be disabled after clearing queue: ok=%v play=%+v", ok, play)
	}

	// Loaded playback snapshot enables Pause with full ControlPrimary brightness.
	setPlaying(store, "song-playing", 1000, 10000)
	tt.Frame()
	pause, ok := tt.AccessByRole(ui.RoleButton, "Pause")
	if !ok || pause.Disabled {
		t.Fatalf("Pause button should be enabled while playing: ok=%v pause=%+v", ok, pause)
	}
	activePixel := tt.Image().RGBAAt(int(pause.Bounds.X+4), int(pause.Bounds.Y+pause.Bounds.H/2))
	if activePixel.R < 200 || activePixel.G < 200 || activePixel.B < 200 {
		t.Fatalf("enabled Play/Pause button in dark mode should use bright ControlPrimary, got %+v", activePixel)
	}

	// Loading state disables the transport button even when a song is present.
	loadingSnap := store.Playback.Peek()
	loadingSnap.State = model.PlaybackLoading
	loadingSnap.IsPlaying = false
	store.Playback.Set(loadingSnap)
	tt.Frame()
	if play, ok := tt.AccessByRole(ui.RoleButton, "Play"); !ok || !play.Disabled {
		t.Fatalf("Play button should be disabled while loading: ok=%v play=%+v", ok, play)
	}

	assertNoReactiveInvariantWarnings(t, tt)
}

func TestSeekBarAccessibilityRangeValueAndTimeLabels(t *testing.T) {
	store, _ := newStageTestStore(nil)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 120)
	defer tt.Close()
	tt.Frame()

	// Empty state exposes 0..100 slider at 0 with "0:00 / 0:00" and accessible time text.
	slider, ok := tt.AccessByRole(ui.RoleSlider, "Seek waveform")
	if !ok {
		t.Fatalf("Seek waveform slider missing; access=%+v", tt.AccessAll())
	}
	if slider.Min != 0 || slider.Max != 100 || slider.Now != 0 || slider.Value != "0:00 / 0:00" {
		t.Fatalf("empty seek slider = min:%v max:%v now:%v value:%q", slider.Min, slider.Max, slider.Now, slider.Value)
	}
	if _, ok := tt.AccessByRole(ui.RoleText, "0:00"); !ok {
		t.Fatalf("empty seek time text missing; access=%+v", tt.AccessAll())
	}

	// Loaded track (4:16 = 256000ms) starts at 0:00 / 4:16.
	setPlaying(store, "song-seek-a11y", 0, 256000)
	store.PlaybackPositionMS.Set(0)
	tt.Frame()

	slider, ok = tt.AccessByRole(ui.RoleSlider, "Seek waveform")
	if !ok {
		t.Fatalf("Seek waveform slider missing after load")
	}
	if slider.Min != 0 || slider.Max != 100 || slider.Now != 0 || slider.Value != "0:00 / 4:16" {
		t.Fatalf("initial seek slider = min:%v max:%v now:%v value:%q", slider.Min, slider.Max, slider.Now, slider.Value)
	}
	if _, ok := tt.AccessByRole(ui.RoleText, "0:00"); !ok {
		t.Fatalf("elapsed time text 0:00 missing from AX tree")
	}
	if _, ok := tt.AccessByRole(ui.RoleText, "4:16"); !ok {
		t.Fatalf("duration time text 4:16 missing from AX tree")
	}

	// Advancing PlaybackPositionMS updates Range.Now, Value, and elapsed RoleText live.
	store.PlaybackPositionMS.Set(83000) // 1:23
	tt.Frame()
	slider, ok = tt.AccessByRole(ui.RoleSlider, "Seek waveform")
	if !ok {
		t.Fatalf("Seek waveform slider missing after position update")
	}
	wantNow := (83000.0 / 256000.0) * 100.0
	if math.Abs(slider.Now-wantNow) > 0.01 {
		t.Fatalf("slider.Now = %v, want %v", slider.Now, wantNow)
	}
	if slider.Value != "1:23 / 4:16" {
		t.Fatalf("slider.Value = %q, want %q", slider.Value, "1:23 / 4:16")
	}
	if _, ok := tt.AccessByRole(ui.RoleText, "1:23"); !ok {
		t.Fatalf("updated elapsed time text 1:23 missing from AX tree")
	}
	if _, ok := tt.AccessByRole(ui.RoleText, "4:16"); !ok {
		t.Fatalf("duration time text 4:16 missing from AX tree")
	}

	// Dragging the seek rail updates Range.Now and Value live before release.
	mid := ui.Point{X: slider.Bounds.X + slider.Bounds.W/2, Y: slider.Bounds.Y + slider.Bounds.H/2}
	tt.PressButton(mid, 0, 1)
	tt.Frame()
	dragSlider, ok := tt.AccessByRole(ui.RoleSlider, "Seek waveform")
	if !ok {
		t.Fatalf("Seek waveform slider missing during drag")
	}
	if math.Abs(dragSlider.Now-50) > 1.0 {
		t.Fatalf("dragging midpoint slider.Now = %v, want ~50", dragSlider.Now)
	}
	if dragSlider.Value != "2:08 / 4:16" {
		t.Fatalf("dragging midpoint slider.Value = %q, want %q", dragSlider.Value, "2:08 / 4:16")
	}
	tt.ReleaseButton(mid, 0)
	tt.Frame()

	assertNoReactiveInvariantWarnings(t, tt)
}

func TestMicrophoneButtonShowsWhileAMicrophoneIsOn(t *testing.T) {
	store, _, _ := newAudioStore(t)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 400)
	defer tt.Close()
	tt.Frame()
	if _, found := tt.AccessByRole(ui.RoleButton, "Microphone"); found {
		t.Fatal("microphone button shown while no microphone is on")
	}
	store.Microphone.Set(model.MicrophoneState{Enabled: true, Gain: 2, Reverb: 0.3})
	tt.Frame()
	if err := tt.Click("Microphone"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Mic level", "200%", "Reverb", "30%"} {
		if !tt.HasExactText(want) {
			t.Errorf("microphone panel does not show %q; texts: %v", want, tt.Texts())
		}
	}
}

func TestMicrophonePanelHasALevelForEachPhone(t *testing.T) {
	store, _, _ := newAudioStore(t)
	tt := ui.NewTester(func() { PlaybackBar(store) }, 1100, 500)
	defer tt.Close()
	phones := []model.MicrophonePhone{{Slot: 0, Name: "Alex", Level: 1}, {Slot: 1, Level: 0.5}, {Slot: 2, Name: "Alex", Level: 1.5}, {Slot: 3, Name: "Sam", Level: 2}}
	store.Microphone.Set(model.MicrophoneState{Enabled: true, Gain: 3, Reverb: 0.3, Phones: phones})
	tt.Frame()
	if err := tt.Click("Microphone"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Alex", "100%", "Phone 2", "50%", "150%", "Sam", "200%"} {
		if !tt.HasExactText(want) {
			t.Errorf("microphone panel does not show %q; texts: %v", want, tt.Texts())
		}
	}
	store.Microphone.Set(model.MicrophoneState{Enabled: true, Gain: 3, Reverb: 0.3, Phones: []model.MicrophonePhone{{Slot: 1, Level: 0.75}}})
	tt.Frame()
	if !tt.HasExactText("75%") || tt.HasExactText("Sam") {
		t.Errorf("panel did not follow the phones; texts: %v", tt.Texts())
	}
}

func TestScrollingOverTheVolumeControlChangesIt(t *testing.T) {
	store, poster, _ := newAudioStore(t)
	setPlaying(store, "song-volume", 0, 10000)
	setVolume := func(volume float32) {
		snapshot := store.Playback.Peek()
		snapshot.Volume = volume
		store.Playback.Set(snapshot)
	}
	volumeIs := func(want float32) func() bool {
		return func() bool { return math.Abs(float64(store.Playback.Peek().Volume-want)) < 0.001 }
	}
	setVolume(0.5)
	// At this width the bar has no slider, only the mute button.
	tt := ui.NewTester(func() { PlaybackBar(store) }, 700, 150)
	defer tt.Close()
	tt.Frame()
	mute, ok := tt.Find("Mute")
	if !ok {
		t.Fatal("mute button missing")
	}
	wheel := func(dy float32) { tt.SendScroll(mute.Center(), ui.ScrollEvent{DY: dy}) }
	wheel(-120)
	waitForCondition(t, poster, volumeIs(0.55))
	wheel(40)
	wheel(40)
	waitForCondition(t, poster, volumeIs(0.45))
	tt.Scroll(mute.Center(), 0, -40) // A touchpad's scroll.
	waitForCondition(t, poster, volumeIs(0.55))

	setVolume(0.0025)
	tt.Frame()
	wheel(40)
	waitForCondition(t, poster, func() bool { return store.Playback.Peek().Volume == 0 })
}

func TestQuickVolumeChangesEndAtTheLastOne(t *testing.T) {
	store, poster, engine := newAudioStore(t)
	for range 200 {
		for _, volume := range []float32{0.2, 0.4, 0.6, 0.8} {
			store.SetVolume(volume)
		}
		waitForCondition(t, poster, func() bool {
			snapshot, err := engine.Snapshot(context.Background())
			return err == nil && snapshot.Volume == 0.8
		})
	}
}

func TestNowPlayingInfoCoverLoadDoesNotRebuildTextOrUnrelatedCovers(t *testing.T) {
	dir := t.TempDir()
	coverA := writeTestAmbientFile(t, dir, "a.png", encodeTestAmbientCover(t, 32, "png"))
	coverB := writeTestAmbientFile(t, dir, "b.png", encodeTestAmbientCover(t, 32, "png"))

	store, poster := newStageTestStore(nil)
	titleA, artistA := "Song A", "Artist A"
	songA := &model.Song{
		Hash:             ambientTestKey(t) + "-nowplaying-a",
		Title:            &titleA,
		Artist:           &artistA,
		HasCoverArt:      true,
		ArtworkThumbPath: &coverA,
	}
	songB := &model.Song{
		Hash:             ambientTestKey(t) + "-unrelated-b",
		HasCoverArt:      true,
		ArtworkThumbPath: &coverB,
	}
	store.CurrentSong.Set(songA)
	setPlaying(store, songA.Hash, 0, 120000)

	tt := ui.NewTester(func() {
		NowPlayingInfo(store)
	}, 320, 80)
	defer tt.Close()
	tt.Frame()

	// Drain initial cover A load first so NowPlayingInfo is steady.
	waitForPost(t, poster)
	tt.Frame()
	if _, ok := tt.Find("Cover art"); !ok {
		t.Fatal("expected Cover art image after song A cover loaded")
	}

	remakesBeforeUnrelated := len(tt.Remakes())
	// Load an unrelated library cover B: must cause zero remakes in NowPlayingInfo.
	_ = store.CoverBitmap(songB, model.CoverArtThumb)
	waitForPost(t, poster)
	tt.Frame()

	if got := tt.Remakes()[remakesBeforeUnrelated:]; len(got) != 0 {
		t.Fatalf("unrelated cover load caused NowPlayingInfo remakes: %+v", got)
	}

	// Switch to song C whose cover is uncached, then let song C's cover load.
	coverC := writeTestAmbientFile(t, dir, "c.png", encodeTestAmbientCover(t, 32, "png"))
	titleC, artistC := "Song C", "Artist C"
	songC := &model.Song{
		Hash:             ambientTestKey(t) + "-nowplaying-c",
		Title:            &titleC,
		Artist:           &artistC,
		HasCoverArt:      true,
		ArtworkThumbPath: &coverC,
	}
	store.CurrentSong.Set(songC)
	setPlaying(store, songC.Hash, 0, 120000)
	tt.Frame()

	// Record remakes before song C's cover finishes decoding.
	remakesBeforeCoverC := len(tt.Remakes())
	waitForPost(t, poster)
	tt.Frame()

	newRemakes := tt.Remakes()[remakesBeforeCoverC:]
	if len(newRemakes) != 1 {
		t.Fatalf("expected exactly 1 inner cover remake when song C cover loaded, got %d: %+v", len(newRemakes), newRemakes)
	}
	// The single remake must be the inner cover DynamicOn (making 1 image node),
	// NOT the outer NowPlayingInfo DynamicOn (which would tear down title & artist text nodes).
	if newRemakes[0].Made > 2 || !strings.Contains(newRemakes[0].At, "playerbar.go:") {
		t.Fatalf("expected inner artwork remake only, got %+v", newRemakes[0])
	}
	if !tt.HasText("Song C") || !tt.HasText("Artist C") {
		t.Fatalf("NowPlayingInfo text missing after cover load: %v", tt.Texts())
	}
	assertNoReactiveInvariantWarnings(t, tt)
}
