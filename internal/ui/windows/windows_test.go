package windows

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"encoding/json"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/thedavidweng/openkara/internal/airplay"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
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

func newTestStore(services *app.Services) (*appstate.Store, *queuedPoster) {
	poster := &queuedPoster{}
	if services == nil {
		services = &app.Services{}
	}
	if services.I18n == nil {
		clone := *services
		clone.I18n = i18n.Must("en")
		services = &clone
	}
	return appstate.NewStore(services, poster.post), poster
}

type fakeSource struct {
	browseCalled  chan struct{}
	searchQueries chan string
	previewCalls  chan [2]string
	err           error
	mediaURL      string
	playlists     []map[string]any
	likeErr       error
}

func newFakeSource() *fakeSource {
	return &fakeSource{browseCalled: make(chan struct{}, 4), searchQueries: make(chan string, 8), previewCalls: make(chan [2]string, 4), playlists: []map[string]any{{"id": "playlist", "name": "Karaoke Mix"}}}
}

func pluginTrack(id, title, artist string) map[string]any {
	return map[string]any{"id": id, "title": title, "artists": []string{artist}}
}

func (f *fakeSource) CallSource(_ context.Context, sourceID, method string, params any, out any) error {
	if f.err != nil {
		return f.err
	}
	var payload any
	switch method {
	case "liked_tracks":
		f.browseCalled <- struct{}{}
		payload = map[string]any{"items": []map[string]any{pluginTrack("remote 1", "Song One", "Artist One")}}
	case "search":
		if values, ok := params.(map[string]any); ok {
			f.searchQueries <- values["query"].(string)
		}
		payload = map[string]any{"items": []map[string]any{pluginTrack("remote 2", "Streaming Hit", "Remote Artist")}}
	case "playlists":
		payload = map[string]any{"items": f.playlists}
	case "similar_tracks":
		payload = map[string]any{"items": []map[string]any{pluginTrack("remote 2", "Streaming Hit", "Remote Artist")}}
	case "tracks.like":
		return f.likeErr
	case "playlist.tracks":
		payload = map[string]any{"playlist": map[string]any{"id": params.(map[string]any)["playlist_id"], "name": "Karaoke Mix"}, "items": []map[string]any{pluginTrack("remote 1", "Song One", "Artist One")}}
	case "tracks.get":
		items := []map[string]any{}
		available := map[string]map[string]any{
			"remote 1": pluginTrack("remote 1", "Song One", "Artist One"),
			"remote 2": pluginTrack("remote 2", "Streaming Hit", "Remote Artist"),
		}
		if values, ok := params.(map[string]any); ok {
			if ids, ok := values["track_ids"].([]string); ok {
				for _, id := range ids {
					if track, ok := available[id]; ok {
						items = append(items, track)
					}
				}
			}
		}
		if len(items) == 0 {
			items = append(items, available["remote 1"])
		}
		payload = map[string]any{"items": items, "missing_ids": []string{}}
	case "media.resolve":
		if values, ok := params.(map[string]any); ok {
			f.previewCalls <- [2]string{sourceID, values["track_id"].(string)}
		}
		mediaURL := f.mediaURL
		if mediaURL == "" {
			mediaURL = "https://media.example/song.mp3"
		}
		payload = map[string]any{"kind": "media", "media": map[string]any{"url": mediaURL, "headers": map[string]string{}, "file_extension": "wav"}}
	default:
		return errors.New("unexpected source method " + method)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func newTestCatalog(t *testing.T) (*catalog.Service, *fakeSource) {
	t.Helper()
	source := newFakeSource()
	service, err := catalog.New(catalog.Options{DataRoot: t.TempDir(), Source: source})
	if err != nil {
		t.Fatal(err)
	}
	return service, source
}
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

func streamingPreviewOnlyTestSource() model.StreamingSource {
	source := streamingTestSource()
	source.Manifest.Capabilities = slices.DeleteFunc(source.Manifest.Capabilities, func(capability string) bool { return capability == "import" })
	return source
}

func newQueueTestEngine(t *testing.T) *audio.Engine {
	t.Helper()
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(audio.MapSongResolver{}, audio.WithPlayerFactory(factory))
	t.Cleanup(engine.Close)
	return engine
}

func waitForTestCondition(t *testing.T, message string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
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
	mgr.displays = func() []mygo.Display {
		return []mygo.Display{
			{ID: 1, Label: "Built-in", Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1470, Height: 956}, ScaleFactor: 2, Primary: true, Internal: true},
			{ID: 2, Label: "Projector", Bounds: mygo.Rectangle{X: 1512, Y: 0, Width: 1920, Height: 1080}, Internal: false},
		}
	}
	tester := ui.NewTester(func() { MonitorPickerButton(store, mgr) }, 500, 300)
	tester.Frame()
	if access, ok := tester.AccessByRole(ui.RoleButton, "Choose audience display"); !ok || access.Bounds.W != 28 || access.Bounds.H != 28 {
		t.Fatalf("monitor toolbar button bounds = %#v, want 28x28", access.Bounds)
	}
	if err := tester.Click("Choose audience display"); err != nil {
		t.Fatalf("click audience button: %v", err)
	}
	tester.Frame()
	for _, text := range []string{"Local Display Output", "Projector", "1920x1080", "Built-in", "2940x1912"} {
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
	catalogService, caller := newTestCatalog(t)
	store, _ := newTestStore(&app.Services{Catalog: catalogService})
	track := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote 1", Title: "Song One", Artist: "Artist One"}
	source := streamingTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	tracks := ui.NewSignalFunc([]model.StreamingTrack{track}, nil)
	selected := ui.NewSet[string]()
	importCalls := make(chan string, 1)
	tester := ui.NewTester(func() {
		streamingTrackList(store, streamingTheme(store), tracks, ui.NewScrollState(), trackActions{selected: selected, importTracks: func(ids []string) { importCalls <- ids[0] }}, func() float32 { return 800 })
	}, 800, 300)
	tester.Frame()

	access, ok := tester.AccessByRole(ui.RoleButton, "Play")
	if !ok || !access.Focusable {
		t.Fatalf("explicit Play row action missing or unfocusable: %+v", access)
	}
	if err := tester.Click("Play"); err != nil {
		t.Fatalf("click explicit Play action: %v", err)
	}
	select {
	case got := <-caller.previewCalls:
		if got != [2]string{"source", "remote 1"} {
			t.Fatalf("explicit preview call = %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("explicit preview action was not requested")
	}
	if err := tester.Click("Song One"); err != nil {
		t.Fatalf("select streaming row: %v", err)
	}
	tester.Key(0, ui.KeyEnter)
	select {
	case got := <-caller.previewCalls:
		if got != [2]string{"source", "remote 1"} {
			t.Fatalf("row activation preview call = %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("row activation did not preview the track")
	}

	if err := tester.RightClick("Song One"); err != nil {
		t.Fatalf("right-click streaming track: %v", err)
	}
	if got := tester.Menu(); !slices.Equal(got, []string{"Play", "Play Next", "Add to Queue", "Import to sing"}) {
		t.Fatalf("streaming track menu = %v", got)
	}
	if err := tester.ChooseMenuItem("Play"); err != nil {
		t.Fatalf("choose preview item: %v", err)
	}
	select {
	case got := <-caller.previewCalls:
		if got != [2]string{"source", "remote 1"} {
			t.Fatalf("preview call = %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preview was not requested")
	}

	if err := tester.RightClick("Song One"); err != nil {
		t.Fatalf("right-click streaming track again: %v", err)
	}
	if err := tester.ChooseMenuItem("Import to sing"); err != nil {
		t.Fatalf("choose import item: %v", err)
	}
	select {
	case got := <-importCalls:
		if got != "remote 1" {
			t.Fatalf("import call = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("import was not requested")
	}
	tester.Close()
}

func TestStreamingBrowserLoadFailureHidesTechnicalError(t *testing.T) {
	catalogService, caller := newTestCatalog(t)
	caller.err = errors.New("dial tcp 192.0.2.1:443: connect: connection refused")
	store, poster := newTestStore(&app.Services{Catalog: catalogService})
	source := streamingTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.ActiveStreamingSourceID.Set(source.SourceID)
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	manager := NewSignInManager(store)
	tester := ui.NewTester(func() { StreamingBrowser(store, manager, SourceBrowsers{}) }, 900, 700)
	defer tester.Close()
	tester.Frame()
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	if !tester.HasText("Couldn't load this list.") {
		t.Fatalf("plain load failure missing; texts: %q", tester.Texts())
	}
	if tester.HasText("dial tcp 192.0.2.1:443: connect: connection refused") {
		t.Fatalf("technical error text is shown as the empty-state body; texts: %q", tester.Texts())
	}
}

func newBrowserTester(t *testing.T, source model.StreamingSource, playlists ...map[string]any) (*ui.Tester, *fakeSource, *appstate.Store, func()) {
	t.Helper()
	catalogService, caller := newTestCatalog(t)
	if len(playlists) != 0 {
		caller.playlists = playlists
	}
	store, poster := newTestStore(&app.Services{Catalog: catalogService})
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.ActiveStreamingSourceID.Set(source.SourceID)
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	manager, kept := NewSignInManager(store), SourceBrowsers{}
	tester := ui.NewTester(func() { StreamingBrowser(store, manager, kept) }, 900, 700)
	t.Cleanup(tester.Close)
	settle := func() {
		tester.Frame()
		waitForQueued(t, poster)
		poster.drain()
		tester.Frame()
	}
	settle()
	return tester, caller, store, settle
}

func wantTexts(t *testing.T, tester *ui.Tester, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !tester.HasText(text) {
			t.Fatalf("missing %q; texts: %q", text, tester.Texts())
		}
	}
}

func click(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
}

func TestStreamingBrowserTabsTracksAndSelection(t *testing.T) {
	tester, _, _, settle := newBrowserTester(t, streamingTestSource())
	wantTexts(t, tester, "Liked songs", "Playlists", "Karaoke Mix")
	click(t, tester, "Karaoke Mix")
	settle()
	wantTexts(t, tester, "Import playlist", "Song One", "Artist One")
	click(t, tester, "Song One")
	wantTexts(t, tester, "1 selected")
	click(t, tester, "Back")
	wantTexts(t, tester, "Karaoke Mix", "Liked songs")
	click(t, tester, "Liked songs")
	settle()
	wantTexts(t, tester, "Song One")
	if tester.HasText("1 selected") {
		t.Fatal("selection survived leaving the page")
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked streaming browser reads: %v", got)
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned streaming browser writes: %v", got)
	}
}

func TestStreamingBrowserSectionsLikesAndSimilarSongs(t *testing.T) {
	source := streamingPreviewOnlyTestSource()
	source.Manifest.Capabilities = append(source.Manifest.Capabilities, "similar_tracks", "like_tracks")
	playlists := []map[string]any{{"id": "mine", "name": "My Set", "section": "personal"}, {"id": "x", "name": "Unsorted", "track_count": 1}}
	for i := range 9 {
		playlists = append(playlists, map[string]any{"id": fmt.Sprint("g", i), "name": fmt.Sprint("Genre ", i), "section": "genres"})
	}
	tester, caller, store, settle := newBrowserTester(t, source, playlists...)
	caller.likeErr = errors.New("offline")
	wantTexts(t, tester, "My playlists", "My Set", "Genres", "Genre 0", "More playlists", "Unsorted", "1 song")
	if tester.HasText("Genre 8") || tester.HasText("Charts") {
		t.Fatalf("a section shows more than its first row, or an empty section shows: %q", tester.Texts())
	}
	click(t, tester, "Show all: Genres")
	wantTexts(t, tester, "Genre 0", "Genre 8")
	if tester.HasText("My Set") {
		t.Fatal("another section shows inside Genres")
	}
	click(t, tester, "Back")
	click(t, tester, "My Set")
	settle()
	click(t, tester, "Add to liked songs")
	settle()
	if _, ok := tester.AccessByRole(ui.RoleButton, "Add to liked songs"); !ok {
		t.Fatal("a failed change still shows the song as liked")
	}
	caller.likeErr = nil
	click(t, tester, "Add to liked songs")
	settle()
	if _, ok := tester.AccessByRole(ui.RoleButton, "Remove from liked songs"); !ok {
		t.Fatal("liked song does not show as liked")
	}
	if err := tester.RightClick("Song One"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Show similar songs"); err != nil {
		t.Fatal(err)
	}
	settle()
	wantTexts(t, tester, "Similar to “Song One”", "Streaming Hit")
	click(t, tester, "Back")
	wantTexts(t, tester, "Song One")

	store.StreamingSources.Set(nil)
	tester.Frame()
	store.StreamingSources.Set([]model.StreamingSource{source})
	tester.Frame()
	wantTexts(t, tester, "My Set", "Song One")
	other := "Other account"
	store.StreamingSources.Set(nil)
	tester.Frame()
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true, DisplayName: &other}})
	store.StreamingSources.Set([]model.StreamingSource{source})
	settle()
	if tester.HasText("Song One") {
		t.Fatal("another account opens on the last account's page")
	}
}

func TestStreamingBrowserSearchCoversAndRestoresThePage(t *testing.T) {
	tester, caller, _, settle := newBrowserTester(t, streamingTestSource())
	if err := tester.Focus("Search Test Source"); err != nil {
		t.Fatal(err)
	}
	tester.Type("hit")
	settle()
	if got := <-caller.searchQueries; got != "hit" {
		t.Fatalf("searched for %q", got)
	}
	settleText := func(want string) {
		for range 100 {
			tester.Frame()
			if tester.HasText(want) {
				return
			}
			settle()
		}
		t.Fatalf("missing %q; texts: %q", want, tester.Texts())
	}
	settleText("Streaming Hit")
	click(t, tester, "Back")
	wantTexts(t, tester, "Karaoke Mix")
	if len(caller.searchQueries) != 0 {
		t.Fatal("typing searched more than once")
	}
}

func TestGlobalSearchViewGroupsLocalResults(t *testing.T) {
	store, _ := newTestStore(nil)
	title, artist := "Local Hit", "Local Artist"
	store.Songs.Set([]model.Song{{Hash: "local", Title: &title, Artist: &artist}})
	store.SearchQuery.Set("local")
	tester := ui.NewTester(func() { GlobalSearchView(store) }, 800, 600)
	tester.Frame()
	for _, text := range []string{"Library", "Local Hit", "Local Artist"} {
		if !tester.HasText(text) {
			t.Fatalf("global search missing %q; texts: %q", text, tester.Texts())
		}
	}
	tester.Close()
}

func TestSignInChallengeExpiryParsesRFC3339(t *testing.T) {
	expires, ok := signInChallengeExpiry("2030-01-02T03:04:05Z")
	if !ok || expires.Unix() != time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
		t.Fatalf("RFC3339 expiry = %v, %v", expires, ok)
	}
	if _, ok := signInChallengeExpiry("1893456000"); ok {
		t.Fatal("Unix seconds text is not the protocol expiry format")
	}
	if _, ok := signInChallengeExpiry("not a time"); ok {
		t.Fatal("invalid expiry accepted")
	}
}

type fakeSignInBeginner struct {
	challenge model.SignInChallenge
	calls     chan string
}

func (f *fakeSignInBeginner) BeginSignIn(_ context.Context, sourceID string) (model.SignInChallenge, error) {
	f.calls <- sourceID
	return f.challenge, nil
}

func TestRenewWebSignInChallengeStartsFreshChallenge(t *testing.T) {
	store, _ := newTestStore(nil)
	source := streamingTestSource()
	source.Manifest.Authentication = map[string]any{"flow": "web", "sign_in_url": "https://service.example/login", "navigation_origins": []any{"https://service.example"}, "cookie_names": []any{"SESSION"}}
	store.StreamingSources.Set([]model.StreamingSource{source})
	manager := NewSignInManager(store)
	next := model.SignInChallenge{SourceID: "source", Challenge: "fresh", ExpiresAt: "2030-01-02T03:04:05Z", Kind: model.SignInChallengeWebview, Content: "https://service.example/login"}
	beginner := &fakeSignInBeginner{challenge: next, calls: make(chan string, 1)}
	manager.beginner = beginner
	old := model.SignInChallenge{SourceID: "source", Challenge: "expired", ExpiresAt: "2020-01-02T03:04:05Z", Kind: model.SignInChallengeWebview, Content: "https://service.example/login"}

	renewed, spec, err := manager.renewWebSignIn(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Challenge != "fresh" || spec.signInURL != "https://service.example/login" {
		t.Fatalf("renewed challenge/spec wrong: %+v %+v", renewed, spec)
	}
	select {
	case sourceID := <-beginner.calls:
		if sourceID != "source" {
			t.Fatalf("renewal source = %q", sourceID)
		}
	default:
		t.Fatal("renewal did not start a fresh source challenge")
	}
}

func TestWebSignInViewHasNoStaticEffect(t *testing.T) {
	store, _ := newTestStore(nil)
	store.ActiveSignInChallenge.Set(&model.SignInChallenge{SourceID: "source", Challenge: "challenge", Kind: model.SignInChallengeWebview, Content: "https://service.example/login"})
	tester := ui.NewTester(func() { SignInChallengeView(store, nil) }, 500, 500)
	defer tester.Close()
	tester.Frame()
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("static sign-in effects: %v", got)
	}
}

func TestQRBitmapAndSignInView(t *testing.T) {
	bitmap, err := uikit.QRBitmap("https://example.com/login")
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

func TestQRSignInOffersTheBrowserOnlyForAVerificationPage(t *testing.T) {
	const page = "https://service.example/connect?code=ABCD"
	store, _ := newTestStore(nil)
	source := streamingTestSource()
	source.Manifest.ResourceOrigins = []string{"https://service.example"}
	store.StreamingSources.Set([]model.StreamingSource{source})
	challenge := model.SignInChallenge{SourceID: "source", Challenge: "one", Kind: model.SignInChallengeQR, Content: page}
	store.ActiveSignInChallenge.Set(&challenge)
	tester := ui.NewTester(func() { SignInChallengeView(store, nil) }, 500, 500)
	defer tester.Close()
	if tester.HasText("Sign in with your browser") {
		t.Fatal("a QR code meant for a phone app offers the browser")
	}
	challenge.VerificationURI = "https://service.example/connect"
	next := challenge
	store.ActiveSignInChallenge.Set(&next)
	tester.Frame()
	if err := tester.Click("Sign in with your browser"); err != nil {
		t.Fatal(err)
	}
	if got := tester.OpenedURLs(); len(got) != 1 || got[0] != page {
		t.Fatalf("opened %v, want %s", got, page)
	}
}

func TestQRSignInBrowserLinkOriginValidation(t *testing.T) {
	cases := []struct {
		name            string
		resourceOrigins []string
		navOrigins      []any
		challenge       model.SignInChallenge
		wantLink        bool
	}{
		{
			name:            "off-origin content is blocked",
			resourceOrigins: []string{"https://allowed.example.test"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c1",
				Kind:            model.SignInChallengeQR,
				Content:         "https://untrusted.example.invalid/signin",
				VerificationURI: "https://allowed.example.test/connect",
			},
			wantLink: false,
		},
		{
			name:            "off-origin verification_uri is blocked",
			resourceOrigins: []string{"https://allowed.example.test"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c2",
				Kind:            model.SignInChallengeQR,
				Content:         "https://allowed.example.test/signin",
				VerificationURI: "https://untrusted.example.invalid/connect",
			},
			wantLink: false,
		},
		{
			name:            "userinfo in content is blocked",
			resourceOrigins: []string{"https://allowed.example.test"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c3",
				Kind:            model.SignInChallengeQR,
				Content:         "https://user:pass@allowed.example.test/signin",
				VerificationURI: "https://allowed.example.test/connect",
			},
			wantLink: false,
		},
		{
			name:            "userinfo in verification_uri is blocked",
			resourceOrigins: []string{"https://allowed.example.test"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c4",
				Kind:            model.SignInChallengeQR,
				Content:         "https://allowed.example.test/signin",
				VerificationURI: "https://user@allowed.example.test/connect",
			},
			wantLink: false,
		},
		{
			name:            "non-QR challenge with verification_uri is blocked",
			resourceOrigins: []string{"https://allowed.example.test"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c5",
				Kind:            model.SignInChallengeText,
				Content:         "https://allowed.example.test/signin",
				VerificationURI: "https://allowed.example.test/connect",
			},
			wantLink: false,
		},
		{
			name:            "non-public IP origin is blocked",
			resourceOrigins: []string{"https://127.0.0.1"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c6",
				Kind:            model.SignInChallengeQR,
				Content:         "https://127.0.0.1/signin",
				VerificationURI: "https://127.0.0.1/connect",
			},
			wantLink: false,
		},
		{
			name:            "same-origin via navigation_origins is allowed",
			resourceOrigins: []string{"https://api.example.test"},
			navOrigins:      []any{"https://auth.example.test"},
			challenge: model.SignInChallenge{
				SourceID:        "source",
				Challenge:       "c7",
				Kind:            model.SignInChallengeQR,
				Content:         "https://auth.example.test/connect?code=ABCD",
				VerificationURI: "https://auth.example.test/connect",
			},
			wantLink: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := newTestStore(nil)
			source := streamingTestSource()
			source.Manifest.ResourceOrigins = tc.resourceOrigins
			if len(tc.navOrigins) > 0 {
				source.Manifest.Authentication = map[string]any{
					"flow":               "plugin",
					"navigation_origins": tc.navOrigins,
				}
			}
			store.StreamingSources.Set([]model.StreamingSource{source})
			ch := tc.challenge
			store.ActiveSignInChallenge.Set(&ch)
			tester := ui.NewTester(func() { SignInChallengeView(store, nil) }, 500, 500)
			defer tester.Close()
			tester.Frame()

			hasLink := tester.HasText("Sign in with your browser")
			if hasLink != tc.wantLink {
				t.Fatalf("hasLink = %v, want %v (texts: %q)", hasLink, tc.wantLink, tester.Texts())
			}
			if tc.wantLink {
				if err := tester.Click("Sign in with your browser"); err != nil {
					t.Fatal(err)
				}
				if got := tester.OpenedURLs(); len(got) != 1 || got[0] != tc.challenge.Content {
					t.Fatalf("opened %v, want [%s]", got, tc.challenge.Content)
				}
			} else if got := tester.OpenedURLs(); len(got) != 0 {
				t.Fatalf("unexpected opened URLs: %v", got)
			}
		})
	}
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

func TestAirPlayButtonKeepsPickerBounds(t *testing.T) {
	airplayService := airplay.NewService()
	store, _ := newTestStore(&app.Services{AirPlay: airplayService})
	tester := ui.NewTester(func() { AirPlayButton(store, nil) }, 500, 200)
	tester.Frame()
	if access, ok := tester.AccessByRole(ui.RoleButton, "Toggle AirPlay audience output"); !ok || access.Bounds.W != 28 || access.Bounds.H != 28 {
		t.Fatalf("AirPlay toolbar button bounds = %#v, want 28x28", access.Bounds)
	}
	if tester.HasText("AirPlay on") {
		t.Fatalf("AirPlay text pill is still rendered: %q", tester.Texts())
	}
	tester.Close()
}

func TestStreamingImportBarShowsProgressAndFailureSummary(t *testing.T) {
	store, _ := newTestStore(nil)
	store.StreamingImport.Set(&appstate.StreamingImportState{
		SourceID: "source", JobID: "job", Active: true, Completed: 3, Total: 10,
		LastTrack: &model.StreamingImportEvent{Title: "Current Song"},
	})
	tester := ui.NewTester(func() { StreamingImportBar(store) }, 600, 250)
	tester.Frame()
	if !tester.HasText("Importing 3 of 10 · Current Song") {
		t.Fatalf("import progress missing: %q", tester.Texts())
	}
	tester.Close()
}

func TestYoutubeLinkModalOpensAndClosesWithStoreDialog(t *testing.T) {
	store, poster := newTestStore(nil)
	tester := ui.NewTester(func() { YoutubeLinkModal(store) }, 700, 500)
	tester.Frame()
	if tester.HasText("Add a YouTube link") {
		t.Fatal("YouTube modal opened before its dialog state")
	}
	store.YoutubeLinkOpen.Set(true)
	tester.Frame()
	if !tester.HasText("Add a YouTube link") || !tester.HasText("Play Now") {
		t.Fatalf("YouTube modal missing: %q", tester.Texts())
	}
	store.YoutubeLinkOpen.Set(false)
	poster.drain()
	tester.Advance(300 * time.Millisecond)
	if tester.HasText("Add a YouTube link") {
		t.Fatal("YouTube modal stayed open after close")
	}
	tester.Close()
}

func TestYoutubeLinkModalSaysWhyALinkCannotPlay(t *testing.T) {
	var fetchErr error
	fetches := 0
	answer := make(chan struct{})
	service, err := catalog.New(catalog.Options{DataRoot: t.TempDir(), Source: newFakeSource(), YouTubeFetch: func(context.Context, string) (string, error) {
		fetches++
		<-answer
		return `"playabilityStatus":{"status":"ERROR"}`, fetchErr
	}})
	if err != nil {
		t.Fatal(err)
	}
	store, poster := newTestStore(&app.Services{Catalog: service})
	store.ActiveYoutubeURL.Set("https://youtu.be/dQw4w9WgXcQ")
	tester := ui.NewTester(func() { YoutubeLinkModal(store) }, 700, 500)
	t.Cleanup(tester.Close)
	tester.Frame()
	store.YoutubeLinkOpen.Set(true)
	tester.Frame()
	resolve := func() {
		click(t, tester, "Play Now")
		wantTexts(t, tester, "Resolving link")
		click(t, tester, "Play Now")
		answer <- struct{}{}
		waitForTestCondition(t, "the dialog never stopped resolving", func() bool {
			poster.drain()
			tester.Frame()
			return !tester.HasText("Resolving link")
		})
	}
	resolve()
	wantTexts(t, tester, "This video or playlist is not available on YouTube.")
	fetchErr = errors.New("offline")
	resolve()
	if fetches != 2 {
		t.Fatalf("lookups = %d, want 2: a click while resolving starts none", fetches)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked YouTube dialog reads: %v", got)
	}
}

type testVideoTransport struct {
	played  chan string
	state   model.VideoMediaState
	playErr error
}

func newTestVideoTransport() *testVideoTransport {
	return &testVideoTransport{played: make(chan string, 4), state: model.VideoMediaState{Paused: false}}
}

func (f *testVideoTransport) Play(_ context.Context, songID string) (model.VideoMediaState, error) {
	f.played <- songID
	return f.state, f.playErr
}
func (f *testVideoTransport) Resume(context.Context) (model.VideoMediaState, error) {
	return f.state, nil
}
func (f *testVideoTransport) Pause(context.Context) (model.VideoMediaState, error) {
	return f.state, nil
}
func (f *testVideoTransport) Seek(context.Context, uint64) (model.VideoMediaState, error) {
	return f.state, nil
}
func (f *testVideoTransport) SetVolume(context.Context, float32) (model.VideoMediaState, error) {
	return f.state, nil
}
func (f *testVideoTransport) Query(context.Context) (model.VideoMediaState, error) {
	return f.state, nil
}
func (f *testVideoTransport) Teardown(context.Context) error { return nil }

func TestQueueYoutubeItemsPlaysFirstAndQueuesRest(t *testing.T) {
	transport := newTestVideoTransport()
	engine := newQueueTestEngine(t)
	engine.SetVideoTransport(transport)
	store, _ := newTestStore(&app.Services{Audio: engine})
	items := []model.VideoQueueItem{
		{ID: "yt:one", Title: "One", Channel: "Channel", WatchURL: "https://www.youtube.com/watch?v=one"},
		{ID: "yt:two", Title: "Two", Channel: "Channel", WatchURL: "https://www.youtube.com/watch?v=two"},
	}
	queueYoutubeItems(store, items, true)
	waitForTestCondition(t, "first YouTube video did not start through the engine", func() bool {
		snapshot, err := engine.Snapshot(context.Background())
		return err == nil && snapshot.SongID != nil && *snapshot.SongID == "yt:one"
	})
	select {
	case played := <-transport.played:
		if played != "yt:one" {
			t.Fatalf("transport played %q", played)
		}
	default:
		t.Fatal("video transport was not asked to play")
	}
	if got := store.ActiveYoutubeURL.Peek(); got != items[0].WatchURL {
		t.Fatalf("active YouTube URL = %q", got)
	}
	waitForTestCondition(t, "second YouTube video was not queued", func() bool {
		queued, _ := engine.QueueCoordinator.Snapshot()
		return len(queued) == 1 && queued[0].SongID == "yt:two"
	})
}

func TestQueueYoutubeItemsLeavesTheVideoStageWhenItFailsToStart(t *testing.T) {
	transport := newTestVideoTransport()
	transport.playErr = errors.New("video refused")
	engine := newQueueTestEngine(t)
	engine.SetVideoTransport(transport)
	store, poster := newTestStore(&app.Services{Audio: engine})
	songID := "song-local"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true})
	queueYoutubeItems(store, []model.VideoQueueItem{{ID: "yt:one", Title: "One", WatchURL: "https://www.youtube.com/watch?v=one"}}, true)
	waitForTestCondition(t, "the failed video kept its URL or the unloaded song", func() bool {
		poster.drain()
		return store.ActiveYoutubeURL.Peek() == "" && store.Playback.Peek().SongID == nil
	})
}

func TestAirPlayLabel(t *testing.T) {
	store, _ := newTestStore(nil)
	route := "Living Room"
	if got := airPlayLabel(store, model.AirPlayState{Active: true, RouteName: &route}); got != route {
		t.Fatalf("route label = %q", got)
	}
	if got := airPlayLabel(store, model.AirPlayState{}); got != "AirPlay Output" {
		t.Fatalf("idle label = %q", got)
	}
}

func TestAudienceKeepsOnlyPlaybackControlSubset(t *testing.T) {
	store, _ := newTestStore(nil)
	songID := "song-audience"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true})
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 0, Text: "audience lyric"}}})
	tester := ui.NewTester(func() { AudienceView(store) }, 1000, 700)
	tester.Frame()
	for _, want := range []string{"Previous", "Pause", "Next", "Seek bar", "Romanized lyrics", "Switch to centered lyrics"} {
		if _, ok := tester.AccessNamed(want); !ok {
			t.Fatalf("audience control %q missing", want)
		}
	}
	for _, unwanted := range []string{"Edit lyrics", "Reset lyrics timing", "Decrease lyrics font size", "Increase lyrics font size", "Reset lyrics font size"} {
		if _, ok := tester.AccessNamed(unwanted); ok {
			t.Fatalf("audience exposes main-window control %q", unwanted)
		}
	}
	img := tester.Image()
	for _, pt := range [][2]int{{2, 2}, {998, 2}, {2, 698}, {998, 698}} {
		if c := img.RGBAAt(pt[0], pt[1]); c.R != 0 || c.G != 0 || c.B != 0 {
			t.Fatalf("audience corner (%d,%d) is %#v, want pure black", pt[0], pt[1], c)
		}
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned signal writes in audience view: %v", got)
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked signal reads in audience view: %v", got)
	}
}

