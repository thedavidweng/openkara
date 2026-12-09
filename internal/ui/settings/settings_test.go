package settings

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func testStore(t *testing.T) *uistate.AppStore {
	t.Helper()
	store := uistate.NewAppStore(&contracts.RuntimeServices{
		I18n: i18n.Must("en"),
	}, func(fn func()) { fn() })
	return store
}

type settingsSeparatorStub struct {
	contracts.SeparatorService
}

func (settingsSeparatorStub) ModelStatus(_ context.Context, variant *model.ModelVariant) (model.ModelStatus, error) {
	mv := model.ModelVariantHtdemucs
	if variant != nil {
		mv = *variant
	}
	status := model.ModelStatus{Variant: string(mv)}
	if mv == model.ModelVariantHtdemucs {
		size := uint64(1_000_000)
		status.Downloaded = true
		status.FileSizeBytes = &size
	}
	return status, nil
}

type recordingSettingsSeparatorStub struct {
	settingsSeparatorStub
	calls chan model.ModelVariant
}

func (s recordingSettingsSeparatorStub) ModelStatus(ctx context.Context, variant *model.ModelVariant) (model.ModelStatus, error) {
	mv := model.ModelVariantHtdemucs
	if variant != nil {
		mv = *variant
	}
	s.calls <- mv
	return s.settingsSeparatorStub.ModelStatus(ctx, variant)
}

func frame(t *testing.T, tester *ui.Tester) {
	t.Helper()
	tester.Advance(20 * time.Millisecond)
}

func TestLibrarySetupViewRendersLanguageStep(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { LibrarySetupView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)

	if !tester.HasText("Choose a language") {
		t.Fatalf("language step title missing; texts: %v", tester.Texts())
	}
	for _, name := range []string{"English", "Deutsch", "日本語"} {
		if !tester.HasText(name) {
			t.Fatalf("locale %q missing from selector", name)
		}
	}
}

func TestLibrarySetupViewLanguageSelectionAndAdvance(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { LibrarySetupView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)

	if err := tester.Click("Deutsch"); err != nil {
		t.Fatalf("click Deutsch: %v", err)
	}
	frame(t, tester)
	if store.Locale.Peek() != "de" {
		t.Fatalf("locale = %q, want de", store.Locale.Peek())
	}

	// The real setup flow advances immediately after choosing a language,
	// with the library step already retranslated live.
	if !tester.HasText("Neue Bibliothek erstellen") && !tester.HasText("Create new library") {
		t.Fatalf("folder step missing after advance; texts: %v", tester.Texts())
	}
}

func TestLibrarySetupViewLanguageSearchFilters(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { LibrarySetupView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)

	if err := tester.Focus("Search"); err == nil {
		tester.Type("engl")
		frame(t, tester)
		if !tester.HasText("English") {
			t.Fatalf("English should match the filter")
		}
		if tester.HasText("Deutsch") {
			t.Fatalf("Deutsch should be filtered out")
		}
	} else {
		t.Skipf("search field not focusable by label: %v", err)
	}
}

func TestMissingLibraryRecoveryViewRenders(t *testing.T) {
	store := testStore(t)
	path := "/missing/library"
	store.LibraryStatus.Set(uistate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryUnavailable: &model.ActiveLibraryUnavailable{Path: path, Reason: "not_found"},
		},
	})
	tester := ui.NewTester(func() { MissingLibraryRecoveryView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)

	if !tester.HasText("Your library could not be found") {
		t.Fatalf("recovery title missing; texts: %v", tester.Texts())
	}
	if !tester.HasText(path) {
		t.Fatalf("missing path not displayed")
	}
	for _, action := range []string{"Try again", "Locate library…"} {
		if !tester.HasText(action) {
			t.Fatalf("recovery action %q missing", action)
		}
	}

	// Retry with no services wired must not panic.
	if err := tester.Click("Try again"); err != nil {
		t.Fatalf("click retry: %v", err)
	}
	frame(t, tester)
}

func TestSettingsOverlayHiddenWhenClosed(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { SettingsOverlay(store) }, 1100, 800)
	defer tester.Close()
	frame(t, tester)
	if tester.HasText("Preferences") {
		t.Fatalf("overlay should be hidden while SettingsOpen is false")
	}
}

