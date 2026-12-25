package settings

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/separator"
	"github.com/thedavidweng/openkara/internal/sourcehost"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func testStore(t *testing.T) *appstate.Store {
	t.Helper()
	return appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, func(fn func()) { fn() })
}

type settingsPoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *settingsPoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *settingsPoster) drain() {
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

func frame(t *testing.T, tester *ui.Tester) {
	t.Helper()
	tester.Advance(20 * time.Millisecond)
}

func openSettings(t *testing.T, store *appstate.Store) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func() { View(store, false) }, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	if !tester.HasText("Library") {
		t.Fatalf("settings view did not render; texts: %v", tester.Texts())
	}
	return tester
}

type registryTestHTTP struct {
	client    *http.Client
	community string // the items that GitHub finds
}

func (h registryTestHTTP) Do(req *http.Request) (*http.Response, error) {
	if req.URL.String() == sourcehost.OfficialRegistryURL {
		body := `{"format_version":1,"registry_id":"org.openkara.sources","display_name":"OpenKara","homepage":"https://openkara.example","packages":[]}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	if req.URL.Host == "api.github.com" {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"items":[` + h.community + `]}`))}, nil
	}
	return h.client.Do(req)
}

func writeSourceHostState(t *testing.T, root, customURL string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	state := fmt.Sprintf(`{"generation":4,"sources":{},"registries":[{"url":%q,"registry_id":"org.openkara.sources","official":true},{"url":%q,"registry_id":"org.test.registry"}]}`, sourcehost.OfficialRegistryURL, customURL)
	if err := os.WriteFile(filepath.Join(root, "state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
}

func registryDocument(serverURL string) string {
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))
	return fmt.Sprintf(`{"format_version":1,"registry_id":"org.test.registry","display_name":"Test Registry","homepage":%q,"packages":[{"package_id":"org.test.package","source_id":"testsource","name":"Test Source","description":"A test source","license":"MIT","versions":[{"version":"2.2.1","protocol_majors":[2],"minimum_host_version":"0.1.0","size":1000,"integrity":%q,"urls":[%q]}]}]}`, serverURL, integrity, serverURL+"/package.tgz")
}

func TestMarketDialogVersionMatchesInstallableSelection(t *testing.T) {
	installable := "2.2.1"
	entry := model.SourceMarketEntry{Versions: []model.MarketVersion{{Version: "2.0.0", Size: 1}, {Version: "2.2.1", Size: 2}}, InstallableVersion: &installable}
	version := marketDialogVersion(&entry)
	if version == nil || version.Version != "2.2.1" || version.Size != 2 {
		t.Fatalf("dialog version = %+v, want installable 2.2.1", version)
	}
}

func TestInstalledMarketPackageLeavesDiscover(t *testing.T) {
	installed := model.SourceMarketEntry{PackageID: "installed", Installed: &model.MarketInstall{Version: "2.2.1"}}
	available := model.SourceMarketEntry{PackageID: "available"}
	if marketEntryDiscoverable(installed) {
		t.Fatal("an installed package must leave Discover")
	}
	if !marketEntryDiscoverable(available) {
		t.Fatal("an uninstalled package must stay discoverable")
	}
}

func TestDiscoverNamesTheRegistryThatFailedToRefresh(t *testing.T) {
	const brokenURL = "http://registry.example.com/registry.json"
	root := filepath.Join(t.TempDir(), "streaming-sources")
	writeSourceHostState(t, root, brokenURL)
	host, err := sourcehost.New(sourcehost.Options{DataRoot: root, HTTP: registryTestHTTP{}})
	if err != nil {
		t.Fatal(err)
	}
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), SourceHost: host}, poster.post)
	tester := openSettings(t, store)
	if err := tester.Click("Online Sources"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	if err := tester.Click("Discover"); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		poster.drain()
		frame(t, tester)
		if len(store.Toasts.Peek()) > 0 && tester.HasText("URL must be HTTPS") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !tester.HasText("org.test.registry · refresh failed") || !tester.HasText("URL must be HTTPS") || !tester.HasText("Remove registry") {
		t.Fatalf("the failing registry is not marked: %v", tester.Texts())
	}
	toasts := store.Toasts.Peek()
	if len(toasts) != 1 || toasts[0].Message != brokenURL+": URL must be HTTPS" {
		t.Fatalf("toasts = %+v", toasts)
	}
}

func TestDiscoverRefreshesRegistryWhenShown(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, registryDocument(server.URL))
	}))
	defer server.Close()
	root := filepath.Join(t.TempDir(), "streaming-sources")
	writeSourceHostState(t, root, server.URL+"/registry.json")
	host, err := sourcehost.New(sourcehost.Options{DataRoot: root, HTTP: registryTestHTTP{client: server.Client()}, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	var postMu sync.Mutex
	var posted []func()
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), SourceHost: host}, func(fn func()) {
		postMu.Lock()
		posted = append(posted, fn)
		postMu.Unlock()
	})
	drain := func() {
		postMu.Lock()
		callbacks := append([]func(){}, posted...)
		posted = nil
		postMu.Unlock()
		for _, fn := range callbacks {
			fn()
		}
	}
	tester := openSettings(t, store)
	if err := tester.Click("Online Sources"); err != nil {
		t.Fatalf("open online sources: %v", err)
	}
	frame(t, tester)
	if err := tester.Click("Discover"); err != nil {
		t.Fatalf("open discover: %v", err)
	}
	found := false
	for range 100 {
		drain()
		frame(t, tester)
		time.Sleep(5 * time.Millisecond)
		if tester.HasText("Test Source") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Discover did not refresh and show the registry package; texts: %v", tester.Texts())
	}
}

func TestAddedAndRemovedRegistryUpdatesDiscover(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, registryDocument(server.URL))
	}))
	defer server.Close()
	host, err := sourcehost.New(sourcehost.Options{DataRoot: t.TempDir(), HTTP: registryTestHTTP{client: server.Client()}, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), SourceHost: host}, poster.post)
	tester := openSettings(t, store)
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for range 200 {
			poster.drain()
			frame(t, tester)
			if done() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s; texts: %v", what, tester.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		frame(t, tester)
	}
	click("Online Sources")
	click("Discover")
	store.PendingRegistryURL.Set(server.URL + "/registry.json")
	frame(t, tester)
	click("Add registry")
	waitFor("the added registry is not listed", func() bool { return tester.HasText("Test Source") && tester.HasText("Test Registry") })
	click("Remove registry")
	click("Remove registry")
	waitFor("the removed registry is still listed", func() bool { return !tester.HasText("Test Source") && !tester.HasText("Test Registry") })
}

func TestDiscoverOffersCommunityRepositoriesUntilTheyAreAdded(t *testing.T) {
	root := filepath.Join(t.TempDir(), "streaming-sources")
	writeSourceHostState(t, root, "https://github.com/Ada/added/releases/latest/download/registry.json")
	host, err := sourcehost.New(sourcehost.Options{DataRoot: root, HTTP: registryTestHTTP{
		client:    &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })},
		community: `{"full_name":"ada/added","description":"Added"},{"full_name":"ada/songs","description":"Songs by Ada"},{"full_name":"ada/plain","description":null}`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), SourceHost: host}, poster.post)
	tester := openSettings(t, store)
	for _, label := range []string{"Online Sources", "Discover"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		frame(t, tester)
	}
	for range 200 {
		poster.drain()
		frame(t, tester)
		if tester.HasText("ada/songs") && !tester.HasText("ada/added") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !tester.HasText("Community sources") || !tester.HasText("Songs by Ada") || !tester.HasText("ada/plain") || tester.HasText("ada/added") {
		t.Fatalf("community repositories: %v", tester.Texts())
	}
	if err := tester.Click("Add registry: ada/songs"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	if !tester.HasText("ada/songs is maintained outside OpenKara. Its maintainers decide which sources it offers. OpenKara checks every download before installing it.") {
		t.Fatalf("adding a repository does not ask first: %v", tester.Texts())
	}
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

func libraryFixture(t *testing.T, store *appstate.Store) (string, string) {
	t.Helper()
	musicRoot := t.TempDir()
	archiveRoot := t.TempDir()
	active := "lib-active"
	other := "lib-other"
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries: []model.RegisteredLibrary{
				{Kind: model.LibraryKindLocal, ID: active, DisplayName: "OpenKara", RootPath: musicRoot},
				{Kind: model.LibraryKindLocal, ID: other, DisplayName: "Archive", RootPath: archiveRoot},
			},
		},
	})
	return musicRoot, archiveRoot
}

