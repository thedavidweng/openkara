package settings

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func testStore(t *testing.T) *appstate.Store {
	t.Helper()
	return appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, func(fn func()) { fn() })
}

func frame(t *testing.T, tester *ui.Tester) {
	t.Helper()
	tester.Advance(20 * time.Millisecond)
}

func openSettings(t *testing.T, store *appstate.Store) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func() { View(store) }, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	if !tester.HasText("Library") {
		t.Fatalf("settings view did not render; texts: %v", tester.Texts())
	}
	return tester
}

func TestSettingsWindowHasFiveSourceListPages(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	for _, page := range []string{"Library", "Online Sources", "Separation", "Playback", "General"} {
		if !tester.HasText(page) {
			t.Fatalf("source-list page %q missing; texts: %v", page, tester.Texts())
		}
	}
	if tester.HasText("×") {
		t.Fatalf("settings content must not duplicate the native window close button")
	}
}

func TestSettingsViewSwitchesAllPages(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	cases := []struct {
		nav     string
		tab     appstate.SettingsTab
		content string
	}{
		{"Online Sources", appstate.SettingsTabOnlineSources, "Installed"},
		{"Separation", appstate.SettingsTabSeparation, "Default separation"},
		{"Playback", appstate.SettingsTabPlayback, "Equalizer"},
		{"General", appstate.SettingsTabGeneral, "Reset and delete"},
	}
	for _, tc := range cases {
		if err := tester.Click(tc.nav); err != nil {
			t.Fatalf("click nav %q: %v", tc.nav, err)
		}
		frame(t, tester)
		if store.SettingsTab.Peek() != tc.tab {
			t.Fatalf("tab = %q, want %q", store.SettingsTab.Peek(), tc.tab)
		}
		if !tester.HasText(tc.content) {
			t.Fatalf("page %q content %q missing; texts: %v", tc.nav, tc.content, tester.Texts())
		}
	}
}

func libraryFixture(store *appstate.Store) {
	active := "lib-active"
	other := "lib-other"
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries: []model.RegisteredLibrary{
				{Kind: model.LibraryKindLocal, ID: active, DisplayName: "OpenKara", RootPath: "/music"},
				{Kind: model.LibraryKindLocal, ID: other, DisplayName: "Archive", RootPath: "/archive"},
			},
		},
	})
}

