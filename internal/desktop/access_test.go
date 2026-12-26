package desktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func TestMainWindowIsAccessible(t *testing.T) {
	// The letters beside the list are small, and only jump in it: the
	// search field finds the same songs.
	var letters []string
	for _, letter := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ#" {
		letters = append(letters, "Jump to "+string(letter))
	}
	for _, tactile := range []bool{false, true} {
		uikit.Tactile.Set(tactile)
		store, tester := playingWindow(t)
		accesstest.Check(t, tester, letters...)

		store.QueueOpen.Set(true)
		if err := tester.Click("Vocals, key and tempo"); err != nil {
			t.Fatal(err)
		}
		tester.Advance(time.Second)
		accesstest.Check(t, tester, letters...)

		store.ActivePlaylistID.Set("p")
		for _, style := range config.LyricsStyles {
			store.LyricsStyle.Set(style)
			tester.Advance(time.Second)
			accesstest.Check(t, tester, letters...)
		}
	}
	uikit.Tactile.Set(false)
}

// playingWindow is the main window with a small library, the first song
// playing and the others queued.
func playingWindow(t *testing.T) (*appstate.Store, *ui.Tester) {
	t.Helper()
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, func(fn func()) { fn() })
	str := func(s string) *string { return &s }
	songs := []model.Song{
		{Hash: "a", Title: str("Alpha"), Artist: str("Adele"), DurationMS: 120_000},
		{Hash: "b", Title: str("Beta"), Artist: str("Zulu"), DurationMS: 180_000},
		{Hash: "c", Title: str("Gamma"), Artist: str("Adele"), DurationMS: 240_000},
	}
	store.Songs.Set(songs)
	store.SortMode.Set(config.LibrarySortTitleAsc)
	store.Playlists.Set([]model.Playlist{{ID: "p", Name: "Party", SongCount: 1}})
	store.Queue.Set([]model.QueueItem{{ID: "1", SongID: "b", Title: songs[1].Title, Artist: songs[1].Artist}, {ID: "2", SongID: "c", Title: songs[2].Title, Artist: songs[2].Artist}})
	store.Rotation.Set(model.RotationState{SingerNames: []string{"Ann", "Bo"}, Active: true})
	duration, mode := uint64(120_000), model.StemModeFour
	store.CurrentSong.Set(&songs[0])
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songs[0].Hash, State: model.PlaybackPlaying, IsPlaying: true, DurationMS: &duration, Volume: 0.8, HasStems: true, StemMode: &mode})
	store.PlaybackPositionMS.Set(10_500)
	store.LyricsRomanization.Set(true)
	store.Lyrics.Set(&model.LyricsDocument{SongID: "a", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{
		{TimeMS: 10_000, Text: "忘れた", Roman: str("wasureta")}, {TimeMS: 12_000, Text: "second line"}, {TimeMS: 14_000, Text: "third line"},
	}})
	desktop := &App{Store: store}
	tester := ui.NewTester(func() { desktop.RootView() }, 1280, 800)
	t.Cleanup(tester.Close)
	tester.SetReduceMotion(true)
	tester.Advance(time.Second)
	return store, tester
}

func TestScreenReadersHearWhereTheyAre(t *testing.T) {
	store, tester := playingWindow(t)
	for _, landmark := range []struct {
		role ui.AccessRole
		name string
	}{{ui.RoleNavigation, "Sidebar"}, {ui.RoleMain, "Main content"}, {ui.RoleRegion, "Playback bar"}, {ui.RoleHeading, "Library"}, {ui.RoleHeading, "Songs"}} {
		if _, ok := tester.AccessByRole(landmark.role, landmark.name); !ok {
			t.Errorf("%q is missing", landmark.name)
		}
	}
	if a, _ := tester.AccessNamed("All Tracks"); a.Current != ui.CurrentPage {
		t.Errorf("the shown page is not current: %+v", a)
	}
	if a, _ := tester.AccessNamed("Alpha"); a.Current != ui.CurrentItem || a.Description != "Adele" {
		t.Errorf("the playing song does not say so: %+v", a)
	}
	if a, _ := tester.AccessByRole(ui.RoleButton, "忘れた"); a.Current != ui.CurrentItem || a.Description != "wasureta" {
		t.Errorf("the line being sung: %+v", a)
	}
	if a, _ := tester.AccessNamed("Volume"); a.Value != "80%" {
		t.Errorf("volume reads %q", a.Value)
	}
	if _, ok := tester.AccessNamed("Queue panel"); ok {
		t.Error("the closed queue is read")
	}
	if a, _ := tester.AccessNamed("Queue"); a.Expanded {
		t.Error("the closed queue reads as open")
	}
	store.QueueOpen.Set(true)
	tester.Frame()
	if a, _ := tester.AccessNamed("Queue"); !a.Expanded {
		t.Error("the open queue reads as closed")
	}
}

// WCAG 2.1.4: the shortcuts of one letter can be turned off.
func TestLetterShortcutsTurnOff(t *testing.T) {
	store, tester := playingWindow(t)
	store.LetterShortcuts.Set(false)
	tester.Frame()
	tester.Key(0, ui.KeyQ)
	if store.QueueOpen.Peek() {
		t.Error("Q opened the queue with letter shortcuts off")
	}
	if a, _ := tester.AccessNamed("Queue"); a.KeyShortcuts != "" {
		t.Errorf("the queue button still names %q", a.KeyShortcuts)
	}
	store.LetterShortcuts.Set(true)
	tester.Key(0, ui.KeyQ)
	if !store.QueueOpen.Peek() {
		t.Error("Q did not open the queue")
	}
}

// WCAG 1.4.4 and 1.4.10: twice the size keeps the controls in the window.
func TestInterfaceAtTwiceTheSize(t *testing.T) {
	store, tester := playingWindow(t)
	store.InterfaceZoom.Set(2)
	tester.Advance(time.Second)
	for _, name := range []string{"Search", "Settings", "Queue", "Pause", "Seek waveform", "Mute", "忘れた"} {
		if a, ok := tester.AccessNamed(name); !ok || a.Bounds.W < a.UnclippedBounds.W-1 || a.Bounds.H < a.UnclippedBounds.H-1 {
			t.Errorf("%q is cut off: %+v of %+v", name, a.Bounds, a.UnclippedBounds)
		}
	}
	store.QueueOpen.Set(true)
	tester.Advance(time.Second)
	if a, ok := tester.AccessNamed("Queue panel"); !ok || a.Bounds.W < a.UnclippedBounds.W-1 {
		t.Errorf("Up Next is cut off: %+v of %+v", a.Bounds, a.UnclippedBounds)
	}
	if a, ok := tester.AccessNamed("Lyrics panel"); !ok || a.UnclippedBounds.W < 400 {
		t.Errorf("Up Next leaves the lyrics no room: %+v", a.UnclippedBounds)
	}
}