func TestLibraryRowsShowLocationActiveAndUseAction(t *testing.T) {
	store := testStore(t)
	musicRoot, archiveRoot := libraryFixture(t, store)
	tester := openSettings(t, store)
	for _, text := range []string{"Libraries", "OpenKara", musicRoot, "Active", "Archive", archiveRoot, "Use", "New Library", "Open Library"} {
		if !tester.HasText(text) {
			t.Fatalf("library row text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestLibraryRowMarksMissingLocalPathUnavailable(t *testing.T) {
	store := testStore(t)
	existing := t.TempDir()
	missing := filepath.Join(t.TempDir(), "missing-library")
	active := "valid"
	store.LibraryStatus.Set(appstate.LibraryStatus{Ready: true, Registry: model.LibraryRegistrySnapshot{
		ActiveLibraryID: &active,
		Libraries: []model.RegisteredLibrary{
			{Kind: model.LibraryKindLocal, ID: active, DisplayName: "Valid", RootPath: existing},
			{Kind: model.LibraryKindLocal, ID: "missing", DisplayName: "Missing", RootPath: missing},
		},
	}})
	tester := openSettings(t, store)
	// The paths are probed off the UI thread.
	for deadline := time.Now().Add(time.Second); !tester.HasExactText(missing+" · Unavailable") && time.Now().Before(deadline); {
		tester.Frame()
	}
	if !tester.HasExactText(existing) {
		t.Fatalf("existing library path was marked unavailable or missing; texts: %v", tester.Texts())
	}
	if tester.HasExactText(existing + " · Unavailable") {
		t.Fatalf("existing local path incorrectly marked unavailable; texts: %v", tester.Texts())
	}
	if !tester.HasExactText(missing + " · Unavailable") {
		t.Fatalf("missing local path lacks unavailable suffix; texts: %v", tester.Texts())
	}
}

func TestUnifiedAddLibraryFlowOffersAllChoices(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { addLibraryFlowView(store, "", "folder", nil) }, 600, 500)
	t.Cleanup(tester.Close)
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
	bass, ok := tester.AccessByRole(ui.RoleSlider, "Bass")
	if !ok || !bass.Disabled || bass.Min != -12 || bass.Max != 12 || bass.Step != 0.5 {
		t.Fatalf("disabled bass slider exposure = %+v, found=%v", bass, ok)
	}
	crossfade, ok := tester.AccessByRole(ui.RoleSlider, "Duration")
	if !ok || !crossfade.Disabled || crossfade.Min != 500 || crossfade.Max != 10000 || crossfade.Step != 100 {
		t.Fatalf("disabled crossfade duration slider exposure = %+v, found=%v", crossfade, ok)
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

func TestGeneralPageControlsAppUpdates(t *testing.T) {
	store := testStore(t)
	checks := 0
	store.CheckUpdates = func() { checks++ }
	store.AutomaticUpdates = ui.NewSignal(false)
	tester := openSettings(t, store)
	for _, label := range []string{"General", "Check for Updates…", "Install updates automatically"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		frame(t, tester)
	}
	if checks != 1 || !store.AutomaticUpdates.Peek() {
		t.Fatalf("checks = %d, automatic = %v", checks, store.AutomaticUpdates.Peek())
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
	for _, text := range []string{"Set up your karaoke library", "Create new library", "Use existing library", "Use remote repository"} {
		if !tester.HasText(text) {
			t.Fatalf("library setup text %q missing; texts: %v", text, tester.Texts())
		}
	}
	if err := tester.Click("Use remote repository"); err != nil {
		t.Fatalf("choose remote setup: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Choose a remote provider", "Google Drive", "Dropbox", "WebDAV"} {
		if !tester.HasText(text) {
			t.Fatalf("remote setup text %q missing; texts: %v", text, tester.Texts())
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
	for _, text := range []string{"Your library could not be found", path, "Try again", "Locate library…", "Create new library…", "Use remote repository"} {
		if !tester.HasText(text) {
			t.Fatalf("recovery text %q missing; texts: %v", text, tester.Texts())
		}
	}
	if err := tester.Click("Use remote repository"); err != nil {
		t.Fatalf("choose remote recovery: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Choose a remote provider", "Google Drive", "Dropbox", "WebDAV"} {
		if !tester.HasText(text) {
			t.Fatalf("remote recovery text %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestMissingLibraryRetryShowsInlineError(t *testing.T) {
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	librarySvc, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer librarySvc.Close()
	root := filepath.Join(t.TempDir(), "missing")
	snap, err := librarySvc.AddLocalLibrary(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	snap, err = librarySvc.RegistrySnapshot(context.Background())
	if err != nil || snap.ActiveLibraryUnavailable == nil {
		t.Fatalf("snapshot %#v %v", snap, err)
	}
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Library: librarySvc}, poster.post)
	store.LibraryStatus.Set(appstate.LibraryStatus{Ready: true, Registry: snap})
	tester := ui.NewTester(func() { MissingLibraryRecoveryView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)
	if err := tester.Click("Try again"); err != nil {
		t.Fatalf("click retry: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		poster.drain()
		frame(t, tester)
		if _, ok := tester.AccessByRole(ui.RoleAlert, ""); ok {
			break
		}
	}
	if _, ok := tester.AccessByRole(ui.RoleAlert, ""); !ok {
		t.Fatalf("retry error alert missing; texts: %v", tester.Texts())
	}
	if len(store.Toasts.Peek()) != 0 {
		t.Fatalf("retry error used a toast instead of inline feedback: %#v", store.Toasts.Peek())
	}
}

func TestBannerHostBootstrapStates(t *testing.T) {
	store := testStore(t)
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored, Version: "1.0.0"})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapPending})
	frame(t, tester)
	if !tester.HasText("AI separation model required for karaoke mode.") || !tester.HasText("Download") {
		t.Fatalf("pending model banner missing; texts: %v", tester.Texts())
	}
	const activation = "The engine update failed to activate; the previous engine was restored."
	if tester.HasText(activation) {
		t.Fatalf("pending model banner stacked with the lower-priority runtime banner; texts: %v", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleStatus, ""); !ok {
		t.Fatalf("pending banners are not exposed as status live regions")
	}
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
	if !tester.HasText(activation) {
		t.Fatalf("lower-priority runtime banner should appear once the model banner clears; texts: %v", tester.Texts())
	}
}

func TestBannerHostSinglePriorityAndDismissalRevealsNext(t *testing.T) {
	store := testStore(t)
	store.CatalogUpgradeRequired.Set(true)
	store.StreamingSources.Set([]model.StreamingSource{{SourceID: "one", Name: "One", LastError: &model.HostError{Code: "auth_expired", Message: "expired"}}})
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored, Version: "2.0.0"})
	store.SourceReplacementNotice.Set([]model.RetiredSource{{SourceID: "old", Name: "Old", Version: "1.0.0"}})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 240)
	defer tester.Close()
	frame(t, tester)

	const catalog = "This catalog requires a newer OpenKara version. Update OpenKara to continue."
	const streaming = "Sign-in failed: expired"
	const pending = "AI separation model required for karaoke mode."
	const runtimeAlert = "The engine update failed to activate; the previous engine was restored."
	const replacement = "Streaming Sources need replacement"
	assertOnly := func(want string) {
		t.Helper()
		for _, text := range []string{catalog, streaming, pending, runtimeAlert, replacement} {
			if text == want && !tester.HasText(text) {
				t.Fatalf("banner %q missing; texts: %v", text, tester.Texts())
			}
			if text != want && tester.HasText(text) {
				t.Fatalf("banner %q stacked over %q; texts: %v", text, want, tester.Texts())
			}
		}
	}
	assertOnly(catalog)
	store.CatalogUpgradeRequired.Set(false)
	frame(t, tester)
	assertOnly(streaming)
	store.StreamingSources.Set(nil)
	frame(t, tester)
	assertOnly(pending)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	frame(t, tester)
	assertOnly(runtimeAlert)
	if err := tester.Click("Close"); err != nil {
		t.Fatalf("dismiss runtime banner: %v", err)
	}
	frame(t, tester)
	assertOnly(replacement)
}

func TestBannerHostOutdatedModelDeleteAndSettingsActions(t *testing.T) {
	appData := t.TempDir()
	modelPath := filepath.Join(appData, "models", string(model.ModelVariantHtdemucs)+".onnx")
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, []byte("old model"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offlineClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline test")
	})}
	sep := separator.NewService(separator.ServiceOptions{AppDataDir: appData, HTTPClient: offlineClient})
	downloadFailed := make(chan struct{})
	sep.SetHooks(separator.Hooks{Model: func(status model.ModelBootstrapStatus) {
		if status.State == model.ModelBootstrapFailed {
			close(downloadFailed)
		}
	}})
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg, Separator: sep}, poster.post)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapOutdated})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	if err := tester.Click("Update"); err != nil {
		t.Fatalf("update model action missing: %v; texts: %v", err, tester.Texts())
	}
	select {
	case <-downloadFailed:
	case <-time.After(5 * time.Second):
		t.Fatal("update model action did not try the download")
	}
	if _, err := os.Stat(modelPath); !os.IsNotExist(err) {
		t.Fatal("update model action did not remove the outdated model")
	}
	if err := tester.Click("Open Settings"); err != nil {
		t.Fatalf("open settings action missing: %v", err)
	}
	poster.drain()
	frame(t, tester)
	if !store.SettingsOpen.Peek() || store.SettingsTab.Peek() != appstate.SettingsTabSeparation {
		t.Fatalf("secondary action did not open separation settings: open=%v tab=%v", store.SettingsOpen.Peek(), store.SettingsTab.Peek())
	}
}

func TestBannerHostInformationBannersCloseForGood(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg}, func(fn func()) { fn() })
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored, Version: "2.0.0"})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	const activation = "The engine update failed to activate; the previous engine was restored."
	if !tester.HasText(activation) {
		t.Fatalf("activation failure banner absent; texts: %v", tester.Texts())
	}
	if info, ok := tester.AccessNamed("Close"); !ok || info.Role != ui.RoleButton {
		t.Fatalf("activation failure banner has no named close button: %#v", info)
	}
	if err := tester.Click("Close"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	if tester.HasText(activation) {
		t.Fatalf("close did not hide the activation failure banner; texts: %v", tester.Texts())
	}

	reloaded, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fresh := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: reloaded}, func(fn func()) { fn() })
	fresh.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	freshTester := ui.NewTester(func() { BannerHost(fresh) }, 1100, 200)
	defer freshTester.Close()
	fresh.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored, Version: "2.0.0"})
	frame(t, freshTester)
	if freshTester.HasText(activation) {
		t.Fatalf("dismissed activation failure came back after reload; texts: %v", freshTester.Texts())
	}
	fresh.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored, Version: "3.0.0"})
	frame(t, freshTester)
	if !freshTester.HasText(activation) {
		t.Fatalf("a later failed update must still be reported; texts: %v", freshTester.Texts())
	}
}