func TestLibraryRowsShowLocationActiveAndUseAction(t *testing.T) {
	store := testStore(t)
	libraryFixture(store)
	tester := openSettings(t, store)
	for _, text := range []string{"OpenKara", "/music", "Active", "Archive", "/archive", "Use", "Add library…"} {
		if !tester.HasText(text) {
			t.Fatalf("library row text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestUnifiedAddLibraryFlowOffersAllChoices(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("Add library…"); err != nil {
		t.Fatalf("open add-library flow: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Folder on this computer", "Google Drive", "Dropbox", "WebDAV", "This folder is synced by another app"} {
		if !tester.HasText(text) {
			t.Fatalf("add-library choice %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestPlaybackPageShowsEQCrossfadeAndOutput(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("Playback"); err != nil {
		t.Fatalf("open playback: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Equalizer", "Crossfade", "Output device", "System default", "Bass", "Treble"} {
		if !tester.HasText(text) {
			t.Fatalf("playback text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestGeneralPageSections(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("General"); err != nil {
		t.Fatalf("open general: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Language", "Appearance", "About", "Copy debug info", "Reset and delete", "Delete runtime"} {
		if !tester.HasText(text) {
			t.Fatalf("general text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestOnboardingStartsWithLanguageThenUsesAddLibraryFlow(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { LibrarySetupView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)
	if !tester.HasText("Choose a language") || !tester.HasText("English") {
		t.Fatalf("language step missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("English"); err != nil {
		t.Fatalf("choose English: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Set up your karaoke library", "Folder on this computer", "Google Drive", "WebDAV"} {
		if !tester.HasText(text) {
			t.Fatalf("library setup text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestMissingLibraryRecoveryNamesPathAndActions(t *testing.T) {
	store := testStore(t)
	path := "/missing/library"
	store.LibraryStatus.Set(appstate.LibraryStatus{Ready: true, Registry: model.LibraryRegistrySnapshot{
		ActiveLibraryUnavailable: &model.ActiveLibraryUnavailable{Path: path, Reason: "not_found"},
	}})
	tester := ui.NewTester(func() { MissingLibraryRecoveryView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)
	for _, text := range []string{"Your library could not be found", path, "Try again", "Locate library…", "Create new library…"} {
		if !tester.HasText(text) {
			t.Fatalf("recovery text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func renderDialog(t *testing.T, store *appstate.Store, dialog appstate.ActiveDialogState) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func() { DialogHost(store) }, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	store.ShowDialog(dialog)
	frame(t, tester)
	return tester
}

func TestDialogHostConfirmation(t *testing.T) {
	store := testStore(t)
	confirmed := false
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogConfirmation, Confirmation: &appstate.ConfirmationDialog{
		Title: "Delete everything?", Message: "This cannot be undone.", ConfirmLabel: "Delete", Danger: true, OnConfirm: func() { confirmed = true },
	}})
	if !tester.HasText("Delete everything?") {
		t.Fatalf("confirmation title missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Delete"); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	frame(t, tester)
	if !confirmed || store.ActiveDialog.Peek().Kind != appstate.DialogNone {
		t.Fatalf("confirm did not run and close: confirmed=%v kind=%v", confirmed, store.ActiveDialog.Peek().Kind)
	}
}

func TestDialogHostInput(t *testing.T) {
	store := testStore(t)
	var submitted string
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogInput, Input: &appstate.InputDialog{
		Title: "Rename playlist", Value: "Old name", SubmitLabel: "Save", OnSubmit: func(v string) { submitted = v },
	}})
	if err := tester.Click("Save"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	frame(t, tester)
	if submitted != "Old name" {
		t.Fatalf("submitted = %q, want seeded value", submitted)
	}
}

func TestDialogHostMergedSongInfoEdit(t *testing.T) {
	store := testStore(t)
	title, artist := "Test Song", "Test Artist"
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogSongEdit, SongEdit: &appstate.SongEditDialog{
		Song: model.Song{Hash: "hash-1", Title: &title, Artist: &artist},
	}})
	for _, text := range []string{"Song info", "Title", "Artist", "Instrumental", "Save"} {
		if !tester.HasText(text) {
			t.Fatalf("song info text %q missing; texts: %v", text, tester.Texts())
		}
	}
	if err := tester.Click("Save"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	frame(t, tester)
	if store.ActiveDialog.Peek().Kind != appstate.DialogNone {
		t.Fatalf("song info should close on save")
	}
}

func TestDialogHostSongInfoProperties(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogSongProperties, SongProperties: &appstate.SongPropertiesDialog{SongID: "hash-1"}})
	if !tester.HasText("Song info") {
		t.Fatalf("song info properties title missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostLyricsEdit(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogLyricsEdit, LyricsEdit: &appstate.LyricsEditDialog{SongID: "hash-1", Text: "[00:01.00]hello"}})
	for _, text := range []string{"Edit Lyrics", "Import lyrics file…"} {
		if !tester.HasText(text) {
			t.Fatalf("lyrics text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestDialogHostLibraryDecisionHasFileManagerChoices(t *testing.T) {
	store := testStore(t)
	songTitle := "Lib Song"
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogLibraryDecision, LibraryDecision: &appstate.LibraryDecisionDialog{
		Conflict: model.ImportConflictPrompt{SourceID: "src", Library: model.LibraryDecisionMeta{Title: &songTitle, Format: "mp3"}, Incoming: model.LibraryDecisionMeta{Title: &songTitle, Format: "flac"}},
	}})
	for _, text := range []string{"File already exists", "Keep existing", "Replace existing", "Apply to remaining"} {
		if !tester.HasText(text) {
			t.Fatalf("decision text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestDialogHostPlayableMatch(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogPlayableMatch, PlayableMatch: &appstate.PlayableMatchDialog{
		SongID: "hash-1",
		Match:  &model.PlayableMatch{Candidates: []model.StreamingTrack{{SourceID: "Source One", RemoteTrackID: "t1", Title: "Song", Artist: "Artist"}}},
	}})
	for _, text := range []string{"Choose a playable version", "Source One", "Import"} {
		if !tester.HasText(text) {
			t.Fatalf("playable-match text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestDialogHostSingerPickerAndIntegrityReport(t *testing.T) {
	store := testStore(t)
	store.Rotation.Set(model.RotationState{SingerNames: []string{"Alice", "Bob"}})
	singerTester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogSingerPicker, SingerPicker: &appstate.SingerPickerDialog{QueueEntryID: "q1"}})
	if !singerTester.HasText("Alice") || !singerTester.HasText("Bob") {
		t.Fatalf("known singers missing; texts: %v", singerTester.Texts())
	}
	store.CloseDialog()
	frame(t, singerTester)

	reportTester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogIntegrityReport, IntegrityReport: &appstate.IntegrityReportDialog{
		Report: &model.IntegrityReport{CheckedLocalSongs: 12, OrphanedManagedFiles: []string{"/tmp/orphan.mp3"}},
	}})
	if !reportTester.HasText("Library Integrity Report") || !reportTester.HasText("/tmp/orphan.mp3") {
		t.Fatalf("integrity report missing; texts: %v", reportTester.Texts())
	}
}

func TestDialogHostSourceInstallConfirmationShowsTrustFacts(t *testing.T) {
	store := testStore(t)
	version := "1.2.3"
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogSourceMarket, SourceMarket: &appstate.SourceMarketDialog{
		Entry: &model.SourceMarketEntry{RegistryID: "official", PackageID: "example-source", Name: "Example Source", License: "MIT", InstallableVersion: &version, Versions: []model.MarketVersion{{Version: version, Size: 1024, Capabilities: []string{"library.write"}, MediaOrigins: []string{"media.example.com"}}}},
	}})
	for _, text := range []string{"Install Example Source", "MIT", "media.example.com", "library.write", "Install package"} {
		if !tester.HasText(text) {
			t.Fatalf("source-install text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestDialogHostCdgImportChoice(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, appstate.ActiveDialogState{Kind: appstate.DialogCdgImportChoice, CdgImportChoice: &appstate.CdgImportChoiceDialog{
		AudioPaths: []string{"/music/song.mp3"}, CdgPaths: []string{"/music/song.cdg"},
	}})
	for _, text := range []string{"Skip CD+G pairing", "Pair with matching audio"} {
		if !tester.HasText(text) {
			t.Fatalf("cdg choice text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestBannerHostBootstrapStates(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapOutdated})
	frame(t, tester)
	if !tester.HasText("The installed model file is from an older release and cannot be used.") {
		t.Fatalf("outdated model banner missing; texts: %v", tester.Texts())
	}
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	frame(t, tester)
	if tester.HasText("The installed model file is from an older release and cannot be used.") {
		t.Fatalf("model banner should clear once ready")
	}
}

func TestWatchChangesSkipsInitialValue(t *testing.T) {
	value := ui.NewSignal(false)
	calls := 0
	tester := ui.NewTester(func() {
		watchChanges(value.Get, func(bool, bool) { calls++ })
		ui.Box()
	}, 100, 100)
	defer tester.Close()
	frame(t, tester)
	if calls != 0 {
		t.Fatalf("watchChanges replayed the initial value")
	}
	value.Set(true)
	frame(t, tester)
	if calls != 1 {
		t.Fatalf("watchChanges calls = %d, want 1", calls)
	}
}
