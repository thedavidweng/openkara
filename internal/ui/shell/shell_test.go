package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/separator"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func testServices() *app.Services {
	translator, err := i18n.New("en")
	if err != nil {
		panic(err)
	}
	return &app.Services{I18n: translator}
}

func testStore() *appstate.Store {
	return appstate.NewStore(testServices(), func(fn func()) { fn() })
}

func strptr(s string) *string { return &s }

func legacyCompareText(a, b *string, useAlphabetBucketOrder bool) int {
	ak, bk := normalizeText(a), normalizeText(b)
	if ak == "" || bk == "" {
		return cmp.Compare(boolScore(ak == ""), boolScore(bk == ""))
	}
	if useAlphabetBucketOrder {
		if c := cmp.Compare(alphabetBucketOrder(ak), alphabetBucketOrder(bk)); c != 0 {
			return c
		}
	}
	return compareLibraryText(ak, bk)
}

func legacyCompareSongs(a, b model.Song, mode config.LibrarySortMode) int {
	var c int
	switch mode {
	case config.LibrarySortTitleAsc, "title":
		c = legacyCompareText(a.Title, b.Title, true)
		if c == 0 {
			c = legacyCompareText(a.Artist, b.Artist, false)
		}
	case config.LibrarySortArtistAsc, "artist":
		c = legacyCompareText(a.Artist, b.Artist, true)
		if c == 0 {
			c = legacyCompareText(a.Title, b.Title, false)
		}
	case "duration", "duration_desc":
		c = cmp.Compare(b.DurationMS, a.DurationMS)
	default:
		c = cmp.Compare(b.ImportedAt, a.ImportedAt)
		if c == 0 {
			c = legacyCompareText(a.Title, b.Title, false)
		}
		if c == 0 {
			c = legacyCompareText(a.Artist, b.Artist, false)
		}
	}
	if c == 0 && mode != config.LibrarySortRecentlyImported {
		c = cmp.Compare(b.ImportedAt, a.ImportedAt)
	}
	if c == 0 {
		c = legacyCompareText(a.Title, b.Title, false)
	}
	if c == 0 {
		c = strings.Compare(a.Hash, b.Hash)
	}
	return c
}

func legacySongMatchesQuery(song model.Song, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(displayTitle(song)), query) || strings.Contains(strings.ToLower(displayArtist(song)), query) {
		return true
	}
	for _, field := range []*string{song.Album, song.FilePath} {
		if field != nil && strings.Contains(strings.ToLower(*field), query) {
			return true
		}
	}
	return false
}

func TestSongMatchesQueryMatchesLegacySemantics(t *testing.T) {
	album := "Live Át Omega"
	path := "/music/AΩ/Track 10.flac"
	songs := []model.Song{
		{Hash: "unicode-title", Title: strptr("AΩmega"), Artist: strptr("Artist"), Album: &album, FilePath: &path},
		{Hash: "ascii-title", Title: strptr("Alpha Bravo"), Artist: strptr("Adele"), Album: strptr("Greatest Hits"), FilePath: strptr("/Music/Adele/Alpha.flac")},
		{Hash: "fallback-path", Artist: strptr("郑州"), FilePath: strptr("/Media/北京/Song.MP3")},
		{Hash: "empty-fields"},
	}
	queries := []string{"", "  ", "alpha", "ALPHA", "aω", "AΩ", "郑州", "北京", "track 10", "omega", "Ω", "missing", "  ALPHA  "}
	for _, song := range songs {
		for _, query := range queries {
			if got, want := songMatchesQuery(song, query), legacySongMatchesQuery(song, query); got != want {
				t.Errorf("songMatchesQuery(%q, %q) = %v, want %v", song.Hash, query, got, want)
			}
		}
	}
}

func TestFilteredSortedSongsMatchesLegacyOrdering(t *testing.T) {
	titles := []*string{nil, strptr(""), strptr("  "), strptr("Alpha"), strptr("alpha"), strptr("Álpha"), strptr("北京"), strptr("上海"), strptr("10cc"), strptr("2 Unlimited"), strptr("Alpha")}
	artists := []*string{nil, strptr(""), strptr("Adele"), strptr("adele"), strptr("Özlem"), strptr("陈奕迅"), strptr("周杰伦"), strptr("10cc"), strptr("Adele")}
	songs := make([]model.Song, 0, len(titles)*len(artists))
	for i, title := range titles {
		for j, artist := range artists {
			path := strptr("/music/file" + strings.Repeat("x", i+j) + ".flac")
			songs = append(songs, model.Song{
				Hash:       fmt.Sprintf("hash-%02d-%02d", i, j),
				Title:      title,
				Artist:     artist,
				FilePath:   path,
				DurationMS: int64(120_000 + (i%3)*1000),
				ImportedAt: int64(100 + j%4),
			})
		}
	}
	for i := len(songs) - 1; i > 0; i-- {
		j := (i*37 + 11) % (i + 1)
		songs[i], songs[j] = songs[j], songs[i]
	}
	modes := []config.LibrarySortMode{config.LibrarySortTitleAsc, config.LibrarySortArtistAsc, config.LibrarySortRecentlyImported, config.LibrarySortMode("duration"), config.LibrarySortMode("duration_desc")}
	for _, mode := range modes {
		want := append([]model.Song(nil), songs...)
		slices.SortStableFunc(want, func(a, b model.Song) int { return legacyCompareSongs(a, b, mode) })
		got := filteredSortedSongs(songs, "", mode)
		if len(got) != len(want) {
			t.Fatalf("%s: got %d songs, want %d", mode, len(got), len(want))
		}
		for i := range want {
			if got[i].Hash != want[i].Hash {
				t.Fatalf("%s: order differs at %d: got %s, want %s", mode, i, got[i].Hash, want[i].Hash)
			}
		}
	}
}

type shellPoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *shellPoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *shellPoster) drain() {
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

func queuedShellStore() (*appstate.Store, *shellPoster) {
	poster := &shellPoster{}
	return appstate.NewStore(testServices(), poster.post), poster
}

func waitForShellQueue(t *testing.T, poster *shellPoster, store *appstate.Store, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if len(store.Queue.Peek()) == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("queue length never became %d: %#v", n, store.Queue.Peek())
}

func waitForShellCondition(t *testing.T, poster *shellPoster, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(message)
}

func writeShellWAV(t *testing.T, path string) {
	t.Helper()
	const sampleRate = 8000
	const samples = sampleRate / 4
	data := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		sample := int16(math.Sin(2*math.Pi*440*float64(i)/sampleRate) * 12000)
		binary.LittleEndian.PutUint16(data[i*2:], uint16(sample))
	}
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(data)))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func shortcutAudioStore(t *testing.T) (*appstate.Store, *shellPoster, *audio.Engine) {
	t.Helper()
	mediaPath := t.TempDir() + "/song.wav"
	writeShellWAV(t, mediaPath)
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(audio.MapSongResolver{
		"song": {Hash: "song", FilePath: &mediaPath, AudioSourceKind: model.AudioSourceOriginal},
	}, audio.WithPlayerFactory(factory))
	t.Cleanup(func() { engine.Close() })
	store, poster := queuedShellStore()
	store.Services.Audio = engine
	return store, poster, engine
}