func TestBannerHostCloseReturnsWhenPersistenceFails(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg}, func(fn func()) { fn() })
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored, Version: "2.0.0"})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	const activation = "The engine update failed to activate; the previous engine was restored."
	if !tester.HasText(activation) {
		t.Fatalf("activation failure banner absent; texts: %v", tester.Texts())
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Close"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	if !tester.HasText(activation) {
		t.Fatal("failed dismissal hid the banner without a way to retry")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := true
	if err := cfg.Update(func(c *config.AppConfig) { c.HideUpgradeAll = &marker }); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Config().DismissedBanners; len(got) != 0 {
		t.Fatalf("later settings save persisted the failed dismissal: %+v", got)
	}
}

func TestBannerHostReplacementNotice(t *testing.T) {
	store := testStore(t)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeReady})
	store.SourceReplacementNotice.Set([]model.RetiredSource{{SourceID: "one", Name: "One", Version: "1.0.0"}, {SourceID: "two", Name: "Two", Version: "2.0.0"}})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 240)
	defer tester.Close()
	frame(t, tester)
	if !tester.HasText("Streaming Sources need replacement") || !tester.HasText("OpenKara no longer runs Node-based Streaming Sources. It removed One, Two and the saved sign-in.") {
		t.Fatalf("replacement notice copy missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Open Settings"); err != nil {
		t.Fatalf("open settings action missing: %v", err)
	}
	frame(t, tester)
	if !store.SettingsOpen.Peek() || store.SettingsTab.Peek() != appstate.SettingsTabOnlineSources {
		t.Fatalf("open settings action did not open online sources: open=%v tab=%v", store.SettingsOpen.Peek(), store.SettingsTab.Peek())
	}
	if len(store.SourceReplacementNotice.Peek()) != 2 {
		t.Fatal("open settings must not dismiss the notice")
	}
	if err := tester.Click("Dismiss"); err != nil {
		t.Fatalf("dismiss action missing: %v", err)
	}
	frame(t, tester)
	if len(store.SourceReplacementNotice.Peek()) != 0 || tester.HasText("Streaming Sources need replacement") {
		t.Fatalf("dismiss did not hide the notice; texts: %v", tester.Texts())
	}
}

func TestBannerHostRuntimeRestartAction(t *testing.T) {
	store := testStore(t)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	oldRelaunch := relaunchApp
	called := false
	relaunchApp = func(...string) { called = true }
	defer func() { relaunchApp = oldRelaunch }()
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	frame(t, tester)
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeCandidateReadyRestartRequired, RestartRequired: true})
	frame(t, tester)
	if err := tester.Click("Restart to apply"); err != nil {
		t.Fatalf("restart action missing: %v; texts: %v", err, tester.Texts())
	}
	frame(t, tester)
	if !called {
		t.Fatal("restart action did not relaunch the app")
	}
}

