package windows

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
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

func (p *queuedPoster) pending() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue) != 0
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

func waitForQueued(t *testing.T, poster *queuedPoster) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if poster.pending() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for UI update")
}

func newTestStore(services *contracts.RuntimeServices) (*uistate.AppStore, *queuedPoster) {
	poster := &queuedPoster{}
	return uistate.NewAppStore(services, poster.post), poster
}

type fakeCatalog struct {
	browseListing   model.StreamingTrackListing
	searchListing   model.StreamingTrackListing
	playlistListing model.StreamingPlaylistListing
	playlistDetail  model.StreamingPlaylistDetail
	browseCalled    chan struct{}
	searchQueries   chan string
	previewCalls    chan [2]string
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{
		browseListing:   model.StreamingTrackListing{Tracks: []model.StreamingTrack{{SourceID: "source", RemoteTrackID: "remote 1", Title: "Song One", Artist: "Artist One"}}},
		searchListing:   model.StreamingTrackListing{Tracks: []model.StreamingTrack{{SourceID: "source", RemoteTrackID: "remote 2", Title: "Streaming Hit", Artist: "Remote Artist"}}},
		playlistListing: model.StreamingPlaylistListing{Items: []model.StreamingPlaylist{{SourceID: "source", RemoteID: "playlist", Name: "Karaoke Mix"}}},
		playlistDetail:  model.StreamingPlaylistDetail{SourceID: "source", RemoteID: "playlist", Name: "Karaoke Mix", Tracks: []model.StreamingTrack{{SourceID: "source", RemoteTrackID: "remote 1", Title: "Song One", Artist: "Artist One"}}},
		browseCalled:    make(chan struct{}, 4),
		searchQueries:   make(chan string, 8),
		previewCalls:    make(chan [2]string, 4),
	}
}

func (f *fakeCatalog) Browse(context.Context, string, *string) (model.StreamingTrackListing, error) {
	f.browseCalled <- struct{}{}
	return f.browseListing, nil
}
func (f *fakeCatalog) Search(_ context.Context, _ string, query string, _ *string) (model.StreamingTrackListing, error) {
	f.searchQueries <- query
	return f.searchListing, nil
}
func (f *fakeCatalog) ListPlaylists(context.Context, string, *string) (model.StreamingPlaylistListing, error) {
	return f.playlistListing, nil
}
func (f *fakeCatalog) Playlist(context.Context, string, string, *string) (model.StreamingPlaylistDetail, error) {
	return f.playlistDetail, nil
}
func (f *fakeCatalog) ResolveMatch(context.Context, string) (model.PlayableMatch, error) {
	return model.PlayableMatch{}, nil
}
func (f *fakeCatalog) Preview(_ context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	f.previewCalls <- [2]string{sourceID, remoteTrackID}
	return model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID}, nil
}
func (f *fakeCatalog) RememberPlayableMatch(context.Context, string, string, string, string) error {
	return nil
}
func (f *fakeCatalog) ImportTracks(context.Context, string, []string) (model.StreamingImportProgress, error) {
	return model.StreamingImportProgress{}, nil
}
func (f *fakeCatalog) ImportPlaylist(context.Context, string, string) (model.StreamingImportProgress, error) {
	return model.StreamingImportProgress{}, nil
}
func (f *fakeCatalog) ImportJob(context.Context, string, string) (model.StreamingImportJob, error) {
	return model.StreamingImportJob{}, nil
}
func (f *fakeCatalog) CancelImport(context.Context, string, string) error { return nil }
func (f *fakeCatalog) ResolveImportConflict(context.Context, string, string, bool) (model.StreamingImportProgress, error) {
	return model.StreamingImportProgress{}, nil
}
func (f *fakeCatalog) ResolveYouTube(context.Context, string) (model.YoutubeResolution, error) {
	return model.YoutubeResolution{}, errors.New("not implemented")
}
func (f *fakeCatalog) SetYouTubeEnabled(context.Context, bool) error { return nil }

type fakeAirPlay struct {
	modeCalls chan model.AirPlayAudienceMode
}