func TestAudienceControlsFollowMediaKind(t *testing.T) {
	store, _ := newTestStore(nil)
	tester := ui.NewTester(func() { AudienceView(store) }, 1000, 700)
	defer tester.Close()
	video := []string{"Fullscreen playback controls", "Pause", "Seek bar", "Mute", "Volume"}
	song := []string{"Previous", "Next", "Romanized lyrics", "Lyrics style", "Switch to centered lyrics"}
	check := func(kind string, want, unwanted []string) {
		t.Helper()
		tester.Frame()
		tester.MoveTo(ui.Point{X: 500, Y: 350})
		tester.MoveTo(ui.Point{X: 501, Y: 350})
		for _, name := range want {
			if _, ok := tester.AccessNamed(name); !ok {
				t.Errorf("%s: audience control %q missing", kind, name)
			}
		}
		for _, name := range unwanted {
			if _, ok := tester.AccessNamed(name); ok {
				t.Errorf("%s: audience shows %q", kind, name)
			}
		}
	}
	play := func(songID string) {
		store.ApplyPlaybackSnapshot(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, Volume: 1})
	}
	songControls := append([]string{"Fullscreen playback controls", "Pause", "Seek bar"}, song...)

	store.ActiveView.Set(appstate.ViewYouTube)
	play("yt:abc")
	check("YouTube", video, song)

	// The main window stays on its YouTube view as the queue goes on to a song.
	play("song-audience")
	store.Lyrics.Set(&model.LyricsDocument{SongID: "song-audience", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 0, Text: "audience lyric"}}})
	check("song after a video", append([]string{"audience lyric"}, songControls...), []string{"Volume"})

	store.CdgFrame.Set(&model.CdgFrame{Width: 288, Height: 192, RGBA: make([]byte, 288*192*4), FrameVersion: 1})
	check("CD+G", video, song)
}

