package shell

import (
	"runtime"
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
	chrome, ok := tester.Find("Window chrome")
	if !ok {
		t.Fatalf("window chrome is missing")
	}
	if got, want := chrome.H, float32(35.75); got != want {
		t.Fatalf("desktop chrome height = %v, want %v", got, want)
	}
	title, ok := tester.Find("OpenKara")
	if !ok {
		t.Fatalf("desktop chrome did not render the far-left title")
	}
	if title.X > 40 {
		t.Fatalf("desktop title is not at the far left: rect %#v", title)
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
	if err := tester.Click("Toggle queue"); err == nil {
		t.Fatalf("chrome still has a queue button not present in the real toolbar")
	}
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click settings: %v", err)
	}
	if !store.SettingsOpen.Peek() {
		t.Fatalf("settings button did not open settings")
	}
}

func TestWindowChromeMacHasEmptyCenterDragRegion(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS chrome is only used on darwin")
	}
	store := testStore()
	tester := ui.NewTester(func() { WindowChrome(store, ChromeSlots{}) }, 900, 90)
	defer tester.Close()
	tester.Frame()
	chrome, ok := tester.Find("Window chrome")
	if !ok {
		t.Fatalf("window chrome is missing")
	}
	if got, want := chrome.H, float32(48); got != want {
		t.Fatalf("mac chrome height = %v, want %v", got, want)
	}
	if tester.HasExactText("OpenKara") {
		t.Fatalf("mac chrome renders centered title text")
	}
	toggle, ok := tester.Find("Toggle sidebar")
	if !ok {
		t.Fatalf("sidebar toggle is missing")
	}
	if got, want := toggle.X, float32(91); got < want-1 || got > want+1 {
		t.Fatalf("sidebar toggle x = %v, want traffic-light safe inset %v", got, want)
	}
	for _, label := range []string{"Import", "Settings"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("mac chrome missing clickable %q: %v", label, err)
		}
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
	if !tester.HasText("No tracks yet") || !tester.HasText("Import Music") {
		t.Fatalf("empty library state is missing")
	}
	if tester.HasText("No music yet") || tester.HasText("Import Files") || tester.HasText("Separate All") {
		t.Fatalf("empty library renders obsolete copy or the hidden batch footer")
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
	if tester.HasText("LOCAL MUSIC") {
		t.Fatalf("active playlist mode still renders the local-music sort header")
	}
	if !tester.HasText("PLAYLISTS") {
		t.Fatalf("active playlist mode must keep the playlists section")
	}
	if err := tester.Click("Back to library"); err != nil {
		t.Fatalf("click playlist back button: %v", err)
	}
	if store.ActivePlaylistID.Peek() != "" {
		t.Fatalf("back did not clear the active playlist")
	}
}

func TestSidebarBatchFooterVisibility(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if tester.HasText("Separate All") || tester.HasText("Upgrade All to 4-stem") {
		t.Fatalf("batch footer is visible with an empty library")
	}
	seedSongs(store)
	tester.Frame()
	if !tester.HasText("Separate All") {
		t.Fatalf("batch footer is missing with separable songs")
	}
	store.HideBatchSeparate.Set(true)
	tester.Frame()
	if tester.HasText("Separate All") {
		t.Fatalf("batch footer ignores hideBatchSeparate")
	}
}

func TestAlphabetRailRenderConditions(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if tester.HasExactText("Z") {
		t.Fatalf("alphabet rail rendered in non-alphabetical recent sort")
	}
	store.SortMode.Set(config.LibrarySortTitleAsc)
	tester.Frame()
	if !tester.HasExactText("Z") {
		t.Fatalf("alphabet rail missing for alphabetical sort at desktop width")
	}
	alpha, ok := tester.Find("Alpha")
	if !ok {
		t.Fatalf("alpha row is missing")
	}
	beta, ok := tester.Find("Beta")
	if !ok {
		t.Fatalf("beta row is missing")
	}
	if alpha.H < 53.5 || alpha.H > 54.5 {
		t.Fatalf("song row height = %v, want the measured 54px compact row", alpha.H)
	}
	if gap := beta.Y - (alpha.Y + alpha.H); gap < 3.5 || gap > 4.5 {
		t.Fatalf("song row gap = %v, want 4px", gap)
	}
	rail, ok := tester.Find("Alphabet rail")
	if !ok {
		t.Fatalf("alphabet rail element is missing")
	}
	footer, ok := tester.Find("Separate All")
	if !ok {
		t.Fatalf("batch footer is missing")
	}
	if rail.Y+rail.H >= footer.Y {
		t.Fatalf("alphabet rail escapes onto the batch footer: rail=%#v footer=%#v", rail, footer)
	}
	store.SearchQuery.Set("no matching song")
	tester.Frame()
	if tester.HasExactText("Z") || !tester.HasText("No tracks yet") {
		t.Fatalf("alphabet rail rendered with zero filtered songs")
	}
	store.SearchQuery.Set("")
	store.ActivePlaylistID.Set("p1")
	tester.Frame()
	if tester.HasExactText("Z") {
		t.Fatalf("alphabet rail rendered in playlist mode")
	}
}