func findAccessTextRect(tester *ui.Tester, label string) (ui.Rect, bool) {
	for _, node := range tester.Access().Nodes {
		if node.Role == ui.RoleText && node.Label == label {
			return ui.Rect{X: float32(node.Bounds.X), Y: float32(node.Bounds.Y), W: float32(node.Bounds.W), H: float32(node.Bounds.H)}, true
		}
	}
	return ui.Rect{}, false
}

func seedSongs(store *appstate.Store) {
	store.Songs.Set([]model.Song{
		{Hash: "b", Title: strptr("Beta"), Artist: strptr("Zulu"), DurationMS: 180_000, ImportedAt: 20},
		{Hash: "a", Title: strptr("Alpha"), Artist: strptr("Adele"), DurationMS: 120_000, ImportedAt: 10},
		{Hash: "c", Title: strptr("Gamma"), Artist: strptr("Adele"), DurationMS: 240_000, ImportedAt: 30},
	})
}

func TestToastHostRendersAndDismisses(t *testing.T) {
	store := testStore()
	store.Notify(appstate.ToastWarning, "Can't play song", "No play rights")
	tester := ui.NewTester(func() { ToastHost(store) }, 420, 180)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("Can't play song") || !tester.HasText("No play rights") {
		t.Fatalf("toast content missing: %q", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleAlert, "Can't play song"); !ok {
		t.Fatalf("warning toast does not use an alert live region")
	}
	if err := tester.Click("Close"); err != nil {
		t.Fatalf("click toast close: %v", err)
	}
	if got := store.Toasts.Peek(); len(got) != 0 {
		t.Fatalf("toast was not dismissed: %+v", got)
	}
}

func TestMicRequestNamesTheGuestUntilAnswered(t *testing.T) {
	store := testStore()
	store.PhoneRemote.Set(model.PhoneRemoteStatus{MicRequests: []model.GuestMicRequest{{ID: "1", Name: "Alex"}}})
	tester := ui.NewTester(func() { ToastHost(store) }, 420, 180)
	defer tester.Close()
	tester.Frame()
	if _, ok := tester.AccessByRole(ui.RoleAlert, "Alex wants to sing"); !ok || !tester.HasText("Allow") || !tester.HasText("Don't Allow") {
		t.Fatalf("microphone request missing: %q", tester.Texts())
	}
	store.PhoneRemote.Set(model.PhoneRemoteStatus{})
	tester.Frame()
	if tester.HasText("Alex wants to sing") {
		t.Fatal("an answered request stays on screen")
	}
}

func TestErrorToastOffersRetryAndCopyDebugInfo(t *testing.T) {
	store := testStore()
	calls := 0
	store.ReportErrorWithRetry("Playback error", &model.CommandError{Code: model.ErrMediaReadFailed, Message: "decode failed", Retryable: true}, func() { calls++ })
	tester := ui.NewTester(func() { ToastHost(store) }, 420, 180)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("Try Again") {
		t.Fatalf("retry action missing: %q", tester.Texts())
	}
	if !tester.HasText("Copy debug info") {
		t.Fatalf("copy debug action missing: %q", tester.Texts())
	}
	if err := tester.Click("Try Again"); err != nil {
		t.Fatalf("click retry: %v", err)
	}
	if calls != 1 {
		t.Fatalf("retry calls = %d, want 1", calls)
	}
	if got := store.Toasts.Peek(); len(got) != 0 {
		t.Fatalf("retry did not dismiss toast: %+v", got)
	}
}

func TestVisibleToastRelocalizesInPlace(t *testing.T) {
	mygo.App.SetLanguages("en", "zh-CN")
	t.Cleanup(func() { mygo.App.SetLanguages() })
	store := testStore()
	tester := ui.NewTester(func() { ToastHost(store) }, 420, 180)
	id := store.Notify(appstate.ToastSuccess, store.T("settings.about.copyDebugInfo"), store.T("settings.about.copied"))
	t.Cleanup(func() {
		// Cancels the auto-dismiss timer so it cannot fire during a later test.
		store.DismissToast(id)
		tester.SetLocale("")
		tester.Close()
	})
	tester.Frame()
	if !tester.HasText("Copy debug info") || !tester.HasText("Copied!") {
		t.Fatalf("English toast missing: %q", tester.Texts())
	}
	if !store.Services.I18n.SetLocale("zh-CN") {
		t.Fatal("zh-CN catalog missing")
	}
	tester.SetLocale("zh-CN")
	tester.Frame()
	if !tester.HasText("复制调试信息") || !tester.HasText("已复制！") {
		t.Fatalf("visible toast did not relocalize: %q", tester.Texts())
	}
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
	wantAirplay := 0
	if runtime.GOOS == "darwin" {
		wantAirplay = 1
	}
	if airplay != wantAirplay || monitor != 1 {
		t.Fatalf("slots built airplay=%d monitor=%d", airplay, monitor)
	}
	airplayRect, airplayOK := tester.Find("AirPlay")
	monitorRect, monitorOK := tester.Find("Monitors")
	if !monitorOK || airplayOK != (runtime.GOOS == "darwin") {
		t.Fatalf("top-right toolbar buttons are missing")
	}
	if airplayOK && airplayRect.X >= monitorRect.X {
		t.Fatalf("toolbar order is airplay=%#v monitor=%#v, want AirPlay → Monitor", airplayRect, monitorRect)
	}
	if _, settingsFound := tester.Find("Settings"); !settingsFound {
		t.Fatalf("chrome is missing the Settings button")
	}
	if err := tester.Click("Settings"); err != nil || !store.SettingsOpen.Peek() {
		t.Fatalf("settings button click err=%v open=%v", err, store.SettingsOpen.Peek())
	}
	store.SettingsOpen.Set(false)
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
}

func TestWindowChromeHidesLibraryActionsDuringOnboardingAndRecovery(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() {
		WindowChrome(store, ChromeSlots{
			ForceCustomBar: true,
			AirPlayButton:  func() { ui.Button("AirPlay").Label("AirPlay") },
			MonitorButton:  func() { ui.Button("Monitors").Label("Monitors") },
		})
	}, 900, 90)
	defer tester.Close()
	for _, view := range []appstate.ViewID{appstate.ViewOnboarding, appstate.ViewMissingLibrary} {
		store.ActiveView.Set(view)
		tester.Frame()
		for _, label := range []string{"Toggle sidebar", "Import", "Monitors"} {
			if _, found := tester.Find(label); found {
				t.Fatalf("%s shows %q", view, label)
			}
		}
		if runtime.GOOS == "darwin" {
			if _, found := tester.Find("AirPlay"); found {
				t.Fatalf("%s shows AirPlay", view)
			}
		}
	}
	store.ActiveView.Set(appstate.ViewLibrary)
	tester.Frame()
	for _, label := range []string{"Toggle sidebar", "Import", "Monitors"} {
		if _, found := tester.Find(label); !found {
			t.Fatalf("library chrome missing %q", label)
		}
	}
}