func TestSourceRowShowsContinuousInstallProgress(t *testing.T) {
	store := testStore(t)
	total := uint64(1024)
	source := model.StreamingSource{SourceID: "fixture", Name: "Fixture", State: model.SourceInstalling, Progress: &model.InstallProgress{Phase: "package", Completed: 512, Total: &total}}
	details := ui.NewSignal[*model.StreamingSource](nil)
	confirming := ui.NewSignal[*confirmRequest](nil)
	tester := ui.NewTester(func() { sourceRow(store, themeOf(store), source, details, confirming) }, 700, 120)
	defer tester.Close()
	frame(t, tester)
	if !tester.HasText("package · 50%") {
		t.Fatalf("byte and percent progress missing; texts: %v", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleProgress, "package"); !ok {
		t.Fatal("install progress is not exposed as a progress bar")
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

func TestGeneralSettingsExposeMainPreferenceToggles(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("General"); err != nil {
		t.Fatalf("open general: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Hide “Separate All”", "Disable blurred album art backdrop", "Blur lyrics that are not playing"} {
		if !tester.HasText(text) {
			t.Fatalf("general preference %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestSeparationSettingsExposeHideUpgradeAllToggle(t *testing.T) {
	store := testStore(t)
	tester := openSettings(t, store)
	if err := tester.Click("Separation"); err != nil {
		t.Fatalf("open separation: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Hide “Upgrade All to 4-stem”") {
		t.Fatalf("hide-upgrade preference missing; texts: %v", tester.Texts())
	}
}

func TestBannerHostModelFailureHasRetryAction(t *testing.T) {
	store := testStore(t)
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 200)
	defer tester.Close()
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapFailed, Error: &model.CommandError{Message: "network offline"}})
	frame(t, tester)
	if !tester.HasText("Retry") {
		t.Fatalf("model failure retry action missing; texts: %v", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleAlert, ""); !ok {
		t.Fatalf("model failure is not exposed as an alert live region")
	}
}

func TestBannerHostRuntimeStatesMatchMain(t *testing.T) {
	store := testStore(t)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	tester := ui.NewTester(func() { BannerHost(store) }, 1100, 240)
	defer tester.Close()

	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeMissing})
	frame(t, tester)
	if tester.HasText("Separation engine required for AI stem separation.") {
		t.Fatalf("missing runtime should not render a persistent top banner; texts: %v", tester.Texts())
	}

	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeCandidateReadyRestartRequired})
	frame(t, tester)
	if !tester.HasText("An engine update is ready. Restart to apply it.") || !tester.HasText("Restart to apply") {
		t.Fatalf("restart-required runtime banner missing action; texts: %v", tester.Texts())
	}

	for state, want := range map[model.RuntimeBootstrapState]string{
		model.RuntimeInstalling: "Installing the separation engine…",
		model.RuntimeProbing:    "Checking separation engine compatibility…",
		model.RuntimeActivating: "Activating the separation engine…",
	} {
		store.RuntimeStatus.Set(model.RuntimeStatus{State: state})
		frame(t, tester)
		if !tester.HasText(want) {
			t.Fatalf("%s banner text %q missing; texts: %v", state, want, tester.Texts())
		}
	}

	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeFailed, FailurePhase: model.RuntimeFailureInstall, Error: &model.CommandError{Message: "bad archive"}})
	frame(t, tester)
	if !tester.HasText("The separation engine downloaded but failed to install. This is not a network issue; check the error details.") || !tester.HasText("Copy debug info") {
		t.Fatalf("install failure banner copy missing; texts: %v", tester.Texts())
	}
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeFailed, FailurePhase: model.RuntimeFailureProbe, Error: &model.CommandError{Message: "incompatible"}})
	frame(t, tester)
	if !tester.HasText("The separation engine downloaded but cannot be loaded on this system. This is not a network issue; check the error details.") {
		t.Fatalf("load failure banner copy missing or blames the network; texts: %v", tester.Texts())
	}
}

func TestSeparationSettingsRuntimeUpdateAvailableAction(t *testing.T) {
	store := testStore(t)
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeUpdateAvailable, Version: "1.0"})
	tester := openSettings(t, store)
	defer tester.Close()
	if err := tester.Click("Separation"); err != nil {
		t.Fatalf("open separation: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Update") {
		t.Fatalf("runtime update action missing; texts: %v", tester.Texts())
	}
}

func TestGeneralAboutShowsDiagnosticDetails(t *testing.T) {
	store := testStore(t)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady, ModelPath: "/tmp/model.onnx"})
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeReady, Version: "1.32.0"})
	tester := openSettings(t, store)
	defer tester.Close()
	if err := tester.Click("General"); err != nil {
		t.Fatalf("open general: %v", err)
	}
	frame(t, tester)
	for _, text := range []string{"Catalog", "Model", "Model file", "Separation engine", "Execution provider", "/tmp/model.onnx", "1.32.0"} {
		if !tester.HasText(text) {
			t.Fatalf("about diagnostic %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestDebugInfoLinesIncludeBootstrapDiagnostics(t *testing.T) {
	store := testStore(t)
	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady, ModelPath: "/tmp/model.onnx"})
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeReady, Version: "1.32.0"})
	lines := debugInfoLines(store, ui.NewSignalFunc(map[string]model.ModelStatus{}, nil))
	joined := strings.Join(lines, "\n")
	for _, text := range []string{"Catalog:", "Model: htdemucs · ready", "Model file: /tmp/model.onnx", "Separation engine: ready · 1.32.0", "Execution provider: cpu"} {
		if !strings.Contains(joined, text) {
			t.Fatalf("debug info missing %q:\n%s", text, joined)
		}
	}
}

func TestDebugInfoLinesIncludeVersionedRuntimeAndModelDiagnostics(t *testing.T) {
	store := testStore(t)
	installed := "v4"
	artifact := "ort-artifact"
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{
		string(model.ModelVariantHtdemucs): {Variant: string(model.ModelVariantHtdemucs), Downloaded: true, InstalledVersion: &installed, PinnedVersion: "v5"},
	}, nil)
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeReady, Version: "1.32.0", ActiveArtifactID: &artifact, TargetTriple: "aarch64-apple-darwin", RuntimePath: "/tmp/ort"})
	joined := strings.Join(debugInfoLines(store, statuses), "\n")
	for _, text := range []string{"Model: htdemucs · pending · v4 · v5", "Separation engine: ready · 1.32.0 · ort-artifact · aarch64-apple-darwin", "Runtime path: /tmp/ort"} {
		if !strings.Contains(joined, text) {
			t.Fatalf("debug info missing %q:\n%s", text, joined)
		}
	}
}

func TestDangerZoneHidesAbsentModelAndRuntimeDeletion(t *testing.T) {
	store := testStore(t)
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{}, nil)
	tester := ui.NewTester(func() { generalPage(store, themeOf(store), statuses) }, 700, 900)
	defer tester.Close()
	frame(t, tester)
	for _, text := range []string{"Delete Standard Model", "Delete High Quality Model", "Delete separation engine"} {
		if tester.HasText(text) {
			t.Fatalf("absent maintenance row %q is visible; texts: %v", text, tester.Texts())
		}
	}
}

func TestDangerZoneShowsOnlyInstalledModelAndReadyRuntimeDeletion(t *testing.T) {
	store := testStore(t)
	store.RuntimeStatus.Set(model.RuntimeStatus{State: model.RuntimeReady, Version: "1.32.0"})
	size := uint64(1536)
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{
		string(model.ModelVariantHtdemucs): {Variant: string(model.ModelVariantHtdemucs), Downloaded: true, FileSizeBytes: &size},
	}, nil)
	tester := ui.NewTester(func() { generalPage(store, themeOf(store), statuses) }, 700, 900)
	defer tester.Close()
	frame(t, tester)
	for _, text := range []string{"Delete Standard Model", "1.5 KB", "Delete separation engine"} {
		if !tester.HasText(text) {
			t.Fatalf("maintenance row %q missing; texts: %v", text, tester.Texts())
		}
	}
	if tester.HasText("Delete High Quality Model") {
		t.Fatalf("absent high quality model deletion is visible; texts: %v", tester.Texts())
	}
}