func TestAudienceControlsStayWhileInUse(t *testing.T) {
	store, _ := newTestStore(nil)
	songID := "song-audience"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true})
	store.Lyrics.Set(&model.LyricsDocument{SongID: songID, Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 0, Text: "audience lyric"}}})
	tester := ui.NewTester(func() { AudienceView(store) }, 1000, 700)
	defer tester.Close()
	tester.Frame()
	shown := func() bool {
		tester.Advance(3 * time.Second)
		_, ok := tester.AccessNamed("Fullscreen playback controls")
		return ok
	}
	center := ui.Point{X: 500, Y: 200}
	if err := tester.Hover("Pause"); err != nil {
		t.Fatal(err)
	}
	if !shown() {
		t.Error("controls hid under the pointer")
	}
	if err := tester.Click("Lyrics style"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Hover("Karaoke"); err != nil {
		t.Fatal(err)
	}
	if !shown() {
		t.Error("controls hid while the style menu was open")
	}
	if err := tester.Click("Karaoke"); err != nil {
		t.Fatal(err)
	}
	tester.MoveTo(center)
	if shown() {
		t.Error("controls stayed after the menu closed and the pointer rested")
	}
	tester.MoveTo(center)
	if err := tester.Click("Romanized lyrics"); err != nil {
		t.Fatal(err)
	}
	tester.MoveTo(center)
	if shown() {
		t.Error("a click left the controls on screen")
	}
	tester.Key(0, ui.KeyTab)
	if _, ok := tester.AccessNamed("Fullscreen playback controls"); !ok {
		t.Fatal("Tab did not bring the controls back")
	}
	if !shown() {
		t.Error("controls hid under the keyboard focus")
	}
	tester.Key(0, ui.KeyTab)
	if !tester.Focused("Pause") {
		t.Error("Tab did not go on to the first control")
	}
}