func TestWindowChromeImportFollowsLocale(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { WindowChrome(store, ChromeSlots{}) }, 900, 90)
	defer tester.Close()
	tester.Frame()
	if !tester.HasExactText("Import") {
		t.Fatalf("English import label missing: %v", tester.Texts())
	}
	if !store.Services.I18n.SetLocale("zh-CN") {
		t.Fatal("zh-CN locale missing")
	}
	store.Locale.Set("zh-CN")
	tester.Frame()
	if !tester.HasExactText("导入") {
		t.Fatalf("localized import label missing: %v", tester.Texts())
	}
	if tester.HasExactText("Import") {
		t.Fatalf("stale English import label remains: %v", tester.Texts())
	}
}

func TestWindowChromeTooltipsShowShortcuts(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { WindowChrome(store, ChromeSlots{ForceCustomBar: true}) }, 900, 90)
	defer tester.Close()
	tester.Frame()
	for _, c := range []struct {
		label string
		key   ui.Key
	}{{"Toggle sidebar", ui.KeyB}, {"Import", ui.KeyO}, {"Settings", ui.KeyComma}} {
		keys := ui.ShortcutText(ui.Cmd, c.key)
		if err := tester.Hover(c.label); err != nil {
			t.Fatal(err)
		}
		tester.Advance(time.Second)
		if !tester.HasExactText(keys) {
			t.Errorf("%s tooltip lacks %q: %v", c.label, keys, tester.Texts())
		}
		if access, _ := tester.AccessByRole(ui.RoleButton, c.label); access.KeyShortcuts != keys {
			t.Errorf("%s key shortcut = %q, want %q", c.label, access.KeyShortcuts, keys)
		}
		tester.MoveTo(ui.Point{X: 450, Y: 80})
		tester.Advance(time.Second)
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
	for _, label := range []string{"Import"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("mac chrome missing clickable %q: %v", label, err)
		}
	}
}

func TestSidebarShowsRemoteReconcileProgressAndResult(t *testing.T) {
	store := testStore()
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.Services.Config = manager
	active := "lib-remote"
	if err := manager.Update(func(cfg *config.AppConfig) {
		cfg.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindSyncedFolder, ID: active, DisplayName: "Cloud", RootPath: t.TempDir()}}
		cfg.ActiveLibraryID = &active
	}); err != nil {
		t.Fatal(err)
	}
	store.RemoteState.Set(remote.StateUpToDate)
	store.RemoteReconcile.Set(model.RemoteReconcileProgress{LibraryID: active, Running: true, Checked: 120, Total: 900})
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("Checking files… 120 of 900") {
		t.Fatalf("sidebar reconcile progress missing; texts: %v", tester.Texts())
	}
	before := len(tester.Remakes())
	store.RemoteReconcile.Set(model.RemoteReconcileProgress{LibraryID: active, Running: true, Checked: 121, Total: 900})
	tester.Frame()
	if !tester.HasText("Checking files… 121 of 900") {
		t.Fatalf("sidebar reconcile progress did not advance; texts: %v", tester.Texts())
	}
	for _, remake := range tester.Remakes()[before:] {
		t.Errorf("reconcile progress remade %d nodes at %s", remake.Made, remake.At)
	}
	store.RemoteReconcile.Set(model.RemoteReconcileProgress{LibraryID: active, Finished: true, Checked: 900, Total: 900, AddedSongs: 3, MissingEntries: 2})
	tester.Frame()
	if !tester.HasText("Added 3 songs, 2 missing") {
		t.Fatalf("sidebar reconcile result missing; texts: %v", tester.Texts())
	}
}

