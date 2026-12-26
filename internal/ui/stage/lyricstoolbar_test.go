package stage

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func lyricsToolbarTester(t *testing.T, manager *config.Manager, w, h float32) (*appstate.Store, *queuedPoster, *ui.Tester) {
	t.Helper()
	store, poster := newStageTestStore(&app.Services{Config: manager})
	setPlaying(store, "song-toolbar", 1500, 10000)
	store.Lyrics.Set(&model.LyricsDocument{SongID: "song-toolbar", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 1000, Text: "first"}, {TimeMS: 3000, Text: "second"}}})
	tt := ui.NewTester(func() { LyricsPanel(store) }, w, h)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Advance(time.Second)
	return store, poster, tt
}

func lyricsToolbarBox(t *testing.T, tt *ui.Tester) ui.Rect {
	t.Helper()
	box, ok := tt.Find("Lyrics controls")
	if !ok {
		t.Fatal("lyrics toolbar missing")
	}
	return box
}

// lyricsToolbarGrip is a point on the grip at the bar's leading edge.
func lyricsToolbarGrip(box ui.Rect) ui.Point { return ui.Point{X: box.X + 8, Y: box.Y + box.H/2} }

func near(a, b float32) bool { return a-b < 1 && b-a < 1 }

func TestLyricsToolbarDragsWithinStageAndRemembersItsPlace(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, poster, tt := lyricsToolbarTester(t, manager, 1000, 700)
	home := lyricsToolbarBox(t, tt)
	if !near(home.X+home.W, 1000-lyricsToolbarInset) || !near(home.Y, lyricsToolbarInset) {
		t.Fatalf("toolbar does not start at the top right: %+v", home)
	}

	// A drag that starts on a button leaves the bar where it is.
	edit, ok := tt.Find("Edit lyrics")
	if !ok {
		t.Fatal("edit lyrics button missing")
	}
	tt.Drag(edit.Center(), ui.Point{X: 100, Y: 600})
	tt.Advance(time.Second)
	if got := lyricsToolbarBox(t, tt); got != home {
		t.Fatalf("dragging a button moved the toolbar: %+v, want %+v", got, home)
	}
	lyricsEditDialog.Set(nil)

	// Dragged past the bottom left corner, it rests in it.
	grip := lyricsToolbarGrip(home)
	tt.Drag(grip, ui.Point{X: grip.X - 2000, Y: grip.Y + 2000})
	tt.Advance(time.Second)
	moved := lyricsToolbarBox(t, tt)
	if !near(moved.X, lyricsToolbarInset) || !near(moved.Y+moved.H, 700-lyricsToolbarInset) {
		t.Fatalf("toolbar not held at the bottom left: %+v", moved)
	}
	want := config.LyricsToolbarPosition{FromRight: 1, FromTop: 1}
	waitForCondition(t, poster, func() bool { cfg := manager.Config(); return cfg.EffectiveLyricsToolbarPosition() == want })
	if got := store.LyricsToolbarPosition.Peek(); got != want {
		t.Fatalf("store position = %+v, want %+v", got, want)
	}

	// A relaunch shows it where it was left.
	_, _, relaunched := lyricsToolbarTester(t, manager, 1000, 700)
	if got := lyricsToolbarBox(t, relaunched); got != moved {
		t.Fatalf("relaunched toolbar at %+v, want %+v", got, moved)
	}
}

func TestLyricsToolbarPositionSavesStayInSubmissionOrder(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, _ := newStageTestStore(&app.Services{Config: manager})
	const writes = 64
	for i := range writes {
		setLyricsToolbarPosition(store, config.LyricsToolbarPosition{FromRight: float32(i), FromTop: float32(i)})
	}
	marker := true
	saveConfig(store, func(cfg *config.AppConfig) { cfg.HideUpgradeAll = &marker })
	stageConfigSaveMu.Lock()
	done := stageConfigSaveTail
	stageConfigSaveMu.Unlock()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the ordered config saves")
	}
	cfg := manager.Config()
	if cfg.HideUpgradeAll == nil || !*cfg.HideUpgradeAll {
		t.Fatal("marker config write did not complete")
	}
	want := config.LyricsToolbarPosition{FromRight: writes - 1, FromTop: writes - 1}
	if cfg.EffectiveLyricsToolbarPosition() != want {
		t.Fatalf("saved toolbar position = %+v, want the last submitted %+v", cfg.EffectiveLyricsToolbarPosition(), want)
	}
}