func TestAudienceControlsStayAfterTabbingInWhileShown(t *testing.T) {
	store, _ := newTestStore(nil)
	songID := "song-audience"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true})
	for _, mods := range []ui.Modifiers{0, ui.Shift} {
		tester := ui.NewTester(func() { AudienceView(store) }, 1000, 700)
		tester.Frame()
		tester.Key(mods, ui.KeyTab)
		tester.Advance(3 * time.Second)
		if _, ok := tester.AccessNamed("Fullscreen playback controls"); !ok {
			t.Errorf("controls hid under the keyboard focus after Tab with modifiers %v", mods)
		}
		tester.Close()
	}
}

func TestAudienceArrowKeysAdjustVolume(t *testing.T) {
	mediaPath := filepath.Join(t.TempDir(), "audience.wav")
	writeWindowsTestWAV(t, mediaPath, 64)
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(audio.MapSongResolver{"song-audience": {Hash: "song-audience", FilePath: &mediaPath, AudioSourceKind: model.AudioSourceOriginal}}, audio.WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song-audience", 0, true); err != nil {
		t.Fatal(err)
	}
	store, poster := newTestStore(&app.Services{Audio: engine})
	songID := "song-audience"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, Volume: 1})
	tester := ui.NewTester(func() { AudienceView(store) }, 1000, 700)
	defer tester.Close()
	tester.Frame()
	tester.Key(0, ui.KeyDown)
	waitForTestCondition(t, "audience volume down did not reach the audio engine", func() bool {
		poster.drain()
		snapshot, err := engine.Snapshot(context.Background())
		return err == nil && snapshot.Volume < 1
	})
	tester.Key(0, ui.KeyUp)
	waitForTestCondition(t, "audience volume up did not reach the audio engine", func() bool {
		poster.drain()
		snapshot, err := engine.Snapshot(context.Background())
		return err == nil && snapshot.Volume == 1
	})
}