func openSettings(t *testing.T, store *uistate.AppStore) *ui.Tester {
	t.Helper()
	store.SettingsOpen.Set(true)
	tester := ui.NewTester(func() { SettingsOverlay(store) }, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	if !tester.HasText("Preferences") {
		t.Fatalf("settings overlay did not open; texts: %v", tester.Texts())
	}
	return tester
}

func TestSettingsOverlaySwitchesAllTabs(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)

	if !tester.HasText("Karaoke Library") {
		t.Fatalf("library page should render by default; texts: %v", tester.Texts())
	}

	cases := []struct {
		nav     string
		tab     uistate.SettingsTab
		content string
	}{
		{"Online Sources", uistate.SettingsTabOnlineSources, "Streaming Sources"},
		{"Separation", uistate.SettingsTabSeparation, "Stem Separation Mode"},
		{"Playback", uistate.SettingsTabPlayback, "Equalizer"},
		{"General", uistate.SettingsTabGeneral, "Danger Zone"},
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

func TestSettingsPlaybackEQScaleMidpointIsCentered(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("Playback"); err != nil {
		t.Fatalf("open playback settings: %v", err)
	}
	frame(t, tester)
	minimum, ok := tester.Find("-12 dB")
	if !ok {
		t.Fatalf("minimum gain label missing")
	}
	neutral, ok := tester.Find("0")
	if !ok {
		t.Fatalf("neutral gain label missing")
	}
	maximum, ok := tester.Find("+12 dB")
	if !ok {
		t.Fatalf("maximum gain label missing")
	}
	center := func(r ui.Rect) float32 { return r.X + r.W/2 }
	leftToMiddle := center(neutral) - center(minimum)
	middleToRight := center(maximum) - center(neutral)
	if diff := leftToMiddle - middleToRight; diff < -1 || diff > 1 {
		t.Fatalf("EQ scale midpoint is off-center: minimum=%#v neutral=%#v maximum=%#v spacing=%v/%v", minimum, neutral, maximum, leftToMiddle, middleToRight)
	}
}

func TestSettingsOverlayNavTurnsHorizontalBelowContainerBreakpoint(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)

	libraryWide, ok := tester.Find("Library")
	if !ok {
		t.Fatalf("library nav missing")
	}
	onlineWide, _ := tester.Find("Online Sources")
	if onlineWide.Y <= libraryWide.Y {
		t.Fatalf("wide layout should keep nav vertical: library=%v online=%v", libraryWide, onlineWide)
	}

	tester.Resize(600, 800)
	frame(t, tester)
	frame(t, tester)
	libraryNarrow, _ := tester.Find("Library")
	onlineNarrow, _ := tester.Find("Online Sources")
	if onlineNarrow.X <= libraryNarrow.X {
		t.Fatalf("narrow layout should put nav items side by side: library=%v online=%v", libraryNarrow, onlineNarrow)
	}
	if onlineNarrow.Y != libraryNarrow.Y {
		t.Fatalf("horizontal nav items should share a row: library=%v online=%v", libraryNarrow, onlineNarrow)
	}
}

func TestSettingsOverlayKeyboardRoving(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)

	if err := tester.Focus("Online Sources"); err != nil {
		t.Skipf("nav button not focusable: %v", err)
	}
	tester.Key(0, ui.KeyDown)
	frame(t, tester)
	if store.SettingsTab.Peek() == uistate.SettingsTabLibrary {
		t.Fatalf("arrow down should move the tab selection off the first tab")
	}
}

func TestSettingsOverlayEscapeCloses(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)

	tester.Key(0, ui.KeyEscape)
	frame(t, tester)
	if store.SettingsOpen.Peek() {
		t.Fatalf("escape should close the settings overlay")
	}
	frame(t, tester)
	if tester.HasText("Preferences") {
		t.Fatalf("overlay should be hidden after escape")
	}
}

func TestSettingsOverlayGeneralPageControls(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)

	if err := tester.Click("General"); err != nil {
		t.Fatalf("click general: %v", err)
	}
	frame(t, tester)
	for _, content := range []string{"Language", "Appearance", "Output Device", "About", "Danger Zone"} {
		if !tester.HasText(content) {
			t.Fatalf("general page missing %q; texts: %v", content, tester.Texts())
		}
	}
}