func TestBatchFooterPlanMatchesMainRules(t *testing.T) {
	song := model.Song{Hash: "song"}
	drums := "drums.ogg"
	statuses := map[string]model.SeparationStatus{}
	plan := planBatchFooter([]model.Song{song}, statuses, false, false, model.StemModeFour, model.BatchSeparationStatus{})
	if plan.Hide || plan.ShowUpgrade {
		t.Fatalf("unseparated separable song should show Separate All: %#v", plan)
	}
	plan = planBatchFooter(nil, statuses, false, false, model.StemModeFour, model.BatchSeparationStatus{})
	if !plan.Hide {
		t.Fatalf("zero separable songs should hide the idle button")
	}
	statuses["song"] = model.SeparationStatus{SongID: "song", State: model.SeparationCompleted}
	plan = planBatchFooter([]model.Song{song}, statuses, false, false, model.StemModeFour, model.BatchSeparationStatus{})
	if plan.Hide || !plan.ShowUpgrade {
		t.Fatalf("two-stem library in four-stem mode should offer upgrade: %#v", plan)
	}
	plan = planBatchFooter([]model.Song{song}, statuses, false, true, model.StemModeFour, model.BatchSeparationStatus{})
	if !plan.Hide {
		t.Fatalf("hideUpgradeAll should hide the upgrade button")
	}
	statuses["song"] = model.SeparationStatus{SongID: "song", State: model.SeparationCompleted, StemPaths: model.StemPaths{Drums: &drums}}
	plan = planBatchFooter([]model.Song{song}, statuses, false, false, model.StemModeFour, model.BatchSeparationStatus{})
	if !plan.Hide {
		t.Fatalf("fully separated matching library should hide the idle button")
	}
}

func TestSearchOfferAppearsOnlyForCapableSources(t *testing.T) {
	store := testStore()
	version := "1.0.0"
	store.StreamingSources.Set([]model.StreamingSource{{
		SourceID: "source", Name: "Source", Enabled: true, Loaded: true, State: model.SourceReady,
		InstalledVersion: &version, Manifest: &model.SourceManifest{Capabilities: []string{"search"}},
	}})
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if tester.HasText("Search online sources") {
		t.Fatalf("search-source offer rendered without a query")
	}
	store.SearchQuery.Set("alpha")
	tester.Frame()
	if !tester.HasText("Search online sources for “alpha”") {
		t.Fatalf("search-source offer is missing")
	}
	if err := tester.Click("Search online sources"); err != nil {
		t.Fatalf("click search-source offer: %v", err)
	}
	if store.ActiveView.Peek() != uistate.ViewGlobalSearch {
		t.Fatalf("search-source offer opened %v, want global search", store.ActiveView.Peek())
	}
}

func TestSidebarResizeKeyboardAndVisualHandle(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	handle, ok := tester.Find("Resize sidebar")
	if !ok {
		t.Fatalf("sidebar resize handle is missing")
	}
	if got, want := handle.W, float32(4.875); got != want {
		t.Fatalf("resize handle width = %v, want %v", got, want)
	}
	if err := tester.Focus("Resize sidebar"); err != nil {
		t.Fatalf("focus resize handle: %v", err)
	}
	tester.Key(0, ui.KeyLeft)
	if got, want := store.SidebarWidth.Peek(), float32(244); got != want {
		t.Fatalf("after ArrowLeft width = %v, want %v", got, want)
	}
	tester.Key(0, ui.KeyEnd)
	if got, want := store.SidebarWidth.Peek(), float32(uistate.SidebarMaxWidth); got != want {
		t.Fatalf("after End width = %v, want %v", got, want)
	}
}

func TestAlphabetBucketAndBatchCompletionLabels(t *testing.T) {
	if got := alphabetBucket("Émile"); got != "E" {
		t.Fatalf("accented bucket = %q, want E", got)
	}
	if got := alphabetBucket("123"); got != "#" {
		t.Fatalf("numeric bucket = %q, want #", got)
	}
	batch := model.BatchSeparationStatus{Total: 4, Completed: 2, Skipped: 1, Failed: 1}
	if got, want := batchCompletionLabel(batch), "Separation complete: 2 done, 1 skipped, 1 failed"; got != want {
		t.Fatalf("completion label = %q, want %q", got, want)
	}
	if batchSeparationInProgress(batch) {
		t.Fatalf("batch with every song completed, skipped or failed still counts as running")
	}
	batch.Failed = 0
	if got, want := batchCompletionLabel(batch), "Separation complete: 2 done, 1 skipped"; got != want {
		t.Fatalf("completion label without failures = %q, want %q", got, want)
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