func TestStreamingImportBarHasNoReactiveInvariantWarnings(t *testing.T) {
	store, _ := newTestStore(nil)
	store.StreamingImport.Set(&appstate.StreamingImportState{SourceID: "source", JobID: "job", Active: true, Completed: 1, Total: 2})
	tester := ui.NewTester(func() { StreamingImportBar(store) }, 500, 100)
	defer tester.Close()
	tester.Frame()
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("untracked streaming import reads: %v", got)
	}
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("static streaming import effects: %v", got)
	}
}

func TestStreamingTrackQueueActionsPreviewOnlySource(t *testing.T) {
	engine := newQueueTestEngine(t)
	store, poster := newTestStore(&app.Services{Audio: engine})
	source := streamingPreviewOnlyTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	first := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote 1", Title: "Song One", Artist: "Artist One"}
	second := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote 2", Title: "Song Two", Artist: "Artist Two"}
	refused := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote refused", Title: "Refused Song", Artist: "Artist", Refusal: &model.ImportRefusal{Reason: model.ImportRefusalNoPlayRights, Title: "Refused Song", Artist: "Artist"}}
	tracks := ui.NewSignalFunc([]model.StreamingTrack{first, second, refused}, nil)
	tester := ui.NewTester(func() {
		streamingTrackList(store, streamingTheme(store), tracks, ui.NewScrollState(), trackActions{selected: ui.NewSet[string]()}, func() float32 { return 800 })
	}, 800, 300)
	defer tester.Close()
	tester.Frame()

	for _, label := range []string{"Play Next", "Add to Queue"} {
		access, ok := tester.AccessByRole(ui.RoleButton, label)
		if !ok || !access.Focusable {
			t.Fatalf("%s action missing or not keyboard-focusable: %+v", label, access)
		}
		if access.Bounds.W < 24 || access.Bounds.H < 24 {
			t.Fatalf("%s action bounds = %+v, want at least 24x24", label, access.Bounds)
		}
	}
	if err := tester.Focus("Add to Queue"); err != nil {
		t.Fatalf("focus Add to Queue: %v", err)
	}
	tester.Key(0, ui.KeyEnter)
	firstID := model.StreamingQueueID(first.SourceID, first.RemoteTrackID)
	waitForTestCondition(t, "first stream was not queued", func() bool {
		items, _ := engine.QueueCoordinator.Snapshot()
		return len(items) == 1 && items[0].SongID == firstID
	})
	items, _ := engine.QueueCoordinator.Snapshot()
	if items[0].Title == nil || *items[0].Title != first.Title || items[0].Source == nil || *items[0].Source != source.Name {
		t.Fatalf("queued stream metadata wrong: %+v", items[0])
	}
	if err := tester.Click("Add to Queue"); err != nil {
		t.Fatalf("pointer-click repeated Add to Queue: %v", err)
	}
	waitForTestCondition(t, "repeated Add to Queue did not append a distinct entry", func() bool {
		items, _ := engine.QueueCoordinator.Snapshot()
		return len(items) == 2 && items[0].SongID == firstID && items[1].SongID == firstID && items[0].ID != items[1].ID
	})

	if err := tester.RightClick("Song Two"); err != nil {
		t.Fatalf("right-click second streaming track: %v", err)
	}
	if got := tester.Menu(); !slices.Equal(got, []string{"Play", "Play Next", "Add to Queue"}) {
		t.Fatalf("preview-only streaming track menu = %v", got)
	}
	if err := tester.ChooseMenuItem("Play Next"); err != nil {
		t.Fatalf("choose Play Next: %v", err)
	}
	secondID := model.StreamingQueueID(second.SourceID, second.RemoteTrackID)
	waitForTestCondition(t, "Play Next did not preserve the existing stream queue", func() bool {
		items, _ := engine.QueueCoordinator.Snapshot()
		return len(items) == 3 && items[0].SongID == secondID && items[1].SongID == firstID && items[2].SongID == firstID
	})

	if err := tester.RightClick("Refused Song"); err != nil {
		t.Fatalf("right-click refused streaming track: %v", err)
	}
	if got := tester.Menu(); !slices.Equal(got, []string{"Play"}) {
		t.Fatalf("refused streaming track menu = %v", got)
	}
	if err := tester.ChooseMenuItem("Play"); err != nil {
		t.Fatalf("choose refused preview: %v", err)
	}
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	toasts := store.Toasts.Peek()
	if len(toasts) == 0 || toasts[len(toasts)-1].Title != "Can't play “Refused Song”" || toasts[len(toasts)-1].Message != "No play rights" {
		t.Fatalf("refusal toast missing or unclear: %+v", toasts)
	}
}