func (f *fakeAirPlay) OutputState(context.Context) (model.AirPlayState, error) {
	return model.AirPlayState{}, nil
}
func (f *fakeAirPlay) SetMode(_ context.Context, mode model.AirPlayAudienceMode, _ *string) (model.AirPlayState, error) {
	f.modeCalls <- mode
	return model.AirPlayState{Active: mode != model.AirPlayAudienceIdle, Mode: mode, Phase: model.AirPlayPhasePlaying}, nil
}
func (f *fakeAirPlay) ShowAudienceWindow(context.Context, *string) error { return nil }
func (f *fakeAirPlay) CloseAudienceWindow(context.Context) error         { return nil }
func (f *fakeAirPlay) ListMonitors(context.Context) ([]model.MonitorInfo, error) {
	return nil, nil
}
func (f *fakeAirPlay) SyncAudience(context.Context, model.AudienceState) error { return nil }

func streamingTestSource() model.StreamingSource {
	version := "1.0.0"
	return model.StreamingSource{
		SourceID:         "source",
		Name:             "Test Source",
		InstalledVersion: &version,
		Enabled:          true,
		Loaded:           true,
		Running:          true,
		State:            "ready",
		Manifest: &model.SourceManifest{
			SourceID:     "source",
			Name:         "Test Source",
			Capabilities: []string{"liked_tracks", "playlists", "playlist_tracks", "search", "import", "preview"},
		},
	}
}

func TestValidYoutubeInput(t *testing.T) {
	valid := []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=PL123",
		"https://www.youtube-nocookie.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ",
		"https://www.youtube.com/live/dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ?t=12",
		"https://www.youtube.com/playlist?list=PL123",
	}
	for _, raw := range valid {
		if !validYoutubeInput(raw) {
			t.Fatalf("valid YouTube URL rejected: %s", raw)
		}
	}
	invalid := []string{
		"", "not a url", "https://example.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/", "https://www.youtube.com/watch",
		"https://youtu.be/", "https://www.youtube.com/playlist",
		"https://evil-youtube.com/watch?v=dQw4w9WgXcQ",
	}
	for _, raw := range invalid {
		if validYoutubeInput(raw) {
			t.Fatalf("invalid YouTube URL accepted: %s", raw)
		}
	}
}

func TestAudienceViewMountsAndFollowsSignals(t *testing.T) {
	store, _ := newTestStore(nil)
	songID := "song"
	duration := uint64(120000)
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, IsPlaying: true, PositionMS: 1000, DurationMS: &duration})
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingWord, Lines: []model.LyricLine{{TimeMS: 0, Text: "hello world", Words: []model.LyricWord{{TimeMS: 0, EndMS: 500, Text: "hello"}, {TimeMS: 500, EndMS: 1000, Text: "world"}}}}})
	tester := ui.NewTester(func() { AudienceView(store) }, 900, 600)
	tester.Frame()
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, IsPlaying: true, PositionMS: 500, DurationMS: &duration})
	store.LyricsOffsetMs.Set(100)
	tester.Advance(100 * time.Millisecond)
	frame := &model.CdgFrame{Width: 288, Height: 192, RGBA: make([]byte, 288*192*4), FrameVersion: 1}
	for i := 0; i < len(frame.RGBA); i += 4 {
		frame.RGBA[i] = 255
		frame.RGBA[i+3] = 255
	}
	store.CdgFrame.Set(frame)
	tester.Frame()
	img := tester.Image()
	red := 0
	for y := 0; y < img.Bounds().Dy(); y += 6 {
		for x := 0; x < img.Bounds().Dx(); x += 6 {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 45000 && g < 15000 && b < 15000 {
				red++
			}
		}
	}
	if red == 0 {
		t.Fatal("CDG frame signal update did not repaint the audience stage")
	}
	tester.Close()
}

func TestMonitorPickerListsMonitorsAndDefaultPrefersSecondExternal(t *testing.T) {
	store, _ := newTestStore(nil)
	mgr := NewMonitorManager(store)
	mgr.SetDisplayProvider(func() []mygo.Display {
		return []mygo.Display{
			{ID: 1, Label: "Built-in", Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1470, Height: 956}, ScaleFactor: 2, Primary: true, Internal: true},
			{ID: 2, Label: "Projector", Bounds: mygo.Rectangle{X: 1512, Y: 0, Width: 1920, Height: 1080}, Internal: false},
		}
	})
	tester := ui.NewTester(func() { MonitorPickerButton(store, mgr) }, 500, 300)
	tester.Frame()
	if access, ok := tester.AccessByRole(ui.RoleButton, "Choose audience display"); !ok || access.Bounds.W != 28 || access.Bounds.H != 28 {
		t.Fatalf("monitor toolbar button bounds = %#v, want 28x28", access.Bounds)
	}
	if err := tester.Click("Choose audience display"); err != nil {
		t.Fatalf("click audience button: %v", err)
	}
	tester.Frame()
	for _, text := range []string{"Select Monitor", "Local Display Output", "Projector", "Monitor 2", "1920x1080", "Built-in", "Monitor 1", "2940x1912"} {
		if !tester.HasText(text) {
			t.Fatalf("monitor popover missing %q: %q", text, tester.Texts())
		}
	}
	for _, unwanted := range []string{"Audience display", "Close audience window"} {
		if tester.HasText(unwanted) {
			t.Fatalf("monitor popover still has non-parity row %q: %q", unwanted, tester.Texts())
		}
	}
	if got := defaultMonitorID(store.Monitors.Peek()); got != "2" {
		t.Fatalf("default external monitor = %q, want 2", got)
	}
	tester.Close()
}