func TestSidebarRendersLibraryAndFiltersSongs(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	for _, want := range []string{"Alpha", "Beta", "Gamma", "All Tracks", "Playlists", "Songs"} {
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

func TestSongRowLongTitleAndArtistClipBeforeAction(t *testing.T) {
	store := testStore()
	title := strings.Repeat("M", 60)
	artist := strings.Repeat("A", 60)
	songID := "long"
	store.Songs.Set([]model.Song{{Hash: songID, Title: &title, Artist: &artist, DurationMS: 180_000}})
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, IsPlaying: true})
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()

	if _, found := findAccessTextRect(tester, title); !found {
		t.Fatalf("long title text is missing")
	}
	artistRect, ok := findAccessTextRect(tester, artist)
	if !ok {
		t.Fatalf("long artist text is missing")
	}
	if _, actionFound := tester.Find("Separate"); actionFound {
		t.Fatalf("song row still carries a permanent separation action")
	}
	durationRect, ok := tester.Find("3:00")
	if !ok {
		t.Fatalf("song duration is missing")
	}
	artistCenter := artistRect.Y + artistRect.H/2
	durationCenter := durationRect.Y + durationRect.H/2
	if delta := artistCenter - durationCenter; delta < -0.6 || delta > 0.6 {
		t.Fatalf("duration should share the artist row: artist=%#v duration=%#v", artistRect, durationRect)
	}
	if durationRect.X <= artistRect.X {
		t.Fatalf("duration should be right of the artist: artist=%#v duration=%#v", artistRect, durationRect)
	}
	if durationRect.W != 42 {
		t.Fatalf("duration column width = %v, want fixed trailing 42px", durationRect.W)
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
	if tester.HasText("Songs") {
		t.Fatalf("active playlist mode still renders the local-music sort header")
	}
	if !tester.HasText("Playlists") {
		t.Fatalf("active playlist mode must keep the playlists section")
	}
	if err := tester.Click("Back to library"); err != nil {
		t.Fatalf("click playlist back button: %v", err)
	}
	if store.ActivePlaylistID.Peek() != "" {
		t.Fatalf("back did not clear the active playlist")
	}
}

func TestSidebarShortWindowCollapsesSongListAroundOnlineSources(t *testing.T) {
	store := testStore()
	seedSongs(store)
	version := "1.0.0"
	store.StreamingSources.Set([]model.StreamingSource{{SourceID: "netease", Name: "NetEase", InstalledVersion: &version, Enabled: true, Loaded: true, State: model.SourceReady}})
	store.Playlists.Set([]model.Playlist{{ID: "p1", Name: "Favorites", SongCount: 2}})
	const height = 420
	tester := ui.NewTester(func() { Sidebar(store) }, 360, height)
	defer tester.Close()
	tester.Frame()
	var listY, listHeight float64
	foundList := false
	for i := range tester.Access().Nodes {
		node := &tester.Access().Nodes[i]
		if node.Role == ui.RoleList {
			listY, listHeight, foundList = float64(node.Bounds.Y), float64(node.Bounds.H), true
			break
		}
	}
	if !foundList {
		t.Fatal("sidebar song list is missing")
	}
	if listHeight >= 3*59 {
		t.Fatalf("song list did not collapse around the fixed navigation sections: height=%v", listHeight)
	}
	if bottom := listY + listHeight; bottom > height+0.5 {
		t.Fatalf("song list overflows the short window: bottom=%v height=%v", bottom, height)
	}
	for _, label := range []string{"Online sources", "NetEase", "Playlists", "Favorites", "Songs"} {
		rect, ok := tester.Find(label)
		if !ok || rect.Y < 0 || rect.Y > float32(height) {
			t.Fatalf("%q is not visible in the collapsed sidebar: rect=%#v ok=%v", label, rect, ok)
		}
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
	if alpha.H < 47.5 || alpha.H > 48.5 {
		t.Fatalf("song row height = %v, want the 48px row (36px artwork + 6px padding)", alpha.H)
	}
	if gap := beta.Y - (alpha.Y + alpha.H); gap < 3.5 || gap > 4.5 {
		t.Fatalf("song row gap = %v, want 4px", gap)
	}
	rail, ok := tester.Find("Alphabet navigation")
	if !ok {
		t.Fatalf("alphabet rail element is missing")
	}
	if rail.Y+rail.H <= 0 {
		t.Fatalf("alphabet rail has empty bounds: %#v", rail)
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
	if store.ActiveView.Peek() != appstate.ViewGlobalSearch {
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
	if got, want := store.SidebarWidth.Peek(), float32(appstate.SidebarMaxWidth); got != want {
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
	if batchSeparationInProgress(batch) {
		t.Fatalf("batch with every song completed, skipped or failed still counts as running")
	}
}

func TestSongListSelectionAndContextMenu(t *testing.T) {
	store, poster := queuedShellStore()
	store.Services.Audio = audio.NewEngine(audio.MapSongResolver{"a": {Hash: "a"}, "b": {Hash: "b"}, "c": {Hash: "c"}})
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
	labels := tester.Menu()
	if len(labels) == 0 {
		labels = tester.Texts()
	}
	for _, want := range []string{"Play Now", "Play Next", "Add to Queue", "Add to Playlist…", "Separate Stems", "Edit Info", "Properties", "Reveal Song File", "Delete"} {
		found := false
		for _, label := range labels {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("context menu missing %q in %#v", want, labels)
		}
	}
	if len(tester.Menu()) != 0 {
		if err := tester.ChooseMenuItem("Add to Queue"); err != nil {
			t.Fatalf("choose Add to Queue: %v", err)
		}
	} else if err := tester.Click("Add to Queue"); err != nil {
		t.Fatalf("choose Add to Queue: %v", err)
	}
	waitForShellQueue(t, poster, store, 1)
	if got := store.Queue.Peek(); got[0].SongID != "b" {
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

func TestEditableTargetSuppressesCommandShortcuts(t *testing.T) {
	store := testStore()
	value := ui.NewSignal("")
	tester := ui.NewTester(func() {
		ui.Column().Children(func() {
			WindowChrome(store, ChromeSlots{})
			uikit.TextField(uikit.ThemeForMode(true), value, "").Label("Shortcut target").AutoFocus()
		})
	}, 700, 300)
	defer tester.Close()
	tester.Frame()
	if !tester.Focused("Shortcut target") {
		t.Fatalf("test input did not take the focus")
	}
	tester.Key(ui.Cmd, ui.KeyB)
	if !store.SidebarOpen.Peek() {
		t.Fatalf("Cmd/Ctrl+B toggled the sidebar while typing in an input")
	}
	tester.Key(ui.Cmd, ui.KeyComma)
	if !store.SettingsOpen.Peek() {
		t.Fatalf("Cmd/Ctrl+, should remain available while typing in an input")
	}
}

func TestShiftedLyricsFontShortcutIsBound(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { WindowChrome(store, ChromeSlots{}) }, 700, 120)
	defer tester.Close()
	tester.Frame()
	tester.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	if got := store.LyricsFontSize.Peek(); got != 36 {
		t.Fatalf("Cmd/Ctrl+Shift+= lyrics font size = %v, want 36", got)
	}
}

func TestLyricsFontShortcutsUseStepperLimitsAndPersist(t *testing.T) {
	store := testStore()
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.Services.Config = manager
	store.LyricsFontSize.Set(24)
	key := func(k ui.Key) bool {
		return HandleKeyEvent(store, ui.KeyEvent{Key: k, Mods: ui.Cmd})
	}
	if !key(ui.KeyMinus) || store.LyricsFontSize.Peek() != 24 {
		t.Fatalf("decrease at XS = %v, want the size to stay at 24", store.LyricsFontSize.Peek())
	}
	if !key(ui.KeyEqual) || store.LyricsFontSize.Peek() != 28 {
		t.Fatalf("increase from XS = %v, want 28", store.LyricsFontSize.Peek())
	}
	waitForSavedStep := func(want int8) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cfg := manager.Config()
			if cfg.EffectiveLyricsFontStep() == want {
				return
			}
			time.Sleep(time.Millisecond)
		}
		cfg := manager.Config()
		if got := cfg.EffectiveLyricsFontStep(); got != want {
			t.Fatalf("saved lyrics font step = %d, want %d", got, want)
		}
	}
	waitForSavedStep(-1)
	if !key(ui.Key0) || store.LyricsFontSize.Peek() != 32 {
		t.Fatalf("reset = %v, want 32", store.LyricsFontSize.Peek())
	}
	waitForSavedStep(0)
}

func TestSpaceDoesNothingWithoutATrackOrQueue(t *testing.T) {
	store, poster, engine := shortcutAudioStore(t)
	if !HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeySpace}) {
		t.Fatalf("Space was not handled")
	}
	time.Sleep(100 * time.Millisecond)
	poster.drain()
	if len(store.Toasts.Peek()) != 0 {
		t.Fatalf("Space with no track or queue reported an error: %#v", store.Toasts.Peek())
	}
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil || snapshot.SongID != nil || snapshot.IsPlaying {
		t.Fatalf("Space with no track or queue changed playback: %+v, err %v", snapshot, err)
	}
}

func TestSpaceDoesNotInterruptLoading(t *testing.T) {
	store, poster, engine := shortcutAudioStore(t)
	if _, err := engine.Enqueue(context.Background(), []string{"song"}, ""); err != nil {
		t.Fatal(err)
	}
	store.Queue.Set([]model.QueueItem{{ID: "q1", SongID: "song"}})
	store.Playback.Set(model.PlaybackSnapshot{State: model.PlaybackLoading})
	HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeySpace})
	time.Sleep(100 * time.Millisecond)
	poster.drain()
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID != nil || snapshot.IsPlaying {
		t.Fatalf("Space interrupted loading and started playback: %+v", snapshot)
	}
}