func TestGlobalSearchStreamingRowsExposeQueueActions(t *testing.T) {
	catalogService, _ := newTestCatalog(t)
	engine := newQueueTestEngine(t)
	store, poster := newTestStore(&app.Services{Catalog: catalogService, Audio: engine})
	source := streamingPreviewOnlyTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	store.SearchQuery.Set("streaming")
	tester := ui.NewTester(func() { GlobalSearchView(store) }, 800, 600)
	defer tester.Close()
	tester.Frame()
	waitForQueued(t, poster)
	poster.drain()
	tester.Frame()
	if !tester.HasText("Streaming Hit") {
		t.Fatalf("streaming search result missing; texts: %q", tester.Texts())
	}
	access, ok := tester.AccessByRole(ui.RoleButton, "Add to Queue")
	if !ok || !access.Focusable {
		t.Fatalf("global-search Add to Queue missing or not keyboard-focusable: %+v", access)
	}
	if err := tester.Click("Add to Queue"); err != nil {
		t.Fatalf("click global-search Add to Queue: %v", err)
	}
	wantID := model.StreamingQueueID("source", "remote 2")
	waitForTestCondition(t, "global-search stream was not queued", func() bool {
		items, _ := engine.QueueCoordinator.Snapshot()
		return len(items) == 1 && items[0].SongID == wantID
	})
	if err := tester.RightClick("Streaming Hit"); err != nil {
		t.Fatalf("right-click global-search stream: %v", err)
	}
	labels := tester.Menu()
	if len(labels) == 0 {
		labels = tester.Texts()
	}
	for _, want := range []string{"Play", "Play Next", "Add to Queue"} {
		if !slices.Contains(labels, want) {
			t.Fatalf("global-search stream menu missing %q in %v", want, labels)
		}
	}
}

