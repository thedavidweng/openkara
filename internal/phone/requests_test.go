package phone

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

// signalBackend reports every song that reaches the queue.
type signalBackend struct {
	*fakeBackend
	queued chan [3]string
}

func (b *signalBackend) RequestSong(ctx context.Context, songID, singer string, playNext bool) error {
	err := b.fakeBackend.RequestSong(ctx, songID, singer, playNext)
	b.queued <- [3]string{songID, singer, map[bool]string{true: "next", false: "queue"}[playNext]}
	return err
}

type fakeCatalog struct {
	started  chan string // track ids as their downloads begin
	finish   chan model.StreamingImportProgress
	canceled chan string
	// ignoreCancel lets a download finish after its request was dismissed.
	ignoreCancel bool

	mu        sync.Mutex
	imports   []string
	overwrite []bool
	tracks    map[string]model.StreamingTrack
	onTrack   func()
	art       []byte
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{started: make(chan string, 32), finish: make(chan model.StreamingImportProgress), canceled: make(chan string, 32), tracks: map[string]model.StreamingTrack{}}
}

func (c *fakeCatalog) ImportTracks(ctx context.Context, sourceID string, ids []string) (model.StreamingImportProgress, error) {
	c.mu.Lock()
	c.imports = append(c.imports, ids[0])
	c.mu.Unlock()
	c.started <- ids[0]
	done := ctx.Done()
	if c.ignoreCancel {
		done = nil
	}
	select {
	case progress := <-c.finish:
		return progress, nil
	case <-done:
		c.canceled <- ids[0]
		return model.StreamingImportProgress{}, ctx.Err()
	}
}

func (c *fakeCatalog) ResolveImportConflict(_ context.Context, _, _ string, overwrite bool) (model.StreamingImportProgress, error) {
	c.mu.Lock()
	c.overwrite = append(c.overwrite, overwrite)
	c.mu.Unlock()
	return imported("song2"), nil
}

func (c *fakeCatalog) Search(context.Context, string, string, *string) (model.StreamingTrackListing, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	listing := model.StreamingTrackListing{NextCursor: ptr("page 2")}
	for _, track := range c.tracks {
		listing.Tracks = append(listing.Tracks, track)
	}
	return listing, nil
}

func (c *fakeCatalog) Track(_ context.Context, _, trackID string) (model.StreamingTrack, error) {
	if c.onTrack != nil {
		c.onTrack()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	track, ok := c.tracks[trackID]
	if !ok {
		return model.StreamingTrack{}, errors.New("unknown track")
	}
	return track, nil
}

func (c *fakeCatalog) ListPlaylists(_ context.Context, sourceID string, _ *string) (model.StreamingPlaylistListing, error) {
	return model.StreamingPlaylistListing{Items: []model.StreamingPlaylist{
		{SourceID: sourceID, RemoteID: "mine", Name: "Private", Section: "personal"},
		{SourceID: sourceID, RemoteID: "unknown", Name: "Unmarked"},
		{SourceID: sourceID, RemoteID: "charts", Name: "Top", Section: "charts"},
	}}, nil
}

func (c *fakeCatalog) Playlist(ctx context.Context, sourceID, playlistID string, cursor *string) (model.StreamingPlaylistDetail, error) {
	page, err := c.Search(ctx, sourceID, "", cursor)
	section := ""
	switch playlistID {
	case "mine":
		section = "personal"
	case "charts":
		section = "charts"
	}
	return model.StreamingPlaylistDetail{SourceID: sourceID, RemoteID: playlistID, Section: section, Tracks: page.Tracks}, err
}

func (c *fakeCatalog) ResolveYouTube(_ context.Context, link string) (model.YoutubeResolution, error) {
	if !strings.Contains(link, "video1") {
		return model.YoutubeResolution{}, nil
	}
	return model.YoutubeResolution{Items: []model.VideoQueueItem{{ID: "yt:video1", Title: "Video One", Channel: "Channel"}}}, nil
}

func (c *fakeCatalog) Artwork(context.Context, string) ([]byte, error) { return c.art, nil }

func imported(songID string) model.StreamingImportProgress {
	return model.StreamingImportProgress{Status: model.StreamingImportCompleted, ImportedSongIDs: []string{songID}}
}

type fakeSeparator struct {
	started chan string

	mu       sync.Mutex
	statuses map[string]model.SeparationStatus
	calls    []string
	err      error
}

func newFakeSeparator() *fakeSeparator {
	return &fakeSeparator{started: make(chan string, 32), statuses: map[string]model.SeparationStatus{}}
}

func (s *fakeSeparator) set(songID string, state model.SeparationState, percent uint8) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses[songID] = model.SeparationStatus{SongID: songID, State: state, Percent: percent}
}