func TestSpaceStartsQueuedLibrarySongWhenIdle(t *testing.T) {
	store, poster, _ := shortcutAudioStore(t)
	if _, err := store.Services.Audio.Enqueue(context.Background(), []string{"song"}, ""); err != nil {
		t.Fatal(err)
	}
	store.Queue.Set([]model.QueueItem{{ID: "q1", SongID: "song"}})
	HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeySpace})
	waitForShellCondition(t, poster, func() bool {
		playback := store.Playback.Peek()
		return playback.SongID != nil && *playback.SongID == "song" && playback.IsPlaying
	}, "Space did not start the queued library song")
}

func TestSpaceActivatesFocusedButtonInsteadOfGlobalPlayback(t *testing.T) {
	store, poster, engine := shortcutAudioStore(t)
	if _, err := engine.Enqueue(context.Background(), []string{"song"}, ""); err != nil {
		t.Fatal(err)
	}
	store.Queue.Set([]model.QueueItem{{ID: "q1", SongID: "song"}})
	clicks := 0
	tester := ui.NewTester(func() {
		ui.Column().Children(func() {
			WindowChrome(store, ChromeSlots{})
			ui.Button("Focus action").Label("Focus action").OnClick(func() { clicks++ }).AutoFocus()
		})
	}, 700, 300)
	defer tester.Close()
	tester.Frame()
	tester.Key(0, ui.KeySpace)
	if clicks != 1 {
		t.Fatalf("Space clicks on a focused button = %d, want 1", clicks)
	}
	time.Sleep(50 * time.Millisecond)
	poster.drain()
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil || snapshot.SongID != nil {
		t.Fatalf("Space also triggered global playback behind a focused button: %+v, err %v", snapshot, err)
	}
}

func TestArrowKeysStayInFocusedSlider(t *testing.T) {
	store, poster, engine := shortcutAudioStore(t)
	if _, err := engine.SetVolume(context.Background(), 0.8); err != nil {
		t.Fatal(err)
	}
	store.Playback.Set(model.PlaybackSnapshot{Volume: 0.8})
	level := ui.NewSignal(0.2)
	tester := ui.NewTester(func() {
		ui.Column().Children(func() {
			WindowChrome(store, ChromeSlots{})
			ui.StepSlider(level, 0, 1, 0.05).Label("Level").AutoFocus()
		})
	}, 700, 300)
	defer tester.Close()
	tester.Frame()
	tester.Key(0, ui.KeyUp)
	if got := level.Peek(); got < 0.249 || got > 0.251 {
		t.Fatalf("focused slider level after ArrowUp = %v, want 0.25", got)
	}
	time.Sleep(50 * time.Millisecond)
	poster.drain()
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Volume != 0.8 {
		t.Fatalf("ArrowUp changed global volume behind a focused slider: %v", snapshot.Volume)
	}
}

func TestVolumeShortcutDefaultsToFullBeforeFirstSnapshot(t *testing.T) {
	store, poster, engine := shortcutAudioStore(t)
	HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeyDown})
	waitForShellCondition(t, poster, func() bool {
		snapshot, err := engine.Snapshot(context.Background())
		return err == nil && snapshot.Volume > 0.94 && snapshot.Volume < 0.96
	}, "ArrowDown did not treat the initial volume as 1")
}