func TestStreamingQueueItemPrefersLibraryCopy(t *testing.T) {
	store, _ := newTestStore(nil)
	source := streamingPreviewOnlyTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	librarySongID := "library-song"
	track := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote", LibrarySongID: &librarySongID, Title: "Song", Artist: "Artist"}
	item, ok := streamingQueueItem(store, track)
	if !ok {
		t.Fatal("streaming track unexpectedly not queueable")
	}
	if item.SongID != "library-song" {
		t.Fatalf("streaming queue item did not prefer library copy: %+v", item)
	}
	track.LibrarySongID = nil
	item, ok = streamingQueueItem(store, track)
	if !ok {
		t.Fatal("streaming track unexpectedly not queueable without a library copy")
	}
	if item.SongID != model.StreamingQueueID("source", "remote") {
		t.Fatalf("streaming queue item did not use a stream identity: %+v", item)
	}
}

type countingTrackLibrary struct {
	mu          sync.Mutex
	songs       []model.Song
	importCalls int
}

func (l *countingTrackLibrary) ImportSongs(context.Context, []string, model.ImportSongsOptions) (model.ImportSongsResult, error) {
	l.mu.Lock()
	l.importCalls++
	l.mu.Unlock()
	return model.ImportSongsResult{}, nil
}

func (l *countingTrackLibrary) ListSongs(context.Context) ([]model.Song, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.songs), nil
}

func (l *countingTrackLibrary) state() (songs int, imports int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.songs), l.importCalls
}

