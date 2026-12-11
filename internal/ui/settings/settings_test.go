package settings

import (
	"strings"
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

func TestSettingsWindowHasSixSourceListPages(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	for _, page := range []string{"Library", "Online Sources", "Separation", "Playback", "Phone Remote", "General"} {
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
		{"Phone Remote", appstate.SettingsTabPhoneRemote, "Allow phones to connect"},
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
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned signal writes in settings: %v", got)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked signal reads in settings: %v", got)
	}
}

func countText(texts []string, want string) int {
	count := 0
	for _, text := range texts {
		if text == want {
			count++
		}
	}
	return count
}

func TestPhoneRemoteStatusIsOneLineAndPlural(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("Phone Remote"); err != nil {
		t.Fatalf("open phone remote: %v", err)
	}
	frame(t, tester)
	store.PhoneRemote.Set(model.PhoneRemoteStatus{Enabled: true, URLs: []string{"https://192.0.2.10:38475/#token"}})
	frame(t, tester)
	if !tester.HasText("On · waiting for a phone") {
		t.Fatalf("waiting status missing; texts: %v", tester.Texts())
	}
	for _, duplicate := range []string{"Phone Remote is on", "Phones connected: 0", "Waiting for a phone…"} {
		if tester.HasText(duplicate) {
			t.Fatalf("duplicate status %q still rendered; texts: %v", duplicate, tester.Texts())
		}
	}
	if got := countText(tester.Texts(), "Phone Remote"); got != 2 {
		t.Fatalf("Phone Remote appears %d times, want navigation plus page title; texts: %v", got, tester.Texts())
	}
	store.PhoneRemote.Set(model.PhoneRemoteStatus{Enabled: true, URLs: []string{"https://192.0.2.10:38475/#token"}, Clients: 1})
	frame(t, tester)
	if !tester.HasText("On · 1 phone connected") {
		t.Fatalf("singular status missing; texts: %v", tester.Texts())
	}
	store.PhoneRemote.Set(model.PhoneRemoteStatus{Enabled: true, URLs: []string{"https://192.0.2.10:38475/#token"}, Clients: 2})
	frame(t, tester)
	if !tester.HasText("On · 2 phones connected") {
		t.Fatalf("plural status missing; texts: %v", tester.Texts())
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned signal writes in phone remote settings: %v", got)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked signal reads in phone remote settings: %v", got)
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

func TestPlaybackPageShowsMicrophoneControls(t *testing.T) {
	store := testStore(t)
	store.Microphone.Set(model.MicrophoneState{
		Supported: true, Permission: model.MicrophonePermissionGranted, Enabled: true, Running: true,
		DeviceID: "mic-1", DeviceName: "USB Microphone", Gain: 1, Reverb: 0.3, PopFilter: true,
		Devices: []model.MicrophoneDevice{{ID: "mic-1", Name: "USB Microphone", Default: true}},
	})
	tester := openSettings(t, store)
	if err := tester.Click("Playback"); err != nil {
		t.Fatalf("open playback: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Microphone", "Enable microphone monitoring", "Input device", "USB Microphone", "Mic level", "Reverb", "Input level", "Pop filter"} {
		if !tester.HasText(text) {
			t.Fatalf("microphone text %q missing; texts: %v", text, tester.Texts())
		}
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned signal writes in microphone settings: %v", got)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked signal reads in microphone settings: %v", got)
	}
}

func TestPlaybackPageExplainsMicrophonePermission(t *testing.T) {
	store := testStore(t)
	store.Microphone.Set(model.MicrophoneState{Supported: true, Permission: model.MicrophonePermissionNotDetermined, Gain: 1, Reverb: 0.3, PopFilter: true})
	tester := openSettings(t, store)
	if err := tester.Click("Playback"); err != nil {
		t.Fatalf("open playback: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("When you enable the microphone, the system will ask for permission. OpenKara uses it only to monitor your voice.") {
		t.Fatalf("permission explanation missing; texts: %v", tester.Texts())
	}
	store.Microphone.Set(model.MicrophoneState{Supported: true, Permission: model.MicrophonePermissionDenied, Gain: 1, Reverb: 0.3, PopFilter: true})
	frame(t, tester)
	for _, text := range []string{"Microphone access is off for OpenKara. Open system settings and allow microphone access.", "Open system settings"} {
		if !tester.HasText(text) {
			t.Fatalf("denied text %q missing; texts: %v", text, tester.Texts())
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
	for _, text := range []string{"Language", "Appearance", "About", "Copy debug info", "Reset and delete", "Delete"} {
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

func TestBannerHostBootstrapStates(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapOutdated})
	frame(t, tester)
	if !tester.HasText("The installed separation model is from an older version of OpenKara and cannot be used.") {
		t.Fatalf("outdated model banner missing; texts: %v", tester.Texts())
	}
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	frame(t, tester)
	if tester.HasText("The installed separation model is from an older version of OpenKara and cannot be used.") {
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

func TestRuntimeStatusCopyHidesTechnicalError(t *testing.T) {
	store := testStore(t)
	text := runtimeStatusText(store, model.RuntimeStatus{
		State: model.RuntimeFailed,
		Error: &model.CommandError{Code: model.ErrRuntimePostDownloadTimeout, Message: "dlopen: symbol not found"},
	})
	if strings.Contains(text, "dlopen") || strings.Contains(text, "symbol not found") {
		t.Fatalf("runtime status exposes technical error text: %q", text)
	}
}