func TestInputDialogRequiresExpectedConfirmation(t *testing.T) {
	store := testStore(t)
	request := ui.NewSignal[*inputRequest](&inputRequest{
		title: "Type \"Library\" to confirm permanent deletion.", value: "Wrong", expectedValue: "Library", mismatchHint: "The name does not match \"Library\".",
	})
	tester := ui.NewTester(func() { localInputDialog(store, request) }, 500, 300)
	defer tester.Close()
	frame(t, tester)
	if !tester.HasText("The name does not match \"Library\".") {
		t.Fatalf("confirmation mismatch hint missing; texts: %v", tester.Texts())
	}
}

func TestSeparationEngineRowOffersOnlyWhatItsStateAllows(t *testing.T) {
	store := testStore(t)
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{}, nil)
	tester := ui.NewTester(func() { runtimeRows(store, themeOf(store), statuses) }, 700, 300)
	defer tester.Close()
	buttons := []string{"Install", "Update", "Check for updates", "Restart to apply", "Copy debug info"}
	candidate := "2.0"
	for _, tc := range []struct {
		status model.RuntimeStatus
		text   string
		want   []string
	}{
		{model.RuntimeStatus{State: model.RuntimeMissing}, "Not installed.", []string{"Install"}},
		{model.RuntimeStatus{State: model.RuntimeFailed, FailurePhase: model.RuntimeFailureProbe}, "The separation engine downloaded but cannot be loaded on this system. This is not a network issue; check the error details.", []string{"Install", "Copy debug info"}},
		{model.RuntimeStatus{State: model.RuntimeReady, Version: "1.0"}, "Installed and ready · 1.0", []string{"Check for updates"}},
		{model.RuntimeStatus{State: model.RuntimeUpdateAvailable, Version: "1.0", CandidateVersion: &candidate}, "Engine update available (2.0)", []string{"Update"}},
		{model.RuntimeStatus{State: model.RuntimeDownloading}, "Downloading the separation engine…", nil},
	} {
		store.RuntimeStatus.Set(tc.status)
		frame(t, tester)
		if !tester.HasText(tc.text) {
			t.Errorf("%s: status %q missing; texts: %v", tc.status.State, tc.text, tester.Texts())
		}
		for _, button := range buttons {
			if got := slices.Contains(tester.Texts(), button); got != slices.Contains(tc.want, button) {
				t.Errorf("%s: button %q shown = %v", tc.status.State, button, got)
			}
		}
	}
}

func TestModelUpdateResultReportsMissingModels(t *testing.T) {
	report := func(states ...model.ModelUpdateState) model.ModelUpdateReport {
		var out model.ModelUpdateReport
		for _, state := range states {
			out.Models = append(out.Models, model.ModelUpdateCheck{State: state})
		}
		return out
	}
	for want, got := range map[string]string{
		"settings.modelVariant.notDownloaded": modelUpdateResultKey(report(model.ModelUpdateNotInstalled, model.ModelUpdateNotInstalled)),
		"settings.modelUpdate.upToDate":       modelUpdateResultKey(report(model.ModelUpdateUpToDate, model.ModelUpdateNotInstalled)),
		"":                                    modelUpdateResultKey(report(model.ModelUpdateUpToDate, model.ModelUpdateAvailable)),
	} {
		if got != want {
			t.Errorf("result key = %q, want %q", got, want)
		}
	}
}

func TestInvalidRegistryDeepLinkUsesInlineAlert(t *testing.T) {
	store := testStore(t)
	link := "openkara://add-registry?url=http%3A%2F%2Finsecure.example.com"
	store.PendingInvalidRegistryLink.Set(link)
	tester := openSettings(t, store)
	if err := tester.Click("Online Sources"); err != nil {
		t.Fatalf("open online sources: %v", err)
	}
	frame(t, tester)
	if _, ok := tester.AccessByRole(ui.RoleAlert, ""); !ok {
		t.Fatalf("inline registry alert missing; texts: %v", tester.Texts())
	}
}

func TestSystemAppearanceResolvesCurrentSystemTheme(t *testing.T) {
	dark := true
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, func(fn func()) { fn() }, func() bool { return dark })
	applyThemePreference(store, config.ThemeDark)
	if !store.DarkMode.Peek() {
		t.Fatal("dark preference did not enable dark mode")
	}
	dark = false
	applyThemePreference(store, config.ThemeSystem)
	if store.DarkMode.Peek() {
		t.Fatal("system preference kept stale dark mode")
	}
}

func TestStemModeControlsUseCompactLabels(t *testing.T) {
	store := testStore(t)
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{}, nil)
	tester := ui.NewTester(func() { separationPage(store, themeOf(store), statuses, func() {}) }, 700, 700)
	defer tester.Close()
	frame(t, tester)
	for _, text := range []string{"2-Stem", "4-Stem"} {
		if !tester.HasText(text) {
			t.Fatalf("compact stem mode label %q missing; texts: %v", text, tester.Texts())
		}
	}
}

func TestDevelopmentAboutVersionHasVersionText(t *testing.T) {
	store := testStore(t)
	if got := appVersionWithBuild(store); !strings.HasPrefix(got, "dev") && !strings.HasPrefix(got, "0.") {
		t.Fatalf("version text %q does not start with a version", got)
	}
}

func TestEscapeClosesSettingsWindow(t *testing.T) {
	store := testStore(t)
	store.SettingsOpen.Set(true)
	tester := ui.NewTester(func() { View(store, false) }, 720, 560)
	defer tester.Close()
	frame(t, tester)
	tester.Key(0, ui.KeyEscape)
	frame(t, tester)
	if store.SettingsOpen.Peek() {
		t.Fatal("Escape did not close Settings")
	}
}

