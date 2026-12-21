package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
	"github.com/thedavidweng/openkara/internal/ui/settings"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type queuedPoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *queuedPoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *queuedPoster) drain() {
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

func TestBatchCompletionTextIncludesDoneSkippedAndFailed(t *testing.T) {
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, func(fn func()) { fn() })
	title, message := batchCompletionText(store, model.BatchSeparationStatus{Total: 6, Completed: 3, Skipped: 1, Failed: 2})
	if title != "Batch separation complete" {
		t.Fatalf("title %q", title)
	}
	if message != "3 done, 2 failed" {
		t.Fatalf("message %q", message)
	}
}

func drainUntil(t *testing.T, poster *queuedPoster, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	poster.drain()
	if !condition() {
		t.Fatal("timed out waiting for UI state")
	}
}

func frame(t *testing.T, tester *ui.Tester, poster *queuedPoster) {
	t.Helper()
	poster.drain()
	tester.Advance(20 * time.Millisecond)
	poster.drain()
}

func writeWAV(t *testing.T, path string) {
	t.Helper()
	const sampleRate = 8000
	const samples = sampleRate / 4
	data := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		sample := int16(math.Sin(2*math.Pi*440*float64(i)/sampleRate) * 12000)
		binary.LittleEndian.PutUint16(data[i*2:], uint16(sample))
	}
	var buf bytes.Buffer
	writeString := func(s string) { buf.WriteString(s) }
	writeString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(data)))
	writeString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	writeString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAppEndToEnd(t *testing.T) {
	ctx := context.Background()
	appDataDir := t.TempDir()
	libraryRoot := t.TempDir()
	sourceDir := t.TempDir()
	factory, players := audio.NewHeadlessPlayerFactory()

	rt, err := app.NewRuntime(ctx, app.RuntimeOptions{
		AppDataDir:        appDataDir,
		LibraryRoot:       libraryRoot,
		Credentials:       credentials.NewMemoryStore(),
		PlayerFactory:     factory,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	poster := &queuedPoster{}
	desktop := NewApp(rt, poster.post)
	goroutinesAtStart := runtime.NumGoroutine()

	wavPath := filepath.Join(sourceDir, "Phase Four E2E.wav")
	writeWAV(t, wavPath)
	imported, err := rt.Services.Library.ImportSongs(ctx, []string{wavPath}, model.ImportSongsOptions{})
	if err != nil {
		t.Fatalf("ImportSongs: %v", err)
	}
	if len(imported.Imported) != 1 || len(imported.Failed) != 0 {
		t.Fatalf("import result: %+v", imported)
	}
	song := imported.Imported[0]
	if song.Title == nil || *song.Title != "Phase Four E2E" {
		t.Fatalf("imported title: %+v", song.Title)
	}

	desktop.Store.RefreshLibrary()
	drainUntil(t, poster, func() bool {
		for _, item := range desktop.Store.Songs.Peek() {
			if item.Hash == song.Hash {
				return true
			}
		}
		return false
	})

	matches, err := rt.Services.Library.SearchLibrary(ctx, "Phase Four")
	if err != nil {
		t.Fatalf("SearchLibrary: %v", err)
	}
	if len(matches) != 1 || matches[0].Hash != song.Hash {
		t.Fatalf("search matches: %+v", matches)
	}

	if err := rt.Services.Lyrics.Save(ctx, song.Hash, "[00:00.10]hello integration"); err != nil {
		t.Fatalf("lyrics save: %v", err)
	}
	lyricsDoc, err := rt.Services.Lyrics.Lyrics(ctx, song.Hash, nil)
	if err != nil {
		t.Fatalf("lyrics load: %v", err)
	}
	if lyricsDoc.Timing != model.LyricsTimingLine || lyricsDoc.Source == nil || *lyricsDoc.Source != model.LyricsSourceManual {
		t.Fatalf("unexpected lyrics document: %+v", lyricsDoc)
	}

	tester := ui.NewTester(func() { desktop.RootView() }, 1280, 800)
	frame(t, tester, poster)
	for _, want := range []string{"OpenKara", "Phase Four E2E", "Playlists", "All Tracks"} {
		if !tester.HasText(want) {
			t.Fatalf("root view missing %q; texts: %v", want, tester.Texts())
		}
	}

	tester.Key(ui.Cmd, ui.KeyComma)
	frame(t, tester, poster)
	if !desktop.Store.SettingsOpen.Peek() {
		t.Fatal("settings did not open")
	}
	desktop.Store.SettingsOpen.Set(false)
	frame(t, tester, poster)

	if err := tester.Click("Queue"); err != nil {
		t.Fatalf("click queue button: %v", err)
	}
	frame(t, tester, poster)
	if !desktop.Store.QueueOpen.Peek() || !tester.HasText("Queue") {
		t.Fatalf("queue panel did not open; open=%v texts=%v", desktop.Store.QueueOpen.Peek(), tester.Texts())
	}

	desktop.Store.ActiveView.Set(appstate.ViewOnboarding)
	frame(t, tester, poster)
	if !tester.HasText("Choose a language") {
		t.Fatalf("onboarding did not render; texts: %v", tester.Texts())
	}
	missingPath := filepath.Join(sourceDir, "missing-library")
	desktop.Store.LibraryStatus.Set(appstate.LibraryStatus{Ready: true, Registry: model.LibraryRegistrySnapshot{
		ActiveLibraryUnavailable: &model.ActiveLibraryUnavailable{Path: missingPath, Reason: "not_found"},
	}})
	desktop.Store.ActiveView.Set(appstate.ViewMissingLibrary)
	frame(t, tester, poster)
	if !tester.HasText("Your library could not be found") || !tester.HasText(missingPath) {
		t.Fatalf("missing-library recovery did not render; texts: %v", tester.Texts())
	}
	desktop.Store.ActiveView.Set(appstate.ViewLibrary)
	frame(t, tester, poster)

	registryURL := "https://registry.example.com/openkara.json"
	deepLink := "openkara://add-registry?url=" + url.QueryEscape(registryURL)
	if !desktop.HandleDeepLink(deepLink) {
		t.Fatal("deep link was not recognized")
	}
	drainUntil(t, poster, func() bool { return desktop.Store.PendingRegistryURL.Peek() == registryURL })
	frame(t, tester, poster)
	if !desktop.Store.SettingsOpen.Peek() || desktop.Store.SettingsTab.Peek() != appstate.SettingsTabOnlineSources {
		t.Fatalf("registry deep link did not open online-sources settings")
	}

	if len(players()) != 0 {
		t.Fatalf("headless players before playback = %d", len(players()))
	}
	stemDir, err := rt.Services.Library.StemDirectory(ctx, song.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	vocalsPath := filepath.Join(stemDir, "vocals.wav")
	accompPath := filepath.Join(stemDir, "accompaniment.wav")
	writeWAV(t, vocalsPath)
	writeWAV(t, accompPath)
	if err := rt.Services.Library.SeparatorStemStore().SaveStems(ctx, separator.StemCacheRecord{
		SongID: song.Hash, Mode: model.StemModeTwo, ModelVariant: model.ModelVariantHtdemucs,
		Paths: model.StemPaths{Vocals: &vocalsPath, Accomp: &accompPath},
	}); err != nil {
		t.Fatalf("save stems: %v", err)
	}
	snapshot, err := rt.Services.Audio.Load(ctx, song.Hash, 0, true)
	if err != nil {
		t.Fatalf("audio load: %v", err)
	}
	if !snapshot.HasStems || snapshot.StemMode == nil || *snapshot.StemMode != model.StemModeTwo {
		t.Fatalf("runtime did not resolve cached stems: %+v", snapshot)
	}
	waveform, err := rt.Services.Audio.Waveform(ctx, song.Hash, 24)
	if err != nil || len(waveform.Peaks) != 24 {
		t.Fatalf("waveform: %v %+v", err, waveform)
	}
	if st, err := os.Stat(filepath.Join(appDataDir, "waveforms", song.Hash+"-24.f32")); err != nil || st.Size() != 24*4 {
		t.Fatalf("runtime did not save waveform cache: %v", err)
	}
	if len(players()) != 1 {
		t.Fatalf("headless players after load = %d", len(players()))
	}

	tester.Close()
	if err := desktop.Close(); err != nil {
		t.Fatalf("close app: %v", err)
	}
	if err := desktop.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > goroutinesAtStart+1 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > goroutinesAtStart+1 {
		t.Fatalf("goroutines leaked: before=%d after=%d", goroutinesAtStart, got)
	}
}

func TestStartupHydratesTauriCompatibleState(t *testing.T) {
	ctx := context.Background()
	appDataDir := t.TempDir()
	libraryRoot := t.TempDir()
	sourceDir := t.TempDir()
	factory, _ := audio.NewHeadlessPlayerFactory()

	sourceState := filepath.Join(appDataDir, config.StreamingSourcesDirName)
	if err := os.MkdirAll(sourceState, 0o755); err != nil {
		t.Fatal(err)
	}
	state := `{"generation":4,"sources":{"fixture":{"owner_binding":"","enabled":true,"registry_id":"registry","package_id":"package"}},"registries":[]}`
	if err := os.WriteFile(filepath.Join(sourceState, "state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}

	rt, err := app.NewRuntime(ctx, app.RuntimeOptions{AppDataDir: appDataDir, LibraryRoot: libraryRoot, Credentials: credentials.NewMemoryStore(), PlayerFactory: factory, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	step := int8(1)
	blur := true
	cover := false
	hideBatch := true
	hideUpgrade := true
	eqEnabled := true
	gains := [5]float32{1, 2, 3, 4, 5}
	crossfade := true
	duration := uint32(2500)
	sortMode := config.LibrarySortTitleAsc
	theme := config.ThemeDark
	device := "test-output"
	if err := rt.Services.Config.Update(func(c *config.AppConfig) {
		c.LyricsFontStep = &step
		c.LyricsBlurInactive = &blur
		c.CoverArtBackdrop = &cover
		c.HideBatchSeparate = &hideBatch
		c.HideUpgradeAll = &hideUpgrade
		c.EqEnabled = &eqEnabled
		c.EqGainsDB = &gains
		c.CrossfadeEnabled = &crossfade
		c.CrossfadeDurationMS = &duration
		c.LibrarySortMode = &sortMode
		c.ThemePreference = &theme
		c.OutputDeviceID = &device
		c.WindowState = &config.WindowState{FullScreen: true}
	}); err != nil {
		t.Fatal(err)
	}
	wavPath := filepath.Join(sourceDir, "startup hydration.wav")
	writeWAV(t, wavPath)
	imported, err := rt.Services.Library.ImportSongs(ctx, []string{wavPath}, model.ImportSongsOptions{})
	if err != nil || len(imported.Imported) != 1 {
		t.Fatalf("ImportSongs: %+v %v", imported, err)
	}
	if _, err := rt.Services.Library.CreatePlaylist(ctx, "Startup playlist"); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := app.NewRuntime(ctx, app.RuntimeOptions{AppDataDir: appDataDir, Credentials: credentials.NewMemoryStore(), PlayerFactory: factory, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatalf("reopen runtime: %v", err)
	}
	poster := &queuedPoster{}
	desktop := NewApp(reopened, poster.post)
	defer func() { _ = desktop.Close() }()
	desktop.StartBackground()
	drainUntil(t, poster, func() bool {
		songs := desktop.Store.Songs.Peek()
		playlists := desktop.Store.Playlists.Peek()
		sources := desktop.Store.StreamingSources.Peek()
		return len(songs) == 1 && len(playlists) == 1 && len(sources) == 1
	})

	if got := desktop.Store.Songs.Peek(); len(got) != 1 || got[0].Hash != imported.Imported[0].Hash {
		t.Fatalf("songs not hydrated after startup: %+v", got)
	}
	if got := desktop.Store.Playlists.Peek(); len(got) != 1 || got[0].Name != "Startup playlist" {
		t.Fatalf("playlists not hydrated after startup: %+v", got)
	}
	if got := desktop.Store.StreamingSources.Peek(); len(got) != 1 || got[0].SourceID != "fixture" {
		t.Fatalf("streaming sources not hydrated after startup: %+v", got)
	}
	if got := desktop.Store.LyricsFontSize.Peek(); got != 36 {
		t.Fatalf("lyrics font size = %v", got)
	}
	if !desktop.Store.LyricsBlur.Peek() || desktop.Store.CoverArtBackdrop.Peek() || !desktop.Store.HideBatchSeparate.Peek() || !desktop.Store.HideUpgradeAll.Peek() {
		t.Fatalf("display preferences not hydrated")
	}
	if eq := desktop.Store.EqSettings.Peek(); !eq.Enabled || eq.Bands[2].GainDB != 3 {
		t.Fatalf("eq not hydrated: %+v", eq)
	}
	if cf := desktop.Store.CrossfadeSettings.Peek(); !cf.Enabled || cf.DurationMS != 2500 {
		t.Fatalf("crossfade not hydrated: %+v", cf)
	}
	if desktop.Store.SortMode.Peek() != config.LibrarySortTitleAsc || !desktop.Store.DarkMode.Peek() || desktop.Store.AudioOutputDevice.Peek() != device || desktop.Store.IsFullscreen.Peek() {
		t.Fatalf("scalar preferences not hydrated")
	}
	if !desktop.Store.LibraryStatus.Peek().Ready {
		t.Fatalf("library not ready at startup: %+v", desktop.Store.LibraryStatus.Peek())
	}
}

func TestFreshStartupChoosesOnboarding(t *testing.T) {
	ctx := context.Background()
	rt, err := app.NewRuntime(ctx, app.RuntimeOptions{AppDataDir: t.TempDir(), Credentials: credentials.NewMemoryStore(), PlayerFactory: nil, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Close() }()
	desktop := NewApp(rt, (&queuedPoster{}).post)
	if got := desktop.Store.ActiveView.Peek(); got != appstate.ViewOnboarding {
		t.Fatalf("fresh startup view = %q, want %q", got, appstate.ViewOnboarding)
	}
}

func TestStartupChoosesMissingLibraryRecovery(t *testing.T) {
	ctx := context.Background()
	dataDir, libraryRoot := t.TempDir(), filepath.Join(t.TempDir(), "library")
	factory, _ := audio.NewHeadlessPlayerFactory()
	rt, err := app.NewRuntime(ctx, app.RuntimeOptions{AppDataDir: dataDir, LibraryRoot: libraryRoot, Credentials: credentials.NewMemoryStore(), PlayerFactory: factory, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(libraryRoot); err != nil {
		t.Fatal(err)
	}
	reopened, err := app.NewRuntime(ctx, app.RuntimeOptions{AppDataDir: dataDir, Credentials: credentials.NewMemoryStore(), PlayerFactory: factory, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatalf("reopen runtime: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	poster := &queuedPoster{}
	desktop := NewApp(reopened, poster.post)
	if got := desktop.Store.ActiveView.Peek(); got != appstate.ViewMissingLibrary {
		t.Fatalf("missing-library startup view = %q, want %q", got, appstate.ViewMissingLibrary)
	}
	desktop.Store.RefreshLibrary()
	drainUntil(t, poster, func() bool { return desktop.Store.LibraryStatus.Peek().Ready })
	if toasts := desktop.Store.Toasts.Peek(); len(toasts) != 0 {
		t.Fatalf("missing library refresh reported an error toast: %#v", toasts)
	}
	if _, err := library.CreateRoot(libraryRoot); err != nil {
		t.Fatalf("recreate library root: %v", err)
	}
	desktop.Store.RefreshLibrary()
	drainUntil(t, poster, func() bool {
		return desktop.Store.LibraryStatus.Peek().Ready && desktop.Store.LibraryStatus.Peek().Registry.ActiveLibraryUnavailable == nil
	})
	if got := desktop.Store.ActiveView.Peek(); got != appstate.ViewLibrary {
		t.Fatalf("resolved missing-library view = %q, want %q", got, appstate.ViewLibrary)
	}
}

func TestRotationStateSyncsToEngineAndPersistsAutoAdvance(t *testing.T) {
	ctx := context.Background()
	factory, _ := audio.NewHeadlessPlayerFactory()
	rt, err := app.NewRuntime(ctx, app.RuntimeOptions{
		AppDataDir:        t.TempDir(),
		LibraryRoot:       t.TempDir(),
		Credentials:       credentials.NewMemoryStore(),
		PlayerFactory:     factory,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	sourceDir := t.TempDir()
	wavPath := filepath.Join(sourceDir, "Rotation.wav")
	writeWAV(t, wavPath)
	imported, err := rt.Services.Library.ImportSongs(ctx, []string{wavPath}, model.ImportSongsOptions{})
	if err != nil || len(imported.Imported) != 1 {
		t.Fatalf("ImportSongs: %+v %v", imported, err)
	}
	initial := model.RotationState{SingerNames: []string{"Aiko", "Ben"}, CurrentIndex: 1, Mode: model.RotationRoundRobin, Active: true}
	if err := rt.Services.Library.SetRotationState(ctx, initial); err != nil {
		t.Fatalf("SetRotationState: %v", err)
	}
	// Wire after the import so its refresh cannot race the rotation handoff.
	poster := &queuedPoster{}
	desktop := NewApp(rt, poster.post)
	defer desktop.Close()
	desktop.Store.RefreshLibrary()
	drainUntil(t, poster, func() bool { return desktop.Store.Rotation.Peek().Active })
	if len(desktop.Store.Rotation.Peek().SingerNames) != 2 || desktop.Store.Rotation.Peek().CurrentIndex != 1 {
		t.Fatalf("store rotation did not load: %+v", desktop.Store.Rotation.Peek())
	}

	queue, err := rt.Services.Audio.Enqueue(ctx, []string{imported.Imported[0].Hash}, "")
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if len(queue) != 1 || queue[0].Singer == nil || *queue[0].Singer != "Ben" {
		t.Fatalf("engine did not use the persisted rotation position: %+v", queue)
	}
	drainUntil(t, poster, func() bool {
		state, err := rt.Services.Library.RotationState(ctx)
		return err == nil && state.CurrentIndex == 0
	})
}

func TestQueuedRotationEventDoesNotOverwriteNewLibrary(t *testing.T) {
	ctx := t.Context()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	add := func(state model.RotationState) string {
		t.Helper()
		snapshot, err := lib.AddLocalLibrary(ctx, t.TempDir())
		if err != nil || snapshot.ActiveLibraryID == nil {
			t.Fatalf("add library: %+v, %v", snapshot, err)
		}
		if err := lib.SetRotationState(ctx, state); err != nil {
			t.Fatal(err)
		}
		return *snapshot.ActiveLibraryID
	}
	first := add(model.RotationState{SingerNames: []string{"Aiko", "Ben"}, Mode: model.RotationRoundRobin, Active: true})
	second := add(model.RotationState{SingerNames: []string{"Chen"}, Mode: model.RotationSingle, Active: true})
	if _, err := lib.SelectLibrary(ctx, &first); err != nil {
		t.Fatal(err)
	}
	engine := audio.NewEngine(audio.MapSongResolver{})
	defer engine.Close()
	poster := &queuedPoster{}
	var holdNext atomic.Bool
	held, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	store := appstate.NewStore(&app.Services{Library: lib, Audio: engine, I18n: i18n.Must("en")}, func(fn func()) {
		if holdNext.Swap(false) {
			close(held)
			<-release
		}
		poster.post(fn)
	})
	wireEvents(store)
	store.RefreshLibrary()
	drainUntil(t, poster, func() bool { return len(store.Rotation.Peek().SingerNames) == 2 })
	// Observe a queue event to ensure the first library's initial publication
	// has drained before arming the next one.
	singer := "explicit singer"
	engine.QueueCoordinator.Add(model.QueueItem{SongID: "first", Singer: &singer})
	drainUntil(t, poster, func() bool { return len(store.Queue.Peek()) == 1 })

	holdNext.Store(true)
	engine.QueueCoordinator.Add(model.QueueItem{SongID: "delayed"})
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("old queue event never reached the UI poster")
	}
	if _, err := lib.SelectLibrary(ctx, &second); err != nil {
		t.Fatal(err)
	}
	store.RefreshLibrary()
	drainUntil(t, poster, func() bool {
		got := store.LibraryStatus.Peek().Registry.ActiveLibraryID
		return got != nil && *got == second
	})
	resume()

	// Don't drain the later refresh event first: it can mask the stale
	// callback's momentary UI overwrite and the incorrectly queued write.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		poster.mu.Lock()
		if len(poster.queue) == 0 {
			poster.mu.Unlock()
			time.Sleep(time.Millisecond)
			continue
		}
		fn := poster.queue[0]
		poster.queue = poster.queue[1:]
		poster.mu.Unlock()
		fn()
		if len(store.Queue.Peek()) == 2 {
			if got := store.Rotation.Peek().SingerNames; len(got) != 1 || got[0] != "Chen" {
				t.Fatalf("delayed first-library callback overwrote the new rotation: %v", got)
			}
			return
		}
	}
	t.Fatal("delayed queue update was not delivered")
}

func TestRegistryDeepLinkValidationMatchesMain(t *testing.T) {
	valid := "openkara://add-registry?url=https%3A%2F%2Fsources.example.com%2Fregistry.json"
	target, invalid := registryDeepLink(valid)
	if invalid != "" || target != "https://sources.example.com/registry.json" {
		t.Fatalf("valid link target=%q invalid=%q", target, invalid)
	}
	withSlash := "openkara://add-registry/?url=https://sources.example.com/r.json?v=2"
	target, invalid = registryDeepLink(withSlash)
	if invalid != "" || target != "https://sources.example.com/r.json?v=2" {
		t.Fatalf("valid slash link target=%q invalid=%q", target, invalid)
	}
	for _, link := range []string{
		"openkara://add-registry",
		"openkara://add-registry?url=",
		"openkara://add-registry?url=http%3A%2F%2Fsources.example.com%2Fr.json",
		"openkara://add-registry?url=file%3A%2F%2F%2Fetc%2Fpasswd",
		"openkara://add-registry?url=https%3A%2F%2Fuser%3Apass%40sources.example.com%2F",
		"openkara://add-registry?url=not%20a%20url",
		"openkara://add-registry?url=https%3A%2F%2Fa.example%2F&url=https%3A%2F%2Fb.example%2F",
		"openkara://install?url=https%3A%2F%2Fsources.example.com%2Fr.json",
		"openkara://add-registry/extra?url=https%3A%2F%2Fsources.example.com%2Fr.json",
		"openkara://add-registry?url=https%3A%2F%2Fsources.example.com%2Fr.json#confirm",
		"openkara://add-registry?url=https%3A%2F%2Fsources.example.com%2Fr.json&install=fixture",
		"https://add-registry?url=https%3A%2F%2Fsources.example.com%2Fr.json",
	} {
		if target, invalid := registryDeepLink(link); target != "" || invalid == "" {
			t.Fatalf("invalid link accepted: %q target=%q invalid=%q", link, target, invalid)
		}
	}
}

func TestRegistryDeepLinkRejectsOversizedLinkAndTruncatesForDisplay(t *testing.T) {
	link := "openkara://add-registry?url=https%3A%2F%2Fsources.example.com%2F" + strings.Repeat("a", 4096)
	target, invalid := registryDeepLink(link)
	if target != "" || invalid == "" {
		t.Fatalf("oversized link accepted target=%q invalid len=%d", target, len(invalid))
	}
	if got := len([]rune(invalid)); got != 256 {
		t.Fatalf("invalid display runes = %d, want 256", got)
	}
	if !strings.HasPrefix(link, invalid) {
		t.Fatal("invalid display is not a prefix of the original link")
	}
}

func TestInvalidRegistryDeepLinkOpensSettingsAndReportsError(t *testing.T) {
	poster := &queuedPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, poster.post)
	desktop := &App{Store: store}
	link := "openkara://add-registry?url=http%3A%2F%2Fsources.example.com%2Fr.json"
	if !desktop.HandleDeepLink(link) {
		t.Fatal("invalid openkara link was not recognized as a deep link")
	}
	poster.drain()
	if !store.SettingsOpen.Peek() || store.SettingsTab.Peek() != appstate.SettingsTabOnlineSources {
		t.Fatalf("invalid link did not open online-sources settings")
	}
	if got := store.PendingInvalidRegistryLink.Peek(); got != link {
		t.Fatalf("invalid link state = %q, want %q", got, link)
	}
	if toasts := store.Toasts.Peek(); len(toasts) != 0 {
		t.Fatalf("invalid link used a toast instead of inline feedback: %#v", toasts)
	}
}

func TestMergeUploadStatusSnapshotReplacesPerSongState(t *testing.T) {
	existing := map[string]model.UploadStatusSnapshot{
		"song-a": {SongID: "song-a", State: model.UploadRunning, Percent: 40},
		"song-b": {SongID: "song-b", State: model.UploadCompleted, Percent: 100},
	}
	merged := mergeUploadStatusSnapshot(existing, model.UploadStatusSnapshot{SongID: "song-a", State: model.UploadCompleted, Percent: 100})
	if len(merged) != 2 || merged["song-a"].State != model.UploadCompleted || merged["song-b"].State != model.UploadCompleted {
		t.Fatalf("merged %#v", merged)
	}
	if existing["song-a"].State != model.UploadRunning {
		t.Fatalf("input map mutated: %#v", existing)
	}
}

func TestSettingsViewExposesAccessibilityTree(t *testing.T) {
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, func(fn func()) { fn() })
	tt := ui.NewTester(func() { settings.View(store, false) }, 720, 560)
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.AccessNamed("Settings sections"); !ok {
		t.Fatalf("settings view missing accessible sidebar; access=%+v", tt.AccessAll())
	}
	if _, ok := tt.AccessByRole(ui.RoleTreeItem, "Library"); !ok {
		t.Fatalf("settings view missing accessible Library page item; access=%+v", tt.AccessAll())
	}
	if _, ok := tt.AccessByRole(ui.RoleTreeItem, "General"); !ok {
		t.Fatalf("settings view missing accessible General page item; access=%+v", tt.AccessAll())
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("settings view owned signal writes: %v", got)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("settings view untracked signal reads: %v", got)
	}
}

func TestRuntimeMissingNotifiesOnceViaInfoToast(t *testing.T) {
	appData := t.TempDir()
	// Pre-create a model file so BootstrapStartup stays in Outdated without hitting the network.
	modelPath := filepath.Join(appData, "models", string(model.ModelVariantHtdemucs)+".onnx")
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	sep := separator.NewService(separator.ServiceOptions{AppDataDir: appData})
	services := &app.Services{I18n: i18n.Must("en"), Separator: sep}
	// Queued, so the toast's dismiss timer cannot write the store after the test.
	poster := &queuedPoster{}
	store := appstate.NewStore(services, poster.post)
	wireEvents(store)

	if err := sep.BootstrapStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Running BootstrapStartup a second time must not duplicate the info toast.
	if err := sep.BootstrapStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	poster.drain()
	toasts := store.Toasts.Peek()
	found := 0
	for _, toast := range toasts {
		if toast.Kind == appstate.ToastInfo && toast.Title == store.T("settings.runtime.banner.runtimeRequired") {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("expected exactly 1 RuntimeMissing info toast, got %d (%+v)", found, toasts)
	}
}