func TestSettingsLibraryRowHasDisconnectAndDeleteActions(t *testing.T) {
	store := testStore(t)
	libraryID := "lib-1"
	store.LibraryStatus.Set(uistate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &libraryID,
			Libraries:       []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, DisplayName: "OpenKara", RootPath: "/music"}},
		},
	})
	tester := openSettings(t, store)

	if err := tester.Click("Disconnect repository"); err != nil {
		t.Fatalf("disconnect action missing: %v", err)
	}
	frame(t, tester)
	if store.ActiveDialog.Peek().Kind != uistate.DialogConfirmation {
		t.Fatalf("disconnect should open a confirmation dialog, got %v", store.ActiveDialog.Peek().Kind)
	}
	store.CloseDialog()
	frame(t, tester)

	if err := tester.Click("Delete repository"); err != nil {
		t.Fatalf("delete action missing: %v", err)
	}
	frame(t, tester)
	if store.ActiveDialog.Peek().Kind != uistate.DialogInput {
		t.Fatalf("delete should open the type-to-confirm input dialog, got %v", store.ActiveDialog.Peek().Kind)
	}
}

func TestSettingsOnlineSourcesInstalledUpdateHeader(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("Online Sources"); err != nil {
		t.Fatalf("click online sources: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Official sources update automatically when an update needs no new access. Other updates wait for you.") {
		t.Fatalf("source update notice missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Check for updates"); err != nil {
		t.Fatalf("check-for-updates action missing: %v", err)
	}
}

func TestSettingsSliderFillRange(t *testing.T) {
	if _, _, ok := uikit.CompactSliderFillRange(-12, 12, 0); ok {
		t.Fatalf("zero-centered bipolar slider should have no fill at neutral")
	}
	from, to, ok := uikit.CompactSliderFillRange(-12, 12, 6)
	if !ok || from != 0.5 || to != 0.75 {
		t.Fatalf("positive bipolar fill = %v/%v/%v, want 0.5/0.75/true", from, to, ok)
	}
	from, to, ok = uikit.CompactSliderFillRange(-12, 12, -6)
	if !ok || from != 0.25 || to != 0.5 {
		t.Fatalf("negative bipolar fill = %v/%v/%v, want 0.25/0.5/true", from, to, ok)
	}
	from, to, ok = uikit.CompactSliderFillRange(500, 10000, 5250)
	if !ok || from != 0 || to != 0.5 {
		t.Fatalf("monopolar fill = %v/%v/%v, want 0/0.5/true", from, to, ok)
	}
}

func TestSettingsOverlaySeparationPageControls(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)

	if err := tester.Click("Separation"); err != nil {
		t.Fatalf("click separation: %v", err)
	}
	frame(t, tester)
	for _, content := range []string{"Stem Separation Mode", "AI Model", "ONNX Runtime", "Hardware Acceleration"} {
		if !tester.HasText(content) {
			t.Fatalf("separation page missing %q; texts: %v", content, tester.Texts())
		}
	}
}

func TestSettingsSeparationModelStatusIsNotDuplicated(t *testing.T) {
	queued := make(chan func(), 100)
	calls := make(chan model.ModelVariant, 4)
	store := uistate.NewAppStore(&contracts.RuntimeServices{
		I18n:      i18n.Must("en"),
		Separator: recordingSettingsSeparatorStub{calls: calls},
	}, func(fn func()) { queued <- fn })
	pump := func() {
		for {
			select {
			case fn := <-queued:
				fn()
			default:
				return
			}
		}
	}
	tester := openSettings(t, store)

	seen := map[model.ModelVariant]bool{}
	for deadline := time.Now().Add(time.Second); len(seen) < 2 && time.Now().Before(deadline); {
		pump()
		select {
		case mv := <-calls:
			seen[mv] = true
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if !seen[model.ModelVariantHtdemucs] || !seen[model.ModelVariantHtdemucsFT] {
		t.Fatalf("model statuses were not prefetched when settings opened; seen %v", seen)
	}

	if err := tester.Click("Separation"); err != nil {
		t.Fatalf("click separation: %v", err)
	}

	downloaded := 0
	for range 100 {
		pump()
		frame(t, tester)
		downloaded = 0
		for _, text := range tester.Texts() {
			if strings.HasPrefix(text, "Downloaded (") {
				downloaded++
			}
		}
		if downloaded > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if downloaded != 1 {
		t.Fatalf("downloaded model status rendered %d times, want once; texts: %v", downloaded, tester.Texts())
	}
	if !tester.HasText("Check for updates") {
		t.Fatalf("model update check button missing; texts: %v", tester.Texts())
	}
}

func renderDialog(t *testing.T, store *uistate.AppStore, dialog uistate.ActiveDialogState) *ui.Tester {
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
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogConfirmation,
		Confirmation: &uistate.ConfirmationDialog{
			Title:        "Delete everything?",
			Message:      "This cannot be undone.",
			ConfirmLabel: "Delete",
			Danger:       true,
			OnConfirm:    func() { confirmed = true },
		},
	})
	if !tester.HasText("Delete everything?") {
		t.Fatalf("confirmation title missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Delete"); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	frame(t, tester)
	if !confirmed {
		t.Fatalf("confirm action did not run")
	}
	if store.ActiveDialog.Peek().Kind != uistate.DialogNone {
		t.Fatalf("dialog should close after confirm")
	}
}

func TestDialogHostInput(t *testing.T) {
	store := testStore(t)
	var submitted string
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogInput,
		Input: &uistate.InputDialog{
			Title:       "Rename playlist",
			Value:       "Old name",
			SubmitLabel: "Save",
			OnSubmit:    func(v string) { submitted = v },
		},
	})
	if !tester.HasText("Rename playlist") {
		t.Fatalf("input dialog title missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Save"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	frame(t, tester)
	if submitted != "Old name" {
		t.Fatalf("submitted = %q, want the seeded value", submitted)
	}
}

func TestDialogHostSongEdit(t *testing.T) {
	store := testStore(t)
	title, artist := "Test Song", "Test Artist"
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogSongEdit,
		SongEdit: &uistate.SongEditDialog{
			Song: model.Song{Hash: "hash-1", Title: &title, Artist: &artist},
		},
	})
	if !tester.HasText("Edit Song Info") {
		t.Fatalf("song edit title missing; texts: %v", tester.Texts())
	}
	// Save with nil services must close cleanly and not panic.
	if err := tester.Click("Save"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	frame(t, tester)
	if store.ActiveDialog.Peek().Kind != uistate.DialogNone {
		t.Fatalf("song edit should close on save")
	}
}

func TestDialogHostSongProperties(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind:           uistate.DialogSongProperties,
		SongProperties: &uistate.SongPropertiesDialog{SongID: "hash-1"},
	})
	if !tester.HasText("Song Properties") {
		t.Fatalf("properties title missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostLyricsEdit(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind:       uistate.DialogLyricsEdit,
		LyricsEdit: &uistate.LyricsEditDialog{SongID: "hash-1", Text: "[00:01.00]hello"},
	})
	if !tester.HasText("Edit Lyrics") {
		t.Fatalf("lyrics edit title missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostLibraryDecision(t *testing.T) {
	store := testStore(t)
	songTitle := "Lib Song"
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogLibraryDecision,
		LibraryDecision: &uistate.LibraryDecisionDialog{
			Conflict: model.ImportConflictPrompt{
				SourceID: "src",
				Library:  model.LibraryDecisionMeta{Title: &songTitle, Format: "mp3"},
				Incoming: model.LibraryDecisionMeta{Title: &songTitle, Format: "flac"},
			},
		},
	})
	if !tester.HasText("Library Decision") {
		t.Fatalf("decision title missing; texts: %v", tester.Texts())
	}
	if !tester.HasText("Keep Library Song") || !tester.HasText("Replace Library Song") {
		t.Fatalf("decision actions missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostPlayableMatch(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogPlayableMatch,
		PlayableMatch: &uistate.PlayableMatchDialog{
			SongID: "hash-1",
			Match: &model.PlayableMatch{
				Candidates: []model.StreamingTrack{
					{SourceID: "src", RemoteTrackID: "t1", Title: "Song", Artist: "Artist"},
				},
			},
		},
	})
	if !tester.HasText("Choose a playable version") {
		t.Fatalf("playable match title missing; texts: %v", tester.Texts())
	}
	if !tester.HasText("Artist") {
		t.Fatalf("candidate row missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostSingerPicker(t *testing.T) {
	store := testStore(t)
	store.Rotation.Set(model.RotationState{SingerNames: []string{"Alice", "Bob"}})
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind:         uistate.DialogSingerPicker,
		SingerPicker: &uistate.SingerPickerDialog{QueueEntryID: "q1"},
	})
	if !tester.HasText("Alice") || !tester.HasText("Bob") {
		t.Fatalf("known singers missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostIntegrityReport(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogIntegrityReport,
		IntegrityReport: &uistate.IntegrityReportDialog{
			Report: &model.IntegrityReport{
				CheckedLocalSongs:    12,
				OrphanedManagedFiles: []string{"/tmp/orphan.mp3"},
			},
		},
	})
	if !tester.HasText("Library Integrity Report") {
		t.Fatalf("integrity title missing; texts: %v", tester.Texts())
	}
	if !tester.HasText("/tmp/orphan.mp3") {
		t.Fatalf("orphan path missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostSourceAction(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogSourceAction,
		SourceAction: &uistate.SourceActionDialog{
			SourceID:     "src",
			Action:       "uninstall",
			Title:        "Uninstall source",
			Message:      "Tracks stay in your library.",
			ConfirmLabel: "Uninstall",
			Danger:       true,
		},
	})
	if !tester.HasText("Uninstall source") {
		t.Fatalf("source action title missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostSourceMarket(t *testing.T) {
	store := testStore(t)
	version := "1.2.3"
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogSourceMarket,
		SourceMarket: &uistate.SourceMarketDialog{
			Entry: &model.SourceMarketEntry{
				RegistryID:         "official",
				PackageID:          "example-source",
				Name:               "Example Source",
				License:            "MIT",
				InstallableVersion: &version,
				Versions:           []model.MarketVersion{{Version: version, Size: 1024}},
			},
		},
	})
	if !tester.HasText("Example Source") && !tester.HasText("Install Example Source") {
		t.Fatalf("market dialog content missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostRemoteWizardProviderChoice(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind:         uistate.DialogRemoteWizard,
		RemoteWizard: &uistate.RemoteWizardDialog{},
	})
	for _, provider := range []string{"Google Drive", "Dropbox", "WebDAV"} {
		if !tester.HasText(provider) {
			t.Fatalf("provider %q missing; texts: %v", provider, tester.Texts())
		}
	}
}