func TestLyricsToolbarStaysInsideShrunkStage(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Update(func(cfg *config.AppConfig) {
		cfg.LyricsToolbarPosition = &config.LyricsToolbarPosition{FromRight: 1, FromTop: 1}
	}); err != nil {
		t.Fatal(err)
	}
	_, _, tt := lyricsToolbarTester(t, manager, 1000, 700)
	tt.Resize(640, 360)
	tt.Frame()
	tt.Advance(time.Second)
	box := lyricsToolbarBox(t, tt)
	if !near(box.X, lyricsToolbarInset) || !near(box.Y+box.H, 360-lyricsToolbarInset) {
		t.Fatalf("toolbar left the bottom left corner of the shrunk stage: %+v", box)
	}
}

func TestLyricsToolbarDoubleClickReturnsHome(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Update(func(cfg *config.AppConfig) {
		cfg.LyricsToolbarPosition = &config.LyricsToolbarPosition{FromRight: 0.5, FromTop: 0.5}
	}); err != nil {
		t.Fatal(err)
	}
	store, poster, tt := lyricsToolbarTester(t, manager, 1000, 700)
	tt.ClickCount(lyricsToolbarGrip(lyricsToolbarBox(t, tt)), 2)
	tt.Advance(time.Second)
	box := lyricsToolbarBox(t, tt)
	if !near(box.X+box.W, 1000-lyricsToolbarInset) || !near(box.Y, lyricsToolbarInset) {
		t.Fatalf("double click did not return the toolbar to the top right: %+v", box)
	}
	waitForCondition(t, poster, func() bool {
		cfg := manager.Config()
		return cfg.EffectiveLyricsToolbarPosition() == config.LyricsToolbarPosition{}
	})
	if got := store.LyricsToolbarPosition.Peek(); got != (config.LyricsToolbarPosition{}) {
		t.Fatalf("store position = %+v, want home", got)
	}
}

func TestRomanizationButtonFollowsItsToggle(t *testing.T) {
	_, _, tt := lyricsToolbarTester(t, nil, 1000, 700)
	if !tt.Checked("Romanized lyrics") {
		t.Fatal("romanization does not start checked")
	}
	if err := tt.Click("Romanized lyrics"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.Checked("Romanized lyrics") {
		t.Fatal("romanization button does not show the disabled state")
	}
	if err := tt.Click("Romanized lyrics"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.Checked("Romanized lyrics") {
		t.Fatal("romanization button does not show the enabled state")
	}
}

func TestLyricsTimingAndSizeLiveInTheToolbarPopover(t *testing.T) {
	store, _, tt := lyricsToolbarTester(t, nil, 1000, 700)
	if _, ok := tt.Find("Move lyrics forward 0.5 s"); ok {
		t.Fatal("timing steppers should stay out of the toolbar row until asked for")
	}
	if err := tt.Click("Timing and size"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Move lyrics forward 0.5 s"); err != nil {
		t.Fatal(err)
	}
	if got := store.LyricsOffsetMs.Peek(); got != 500 {
		t.Fatalf("offset = %d, want 500", got)
	}
}

func TestLyricsToolbarStaysVisibleWhileItsPopupsAreOpen(t *testing.T) {
	_, _, tt := lyricsToolbarTester(t, nil, 1000, 700)
	away := ui.Point{X: -10, Y: -10}
	// Only the bar's icons and lit buttons are this dark, not a popup's shadow.
	visible := func() bool {
		tt.Advance(time.Second)
		box, img := lyricsToolbarBox(t, tt), tt.Image()
		for y := int(box.Y); y < int(box.Y+box.H); y++ {
			for x := int(box.X); x < int(box.X+box.W); x++ {
				if img.RGBAAt(x, y).R < 128 {
					return true
				}
			}
		}
		return false
	}
	for label, inside := range map[string]string{"Lyrics style": "", "Timing and size": "Increase lyrics size"} {
		tt.MoveTo(away)
		if visible() {
			t.Fatalf("%s: toolbar shows without the pointer or a popup", label)
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		if inside != "" {
			if err := tt.Click(inside); err != nil {
				t.Fatal(err)
			}
		}
		tt.MoveTo(away)
		if !visible() {
			t.Errorf("%s: toolbar hid while its popup was open", label)
		}
		tt.ClickAt(ui.Point{X: 300, Y: 600})
		tt.MoveTo(away)
		if visible() {
			t.Errorf("%s: toolbar stayed after its popup closed", label)
		}
	}
}
