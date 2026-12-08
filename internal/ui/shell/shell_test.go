package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func testStore() *uistate.AppStore {
	return uistate.NewAppStore(&contracts.RuntimeServices{}, func(fn func()) { fn() })
}

func strptr(s string) *string { return &s }

func seedSongs(store *uistate.AppStore) {
	store.Songs.Set([]model.Song{
		{Hash: "b", Title: strptr("Beta"), Artist: strptr("Zulu"), DurationMS: 180_000, ImportedAt: 20},
		{Hash: "a", Title: strptr("Alpha"), Artist: strptr("Adele"), DurationMS: 120_000, ImportedAt: 10},
		{Hash: "c", Title: strptr("Gamma"), Artist: strptr("Adele"), DurationMS: 240_000, ImportedAt: 30},
	})
}

func TestWindowChromeRendersAndToolbarActions(t *testing.T) {
	store := testStore()
	var airplay, monitor int
	tester := ui.NewTester(func() {
		WindowChrome(store, ChromeSlots{
			ForceCustomBar: true,
			AirPlayButton: func() {
				airplay++
				ui.Button("AirPlay").Label("AirPlay")
			},
			MonitorButton: func() {
				monitor++
				ui.Button("Monitors").Label("Monitors")
			},
		})
	}, 900, 90)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("OpenKara") {
		t.Fatalf("chrome did not render the title")
	}
	if airplay != 1 || monitor != 1 {
		t.Fatalf("slots built airplay=%d monitor=%d", airplay, monitor)
	}
	if err := tester.Click("Toggle sidebar"); err != nil {
		t.Fatalf("click sidebar toggle: %v", err)
	}
	if store.SidebarOpen.Peek() {
		t.Fatalf("sidebar toggle did not close the sidebar")
	}
	tester.Key(ui.Cmd, ui.KeyB)
	if !store.SidebarOpen.Peek() {
		t.Fatalf("installed Cmd/Ctrl+B shortcut did not reopen the sidebar")
	}
	if err := tester.Click("Toggle queue"); err != nil {
		t.Fatalf("click queue toggle: %v", err)
	}
	if !store.QueueOpen.Peek() {
		t.Fatalf("queue toggle did not open the queue")
	}
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click settings: %v", err)
	}
	if !store.SettingsOpen.Peek() {
		t.Fatalf("settings button did not open settings")
	}
}

func TestSidebarRendersLibraryAndFiltersSongs(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	for _, want := range []string{"Alpha", "Beta", "Gamma", "All Tracks", "PLAYLISTS", "LOCAL MUSIC"} {
		if !tester.HasText(want) {
			t.Fatalf("sidebar does not show %q", want)
		}
	}
	store.SearchQuery.Set("alpha")
	tester.Frame()
	if !tester.HasText("Alpha") {
		t.Fatalf("filtered sidebar lost the matching song")
	}
	if tester.HasText("Beta") || tester.HasText("Gamma") {
		t.Fatalf("filtered sidebar still shows non-matching songs")
	}
}

func TestSidebarEmptyLibraryAndPlaylistNavigation(t *testing.T) {
	store := testStore()
	store.Playlists.Set([]model.Playlist{{ID: "p1", Name: "Favorites", SongCount: 2}})
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("No music yet") || !tester.HasText("Import Files") {
		t.Fatalf("empty library state is missing")
	}
	if err := tester.Click("Favorites"); err != nil {
		t.Fatalf("click playlist: %v", err)
	}
	if got := store.ActivePlaylistID.Peek(); got != "p1" {
		t.Fatalf("active playlist = %q", got)
	}
	tester.Frame()
	if !tester.HasText("Favorites") {
		t.Fatalf("active playlist header is missing")
	}
	if err := tester.Click("Back to library"); err != nil {
		t.Fatalf("click playlist back button: %v", err)
	}
	if store.ActivePlaylistID.Peek() != "" {
		t.Fatalf("back did not clear the active playlist")
	}
}