func TestSeparateShortcutIgnoresNonSeparableSongs(t *testing.T) {
	cdgPath := "/tmp/song.cdg"
	cases := map[string]model.Song{
		"instrumental": {Hash: "instrumental", Instrumental: true, AudioSourceKind: model.AudioSourceOriginal},
		"cdg":          {Hash: "cdg", AudioSourceKind: model.AudioSourceOriginal, CdgPath: &cdgPath},
		"remote":       {Hash: "remote", AudioSourceKind: model.AudioSourceOriginalRemote},
	}
	for name, song := range cases {
		t.Run(name, func(t *testing.T) {
			store := testStore()
			batches := make(chan model.BatchSeparationStatus, 1)
			service := separator.NewService(separator.ServiceOptions{
				BackendFactory: func(context.Context, string, model.ExecutionProvider) (separator.InferenceBackend, error) {
					return nil, errors.New("separation backend unavailable in test")
				},
			})
			service.SetHooks(separator.Hooks{Batch: func(status model.BatchSeparationStatus) { batches <- status }})
			store.Services.Separator = service
			songID := song.Hash
			store.Songs.Set([]model.Song{song})
			store.Playback.Set(model.PlaybackSnapshot{SongID: &songID})
			HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeyS, Mods: ui.Cmd | ui.Shift})
			select {
			case status := <-batches:
				t.Fatalf("separation started for a non-separable song: %+v", status)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func TestYouTubeShortcutFollowsRuntimeEnablement(t *testing.T) {
	store := testStore()
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.Services.Config = manager
	tester := ui.NewTester(func() { WindowChrome(store, ChromeSlots{}) }, 700, 120)
	defer tester.Close()
	tester.Frame()
	if err := manager.Update(func(cfg *config.AppConfig) { enabled := true; cfg.YoutubeSourceEnabled = &enabled }); err != nil {
		t.Fatal(err)
	}
	tester.Key(ui.Cmd, ui.KeyL)
	if !store.YoutubeLinkOpen.Peek() {
		t.Fatalf("Cmd/Ctrl+L did not open the YouTube link dialog after the source was enabled")
	}
}

func TestFullscreenShortcutUsesAudienceToggle(t *testing.T) {
	store := testStore()
	called := 0
	if !HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeyF}, func() { called++ }) {
		t.Fatalf("F was not handled")
	}
	if called != 1 {
		t.Fatalf("F audience toggle calls = %d, want 1", called)
	}
	if store.IsFullscreen.Peek() {
		t.Fatalf("F changed the main window fullscreen state instead of the audience player")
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
	if !HandleKeyEvent(store, ui.KeyEvent{Key: ui.KeyF}, func() {}) {
		t.Fatalf("F did not toggle the audience player")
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
	wants := []string{"File", "Edit", "Window", "Help"}
	if runtime.GOOS == "darwin" {
		wants = append([]string{"OpenKara"}, wants[:2]...)
		wants = append(wants, "View")
	}
	for _, want := range wants {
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
	for _, unwanted := range []string{"Playback"} {
		for _, label := range labels {
			if label == unwanted {
				t.Fatalf("application menu unexpectedly contains %q", label)
			}
		}
	}
}

func TestImportDialogExtensionsMatchMain(t *testing.T) {
	want := []string{"mp3", "flac", "wav", "ogg", "m4a", "aac", "wma", "opus", "aiff", "aif", "cdg", "zip", "lrc"}
	if !slices.Equal(importDialogExtensions, want) {
		t.Fatalf("import extensions %v, want %v", importDialogExtensions, want)
	}
}

func TestSidebarEmptyPlaylistsSaysNoPlaylists(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	if !tester.HasExactText("No playlists") {
		t.Fatalf("empty playlists section copy missing: %q", tester.Texts())
	}
	if tester.HasExactText("This playlist is empty. Add songs from your library.") {
		t.Fatalf("sidebar uses the empty-playlist copy when there are no playlists")
	}
}

func TestEmptyPlaylistShowsPlaylistEmptyState(t *testing.T) {
	store := testStore()
	store.Playlists.Set([]model.Playlist{{ID: "p1", Name: "Favorites"}})
	store.ActivePlaylistID.Set("p1")
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 620)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("This playlist is empty. Add songs from your library.") {
		t.Fatalf("playlist empty state missing: %q", tester.Texts())
	}
	if tester.HasText("Import Music") {
		t.Fatalf("playlist empty state should not offer library import: %q", tester.Texts())
	}
}

func TestConfirmExpandedImportShowsSongCountBeforeImport(t *testing.T) {
	store := testStore()
	confirmExpandedImport(store, model.ExpandedImportPaths{Paths: []string{"/music/a.mp3", "/music/a.cdg", "/music/b.wav"}, SongCount: 2})
	tester := ui.NewTester(func() { DialogHost(store) }, 460, 280)
	defer tester.Close()
	tester.Frame()
	for _, want := range []string{"Confirm import", "Import 2 songs?", "Import"} {
		if !tester.HasText(want) {
			t.Fatalf("import confirmation missing %q: %q", want, tester.Texts())
		}
	}
	confirmDialog.Set(nil)
}

func TestBuildAmbiguousCdgChoiceRequests(t *testing.T) {
	paths := []string{"/music/song.mp3", "/music/song.wav", "/music/song.cdg", "/music/other.mp3"}
	requests := buildAmbiguousCdgChoiceRequests(paths)
	if len(requests) != 1 {
		t.Fatalf("requests %#v", requests)
	}
	if requests[0].CdgPath != "/music/song.cdg" || len(requests[0].AudioCandidates) != 2 || requests[0].Stem != "song" {
		t.Fatalf("request %#v", requests[0])
	}

	requests = buildAmbiguousCdgChoiceRequests([]string{"/music/song.mp3", "/music/song.wav"})
	if len(requests) != 1 || requests[0].CdgPath != "/music/song.cdg" {
		t.Fatalf("implicit sibling request %#v", requests)
	}
	if got := buildAmbiguousCdgChoiceRequests([]string{"/music/song.mp3"}); len(got) != 0 {
		t.Fatalf("single audio should not prompt: %#v", got)
	}
	if got := buildAmbiguousCdgChoiceRequests([]string{"/a/song.mp3", "/b/song.wav"}); len(got) != 0 {
		t.Fatalf("different directories should not use implicit sibling: %#v", got)
	}
}

func TestApplyCdgImportChoicesExcludesUnselectedCandidates(t *testing.T) {
	paths := []string{"/music/song.mp3", "/music/song.wav", "/music/song.cdg"}
	requests := buildAmbiguousCdgChoiceRequests(paths)
	filtered, explicit := applyCdgImportChoice(paths, requests[0], "/music/song.wav")
	if len(filtered) != 2 || filtered[0] != "/music/song.wav" || filtered[1] != "/music/song.cdg" {
		t.Fatalf("filtered %#v", filtered)
	}
	if explicit["/music/song.wav"] != "/music/song.cdg" {
		t.Fatalf("explicit %#v", explicit)
	}
}

func TestImportCdgChoiceDialogShowsCandidatesAndSkip(t *testing.T) {
	store := testStore()
	resolve := make(chan string, 1)
	importCdgChoiceDialog.Set(&importCdgChoiceRequest{CdgPath: "/music/song.cdg", AudioCandidates: []string{"/music/song.mp3", "/music/song.wav"}, Stem: "song", resolve: resolve})
	defer importCdgChoiceDialog.Set(nil)
	tester := ui.NewTester(func() { DialogHost(store) }, 620, 560)
	defer tester.Close()
	tester.Frame()
	for _, want := range []string{"Choose a CD+G audio file", "song.mp3", "song.wav", "Skip CD+G pairing"} {
		if !tester.HasText(want) {
			t.Fatalf("CDG choice dialog missing %q: %q", want, tester.Texts())
		}
	}
	if err := tester.Click("Skip CD+G pairing"); err != nil {
		t.Fatalf("skip CDG pairing: %v", err)
	}
	select {
	case got := <-resolve:
		if got != "" {
			t.Fatalf("skip selected %q, want no explicit pairing", got)
		}
	default:
		t.Fatal("skip did not resolve the CDG choice")
	}
}

func TestSeparationTaskBarShowsBatchProgressAndCancel(t *testing.T) {
	store := testStore()
	current := "a"
	store.BatchSeparation.Set(model.BatchSeparationStatus{Total: 4, Completed: 1, CurrentSongID: &current, CurrentPercent: 50})
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	for _, want := range []string{"Separating 2/4", "Cancel"} {
		if !tester.HasText(want) {
			t.Fatalf("separation task bar missing %q: %q", want, tester.Texts())
		}
	}
	if got := batchProgressFraction(store.BatchSeparation.Peek()); got != 0.375 {
		t.Fatalf("batch progress fraction %v, want 0.375", got)
	}
}

func TestSongPropertiesShowsSeparationStateAndActions(t *testing.T) {
	store := testStore()
	title := "Alpha"
	store.Songs.Set([]model.Song{{Hash: "a", Title: &title}})
	vocals, accomp := "/stems/a/vocals.wav", "/stems/a/accompaniment.wav"
	store.SeparationProgress.Set(map[string]model.SeparationStatus{
		"a": {SongID: "a", State: model.SeparationCompleted, Percent: 100, StemPaths: model.StemPaths{Vocals: &vocals, Accomp: &accomp}},
	})
	tester := ui.NewTester(func() { DialogHost(store) }, 560, 640)
	defer tester.Close()
	openSongInfo("a", nil, false)
	tester.Frame()
	for _, want := range []string{"Separation", "2-stem", "Upgrade to 4-stem", "Re-separate"} {
		if !tester.HasText(want) {
			t.Fatalf("song properties missing %q: %q", want, tester.Texts())
		}
	}
	songInfoDialog.Set(nil)
}

func TestSongPropertiesReSeparateControlsStayInsideNarrowDialog(t *testing.T) {
	store := testStore()
	title := "Alpha"
	store.Songs.Set([]model.Song{{Hash: "a", Title: &title}})
	vocals, accomp := "/stems/a/vocals.wav", "/stems/a/accompaniment.wav"
	store.SeparationProgress.Set(map[string]model.SeparationStatus{
		"a": {SongID: "a", State: model.SeparationCompleted, Percent: 100, StemPaths: model.StemPaths{Vocals: &vocals, Accomp: &accomp}},
	})
	tester := ui.NewTester(func() { DialogHost(store) }, 480, 568)
	defer tester.Close()
	openSongInfo("a", nil, false)
	tester.Frame()
	if err := tester.Click("Re-separate"); err != nil {
		t.Fatalf("open re-separate controls: %v", err)
	}
	tester.Frame()
	dialog, ok := tester.AccessByRole(ui.RoleDialog, "Song Properties")
	if !ok {
		t.Fatalf("song properties dialog missing: %#v", tester.Texts())
	}
	controls := []ui.AccessInfo{}
	for _, target := range []struct {
		role ui.AccessRole
		name string
	}{{ui.RoleRadio, "2-stem"}, {ui.RoleRadio, "4-stem"}, {ui.RoleButton, "Confirm"}} {
		control, ok := tester.AccessByRole(target.role, target.name)
		if !ok {
			t.Fatalf("%s control missing from re-separate row", target.name)
		}
		controls = append(controls, control)
	}
	for _, control := range controls {
		bounds := control.Bounds
		if bounds.X < dialog.Bounds.X || bounds.Y < dialog.Bounds.Y || bounds.X+bounds.W > dialog.Bounds.X+dialog.Bounds.W || bounds.Y+bounds.H > dialog.Bounds.Y+dialog.Bounds.H {
			t.Fatalf("%q escapes dialog: control %#v dialog %#v", control.Name, bounds, dialog.Bounds)
		}
	}
	songInfoDialog.Set(nil)
}

func TestPlaylistCreateButtonMatchesMainAccessibleName(t *testing.T) {
	store := testStore()
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	info, ok := tester.AccessNamed("New Playlist…")
	if !ok || info.Role != ui.RoleButton {
		t.Fatalf("create playlist button mismatch: %#v", info)
	}
}

func TestAlphabetRailKeyboardRovingAndTypeaheadFocus(t *testing.T) {
	store := testStore()
	seedSongs(store)
	store.SortMode.Set(config.LibrarySortTitleAsc)
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if err := tester.Focus("Jump to A"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if info, _ := tester.AccessNamed("Jump to B"); !info.Focused {
		t.Fatalf("ArrowDown did not move rail focus to B: %#v", info)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if info, _ := tester.AccessNamed("Jump to B"); info.Current != ui.CurrentItem {
		t.Fatalf("Enter did not activate focused B bucket: %#v", info)
	}
	tester.Key(0, ui.KeyG)
	tester.Frame()
	if info, _ := tester.AccessNamed("Jump to G"); !info.Focused || info.Current != ui.CurrentItem {
		t.Fatalf("typeahead did not focus and activate G: %#v", info)
	}
}

func TestAlphabetRailPointerScrubEndsAtFinalBucket(t *testing.T) {
	store := testStore()
	seedSongs(store)
	store.SortMode.Set(config.LibrarySortTitleAsc)
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	a, ok := tester.Find("Jump to A")
	if !ok {
		t.Fatal("rail A missing")
	}
	g, ok := tester.Find("Jump to G")
	if !ok {
		t.Fatal("rail G missing")
	}
	tester.PressButton(a.Center(), 0, 1)
	tester.MoveTo(g.Center())
	tester.ReleaseButton(g.Center(), 0)
	tester.Frame()
	info, _ := tester.AccessNamed("Jump to G")
	if info.Current != ui.CurrentItem {
		t.Fatalf("pointer scrub did not finish at G: %#v", info)
	}
	if info, _ := tester.AccessNamed("Jump to A"); info.Current == ui.CurrentItem {
		t.Fatalf("pointer scrub ended back at A: %#v", info)
	}
}

func TestLibraryAccessibilityNamesMatchMain(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	if info, ok := tester.AccessNamed("Search"); !ok || info.Role != ui.RoleTextField {
		t.Fatalf("search field accessibility %#v ok %v", info, ok)
	}
	if _, ok := tester.AccessNamed("Search library"); ok {
		t.Fatal("search field uses the old non-main accessible name")
	}
	if info, ok := tester.AccessNamed("Sort by"); !ok || info.Role != ui.RolePopUpButton {
		t.Fatalf("sort selector accessibility %#v ok %v", info, ok)
	}
}

func TestSongPropertiesShowsGraphicsAndInstrumentalControl(t *testing.T) {
	store := testStore()
	title := "Alpha"
	kind := model.MediaGPaired
	store.Songs.Set([]model.Song{{Hash: "a", Title: &title, MediaGContainer: &kind}})
	tester := ui.NewTester(func() { DialogHost(store) }, 560, 640)
	defer tester.Close()
	openSongInfo("a", nil, false)
	tester.Frame()
	for _, want := range []string{"Graphics", "CD+G paired files"} {
		if !tester.HasText(want) {
			t.Fatalf("song properties missing %q: %q", want, tester.Texts())
		}
	}
	songInfoDialog.Set(nil)
}

func TestSongPropertiesShowsInstrumentalControl(t *testing.T) {
	store := testStore()
	title := "Alpha"
	store.Songs.Set([]model.Song{{Hash: "a", Title: &title}})
	tester := ui.NewTester(func() { DialogHost(store) }, 560, 640)
	defer tester.Close()
	openSongInfo("a", nil, false)
	tester.Frame()
	if !tester.HasText("Instrumental") {
		t.Fatalf("song properties missing instrumental control: %q", tester.Texts())
	}
	info, ok := tester.AccessNamed("Close")
	if !ok || !info.Focused {
		t.Fatalf("properties close button is not initially focused: %#v ok %v", info, ok)
	}
	songInfoDialog.Set(nil)
}

func TestChannelCountText(t *testing.T) {
	store := testStore()
	if got := channelCountText(store, 1); got != "Mono (1)" {
		t.Fatalf("mono channels %q", got)
	}
	if got := channelCountText(store, 2); got != "Stereo (2)" {
		t.Fatalf("stereo channels %q", got)
	}
	if got := channelCountText(store, 6); got != "6 channels" {
		t.Fatalf("other channels %q", got)
	}
}

func TestLyricsImportHelpers(t *testing.T) {
	paths := explicitLyricsImportPaths([]string{"/music/a.wav", "/music/a.lrc", "/music/b.TTML", "/music/c.lys", "/music/d.txt"})
	if len(paths) != 3 || paths[0] != "/music/a.lrc" || paths[1] != "/music/b.TTML" || paths[2] != "/music/c.lys" {
		t.Fatalf("lyrics paths %#v", paths)
	}
	title, artist := "Title", "Artist"
	match := model.LyricsMatch{SongID: "abcdef123456", SongTitle: &title, SongArtist: &artist}
	if got := lyricsMatchDisplay(match); got != "Title — Artist" {
		t.Fatalf("display %q", got)
	}
	match.SongTitle, match.SongArtist = nil, nil
	if got := lyricsMatchDisplay(match); got != "abcdef12" {
		t.Fatalf("fallback display %q", got)
	}
}

func TestPlaylistRowsExposeRenameAndDeleteActions(t *testing.T) {
	store := testStore()
	store.Playlists.Set([]model.Playlist{{ID: "p1", Name: "Favorites", SongCount: 2}})
	tester := ui.NewTester(func() { Sidebar(store) }, 360, 720)
	defer tester.Close()
	tester.Frame()
	if err := tester.RightClick("Favorites"); err != nil {
		t.Fatalf("open playlist context menu: %v", err)
	}
	labels := tester.Menu()
	if len(labels) == 0 {
		labels = tester.Texts()
	}
	for _, want := range []string{"Rename", "Delete Playlist"} {
		found := false
		for _, label := range labels {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("playlist context menu missing %q in %#v", want, labels)
		}
	}
}

func TestSidebarShowsMainBatchSeparationFooter(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("Separate All (4-stem)") {
		t.Fatalf("batch separation footer is missing: %#v", tester.Texts())
	}
	if _, ok := tester.Find("Library actions"); ok {
		t.Fatalf("non-main library actions menu is present")
	}
}

func TestSidebarShowsBatchSeparationCompletionSummary(t *testing.T) {
	store := testStore()
	seedSongs(store)
	store.BatchSeparation.Set(model.BatchSeparationStatus{Total: 3, Completed: 2, Skipped: 1})
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("Separation complete: 2 done, 1 skipped") {
		t.Fatalf("batch completion summary mismatch: %#v", tester.Texts())
	}
}

func TestAlphabetRailTypeaheadMarksResolvedBucket(t *testing.T) {
	idx, bucket, ok := resolveAlphabetIndex(map[string]int{"A": 0, "C": 4}, "B")
	if !ok || idx != 4 || bucket != "C" {
		t.Fatalf("missing letter resolved to index=%d bucket=%q ok=%v", idx, bucket, ok)
	}

	store := testStore()
	seedSongs(store)
	store.SortMode.Set(config.LibrarySortTitleAsc)
	tester := ui.NewTester(func() { Sidebar(store) }, 720, 720)
	defer tester.Close()
	tester.Frame()
	if err := tester.Click("Jump to A"); err != nil {
		t.Fatalf("focus rail button: %v", err)
	}
	tester.Key(0, ui.KeyE)
	tester.Frame()
	gamma, ok := tester.AccessNamed("Jump to G")
	if !ok || gamma.Current != ui.CurrentItem {
		t.Fatalf("resolved G button is not aria-current: %#v", gamma)
	}
}

func TestLibrarySortingUsesMainCollationAndHanBuckets(t *testing.T) {
	title := func(v string) *string { return &v }
	songs := []model.Song{
		{Hash: "ten", Title: title("Song 10"), ImportedAt: 10},
		{Hash: "two", Title: title("Song 2"), ImportedAt: 10},
		{Hash: "li", Title: title("李四"), ImportedAt: 10},
		{Hash: "zulu", Title: title("Zulu"), ImportedAt: 10},
	}
	sorted := filteredSortedSongs(songs, "", config.LibrarySortTitleAsc)
	got := []string{sorted[0].Hash, sorted[1].Hash, sorted[2].Hash, sorted[3].Hash}
	want := []string{"li", "two", "ten", "zulu"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sorted order %v, want %v", got, want)
		}
	}
	if bucket := alphabetBucket("张三"); bucket != "Z" {
		t.Fatalf("Han alphabet bucket %q, want Z", bucket)
	}
	if bucket := alphabetBucket("李四"); bucket != "L" {
		t.Fatalf("Han alphabet bucket %q, want L", bucket)
	}
}

func TestLibrarySortingUsesImportedAtAsTieBreaker(t *testing.T) {
	title := func(v string) *string { return &v }
	songs := []model.Song{
		{Hash: "old", Title: title("Same"), ImportedAt: 10},
		{Hash: "new", Title: title("Same"), ImportedAt: 20},
	}
	sorted := filteredSortedSongs(songs, "", config.LibrarySortTitleAsc)
	if sorted[0].Hash != "new" {
		t.Fatalf("title tie did not use newest import first: %#v", sorted)
	}
}

func TestSongRowKeepsItsHeightWhileABatchSeparates(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 320, 720)
	defer tester.Close()
	tester.Frame()
	before, ok := tester.AccessNamed("Alpha")
	if !ok {
		t.Fatal("song row is missing")
	}
	current := "a"
	store.BatchSeparation.Set(model.BatchSeparationStatus{Total: 3, CurrentSongID: &current, CurrentPercent: 46})
	store.SeparationProgress.Set(map[string]model.SeparationStatus{"a": {SongID: "a", State: model.SeparationRunning, Percent: 46}})
	tester.Frame()
	after, _ := tester.AccessNamed("Alpha")
	if after.Bounds.H != before.Bounds.H {
		t.Fatalf("row height changed from %v to %v while separating", before.Bounds.H, after.Bounds.H)
	}
	if !tester.HasText("46%") {
		t.Fatal("running separation shows no percentage")
	}
}

// The list restyles a chosen row as the focus comes and goes; the row's
// own look must outlive that, or it jumps as the focus leaves.
func TestChosenSongRowKeepsItsLookAsTheFocusLeaves(t *testing.T) {
	store := testStore()
	seedSongs(store)
	tester := ui.NewTester(func() { Sidebar(store) }, 320, 720)
	defer tester.Close()
	tester.Frame()
	before, _ := tester.Find("2:00")
	if err := tester.Click("Alpha"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Focus("Search"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if after, _ := tester.Find("2:00"); after != before {
		t.Fatalf("duration moved from %+v to %+v as the focus left the list", before, after)
	}
}

func TestSongRowShowsCompactTwoAndFourStemBadges(t *testing.T) {
	store := testStore()
	seedSongs(store)
	drums := "/stems/b/drums.ogg"
	store.SeparationProgress.Set(map[string]model.SeparationStatus{
		"a": {SongID: "a", State: model.SeparationCompleted},
		"b": {SongID: "b", State: model.SeparationCompleted, StemPaths: model.StemPaths{Drums: &drums}},
	})
	tester := ui.NewTester(func() { Sidebar(store) }, 320, 720)
	defer tester.Close()
	tester.Frame()

	if _, ok := tester.AccessByRole(ui.RoleImage, "2-stem"); !ok {
		t.Fatalf("missing accessible 2-stem badge; access=%+v", tester.AccessAll())
	}
	if _, ok := tester.AccessByRole(ui.RoleImage, "4-stem"); !ok {
		t.Fatalf("missing accessible 4-stem badge; access=%+v", tester.AccessAll())
	}
	if !tester.HasText("2") || !tester.HasText("4") {
		t.Fatalf("expected compact 2 and 4 stem digits; texts=%v", tester.Texts())
	}
}

func TestToastActionRunsAndDismisses(t *testing.T) {
	store := testStore()
	calls := 0
	store.Toasts.Set([]appstate.ToastNotification{{ID: "t", Kind: appstate.ToastInfo, Title: "Hello", ActionLabel: "Do it", Action: func() { calls++ }}})
	tester := ui.NewTester(func() { ToastHost(store) }, 420, 180)
	defer tester.Close()
	tester.Frame()
	if err := tester.Click("Do it"); err != nil {
		t.Fatalf("click toast action: %v", err)
	}
	if calls != 1 || len(store.Toasts.Peek()) != 0 {
		t.Fatalf("calls = %d, toasts = %+v", calls, store.Toasts.Peek())
	}
}