func writeWindowsTestWAV(t *testing.T, path string, frames int) {
	t.Helper()
	const sampleRate, channels = 8000, 2
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	dataSize := uint32(frames * channels * 2)
	write := func(value any) {
		if err := binary.Write(file, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = file.WriteString("RIFF")
	write(36 + dataSize)
	_, _ = file.WriteString("WAVEfmt ")
	write(uint32(16))
	write(uint16(1))
	write(uint16(channels))
	write(uint32(sampleRate))
	write(uint32(sampleRate * channels * 2))
	write(uint16(channels * 2))
	write(uint16(16))
	_, _ = file.WriteString("data")
	write(dataSize)
	samples := make([]int16, frames*channels)
	for i := range samples {
		samples[i] = 3277
	}
	write(samples)
}

func TestStreamingQueueIntegrationAdvancesAcrossPreviewOnlyTracks(t *testing.T) {
	mediaPath := filepath.Join(t.TempDir(), "stream.wav")
	writeWindowsTestWAV(t, mediaPath, 64)
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, mediaPath)
	}))
	defer mediaServer.Close()
	sourceCaller := newFakeSource()
	sourceCaller.mediaURL = mediaServer.URL + "/stream.wav"
	library := &countingTrackLibrary{}
	catalogService, err := catalog.New(catalog.Options{DataRoot: t.TempDir(), Source: sourceCaller, Library: library, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	factory, players := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(
		audio.MapSongResolver{},
		audio.WithPlayerFactory(factory),
		audio.WithStreamingPreviewResolver(catalogService),
		audio.WithStreamingMediaClientProvider(audio.StreamingMediaClientProviderFunc(func(string) (*http.Client, error) {
			return mediaServer.Client(), nil
		})),
	)
	defer engine.Close()
	store, _ := newTestStore(&app.Services{Catalog: catalogService, Audio: engine})
	source := streamingPreviewOnlyTestSource()
	store.StreamingSources.Set([]model.StreamingSource{source})
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID, SignedIn: true}})
	first := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote 1", Title: "Song One", Artist: "Artist One"}
	second := model.StreamingTrack{SourceID: "source", RemoteTrackID: "remote 2", Title: "Streaming Hit", Artist: "Remote Artist"}
	tracks := ui.NewSignalFunc([]model.StreamingTrack{first, second}, nil)
	tester := ui.NewTester(func() {
		streamingTrackList(store, streamingTheme(store), tracks, ui.NewScrollState(), trackActions{selected: ui.NewSet[string]()}, func() float32 { return 800 })
	}, 800, 300)
	defer tester.Close()
	tester.Frame()

	if err := tester.Focus("Add to Queue"); err != nil {
		t.Fatalf("focus first Add to Queue: %v", err)
	}
	tester.Key(0, ui.KeyEnter)
	firstID := model.StreamingQueueID("source", "remote 1")
	secondID := model.StreamingQueueID("source", "remote 2")
	waitForTestCondition(t, "keyboard Add to Queue did not queue the first track", func() bool {
		items, _ := engine.QueueCoordinator.Snapshot()
		return len(items) == 1 && items[0].SongID == firstID
	})
	if err := tester.RightClick("Streaming Hit"); err != nil {
		t.Fatalf("right-click second streaming track: %v", err)
	}
	if err := tester.ChooseMenuItem("Add to Queue"); err != nil {
		t.Fatalf("choose second Add to Queue: %v", err)
	}
	waitForTestCondition(t, "UI actions did not queue both preview-only tracks", func() bool {
		items, _ := engine.QueueCoordinator.Snapshot()
		return len(items) == 2 && items[0].SongID == firstID && items[1].SongID == secondID
	})

	if err := engine.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForTestCondition(t, "first streaming track did not start", func() bool {
		snapshot, _ := engine.Snapshot(context.Background())
		return snapshot.SongID != nil && *snapshot.SongID == firstID && snapshot.Title != nil && *snapshot.Title == "Song One"
	})
	currentPlayers := players()
	if len(currentPlayers) == 0 {
		t.Fatal("first streaming track has no headless player")
	}
	currentPlayers[0].Pump(1000)
	waitForTestCondition(t, "queue did not advance to the second streaming track", func() bool {
		snapshot, _ := engine.Snapshot(context.Background())
		return snapshot.SongID != nil && *snapshot.SongID == secondID && snapshot.Title != nil && *snapshot.Title == "Streaming Hit"
	})
	items, _ := engine.QueueCoordinator.Snapshot()
	if len(items) != 0 {
		t.Fatalf("streaming queue entries were not consumed in order: %+v", items)
	}
	if songs, imports := library.state(); songs != 0 || imports != 0 {
		t.Fatalf("streaming playback created library artifacts: songs=%d imports=%d", songs, imports)
	}
}

func TestStreamingBrowserDownloads(t *testing.T) {
	source := streamingPreviewOnlyTestSource()
	source.Manifest.Capabilities = append(source.Manifest.Capabilities, "offline")
	tester, _, store, settle := newBrowserTester(t, source)
	click(t, tester, "Liked songs")
	settle()
	wantTexts(t, tester, "Download all", "Song One")
	click(t, tester, "Download")
	settle()
	if toasts := store.Toasts.Peek(); len(toasts) != 1 || toasts[0].Title != "Downloads aren't available" {
		t.Fatalf("toasts: %+v", toasts)
	}
	show := func(state model.OfflineSongState, downloaded int) {
		SetOfflineStatus(store, model.OfflineStatus{SourceID: source.SourceID, Limit: 10, Playable: true, Downloaded: downloaded, Total: 2, Songs: map[string]model.OfflineSongState{"remote 1": state}})
		tester.Frame()
	}
	show(model.OfflineSongDownloading, 0)
	wantTexts(t, tester, "Downloaded 0 of 2")
	if _, ok := tester.Find("Download"); ok {
		t.Fatal("a song on its way can be downloaded again")
	}
	show(model.OfflineSongDownloaded, 1)
	if _, ok := tester.Find("Remove download"); !ok {
		t.Fatal("a downloaded song cannot be removed")
	}
	click(t, tester, "Downloaded")
	wantTexts(t, tester, "Songs: 1 / 10", "Remove all")
	store.StreamingSessions.Set(map[string]model.StreamingSession{source.SourceID: {SourceID: source.SourceID}})
	tester.Frame()
	if tester.HasText("Remove all") {
		t.Fatal("downloads show without an account")
	}
}

func TestCoverImageIsolatesPerCardRebuilds(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	pathA := filepath.Join(dir, "card-a.png")
	pathB := filepath.Join(dir, "card-b.png")
	if err := os.WriteFile(pathA, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	store, poster := newTestStore(nil)
	theme := uikit.DarkTheme()
	songA := model.Song{Hash: "cover-image-iso-a", HasCoverArt: true, ArtworkThumbPath: &pathA}
	songB := model.Song{Hash: "cover-image-iso-b", HasCoverArt: true, ArtworkThumbPath: &pathB}

	tt := ui.NewTester(func() {
		songCover(theme, func() *ui.Bitmap { return store.CoverBitmap(&songA, model.CoverArtThumb) })
	}, 120, 80)
	defer tt.Close()
	tt.Frame()
	waitForQueued(t, poster)
	poster.drain()
	tt.Frame()

	remakesBeforeB := len(tt.Remakes())
	_ = store.CoverBitmap(&songB, model.CoverArtThumb)
	waitForQueued(t, poster)
	poster.drain()
	tt.Frame()

	if got := tt.Remakes()[remakesBeforeB:]; len(got) != 0 {
		t.Fatalf("loading cover B rebuilt coverImage for card A: %+v", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("owned writes: %v", got)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("untracked reads: %v", got)
	}
}

func TestStreamingPreviewImportHintShowsOnceAndPersists(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, poster := newTestStore(&app.Services{Config: cfg})

	maybeShowStreamingPreviewImportHint(store)
	poster.drain()
	toasts := store.Toasts.Peek()
	if len(toasts) != 1 || toasts[0].Kind != appstate.ToastInfo {
		t.Fatalf("expected one info toast on first non-imported preview, got %+v", toasts)
	}
	gotCfg := cfg.Config()
	if !gotCfg.EffectiveStreamingPreviewImportHintSeen() {
		t.Fatal("expected StreamingPreviewImportHintSeen to persist in config")
	}

	maybeShowStreamingPreviewImportHint(store)
	poster.drain()
	if got := len(store.Toasts.Peek()); got != 1 {
		t.Fatalf("expected hint to show only once, got %d toasts", got)
	}
}