func TestLibraryActionsMatchMainCopyAndDeleteConfirmation(t *testing.T) {
	store := testStore(t)
	libraryFixture(t, store)
	tester := openSettings(t, store)
	if err := tester.Click("More actions for OpenKara"); err != nil {
		t.Fatalf("open library actions: %v", err)
	}
	frame(t, tester)
	labels := tester.Menu()
	if len(labels) == 0 {
		labels = tester.Texts()
	}
	for _, want := range []string{"Rename", "Remove", "Delete repository"} {
		found := false
		for _, label := range labels {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("library action %q missing from %v", want, labels)
		}
	}
	if err := tester.Click("Delete repository"); err != nil {
		t.Fatalf("open delete confirmation: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Type \"OpenKara\" to confirm permanent deletion.") {
		t.Fatalf("typed delete confirmation missing; texts: %v", tester.Texts())
	}
	confirm, ok := tester.AccessNamed("Confirm")
	if !ok || !confirm.Disabled {
		t.Fatalf("confirm should start disabled; access=%+v ok=%v texts=%v", confirm, ok, tester.Texts())
	}
}

func TestDisconnectLibraryShowsMainConfirmation(t *testing.T) {
	store := testStore(t)
	libraryFixture(t, store)
	tester := openSettings(t, store)
	if err := tester.Click("More actions for OpenKara"); err != nil {
		t.Fatalf("open library actions: %v", err)
	}
	frame(t, tester)
	if err := tester.Click("Remove"); err != nil {
		t.Fatalf("open disconnect confirmation: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Disconnect this library from OpenKara? The library data will stay on disk.") {
		t.Fatalf("main disconnect confirmation missing; texts: %v", tester.Texts())
	}
}

func TestSyncStatusShowsReconcileProgressAndResult(t *testing.T) {
	store := testStore(t)
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.Services.Config = manager
	active := "lib-remote"
	lib := model.RegisteredLibrary{Kind: model.LibraryKindSyncedFolder, ID: active, DisplayName: "Cloud", RootPath: t.TempDir()}
	if err := manager.Update(func(cfg *config.AppConfig) {
		cfg.Libraries = []model.RegisteredLibrary{lib}
		cfg.ActiveLibraryID = &active
	}); err != nil {
		t.Fatal(err)
	}
	store.LibraryStatus.Set(appstate.LibraryStatus{Ready: true, Registry: model.LibraryRegistrySnapshot{ActiveLibraryID: &active, Libraries: []model.RegisteredLibrary{lib}}})
	store.RemoteState.Set(remote.StateUpToDate)
	store.RemoteReconcile.Set(model.RemoteReconcileProgress{LibraryID: active, Running: true, Checked: 120, Total: 900})
	tester := openSettings(t, store)
	if !tester.HasText("Checking files… 120 of 900") {
		t.Fatalf("reconcile progress missing; texts: %v", tester.Texts())
	}
	store.RemoteReconcile.Set(model.RemoteReconcileProgress{LibraryID: active, Finished: true, Checked: 900, Total: 900, AddedSongs: 3, MissingEntries: 2})
	frame(t, tester)
	if !tester.HasText("Added 3 songs, 2 missing") {
		t.Fatalf("reconcile result missing; texts: %v", tester.Texts())
	}
	store.RemoteReconcile.Set(model.RemoteReconcileProgress{LibraryID: active, Finished: true, Checked: 900, Total: 900, AddedSongs: 1, MissingEntries: 1})
	frame(t, tester)
	if !tester.HasText("Added 1 song, 1 missing") {
		t.Fatalf("singular reconcile result missing; texts: %v", tester.Texts())
	}
}

func TestRemoteLibraryRowOffersRefreshAndReauthorize(t *testing.T) {
	store := testStore(t)
	active := "lib-active"
	provider := model.RemoteProviderWebDAV
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries: []model.RegisteredLibrary{{
				Kind: model.LibraryKindRemote, ID: active, DisplayName: "Cloud", Provider: &provider,
				RemoteRootLocator: "/OpenKara", RemotePathDisplay: "/OpenKara",
				ConnectionConfig: &model.RemoteConnectionConfig{Type: provider, ServerURL: "https://dav.example.com", CredentialKey: "user"},
			}},
		},
	})
	tester := openSettings(t, store)
	if err := tester.Click("More actions for Cloud"); err != nil {
		t.Fatalf("open remote library actions: %v", err)
	}
	frame(t, tester)
	labels := tester.Menu()
	if len(labels) == 0 {
		labels = tester.Texts()
	}
	for _, want := range []string{"Refresh remote repository", "Reauthorize remote repository"} {
		found := false
		for _, label := range labels {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("remote action %q missing from %v", want, labels)
		}
	}
}

func TestSyncedFolderLibraryRowOffersRefresh(t *testing.T) {
	store := testStore(t)
	active := "lib-active"
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries:       []model.RegisteredLibrary{{Kind: model.LibraryKindSyncedFolder, ID: active, DisplayName: "Synced", RootPath: t.TempDir()}},
		},
	})
	tester := openSettings(t, store)
	if err := tester.Click("More actions for Synced"); err != nil {
		t.Fatalf("open synced folder actions: %v", err)
	}
	frame(t, tester)
	labels := tester.Menu()
	if len(labels) == 0 {
		labels = tester.Texts()
	}
	found := false
	for _, label := range labels {
		if label == "Refresh remote repository" {
			found = true
		}
	}
	if !found {
		t.Fatalf("synced folder refresh action missing from %v", labels)
	}
}

func TestReauthorizeCloudFlowPrefillsConnection(t *testing.T) {
	store := testStore(t)
	provider := model.RemoteProviderWebDAV
	lib := &model.RegisteredLibrary{
		Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Cloud", Provider: &provider,
		ConnectionConfig: &model.RemoteConnectionConfig{Type: provider, ServerURL: "https://dav.example.com", CredentialKey: "user"},
	}
	flow := newReauthorizeCloudLibraryFlow(store, lib, nil)
	if flow.displayName.Peek() != "Cloud" || flow.serverURL.Peek() != "https://dav.example.com" || flow.username.Peek() != "user" {
		t.Fatalf("prefilled flow %#v %#v %#v", flow.displayName.Peek(), flow.serverURL.Peek(), flow.username.Peek())
	}
	if flow.reauthorize != lib {
		t.Fatalf("reauthorization target %#v", flow.reauthorize)
	}
}