func TestStreamingTrackContextMenuPlaysPreviewAndImports(t *testing.T) {
	catalog := newFakeCatalog()
	store, _ := newTestStore(&contracts.RuntimeServices{Catalog: catalog})
	track := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote 1", Title: "Song One", Artist: "Artist One"}
	store.StreamingTracks.Set([]model.StreamingTrack{track})
	selected := ui.NewSet[string]()
	selectMode := ui.NewSignal(false)
	importCalls := make(chan string, 1)
	tester := ui.NewTester(func() {
		streamingTrackList(store, selected, selectMode, func(sourceID string, remoteIDs []string) {
			if len(remoteIDs) > 0 {
				importCalls <- sourceID + ":" + remoteIDs[0]
			}
		})
	}, 800, 300)
	tester.Frame()

	if err := tester.RightClick("Song One"); err != nil {
		t.Fatalf("right-click streaming track: %v", err)
	}
	if got := tester.Menu(); !slices.Equal(got, []string{"Play Preview", "Import to Library"}) {
		t.Fatalf("streaming track menu = %v", got)
	}
	if err := tester.ChooseMenuItem("Play Preview"); err != nil {
		t.Fatalf("choose preview item: %v", err)
	}
	select {
	case got := <-catalog.previewCalls:
		if got != [2]string{"source", "remote 1"} {
			t.Fatalf("preview call = %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preview was not requested")
	}

	if err := tester.RightClick("Song One"); err != nil {
		t.Fatalf("right-click streaming track again: %v", err)
	}
	if err := tester.ChooseMenuItem("Import to Library"); err != nil {
		t.Fatalf("choose import item: %v", err)
	}
	select {
	case got := <-importCalls:
		if got != "source:remote 1" {
			t.Fatalf("import call = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("import was not requested")
	}
	tester.Close()
}

func TestStreamingBrowserTabsTracksAndSelection(t *testing.T) {
	catalog := newFakeCatalog()
	store, poster := newTestStore(&contracts.RuntimeServices{Catalog: catalog})
	source := streamingTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.ActiveStreamingSourceID.Set(source.SourceID)
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	manager := NewSignInManager(store)
	tester := ui.NewTester(func() { StreamingBrowser(store, manager) }, 900, 700)
	tester.Frame()
	select {
	case <-catalog.browseCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("catalog browse was not requested")
	}
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	for _, text := range []string{"Liked songs", "Playlists", "Song One", "Artist One"} {
		if !tester.HasText(text) {
			t.Fatalf("browser missing %q; texts: %q", text, tester.Texts())
		}
	}
	if err := tester.Click("Select"); err != nil {
		t.Fatalf("enter select mode: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Select Song One"); err != nil {
		t.Fatalf("select track: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Import 1 selected") {
		t.Fatalf("selection import action missing; texts: %q", tester.Texts())
	}
	if err := tester.Click("Done"); err != nil {
		t.Fatalf("leave select mode: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Playlists"); err != nil {
		t.Fatalf("open playlists tab: %v", err)
	}
	tester.Frame()
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	if !tester.HasText("Karaoke Mix") {
		t.Fatalf("playlist grid missing playlist; texts: %q", tester.Texts())
	}
	if err := tester.Click("Karaoke Mix"); err != nil {
		t.Fatalf("open playlist detail: %v", err)
	}
	tester.Frame()
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	for _, text := range []string{"Back", "Import playlist", "Song One"} {
		if !tester.HasText(text) {
			t.Fatalf("playlist detail missing %q; texts: %q", text, tester.Texts())
		}
	}
	tester.Close()
}

func TestGlobalSearchViewGroupsLocalResults(t *testing.T) {
	store, _ := newTestStore(nil)
	title, artist := "Local Hit", "Local Artist"
	store.Songs.Set([]model.Song{{Hash: "local", Title: &title, Artist: &artist}})
	store.SearchQuery.Set("local")
	tester := ui.NewTester(func() { GlobalSearchView(store) }, 800, 600)
	tester.Frame()
	for _, text := range []string{"Local library", "Local Hit", "Local Artist"} {
		if !tester.HasText(text) {
			t.Fatalf("global search missing %q; texts: %q", text, tester.Texts())
		}
	}
	tester.Close()
}

func TestQRBitmapAndSignInView(t *testing.T) {
	bitmap, err := qrBitmap("https://example.com/login")
	if err != nil {
		t.Fatalf("qrBitmap: %v", err)
	}
	if bitmap == nil {
		t.Fatal("qrBitmap returned nil")
	}
	store, _ := newTestStore(nil)
	pollAfter := uint32(1000)
	store.ActiveSignInChallenge.Set(&model.SignInChallenge{SourceID: "source", Challenge: "challenge", Kind: model.SignInChallengeQR, Content: "https://example.com/login", Text: "Scan to sign in", PollAfterMS: &pollAfter})
	tester := ui.NewTester(func() { SignInChallengeView(store, NewSignInManager(store)) }, 500, 500)
	tester.Frame()
	if !tester.HasText("Scan to sign in") {
		t.Fatalf("QR instructions missing: %q", tester.Texts())
	}
	img := tester.Image()
	white := 0
	for y := 0; y < img.Bounds().Dy(); y += 4 {
		for x := 0; x < img.Bounds().Dx(); x += 4 {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 50000 && g > 50000 && b > 50000 {
				white++
			}
		}
	}
	if white == 0 {
		t.Fatalf("rendered view contains no white QR pixels")
	}
	tester.Close()
}

func TestCookieGroupsAndCompletion(t *testing.T) {
	groups := cookieGroups([]any{"SESSION", []any{"uin", "wxuin"}})
	if len(groups) != 2 || len(groups[1]) != 2 {
		t.Fatalf("unexpected cookie groups: %#v", groups)
	}
	values := map[string]string{"SESSION": "s", "wxuin": "w", "other": "x"}
	credentials, complete := completeCookieCredentials(values, groups)
	if !complete || credentials["SESSION"] != "s" || credentials["wxuin"] != "w" {
		t.Fatalf("incomplete credentials: %v %#v", complete, credentials)
	}
	if _, ok := credentials["other"]; ok {
		t.Fatalf("unlisted cookie leaked: %#v", credentials)
	}
	if bad := cookieGroups([]any{"a=b"}); bad != nil {
		t.Fatalf("invalid cookie names accepted: %#v", bad)
	}
	if !originAllowed("https://service.example/login", []string{"https://service.example"}) {
		t.Fatal("declared origin rejected")
	}
	if originAllowed("https://evil.example/login", []string{"https://service.example"}) {
		t.Fatal("undeclared origin accepted")
	}
}

func TestYoutubeURLWithPosition(t *testing.T) {
	raw := "https://www.youtube.com/watch?v=abc123"
	if got := youtubeURLWithPosition(raw, 0); got != raw {
		t.Fatalf("zero position changed URL: %q", got)
	}
	got := youtubeURLWithPosition(raw, 61000)
	parsed, err := url.Parse(got)
	if err != nil || parsed.Query().Get("v") != "abc123" || parsed.Query().Get("t") != "61s" {
		t.Fatalf("timestamped URL = %q", got)
	}
}

func TestAirPlayButtonTogglesService(t *testing.T) {
	airplay := &fakeAirPlay{modeCalls: make(chan model.AirPlayAudienceMode, 2)}
	store, poster := newTestStore(&contracts.RuntimeServices{AirPlay: airplay})
	tester := ui.NewTester(func() { AirPlayButton(store) }, 500, 200)
	tester.Frame()
	if access, ok := tester.AccessByRole(ui.RoleButton, "Toggle AirPlay audience output"); !ok || access.Bounds.W != 28 || access.Bounds.H != 28 {
		t.Fatalf("AirPlay toolbar button bounds = %#v, want 28x28", access.Bounds)
	}
	if tester.HasText("AirPlay on") {
		t.Fatalf("AirPlay text pill is still rendered: %q", tester.Texts())
	}
	if err := tester.Click("Toggle AirPlay audience output"); err != nil {
		t.Fatalf("click AirPlay: %v", err)
	}
	select {
	case mode := <-airplay.modeCalls:
		if mode != model.AirPlayAudienceLyrics {
			t.Fatalf("mode = %q, want lyrics", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SetMode was not called")
	}
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	if !store.AirPlayState.Peek().Active {
		t.Fatalf("AirPlay state was not updated")
	}
	tester.Close()
}

func TestStreamingImportBarShowsProgressAndFailureSummary(t *testing.T) {
	store, _ := newTestStore(nil)
	store.StreamingImport.Set(&uistate.StreamingImportState{
		SourceID: "source", JobID: "job", Active: true, Completed: 3, Total: 10,
		LastTrack: &model.StreamingImportEvent{Title: "Current Song"},
	})
	tester := ui.NewTester(func() { StreamingImportBar(store) }, 600, 250)
	tester.Frame()
	if !tester.HasText("Importing 3/10") || !tester.HasText("Current Song") {
		t.Fatalf("import progress missing: %q", tester.Texts())
	}
	tester.Close()
}

func TestSweepProgressAndLocalSearch(t *testing.T) {
	line := model.LyricLine{TimeMS: 1000, Text: "hello world", Words: []model.LyricWord{{TimeMS: 1000, EndMS: 2000, Text: "hello"}, {TimeMS: 2000, EndMS: 3000, Text: "world"}}}
	if got := sweepProgress(line, 500, 3000); got != 0 {
		t.Fatalf("early sweep = %v", got)
	}
	if got := sweepProgress(line, 1500, 3000); got <= 0 || got >= 0.5 {
		t.Fatalf("mid-first-word sweep = %v", got)
	}
	if got := sweepProgress(line, 3000, 3000); got != 1 {
		t.Fatalf("finished sweep = %v", got)
	}
	title := "Alpha"
	if matches := localSongMatches([]model.Song{{Hash: "1", Title: &title}}, "alp", 8); len(matches) != 1 {
		t.Fatalf("local search matches = %d", len(matches))
	}
}

func TestYoutubeLinkModalOpensAndClosesWithStoreDialog(t *testing.T) {
	store, poster := newTestStore(nil)
	tester := ui.NewTester(func() { YoutubeLinkModal(store) }, 700, 500)
	tester.Frame()
	if tester.HasText("Add YouTube karaoke") {
		t.Fatal("YouTube modal opened before its dialog state")
	}
	store.ActiveDialog.Set(uistate.ActiveDialogState{Kind: uistate.DialogYoutubeLink})
	tester.Frame()
	if !tester.HasText("Add YouTube karaoke") || !tester.HasText("Play now") {
		t.Fatalf("YouTube modal missing: %q", tester.Texts())
	}
	store.CloseDialog()
	poster.drain()
	tester.Advance(300 * time.Millisecond)
	if tester.HasText("Add YouTube karaoke") {
		t.Fatal("YouTube modal stayed open after CloseDialog")
	}
	tester.Close()
}

func TestQueueYoutubeItemsPlaysFirstAndQueuesRest(t *testing.T) {
	store, _ := newTestStore(nil)
	items := []model.VideoQueueItem{
		{ID: "yt:one", Title: "One", Channel: "Channel", WatchURL: "https://www.youtube.com/watch?v=one"},
		{ID: "yt:two", Title: "Two", Channel: "Channel", WatchURL: "https://www.youtube.com/watch?v=two"},
	}
	queueYoutubeItems(store, items, true)
	if got := store.ActiveYoutubeURL.Peek(); got != items[0].WatchURL {
		t.Fatalf("active YouTube URL = %q", got)
	}
	queue := store.Queue.Peek()
	if len(queue) != 1 || queue[0].SongID != "yt:two" {
		t.Fatalf("queued YouTube items = %#v", queue)
	}
}

func TestAirPlayLabel(t *testing.T) {
	route := "Living Room"
	if got := airPlayLabel(model.AirPlayState{Active: true, RouteName: &route}); got != route {
		t.Fatalf("route label = %q", got)
	}
	if got := airPlayLabel(model.AirPlayState{}); got != "AirPlay" {
		t.Fatalf("idle label = %q", got)
	}
}