func TestSongListSelectionAndContextMenu(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	if err := tester.Click("Alpha"); err != nil {
		t.Fatalf("click song row: %v", err)
	}
	tester.Frame()
	if got := store.SelectedSongIDs.Peek(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("selected songs after click: %#v", got)
	}
	if err := tester.RightClick("Beta"); err != nil {
		t.Fatalf("open song context menu: %v", err)
	}
	for _, want := range []string{"Play", "Play Next", "Add to Queue", "Add to Playlist", "Separate Stems", "Edit Metadata…", "Song Properties…", "Reveal in Finder", "Delete…"} {
		found := false
		for _, label := range tester.Menu() {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("context menu missing %q in %#v", want, tester.Menu())
		}
	}
	if err := tester.ChooseMenuItem("Add to Queue"); err != nil {
		t.Fatalf("choose Add to Queue: %v", err)
	}
	if got := store.Queue.Peek(); len(got) != 1 || got[0].SongID != "b" {
		t.Fatalf("queue after context command: %#v", got)
	}
}

func TestSongFilteringAndSorting(t *testing.T) {
	store := testStore()
	seedSongs(store)
	songs := store.Songs.Peek()
	recent := filteredSortedSongs(songs, "", config.LibrarySortRecentlyImported)
	if recent[0].Hash != "c" || recent[2].Hash != "a" {
		t.Fatalf("recent sort order wrong: %#v", recent)
	}
	title := filteredSortedSongs(songs, "", config.LibrarySortTitleAsc)
	if title[0].Hash != "a" || title[1].Hash != "b" || title[2].Hash != "c" {
		t.Fatalf("title sort order wrong")
	}
	artist := filteredSortedSongs(songs, "", config.LibrarySortArtistAsc)
	if artist[0].Hash != "a" || artist[2].Hash != "b" {
		t.Fatalf("artist sort order wrong")
	}
	duration := filteredSortedSongs(songs, "", config.LibrarySortMode("duration"))
	if duration[0].Hash != "c" || duration[2].Hash != "a" {
		t.Fatalf("duration sort order wrong")
	}
	filtered := filteredSortedSongs(songs, "adele", config.LibrarySortTitleAsc)
	if len(filtered) != 2 || filtered[0].Hash != "a" || filtered[1].Hash != "c" {
		t.Fatalf("artist query filtering wrong: %#v", filtered)
	}
}

func TestKeyboardShortcutRouting(t *testing.T) {
	store := testStore()
	key := func(mods ui.Modifiers, k ui.Key) bool {
		return HandleKeyEvent(store, ui.KeyEvent{Key: k, Mods: mods})
	}
	if !key(ui.Cmd, ui.KeyB) || store.SidebarOpen.Peek() {
		t.Fatalf("Cmd/Ctrl+B did not toggle the sidebar")
	}
	if !key(0, ui.KeyQ) || !store.QueueOpen.Peek() {
		t.Fatalf("Q did not toggle the queue")
	}
	if !key(0, ui.KeyF) || !store.FullscreenOpen.Peek() {
		t.Fatalf("F did not toggle fullscreen")
	}
	if !key(ui.Cmd, ui.KeyEqual) || store.LyricsFontSize.Peek() != 36 {
		t.Fatalf("lyrics font increase did not run")
	}
	if !key(ui.Cmd, ui.KeyMinus) || store.LyricsFontSize.Peek() != 32 {
		t.Fatalf("lyrics font decrease did not run")
	}
	if !key(ui.Cmd, ui.Key0) || store.LyricsFontSize.Peek() != 32 {
		t.Fatalf("lyrics font reset did not run")
	}
	store.PlainTextPage.Set(model.PlainTextPageState{PageIndex: 0, PageCount: 3})
	if !key(0, ui.KeyPageDown) || store.PlainTextPage.Peek().PageIndex != 1 {
		t.Fatalf("PageDown did not page lyrics forward")
	}
	if !key(0, ui.KeyPageUp) || store.PlainTextPage.Peek().PageIndex != 0 {
		t.Fatalf("PageUp did not page lyrics back")
	}
	store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogInput, Input: &uistate.InputDialog{Title: "x"}})
	if !key(0, ui.KeyEscape) || store.ActiveDialog.Peek().Kind != uistate.DialogNone {
		t.Fatalf("Escape did not close the active dialog")
	}
	if key(0, ui.KeyX) {
		t.Fatalf("unbound key was handled")
	}
}

func TestBuildAppMenuContainsDesktopSections(t *testing.T) {
	store := testStore()
	menu := BuildAppMenu(store, nil)
	labels := make([]string, 0)
	for _, item := range menu.Items() {
		labels = append(labels, item.Label)
	}
	for _, want := range []string{"File", "Playback", "View"} {
		found := false
		for _, label := range labels {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("application menu is missing %q in %#v", want, labels)
		}
	}
}