func TestLibrarySettingsExposeRemoteRepositoryAction(t *testing.T) {
	store := testStore(t)
	libraryFixture(t, store)
	tester := openSettings(t, store)
	if !tester.HasText("Add Remote Repository") {
		t.Fatalf("remote repository action missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Add Remote Repository"); err != nil {
		t.Fatalf("open remote repository flow: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Google Drive") || !tester.HasText("Open Remote Repository") {
		t.Fatalf("remote repository flow missing; texts: %v", tester.Texts())
	}
	if !tester.HasText("Open an existing remote repository, or create one and mirror the active local library.") {
		t.Fatalf("remote repository description missing; texts: %v", tester.Texts())
	}
	if _, ok := tester.Find("Display name"); !ok {
		t.Fatalf("display name field missing before connect; texts: %v", tester.Texts())
	}
	if !tester.HasText("Connect Google Drive") || !tester.HasText("Close") {
		t.Fatalf("main remote connect/close copy missing; texts: %v", tester.Texts())
	}
	if !tester.HasText("OpenKara creates a folder with this name in My Drive, or uses it if it already exists.") {
		t.Fatalf("Google Drive bundled description missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("WebDAV"); err != nil {
		t.Fatalf("select WebDAV: %v", err)
	}
	frame(t, tester)
	for _, want := range []string{"Server URL", "Library path", "Username", "Password", "Connect", "Close"} {
		if !tester.HasText(want) {
			t.Fatalf("WebDAV field %q missing; texts: %v", want, tester.Texts())
		}
	}
}

func TestRemoteRepositoryMirrorModeUsesMainActionLabel(t *testing.T) {
	store := testStore(t)
	libraryFixture(t, store)
	tester := openSettings(t, store)
	if err := tester.Click("Add Remote Repository"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	if err := tester.Click("Create And Mirror Active Local"); err != nil {
		t.Fatalf("select mirror mode: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Create Remote Repository And Start Mirror") {
		t.Fatalf("mirror connect action missing; texts: %v", tester.Texts())
	}
}

func TestIntegrityReportOffersSelectableCleanup(t *testing.T) {
	store := testStore(t)
	report := &model.IntegrityReport{
		CheckedLocalSongs: 1,
		MissingPrimaryMedia: []model.ManagedAssetIssue{
			{SongHash: "abcdef123456", AssetType: "primary_media", Path: "media/missing.mp3"},
		},
	}
	signal := ui.NewSignal[*model.IntegrityReport](nil)
	tester := ui.NewTester(func() { integrityReportDialog(store, signal) }, 700, 500)
	t.Cleanup(tester.Close)
	frame(t, tester)
	signal.Set(report)
	frame(t, tester)
	for _, text := range []string{"Missing Primary Media", "Primary media", "media/missing.mp3", "Remove selected entries"} {
		if !tester.HasText(text) {
			t.Fatalf("integrity report text %q missing; texts: %v", text, tester.Texts())
		}
	}
	if err := tester.Click("Primary media · abcdef12"); err != nil {
		t.Fatalf("select missing primary entry: %v", err)
	}
	frame(t, tester)
	if err := tester.Click("Remove selected entries"); err != nil {
		t.Fatalf("start integrity cleanup: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("1 entries will be removed from the library. Orphaned files are not deleted.") {
		t.Fatalf("cleanup confirmation missing; texts: %v", tester.Texts())
	}
	if got := countText(tester.Texts(), "Remove entries"); got != 1 {
		t.Fatalf("cleanup confirmation shows %d confirm buttons; texts: %v", got, tester.Texts())
	}
}

func TestMissingLibraryRecoveryOffersOtherLibrariesAsActions(t *testing.T) {
	store := testStore(t)
	activeID := "missing"
	store.LibraryStatus.Set(appstate.LibraryStatus{Ready: true, Registry: model.LibraryRegistrySnapshot{
		ActiveLibraryID:          &activeID,
		ActiveLibraryUnavailable: &model.ActiveLibraryUnavailable{Path: "/missing/library", Reason: "not_found"},
		Libraries: []model.RegisteredLibrary{
			{Kind: model.LibraryKindLocal, ID: activeID, DisplayName: "Missing", RootPath: "/missing/library"},
			{Kind: model.LibraryKindLocal, ID: "backup", DisplayName: "Backup Library", RootPath: "/backup"},
		},
	}})
	tester := ui.NewTester(func() { MissingLibraryRecoveryView(store) }, 900, 700)
	defer tester.Close()
	frame(t, tester)
	info, ok := tester.AccessNamed("Backup Library")
	if !ok || info.Role != ui.RoleButton {
		t.Fatalf("other library action missing or not a button: %#v", info)
	}
}

func TestSeparationSettingsMatchMainCopyAndPersist(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg}, func(fn func()) { fn() })
	tester := openSettings(t, store)
	if err := tester.Click("Separation"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	for _, want := range []string{
		"Default separation",
		"Choose how new songs are split. Existing separations are not affected.",
		"2-Stem",
		"Vocals + Accompaniment",
		"4-Stem",
		"Vocals + Drums + Bass + Other",
		"Hide “Upgrade All to 4-stem”",
		"Hide the sidebar button that re-separates all songs into 4-stem mode.",
		"Separation model",
		"Standard",
		"Default speed and quality balance",
		"Fine-tuned (Experimental)",
		"May produce artifacts in accompaniment tracks",
		"Not downloaded",
		"Separation engine",
		"Computer processor",
		"Software only. Works on all devices, but slowest.",
	} {
		if !tester.HasText(want) {
			t.Fatalf("separation settings missing %q; texts: %v", want, tester.Texts())
		}
	}
	if err := tester.Click("2-Stem"); err != nil {
		t.Fatalf("click 2-Stem: %v", err)
	}
	frame(t, tester)
	cfgValue := cfg.Config()
	if got := cfgValue.EffectiveStemMode(); got != model.StemModeTwo {
		t.Fatalf("stem mode = %q", got)
	}
	if err := tester.Click("Hide “Upgrade All to 4-stem”"); err != nil {
		t.Fatalf("click hide upgrade: %v", err)
	}
	frame(t, tester)
	cfgValue = cfg.Config()
	if !cfgValue.EffectiveHideUpgradeAll() || !store.HideUpgradeAll.Peek() {
		t.Fatalf("hide upgrade not persisted and reflected: cfg=%v store=%v", cfgValue.EffectiveHideUpgradeAll(), store.HideUpgradeAll.Peek())
	}
	if err := tester.Click("Fine-tuned (Experimental)"); err != nil {
		t.Fatalf("click fine-tuned model: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Experimental Model") {
		t.Fatalf("fine-tuned warning missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Use Fine-tuned Model"); err != nil {
		t.Fatalf("confirm fine-tuned model: %v", err)
	}
	frame(t, tester)
	cfgValue = cfg.Config()
	if got := cfgValue.EffectiveModelVariant(); got != model.ModelVariantHtdemucsFT {
		t.Fatalf("model variant = %q", got)
	}
}

func TestGeneralSettingsHideSeparateAllMatchesMainAndPersists(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg}, func(fn func()) { fn() })
	tester := openSettings(t, store)
	if err := tester.Click("General"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	for _, want := range []string{"Hide “Separate All”", "Hide the sidebar button that separates all songs."} {
		if !tester.HasText(want) {
			t.Fatalf("general settings missing %q; texts: %v", want, tester.Texts())
		}
	}
	if err := tester.Click("Hide “Separate All”"); err != nil {
		t.Fatalf("click hide separate all: %v", err)
	}
	frame(t, tester)
	cfgValue := cfg.Config()
	if !cfgValue.EffectiveHideBatchSeparate() || !store.HideBatchSeparate.Peek() {
		t.Fatalf("hide separate all not persisted and reflected: cfg=%v store=%v", cfgValue.EffectiveHideBatchSeparate(), store.HideBatchSeparate.Peek())
	}
}

func TestRemoteConnectErrorTextExplainsMissingGoogleClient(t *testing.T) {
	store := testStore(t)
	err := fmt.Errorf("remote authorization required: OAuth client id is missing")
	if got := remoteConnectErrorText(store, model.RemoteProviderGoogleDrive, err); got != "This build has no Google Drive sign-in configured." {
		t.Fatalf("missing-client message %q", got)
	}
	if got := remoteConnectErrorText(store, model.RemoteProviderDropbox, err); got == "This build has no Google Drive sign-in configured." {
		t.Fatal("Dropbox error used the Google missing-client message")
	}
}

func TestGoogleDriveReauthorizationMessageOpensExistingFlow(t *testing.T) {
	store := testStore(t)
	active := "drive-lib"
	provider := model.RemoteProviderGoogleDrive
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries: []model.RegisteredLibrary{{
				Kind: model.LibraryKindRemote, ID: active, DisplayName: "Drive", Provider: &provider,
				RemoteRootLocator: "OpenKara", RemotePathDisplay: "OpenKara",
				ConnectionConfig: &model.RemoteConnectionConfig{Type: provider},
			}},
		},
	})
	store.RemoteReauthorizationNeeded.Set(true)
	tester := openSettings(t, store)
	if !tester.HasText("This library needs access to all files in its Google Drive folder. Reauthorize it to keep syncing.") {
		t.Fatalf("Drive reauthorization message missing; texts: %v", tester.Texts())
	}
	if err := tester.Click("Reauthorize remote repository"); err != nil {
		t.Fatalf("open reauthorization flow: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Renew access to this remote repository. If the repository was moved, OpenKara will ask before replacing the saved location.") {
		t.Fatalf("existing reauthorization flow did not open; texts: %v", tester.Texts())
	}
	if tester.HasText("Display name") {
		t.Fatalf("reauthorization should keep the library name without asking; texts: %v", tester.Texts())
	}
}

func TestSnapshotChoiceRowListsDriveCopies(t *testing.T) {
	store := testStore(t)
	active := "drive-choice"
	provider := model.RemoteProviderGoogleDrive
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries: []model.RegisteredLibrary{{
				Kind: model.LibraryKindRemote, ID: active, DisplayName: "Drive", Provider: &provider,
				RemoteRootLocator: "OpenKara", RemotePathDisplay: "OpenKara",
				ConnectionConfig: &model.RemoteConnectionConfig{Type: provider},
			}},
		},
	})
	store.RemoteState.Set(remote.StateChoiceNeeded)
	modified := time.Date(2024, 1, 2, 15, 4, 0, 0, time.UTC)
	choices := []remote.ObjectChoice{{ID: "newer", Size: 1536, ModifiedTime: modified}, {ID: "older", Size: 5, ModifiedTime: modified.Add(-24 * time.Hour)}}
	store.RemoteSnapshotChoices.Set(&appstate.RemoteSnapshotChoiceSet{LibraryID: active, Choices: choices})
	tester := openSettings(t, store)
	if !tester.HasText("Google Drive contains more than one openkara.db in this folder. Choose which copy this library should use.") {
		t.Fatalf("snapshot choice explanation missing; texts: %v", tester.Texts())
	}
	for _, choice := range choices {
		if !tester.HasText(snapshotChoiceDetails(choice)) {
			t.Fatalf("snapshot choice details %q missing; texts: %v", snapshotChoiceDetails(choice), tester.Texts())
		}
	}
	if tester.HasText("Keep this computer's changes") || tester.HasText("Choose which version to keep. Neither choice affects playback.") {
		t.Fatalf("conflict copy shown for duplicate snapshot choice; texts: %v", tester.Texts())
	}
	titleBounds, ok := tester.Find("Drive")
	if !ok {
		t.Fatalf("library title bounds missing")
	}
	activeBounds, ok := tester.Find("Active")
	if !ok {
		t.Fatalf("active bounds missing")
	}
	moreBounds, ok := tester.Find("More actions for Drive")
	if !ok {
		t.Fatalf("more-action bounds missing")
	}
	choiceBounds, ok := tester.Find(snapshotChoiceDetails(choices[0]))
	if !ok {
		t.Fatalf("snapshot choice bounds missing")
	}
	if activeBounds.Y-titleBounds.Y > 32 || moreBounds.Y-titleBounds.Y > 32 {
		t.Fatalf("header controls moved down with snapshot choices: title=%v active=%v more=%v", titleBounds, activeBounds, moreBounds)
	}
	if choiceBounds.Y < moreBounds.Y+moreBounds.H {
		t.Fatalf("snapshot choices are not below the header row: choice=%v more=%v", choiceBounds, moreBounds)
	}
	label := "Use this copy · " + snapshotChoiceDetails(choices[0])
	if err := tester.Click(label); err != nil {
		t.Fatalf("choose snapshot copy %q: %v", label, err)
	}
}

func TestSyncStateShowsOnceInLibrarySettings(t *testing.T) {
	store := testStore(t)
	active := "drive-synced"
	provider := model.RemoteProviderGoogleDrive
	store.LibraryStatus.Set(appstate.LibraryStatus{
		Ready: true,
		Registry: model.LibraryRegistrySnapshot{
			ActiveLibraryID: &active,
			Libraries: []model.RegisteredLibrary{{
				Kind: model.LibraryKindRemote, ID: active, DisplayName: "Drive", Provider: &provider,
				RemoteRootLocator: "OpenKara", RemotePathDisplay: "OpenKara",
				ConnectionConfig: &model.RemoteConnectionConfig{Type: provider},
			}},
		},
	})
	store.RemoteState.Set(remote.StateUpToDate)
	tester := openSettings(t, store)
	want := tr(store, "settings.remoteStatus.upToDate")
	count := 0
	for _, text := range tester.Texts() {
		count += strings.Count(text, want)
	}
	if count != 1 {
		t.Fatalf("%q shown %d times; texts: %v", want, count, tester.Texts())
	}
}

type snapshotChoiceStore struct {
	*remote.FileStore
	choices []remote.ObjectChoice
}

func (s *snapshotChoiceStore) Stat(ctx context.Context, objectPath string) (string, int64, error) {
	if objectPath == "openkara.db" {
		return "", 0, remote.ErrChoiceNeeded
	}
	return s.FileStore.Stat(ctx, objectPath)
}

func (s *snapshotChoiceStore) ObjectChoices(context.Context, string) ([]remote.ObjectChoice, error) {
	return s.choices, nil
}

func (s *snapshotChoiceStore) ChooseObject(context.Context, string, string) error { return nil }

func remoteConnectFixture(t *testing.T, backing remote.Store) (*appstate.Store, *settingsPoster, string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "MKCOL" {
			w.WriteHeader(http.StatusCreated)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remoteSvc, err := remote.NewService(t.TempDir(), cfg, credentials.NewMemoryStore(), remote.WithProviderFactory(func(context.Context, model.RegisteredLibrary) (remote.Store, error) {
		return backing, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remoteSvc.Close() })
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg, Remote: remoteSvc}, poster.post)
	return store, poster, server.URL
}

func startWebDAVConnect(store *appstate.Store, serverURL string, done func()) *cloudLibraryFlow {
	flow := newCloudLibraryFlow(store, done)
	flow.provider.Set(model.RemoteProviderWebDAV)
	flow.serverURL.Set(serverURL)
	flow.rootPath.Set("repo")
	flow.username.Set("user")
	flow.password.Set("pass")
	addCloudCandidate(store, flow, model.RemoteLibraryCandidate{Provider: model.RemoteProviderWebDAV, RemoteRootLocator: "repo", DisplayName: "Cloud"})
	return flow
}

func drainSettingsUntil(poster *settingsPoster, condition func() bool) bool {
	// Generous for race-enabled Windows runners; it only bounds a failure.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if condition() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	poster.drain()
	return condition()
}

func TestRemoteConnectChoiceNeededOpensLibrarySettingsWithoutSuccessToast(t *testing.T) {
	modified := time.Date(2024, 1, 2, 15, 4, 0, 0, time.UTC)
	choices := []remote.ObjectChoice{
		{ID: "newer", Size: 1536, ModifiedTime: modified},
		{ID: "older", Size: 512, ModifiedTime: modified.Add(-24 * time.Hour)},
	}
	backing := &snapshotChoiceStore{FileStore: remote.NewFileStore(t.TempDir()), choices: choices}
	store, poster, serverURL := remoteConnectFixture(t, backing)
	done := make(chan struct{})
	flow := startWebDAVConnect(store, serverURL, func() { close(done) })
	doneClosed := func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	if !drainSettingsUntil(poster, doneClosed) {
		t.Fatalf("remote connect did not finish; status=%q", flow.status.Peek())
	}
	for _, toast := range store.Toasts.Peek() {
		if toast.Kind == appstate.ToastSuccess {
			t.Fatalf("choice-needed connect emitted a success toast: %+v", toast)
		}
	}
	if !store.SettingsOpen.Peek() || store.SettingsTab.Peek() != appstate.SettingsTabLibrary {
		t.Fatalf("choice-needed connect did not open library settings: open=%v tab=%v", store.SettingsOpen.Peek(), store.SettingsTab.Peek())
	}
	if store.RemoteState.Peek() != remote.StateChoiceNeeded {
		t.Fatalf("remote state = %q, want %q", store.RemoteState.Peek(), remote.StateChoiceNeeded)
	}
	set := store.RemoteSnapshotChoices.Peek()
	if set == nil || len(set.Choices) != 2 || set.Choices[0].ID != "newer" {
		t.Fatalf("snapshot choices not populated: %+v", set)
	}
}

func TestRemoteConnectSuccessToastUsesAddLibraryTitle(t *testing.T) {
	store, poster, serverURL := remoteConnectFixture(t, remote.NewFileStore(t.TempDir()))
	done := make(chan struct{})
	flow := startWebDAVConnect(store, serverURL, func() { close(done) })
	doneClosed := func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	if !drainSettingsUntil(poster, doneClosed) {
		t.Fatalf("remote connect did not finish; status=%q", flow.status.Peek())
	}
	toasts := store.Toasts.Peek()
	if len(toasts) != 1 || toasts[0].Kind != appstate.ToastSuccess || toasts[0].Title != "Add library" || toasts[0].Message != "Remote repository connected." {
		t.Fatalf("success toast mismatch: %+v", toasts)
	}
	if toasts[0].Title == "Add library…" {
		t.Fatalf("success toast used the ellipsis action title: %+v", toasts[0])
	}
}

func TestClosableSettingsShowsCloseButton(t *testing.T) {
	store := testStore(t)
	if _, ok := openSettings(t, store).Find("Close"); ok {
		t.Fatal("settings in a native window drew its own close button")
	}

	store.SettingsOpen.Set(true)
	tester := ui.NewTester(func() { View(store, true) }, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	if err := tester.Click("Close"); err != nil {
		t.Fatal(err)
	}
	if store.SettingsOpen.Peek() {
		t.Fatal("close button left settings open")
	}
}