func (s *fakeSeparator) Status(_ context.Context, songID string) (model.SeparationStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statuses[songID], nil
}

func (s *fakeSeparator) Separate(ctx context.Context, songID string) (model.SeparationStatus, error) {
	s.mu.Lock()
	s.calls = append(s.calls, songID)
	err := s.err
	if s.statuses[songID].State != model.SeparationRunning {
		s.statuses[songID] = model.SeparationStatus{SongID: songID, State: model.SeparationRunning}
	}
	s.mu.Unlock()
	s.started <- songID
	if err != nil {
		return model.SeparationStatus{}, err
	}
	return s.Status(ctx, songID)
}

type requestRig struct {
	queue     *requestQueue
	backend   *signalBackend
	catalog   *fakeCatalog
	separator *fakeSeparator
	separate  bool
}

func newRequestRig(t *testing.T) *requestRig {
	backend := &signalBackend{fakeBackend: newFakeBackend(), queued: make(chan [3]string, 64)}
	for _, id := range []string{"song2", "song3"} {
		backend.songs = append(backend.songs, model.Song{Hash: id, Title: ptr(id), Artist: ptr("Artist")})
	}
	rig := &requestRig{backend: backend, catalog: newFakeCatalog(), separator: newFakeSeparator(), separate: true}
	rig.queue = newRequestQueue(backend, rig.catalog, rig.separator, func() bool { return rig.separate })
	rig.queue.poll = time.Millisecond
	t.Cleanup(func() {
		rig.queue.close()
		rig.queue.wg.Wait()
	})
	return rig
}

func (r *requestRig) song(id string) model.Song {
	song, _ := r.backend.Song(context.Background(), id)
	return *song
}

func (r *requestRig) addLibrary(t *testing.T, id, singer string, playNext bool) {
	t.Helper()
	if _, err := r.queue.addLibrary(context.Background(), r.song(id), singer, "/api/art/"+id, playNext); err != nil {
		t.Fatal(err)
	}
}