func TestDialogHostRemoteWizardWebDAVForm(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind:         uistate.DialogRemoteWizard,
		RemoteWizard: &uistate.RemoteWizardDialog{Provider: model.RemoteProviderWebDAV},
	})
	if !tester.HasText("Server URL") {
		t.Fatalf("webdav form missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostRegistryConfirm(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { DialogHost(store) }, 1100, 800)
	defer tester.Close()
	frame(t, tester)
	store.PendingRegistryURL.Set("https://registry.example.com/registry.json")
	frame(t, tester)
	if !tester.HasText("https://registry.example.com/registry.json") {
		t.Fatalf("registry url missing; texts: %v", tester.Texts())
	}
}

func TestDialogHostCdgImportChoice(t *testing.T) {
	store := testStore(t)
	tester := renderDialog(t, store, uistate.ActiveDialogState{
		Kind: uistate.DialogCdgImportChoice,
		CdgImportChoice: &uistate.CdgImportChoiceDialog{
			AudioPaths: []string{"/music/song.mp3"},
			CdgPaths:   []string{"/music/song.cdg"},
		},
	})
	if !tester.HasText("Skip CD+G pairing") {
		t.Fatalf("cdg choice actions missing; texts: %v", tester.Texts())
	}
}

func TestBannerHostExplicitBanner(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)

	store.ShowBanner(&uistate.BannerState{
		Kind:    uistate.BannerWarning,
		Title:   "Library missing",
		Message: "Reconnect the drive.",
	})
	frame(t, tester)
	if !tester.HasText("Library missing") {
		t.Fatalf("explicit banner missing; texts: %v", tester.Texts())
	}

	store.ShowBanner(nil)
	frame(t, tester)
	if tester.HasText("Library missing") {
		t.Fatalf("banner should clear")
	}
}

func TestBannerHostModelBootstrapStates(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)

	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapOutdated})
	frame(t, tester)
	if !tester.HasText("The installed model file is from an older release and cannot be used.") {
		t.Fatalf("outdated banner missing; texts: %v", tester.Texts())
	}

	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	frame(t, tester)
	if tester.HasText("The installed model file is from an older release and cannot be used.") {
		t.Fatalf("banner should clear once the model is ready")
	}
}

func TestBannerHostUpdateAvailable(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)

	store.UpdateAvailable.Set(&events.UpdateAvailableEvent{Version: "9.9.9"})
	frame(t, tester)
	if !tester.HasText("9.9.9") {
		t.Fatalf("update banner missing; texts: %v", tester.Texts())
	}
}

func TestBannerHostRuntimeStates(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)

	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeCandidateReadyRestartRequired})
	frame(t, tester)
	if !tester.HasText("A runtime update is ready") {
		t.Fatalf("runtime restart banner missing; texts: %v", tester.Texts())
	}
}