func (r *requestRig) addImport(t *testing.T, trackID string) {
	t.Helper()
	if err := r.queue.addImport(model.StreamingTrack{SourceID: "tube", RemoteTrackID: trackID, Title: trackID}, "Alex", "", false); err != nil {
		t.Fatal(err)
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func (r *requestRig) statuses() []string {
	var out []string
	for _, request := range r.queue.list() {
		out = append(out, request.Status)
	}
	return out
}

// nothingQueued lets the workers finish, then checks the queue was left alone.
func (r *requestRig) nothingQueued(t *testing.T) {
	t.Helper()
	r.queue.wg.Wait()
	select {
	case got := <-r.backend.queued:
		t.Fatalf("queued %v", got)
	default:
	}
}

func TestRequestImportsSeparatesThenQueues(t *testing.T) {
	rig := newRequestRig(t)
	rig.addImport(t, "a/b c")
	receive(t, rig.catalog.started)
	percent := uint8(40)
	rig.queue.importProgress(model.StreamingImportEvent{SourceID: "tube", RemoteTrackID: "a/b c", State: model.StreamingImportTrackState{Kind: "downloading", Percent: &percent}})
	if got := rig.queue.list(); len(got) != 1 || got[0].Status != requestDownloading || got[0].Percent != 40 || got[0].SongID != "" {
		t.Fatalf("downloading = %+v", got)
	}
	rig.catalog.finish <- imported("song2")
	if id := receive(t, rig.separator.started); id != "song2" {
		t.Fatalf("separated %q", id)
	}
	if got := rig.queue.list(); len(got) != 1 || got[0].Status != requestSeparating || got[0].SongID != "song2" {
		t.Fatalf("separating = %+v", got)
	}
	rig.separator.set("song2", model.SeparationCompleted, 100)
	if got := receive(t, rig.backend.queued); got != [3]string{"song2", "Alex", "queue"} {
		t.Fatalf("queued %v", got)
	}
	if got := rig.queue.list(); len(got) != 0 {
		t.Fatalf("left behind %+v", got)
	}
}

func TestRequestHoldsOneSeparationAtATimeAndKeepsPlayNext(t *testing.T) {
	rig := newRequestRig(t)
	// A separation the desktop already runs is joined.
	rig.separator.set("song2", model.SeparationRunning, 10)
	rig.addLibrary(t, "song2", "Alex", true)
	receive(t, rig.separator.started)
	rig.addLibrary(t, "song3", "Bo", false)
	rig.addLibrary(t, "song3", "Cy", false)
	if got := rig.statuses(); !slices.Equal(got, []string{requestSeparating, requestWaitingSeparation}) {
		t.Fatalf("statuses = %v", got)
	}
	rig.separator.set("song2", model.SeparationCompleted, 100)
	if got := receive(t, rig.backend.queued); got != [3]string{"song2", "Alex", "next"} {
		t.Fatalf("queued %v", got)
	}
	receive(t, rig.separator.started)
	rig.separator.set("song3", model.SeparationCompleted, 100)
	if got := receive(t, rig.backend.queued); got != [3]string{"song3", "Bo", "queue"} {
		t.Fatalf("queued %v", got)
	}
	// Separated, and already queued, songs do not wait.
	rig.addLibrary(t, "song3", "Bo", false)
	receive(t, rig.backend.queued)
	rig.backend.queue = []model.QueueItem{{ID: "q", SongID: "song1"}}
	rig.addLibrary(t, "song1", "Bo", true)
	if got := receive(t, rig.backend.queued); got != [3]string{"song1", "Bo", "next"} {
		t.Fatalf("queued %v", got)
	}
}

func TestRequestImportsOneAtATimeAndIsBounded(t *testing.T) {
	rig := newRequestRig(t)
	rig.addImport(t, "first")
	receive(t, rig.catalog.started)
	rig.addImport(t, "first")
	for i := 1; i < maxRequests; i++ {
		rig.addImport(t, strings.Repeat("x", i))
	}
	if got := rig.queue.list(); len(got) != maxRequests || got[1].Status != requestWaiting {
		t.Fatalf("requests = %d %+v", len(got), got[:2])
	}
	err := rig.queue.addImport(model.StreamingTrack{SourceID: "tube", RemoteTrackID: "one more"}, "", "", false)
	if !errors.Is(err, errRequestsFull) {
		t.Fatalf("err = %v", err)
	}
	rig.catalog.mu.Lock()
	defer rig.catalog.mu.Unlock()
	if len(rig.catalog.imports) != 1 {
		t.Fatalf("imports = %v", rig.catalog.imports)
	}
}

func TestRequestDismissCancelsDownload(t *testing.T) {
	for _, late := range []bool{false, true} {
		rig := newRequestRig(t)
		rig.separate = false
		rig.catalog.ignoreCancel = late
		rig.addImport(t, "a")
		receive(t, rig.catalog.started)
		rig.queue.dismiss(rig.queue.list()[0].ID)
		if late {
			rig.catalog.finish <- imported("song2")
		} else {
			receive(t, rig.catalog.canceled)
		}
		rig.nothingQueued(t)
		if got := rig.queue.list(); len(got) != 0 {
			t.Fatalf("late=%v left %+v", late, got)
		}
	}
}

func TestRequestDismissedDuringSeparationIsNotQueued(t *testing.T) {
	rig := newRequestRig(t)
	rig.addLibrary(t, "song2", "", false)
	receive(t, rig.separator.started)
	rig.queue.dismiss(rig.queue.list()[0].ID)
	// The next separation still waits for the running one.
	rig.addLibrary(t, "song3", "", false)
	if got := rig.statuses(); !slices.Equal(got, []string{requestWaitingSeparation}) {
		t.Fatalf("statuses = %v", got)
	}
	rig.separator.set("song2", model.SeparationCompleted, 100)
	receive(t, rig.separator.started)
	rig.separator.set("song3", model.SeparationCompleted, 100)
	if got := receive(t, rig.backend.queued); got[0] != "song3" {
		t.Fatalf("queued %v", got)
	}
	rig.nothingQueued(t)
}

func TestRequestQueuesWhenSeparationFails(t *testing.T) {
	rig := newRequestRig(t)
	rig.addLibrary(t, "song2", "", false)
	receive(t, rig.separator.started)
	rig.separator.set("song2", model.SeparationFailed, 0)
	receive(t, rig.backend.queued)

	rig.separator.err = errors.New("no engine")
	rig.addLibrary(t, "song3", "", false)
	if got := receive(t, rig.backend.queued); got[0] != "song3" {
		t.Fatalf("queued %v", got)
	}
}

func TestRequestSettingOffReleasesHeldSongs(t *testing.T) {
	rig := newRequestRig(t)
	rig.addLibrary(t, "song2", "", false)
	receive(t, rig.separator.started)
	rig.addLibrary(t, "song3", "", false)
	rig.separate = false
	rig.queue.release()
	if first, second := receive(t, rig.backend.queued), receive(t, rig.backend.queued); first[0] != "song2" || second[0] != "song3" {
		t.Fatalf("queued %v %v", first, second)
	}
	rig.separator.set("song2", model.SeparationCompleted, 100)
	rig.nothingQueued(t)
	if !slices.Equal(rig.separator.calls, []string{"song2"}) {
		t.Fatalf("separations = %v", rig.separator.calls)
	}
}

func TestRequestImportConflictKeepsLibraryFile(t *testing.T) {
	rig := newRequestRig(t)
	rig.separate = false
	rig.addImport(t, "a")
	receive(t, rig.catalog.started)
	rig.catalog.finish <- model.StreamingImportProgress{JobID: "job", Status: model.StreamingImportAwaitingDecision}
	if got := receive(t, rig.backend.queued); got[0] != "song2" {
		t.Fatalf("queued %v", got)
	}
	if !slices.Equal(rig.catalog.overwrite, []bool{false}) {
		t.Fatalf("answers = %v", rig.catalog.overwrite)
	}
}

func TestRequestFailedImportExpires(t *testing.T) {
	rig := newRequestRig(t)
	now := time.Now()
	rig.queue.now = func() time.Time { return now }
	rig.addImport(t, "a")
	receive(t, rig.catalog.started)
	rig.catalog.finish <- model.StreamingImportProgress{Status: model.StreamingImportCompleted}
	rig.nothingQueued(t)
	if got := rig.statuses(); !slices.Equal(got, []string{requestFailed}) {
		t.Fatalf("statuses = %v", got)
	}
	now = now.Add(failedRequestTTL)
	if got := rig.statuses(); len(got) != 0 {
		t.Fatalf("statuses = %v", got)
	}
}

func TestRequestCloseStopsWorkers(t *testing.T) {
	rig := newRequestRig(t)
	rig.addImport(t, "a")
	receive(t, rig.catalog.started)
	rig.addLibrary(t, "song2", "", false)
	receive(t, rig.separator.started)
	rig.queue.close()
	rig.nothingQueued(t)
}

func TestRequestProgressTravelsInTicks(t *testing.T) {
	request := requestState{ID: "r", Status: requestDownloading, Percent: 1, Cover: "/api/art/x"}
	state := stateSnapshot{Requests: []requestState{request}}
	broadcaster := seededBroadcasterState(state)
	next := state
	next.Requests = []requestState{request}
	next.Requests[0].Percent = 2
	frame, isState, ok := broadcaster.step(next)
	if !ok || isState || !strings.Contains(string(frame), `"requests":[{"id":"r","percent":2}]`) {
		t.Fatalf("percent frame = %q state=%v", frame, isState)
	}
	next.Requests = []requestState{request}
	next.Requests[0].Status = requestFailed
	if _, isState, _ := broadcaster.step(next); !isState {
		t.Fatal("a status change must resend the state")
	}
	server := newPhoneServer(newFakeBackend(), testToken, nil, nil)
	defer server.close()
	if got := server.guestView(state).Requests[0].Cover; got != "/guest/api/art/x" || state.Requests[0].Cover != "/api/art/x" {
		t.Fatalf("guest cover = %q, trusted = %q", got, state.Requests[0].Cover)
	}
}

type fakeSources struct{ sources []model.StreamingSource }

func (f fakeSources) ListSources(context.Context) ([]model.StreamingSource, error) {
	return f.sources, nil
}

func (f fakeSources) Session(_ context.Context, id string) (model.StreamingSession, error) {
	return model.StreamingSession{SourceID: id}, nil
}

func testSource(id string, capabilities ...string) model.StreamingSource {
	return model.StreamingSource{SourceID: id, Name: id + " name", InstalledVersion: ptr("1"), Enabled: true, Loaded: true, State: model.SourceReady,
		Manifest: &model.SourceManifest{Capabilities: capabilities}}
}

type onlineRig struct {
	*requestRig
	server *phoneServer
	https  *httptest.Server
}

const testGuestToken = "0123456789abcdef0123456789abcdef"

func newOnlineRig(t *testing.T) *onlineRig {
	rig := &onlineRig{requestRig: newRequestRig(t)}
	rig.server = newPhoneServer(rig.backend, testToken, func() string { return "en" }, nil)
	rig.server.setToken(&rig.server.guest, testGuestToken)
	signedOut := testSource("locked", "search", "import")
	signedOut.Manifest.RequiresAuthentication = []string{"search"}
	disabled := testSource("off", "search", "import")
	disabled.Enabled = false
	rig.server.requests, rig.server.catalog = rig.queue, rig.catalog
	rig.server.sources = fakeSources{[]model.StreamingSource{testSource("tube", "search", "import", "playlists", "playlist_tracks"), testSource("stream", "search", "preview"), signedOut, disabled}}
	rig.catalog.tracks["a/b c"] = model.StreamingTrack{SourceID: "tube", RemoteTrackID: "a/b c", Title: "Remote", Artist: "Singer", CoverURL: ptr("openkara-artwork://" + strings.Repeat("ab", 32))}
	rig.server.youTube = func() bool { return true }
	server := httptest.NewTLSServer(rig.server)
	t.Cleanup(func() {
		server.Close()
		rig.server.close()
	})
	rig.https = server
	return rig
}

// phone pairs one phone and returns a caller for its pairing root. A body
// makes the call a POST.
func (r *onlineRig) phone(t *testing.T, guest bool) func(path, body string) (int, string) {
	t.Helper()
	root, token := r.https.URL+"/", testToken
	if guest {
		root, token = r.https.URL+guestPath, testGuestToken
	}
	client := r.https.Client()
	paired, err := postJSON(client, root+"api/pair", nil, `{"token":"`+token+`"}`, true)
	if err != nil {
		t.Fatal(err)
	}
	paired.Body.Close()
	cookies := paired.Cookies()
	return func(path, body string) (int, string) {
		t.Helper()
		var response *http.Response
		var err error
		if body == "" {
			request, _ := http.NewRequest(http.MethodGet, root+path, nil)
			request.Header.Set("Cookie", cookieHeader(cookies))
			response, err = client.Do(request)
		} else {
			response, err = postJSON(client, root+path, cookies, body, true)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(data)
	}
}

const onlineRequest = `{"sourceId":"tube","trackId":"a/b c","singer":"Alex"}`

func TestGuestsUseOnlyTheSourcesTheHostOpened(t *testing.T) {
	rig := newOnlineRig(t)
	rig.separate = false
	trusted, guest := rig.phone(t, false), rig.phone(t, true)
	calls := []struct{ source, path, body string }{
		{"library", "api/search?q=song", ""},
		{"library", "api/request", `{"songId":"song1"}`},
		{"tube", "api/sources/search?source=tube&q=hi", ""},
		{"tube", "api/sources/playlists?source=tube", ""},
		{"tube", "api/sources/playlist?source=tube&id=charts", ""},
		{"tube", "api/request", onlineRequest},
		{"youtube", "api/youtube?url=https://youtu.be/video1", ""},
		{"youtube", "api/request", `{"sourceId":"youtube","trackId":"video1"}`},
	}
	for _, opened := range []string{"library", "tube", "youtube", ""} {
		rig.server.limiter = newRateLimiter()
		rig.server.setGuestPolicy(guestPolicy{sources: []string{opened}})
		for _, c := range calls {
			want := http.StatusForbidden
			if c.source == opened {
				want = http.StatusOK
			}
			if status, body := guest(c.path, c.body); status != want {
				t.Errorf("open %q: %s %s = %d %s", opened, c.path, c.body, status, body)
			}
			if status, body := trusted(c.path, c.body); status != http.StatusOK {
				t.Errorf("trusted %s = %d %s", c.path, status, body)
			}
		}
	}

	rig.server.setGuestPolicy(guestPolicy{sources: []string{"tube", "youtube"}})
	if _, body := guest("api/sources", ""); body != `{"library":false,"youtube":true,"sources":[{"id":"tube","name":"tube name"}]}`+"\n" {
		t.Fatalf("guest sources = %s", body)
	}
	for _, body := range []string{`{"sourceId":"tube","trackId":"a/b c","playNext":true}`, `{"sourceId":"youtube","trackId":"video1","playNext":true}`} {
		if status, _ := guest("api/request", body); status != http.StatusForbidden {
			t.Errorf("play next without full control = %d", status)
		}
	}

	// The host closes the source while the catalog is still answering.
	for _, request := range rig.queue.list() {
		rig.queue.dismiss(request.ID)
	}
	rig.catalog.onTrack = func() { rig.server.setGuestPolicy(guestPolicy{}) }
	if status, body := guest("api/request", onlineRequest); status != http.StatusForbidden || len(rig.queue.list()) != 0 {
		t.Fatalf("closed source = %d %s", status, body)
	}
}

func TestGuestsDoNotSeeTheHostsPlaylists(t *testing.T) {
	rig := newOnlineRig(t)
	rig.server.setGuestPolicy(guestPolicy{sources: []string{"tube"}})
	guest, trusted := rig.phone(t, true), rig.phone(t, false)
	const path = "api/sources/playlists?source=tube"
	if _, body := guest(path, ""); body != `{"playlists":[{"id":"charts","name":"Top","section":"charts"}]}`+"\n" {
		t.Fatalf("guest = %s", body)
	}
	if _, body := trusted(path, ""); strings.Count(body, `"id"`) != 3 {
		t.Fatalf("trusted = %s", body)
	}
	for _, tc := range []struct {
		id        string
		guestWant int
	}{
		{"mine", http.StatusForbidden},
		{"unknown", http.StatusForbidden},
		{"charts", http.StatusOK},
	} {
		detailPath := "api/sources/playlist?source=tube&id=" + tc.id
		if status, body := guest(detailPath, ""); status != tc.guestWant {
			t.Errorf("guest %s = %d %s, want %d", detailPath, status, body, tc.guestWant)
		}
		if status, body := trusted(detailPath, ""); status != http.StatusOK {
			t.Errorf("trusted %s = %d %s, want %d", detailPath, status, body, http.StatusOK)
		}
	}
}

func TestYouTubeLinks(t *testing.T) {
	rig := newOnlineRig(t)
	phone := rig.phone(t, false)
	for link, want := range map[string]int{
		"https://youtu.be/video1":                     http.StatusOK,
		"https://www.youtube.com/watch?v=video1%26x":  http.StatusBadRequest,
		"https://www.youtube.com/playlist?list=PL123": http.StatusBadRequest,
		"https://example.com/watch?v=video1":          http.StatusBadRequest,
		"https://youtu.be/gone":                       http.StatusConflict,
	} {
		if status, body := phone("api/youtube?url="+url.QueryEscape(link), ""); status != want {
			t.Errorf("%s = %d %s", link, status, body)
		}
	}
	for range 2 {
		if status, body := phone("api/request", `{"sourceId":"youtube","trackId":"video1","singer":"Alex"}`); status != http.StatusOK || !strings.Contains(body, `"preparing":false`) {
			t.Fatalf("request = %d %s", status, body)
		}
	}
	rig.backend.mu.Lock()
	queue := rig.backend.queue
	rig.backend.mu.Unlock()
	if len(queue) != 1 || queue[0].SongID != "yt:video1" || *queue[0].Title != "Video One" || len(rig.catalog.imports) != 0 {
		t.Fatalf("queue = %+v", queue)
	}
	rig.server.youTube = func() bool { return false }
	if status, _ := phone("api/youtube?url=https://youtu.be/video1", ""); status != http.StatusNotFound {
		t.Fatalf("turned off = %d", status)
	}
}

func TestOnlineSourcesAndSearch(t *testing.T) {
	rig := newOnlineRig(t)
	phone := rig.phone(t, false)
	_, body := phone("api/sources", "")
	if want := `{"library":true,"youtube":true,"sources":[{"id":"tube","name":"tube name"},{"id":"stream","name":"stream name"}]}` + "\n"; body != want {
		t.Fatalf("sources = %s", body)
	}
	_, body = phone("api/sources/search?source=tube&q=hi", "")
	want := `{"tracks":[{"id":"a/b c","title":"Remote","artist":"Singer","album":"","durationMs":0,"cover":"/api/sources/art/` + strings.Repeat("ab", 32) + `","available":true}],"nextCursor":"page 2"}` + "\n"
	if body != want {
		t.Fatalf("search = %s", body)
	}
	for path, want := range map[string]int{
		"api/sources/search?source=tube&q=":                       http.StatusBadRequest,
		"api/sources/search?source=tube&q=hi&cursor=%00":          http.StatusBadRequest,
		"api/sources/search?source=locked&q=hi":                   http.StatusNotFound,
		"api/sources/search?source=off&q=hi":                      http.StatusNotFound,
		"api/sources/art/http:%2F%2Fexample.com":                  http.StatusNotFound,
		"api/sources/art/" + strings.Repeat("ab", 32):             http.StatusNotFound, // not an image
		"api/sources/search?source=tube&q=hi&cursor=next%2Fpage=": http.StatusOK,
	} {
		rig.catalog.art = []byte("<html>")
		if status, body := phone(path, ""); status != want {
			t.Errorf("%s = %d %s", path, status, body)
		}
	}
	for _, payload := range []string{
		`{"sourceId":"tube","trackId":"a","songId":"song1"}`,
		`{"sourceId":"tube"}`,
		`{"sourceId":"tube","trackId":"a\nb"}`,
		`{"sourceId":"tube","trackId":"a/b c","title":"Spoofed"}`,
	} {
		if status, _ := phone("api/request", payload); status != http.StatusBadRequest {
			t.Errorf("%s = %d", payload, status)
		}
	}
	rig.catalog.tracks["no"] = model.StreamingTrack{SourceID: "tube", RemoteTrackID: "no", Refusal: &model.ImportRefusal{Reason: model.ImportRefusalTrialClip}}
	status, body := phone("api/request", `{"sourceId":"tube","trackId":"no"}`)
	if status != http.StatusConflict || !strings.Contains(body, `"unavailable"`) || len(rig.queue.list()) != 0 {
		t.Fatalf("refused = %d %s", status, body)
	}
}

func TestOnlineStreamingSourceIsNeverImported(t *testing.T) {
	rig := newOnlineRig(t)
	phone := rig.phone(t, false)
	rig.catalog.tracks["k1"] = model.StreamingTrack{SourceID: "stream", RemoteTrackID: "k1", Title: "Stream", Artist: "Singer"}
	for range 2 {
		if status, body := phone("api/request", `{"sourceId":"stream","trackId":"k1","singer":"Alex"}`); status != http.StatusOK {
			t.Fatalf("request = %d %s", status, body)
		}
	}
	queue := rig.backend.queue
	if len(queue) != 1 || queue[0].SongID != "stream:stream:k1" || *queue[0].Singer != "Alex" || *queue[0].Source != "stream name" {
		t.Fatalf("queue = %+v", queue)
	}
	if len(rig.catalog.imports) != 0 || len(rig.separator.calls) != 0 || len(rig.queue.list()) != 0 {
		t.Fatal("a streaming-only track was imported or separated")
	}
}

func TestOnlineTrackInLibraryIsALibraryRequest(t *testing.T) {
	rig := newOnlineRig(t)
	rig.catalog.tracks["have"] = model.StreamingTrack{SourceID: "tube", RemoteTrackID: "have", LibrarySongID: ptr("song2")}
	phone := rig.phone(t, false)
	if status, body := phone("api/request", `{"sourceId":"tube","trackId":"have","playNext":true}`); status != http.StatusOK {
		t.Fatalf("request = %d %s", status, body)
	}
	receive(t, rig.separator.started)
	if _, body := phone("api/request", `{"songId":"song2"}`); body != `{"ok":true,"preparing":true}`+"\n" {
		t.Fatalf("held request = %s", body)
	}
	_, body := phone("api/state", "")
	var state stateSnapshot
	if err := json.Unmarshal([]byte(body), &state); err != nil || len(state.Requests) != 1 || state.Requests[0].SongID != "song2" || state.Requests[0].SourceID != "" {
		t.Fatalf("state requests = %+v %v", state.Requests, err)
	}
}

func TestPhonesShowTheCoverOfAPlayingOnlineSong(t *testing.T) {
	rig := newOnlineRig(t)
	rig.catalog.art = []byte("\x89PNG\r\n\x1a\n")
	rig.backend.playback.SongID = ptr(model.StreamingQueueID("tube", "a/b c"))
	rig.backend.playback.ArtworkURL = rig.catalog.tracks["a/b c"].CoverURL
	for name, guest := range map[string]bool{"trusted": false, "guest": true} {
		call := rig.phone(t, guest)
		_, body := call("api/state", "")
		var state stateSnapshot
		if err := json.Unmarshal([]byte(body), &state); err != nil {
			t.Fatal(err)
		}
		root := "/"
		if guest {
			root = guestPath
		}
		path, ok := strings.CutPrefix(state.Now.Cover, root)
		if !ok {
			t.Fatalf("%s: cover %q is not below %s", name, state.Now.Cover, root)
		}
		if status, art := call(path, ""); status != http.StatusOK || art != string(rig.catalog.art) {
			t.Fatalf("%s: cover = %d %q", name, status, art)
		}
	}
}
