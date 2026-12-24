package phone

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/net/websocket"
)

type lyricsCacheBackend struct {
	*fakeBackend
	version     uint64
	err         error
	lyricsCalls int
}

func (b *lyricsCacheBackend) LyricsVersion() (uint64, bool) { return b.version, true }

func (b *lyricsCacheBackend) Lyrics(ctx context.Context, songID string) (model.LyricsDocument, error) {
	b.lyricsCalls++
	if b.err != nil {
		return model.LyricsDocument{}, b.err
	}
	return b.fakeBackend.Lyrics(ctx, songID)
}

func TestDerivedLyricsCacheDoesNotCacheFailedLookup(t *testing.T) {
	backend := &lyricsCacheBackend{fakeBackend: newFakeBackend(), err: errors.New("offline")}
	cache := &derivedLyricsCache{}
	if got := cache.get(context.Background(), backend, "song1"); got != nil {
		t.Fatalf("failed lookup cached as %+v", got)
	}
	backend.err = nil
	got := cache.get(context.Background(), backend, "song1")
	if got == nil || len(got.Lines) != 1 || got.Lines[0].Text != "first" {
		t.Fatalf("lookup after transient failure = %+v", got)
	}
	if backend.lyricsCalls != 2 {
		t.Fatalf("lyrics calls = %d, want 2", backend.lyricsCalls)
	}
}

func TestDerivedLyricsCacheEntryExpires(t *testing.T) {
	backend := &lyricsCacheBackend{fakeBackend: newFakeBackend()}
	cache := &derivedLyricsCache{}
	if got := cache.get(context.Background(), backend, "song1"); got == nil {
		t.Fatal("initial lyrics lookup failed")
	}
	_ = cache.get(context.Background(), backend, "song1")
	if backend.lyricsCalls != 1 {
		t.Fatalf("fresh cache was not reused, calls = %d", backend.lyricsCalls)
	}
	cache.mu.Lock()
	cache.expiresAt = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	_ = cache.get(context.Background(), backend, "song1")
	if backend.lyricsCalls != 2 {
		t.Fatalf("expired cache was not refreshed, calls = %d", backend.lyricsCalls)
	}
}

func TestRegisterSSEClientRejectsSessionInvalidatedDuringSnapshotBuild(t *testing.T) {
	server := newPhoneServer(newFakeBackend(), testToken, nil, nil)
	server.mu.Lock()
	server.trusted.sessions["stale-session"] = struct{}{}
	server.mu.Unlock()
	server.setToken(&server.trusted, "renewed-token")
	if client, ok := server.registerSSEClient(&server.trusted, stateSnapshot{}, "stale-session"); ok {
		client.close()
		t.Fatal("stale session was registered for SSE")
	}
}

const testToken = "0123456789abcdef0123456789abcdef"

type fakeBackend struct {
	mu        sync.Mutex
	songs     []model.Song
	queue     []model.QueueItem
	playback  model.PlaybackSnapshot
	rotation  model.RotationState
	mic       model.MicrophoneState
	calls     []string
	requests  [][3]string
	pcmRates  []uint32
	micOff    bool
	micName   string
	pcm       [][]float32
	lyricsDoc model.LyricsDocument
	nextErr   error
	toggleErr error
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		songs: []model.Song{{Hash: "song1", Title: ptr("Song One"), Artist: ptr("Artist"), DurationMS: 180000, HasCoverArt: true}},
		playback: model.PlaybackSnapshot{SongID: ptr("song1"), Title: ptr("Song One"), Artist: ptr("Artist"), IsPlaying: true,
			PositionMS: 1000, DurationMS: ptr(uint64(180000)), Volume: 0.8, HasStems: true,
			StemVolumes: model.StemLevels{Vocals: 0.7, Drums: 0.6, Bass: 0.6, Other: 0.6}, PitchSemitones: 1, TempoRate: 1.1},
		mic:       model.MicrophoneState{Enabled: true, Running: true, Gain: 1, Reverb: 0.3, PopFilter: true},
		lyricsDoc: model.LyricsDocument{SongID: "song1", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{{TimeMS: 0, Text: "first"}}},
	}
}

func ptr[T any](value T) *T { return &value }

func (f *fakeBackend) record(call string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}

func (f *fakeBackend) SearchLibrary(context.Context, string) ([]model.Song, error) {
	return f.songs, nil
}
func (f *fakeBackend) Song(_ context.Context, id string) (*model.Song, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, song := range f.songs {
		if song.Hash == id {
			return &song, nil
		}
	}
	return nil, nil
}
func (f *fakeBackend) CoverArt(context.Context, string) ([]byte, error) {
	return []byte{0xff, 0xd8, 0xff, 0xd9}, nil
}
func (f *fakeBackend) PlayerSnapshot(context.Context) (model.PlaybackSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.playback, nil
}
func (f *fakeBackend) QueueSnapshot(context.Context) ([]model.QueueItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.QueueItem(nil), f.queue...), nil
}
func (f *fakeBackend) Rotation(context.Context) (model.RotationState, error) { return f.rotation, nil }
func (f *fakeBackend) RequestSong(_ context.Context, songID, singer string, playNext bool) error {
	f.mu.Lock()
	f.requests = append(f.requests, [3]string{songID, singer, map[bool]string{true: "next", false: "queue"}[playNext]})
	f.queue = append(f.queue, model.QueueItem{ID: "q1", SongID: songID, Singer: ptr(singer)})
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) RequestEntry(_ context.Context, item model.QueueItem, singer string, playNext bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	item.ID, item.Singer = fmt.Sprintf("q%d", len(f.queue)+1), &singer
	if playNext {
		f.queue = append([]model.QueueItem{item}, f.queue...)
	} else {
		f.queue = append(f.queue, item)
	}
	return nil
}
func (f *fakeBackend) PlayQueueEntry(context.Context, string) error {
	f.record("playEntry")
	return nil
}
func (f *fakeBackend) RemoveQueueEntry(context.Context, string) error {
	f.record("removeEntry")
	return nil
}
func (f *fakeBackend) MoveQueueEntry(context.Context, string, int) error {
	f.record("moveEntry")
	return nil
}
func (f *fakeBackend) TogglePlayback(context.Context) error {
	f.record("toggle")
	return f.toggleErr
}
func (f *fakeBackend) Next(context.Context) error         { f.record("next"); return f.nextErr }
func (f *fakeBackend) Seek(context.Context, uint64) error { f.record("seek"); return nil }
func (f *fakeBackend) SetVolume(context.Context, float32) error {
	f.record("volume")
	return nil
}
func (f *fakeBackend) SetPitch(context.Context, int8) error { f.record("pitch"); return nil }
func (f *fakeBackend) SetTempo(context.Context, float32) error {
	f.record("tempo")
	return nil
}
func (f *fakeBackend) SetStemLevels(context.Context, model.StemLevels) error {
	f.record("stems")
	return nil
}
func (f *fakeBackend) SetPreviewStemLevel(_ context.Context, stemID string, level float32) error {
	f.record(fmt.Sprintf("preview stem %s %.2f", stemID, level))
	return nil
}
func (f *fakeBackend) Lyrics(context.Context, string) (model.LyricsDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	doc := f.lyricsDoc
	doc.Lines = append([]model.LyricLine(nil), f.lyricsDoc.Lines...)
	return doc, nil
}
func (f *fakeBackend) AdjustLyricsOffset(_ context.Context, _ string, deltaMS int64, reset bool) error {
	f.mu.Lock()
	f.calls = append(f.calls, "lyricsOffset")
	if reset {
		f.lyricsDoc.OffsetMS = 0
	} else {
		f.lyricsDoc.OffsetMS += deltaMS
	}
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) MicrophoneState(context.Context) model.MicrophoneState { return f.mic }
func (f *fakeBackend) MicrophoneLevel(context.Context) float32               { return 0.5 }
func (f *fakeBackend) SetMicrophoneLevels(context.Context, float32, float32) error {
	f.record("micLevels")
	return nil
}
func (f *fakeBackend) SetMicrophonePopFilter(context.Context, bool) error {
	f.record("micPop")
	return nil
}
func (f *fakeBackend) OpenMicrophone(_, name string, rate uint32) (microphoneVoice, error) {
	f.record("micOpen")
	f.mu.Lock()
	f.micName = name
	f.mu.Unlock()
	return fakeVoice{backend: f, rate: rate}, nil
}

type fakeVoice struct {
	backend *fakeBackend
	rate    uint32
}

func (v fakeVoice) Feed(samples []float32) bool {
	v.backend.mu.Lock()
	defer v.backend.mu.Unlock()
	v.backend.pcmRates = append(v.backend.pcmRates, v.rate)
	v.backend.pcm = append(v.backend.pcm, append([]float32(nil), samples...))
	return !v.backend.micOff
}

func (v fakeVoice) Close() { v.backend.record("micClose") }

func TestPhoneWebFollowsBrowserLanguage(t *testing.T) {
	js, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	html, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "navigator.languages") || strings.Contains(string(js), "openkara.phone.lang") || strings.Contains(string(html), `id="language"`) {
		t.Fatal("the phone page must follow the browser language and offer no language picker")
	}
}

func TestPhoneWebFitsInsideBrowserBars(t *testing.T) {
	read := func(name string) string {
		data, err := webFiles.ReadFile("web/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	css, html, js := read("app.css"), read("index.html"), read("app.js")
	for _, want := range []string{"#161618", "#1d1d20", "#2f2f34", "#e6e6eb", "#a0a0a7", "#3397ff", "#f5f5f7", "#18181b", "prefers-reduced-motion"} {
		if !strings.Contains(css, want) {
			t.Errorf("stylesheet is missing %s", want)
		}
	}
	if !strings.Contains(css, "height: 100vh;\n  height: 100dvh;") {
		t.Error("the app shell must declare 100vh before 100dvh")
	}
	if strings.Contains(css, "position: fixed;\n  bottom") || strings.Contains(html, `class="tabs"`) {
		t.Error("navigation must sit at the top, not in a bottom tab bar")
	}
	if strings.Contains(html, "placeholder") {
		t.Error("inputs use visible labels, not placeholders")
	}
	media := strings.Index(css, "@media (hover: hover) and (pointer: fine)")
	if hover := strings.Index(css, ":hover"); media < 0 || hover < media {
		t.Error("hover styles must sit inside the hover media query")
	}
	for _, file := range []string{css, html, js} {
		for _, r := range file {
			if r >= 0x2190 && r <= 0x2BFF || r >= 0x1F000 {
				t.Errorf("web files must use SVG icons, found %q", r)
			}
		}
	}
}

func TestPhoneWebPanelLandmarksAndMicLiveRegions(t *testing.T) {
	read := func(name string) string {
		data, err := webFiles.ReadFile("web/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	css, html, js := read("app.css"), read("index.html"), read("app.js")

	if !strings.Contains(css, ".sr-only {") {
		t.Error("stylesheet must define reusable .sr-only utility")
	}
	if !strings.Contains(css, ".song-row .meta h2 {") {
		t.Error("stylesheet must style .song-row .meta h2 after demoting #now-title")
	}

	panels := []struct {
		section string
		heading string
	}{
		{
			section: `<section id="panel-now" class="panel" aria-labelledby="panel-now-heading">`,
			heading: `<h1 id="panel-now-heading" class="sr-only" data-i18n="phone.lyrics">Lyrics</h1>`,
		},
		{
			section: `<section id="panel-browse" class="panel" aria-labelledby="panel-browse-heading" hidden>`,
			heading: `<h1 id="panel-browse-heading" class="sr-only" data-i18n="phone.tab.browse">Songs</h1>`,
		},
		{
			section: `<section id="panel-queue" class="panel" aria-labelledby="panel-queue-heading" hidden>`,
			heading: `<h1 id="panel-queue-heading" class="sr-only" data-i18n="phone.tab.queue">Queue</h1>`,
		},
		{
			section: `<section id="panel-mic" class="panel mic-panel mic-only" aria-labelledby="panel-mic-heading" hidden>`,
			heading: `<h1 id="panel-mic-heading" class="sr-only" data-i18n="phone.tab.mic">Mic</h1>`,
		},
	}
	for _, panel := range panels {
		if !strings.Contains(html, panel.section+"\n        "+panel.heading) {
			t.Errorf("panel landmark missing expected section/h1 pair: %s", panel.section)
		}
	}
	if !strings.Contains(html, `<h2 id="now-title"></h2>`) || strings.Contains(html, `<h1 id="now-title">`) {
		t.Error("#now-title must be an h2 heading")
	}
	if !strings.Contains(html, `<p id="mic-status" role="status" aria-atomic="true"></p>`) {
		t.Error("#mic-status must declare role=status and aria-atomic=true")
	}
	if !strings.Contains(html, `<div id="mic-alert" class="sr-only" role="alert" aria-atomic="true"></div>`) {
		t.Error("#panel-mic must include static visually hidden #mic-alert with role=alert and aria-atomic=true")
	}
	if !strings.Contains(js, `micAlert: $("mic-alert")`) || !strings.Contains(js, `setLiveText(els.micStatus, status)`) || !strings.Contains(js, `setLiveText(els.micAlert, micFailed ? status : "")`) {
		t.Error("renderMic must guard live-region writes for #mic-status and #mic-alert")
	}
}

func testServer(t *testing.T) (*httptest.Server, *fakeBackend) {
	t.Helper()
	backend := newFakeBackend()
	server := httptest.NewTLSServer(newPhoneServer(backend, testToken, func() string { return "en" }, nil))
	t.Cleanup(server.Close)
	return server, backend
}

func pairClient(t *testing.T, server *httptest.Server, token string) (*http.Client, []*http.Cookie, error) {
	t.Helper()
	body := strings.NewReader(`{"token":` + strconvQuote(token) + `}`)
	response, err := server.Client().Post(server.URL+"/api/pair", "application/json", body)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	return server.Client(), response.Cookies(), nil
}

func strconvQuote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func cookieHeader(cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

func postJSON(client *http.Client, rawURL string, cookies []*http.Cookie, payload string, control bool) (*http.Response, error) {
	request, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Cookie", cookieHeader(cookies))
	if control {
		request.Header.Set(controlHeader, controlHeaderIn)
	}
	return client.Do(request)
}

func TestPairingRejectsWrongToken(t *testing.T) {
	server, _ := testServer(t)
	_, _, err := pairClient(t, server, "wrong")
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/pair", strings.NewReader(`{"token":"wrong"}`))
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", response.StatusCode)
	}

	_, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(cookies) != 1 || cookies[0].Name != sessionCookie || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("unexpected session cookies: %#v", cookies)
	}
	response, err = postJSON(server.Client(), server.URL+"/api/player", cookies, `{"action":"toggle"}`, false)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mutation without control header status = %d", response.StatusCode)
	}
}

func TestPlayerReportsEmptyQueueAndNoTrackAsCodes(t *testing.T) {
	server, backend := testServer(t)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	backend.nextErr = fmt.Errorf("skip: %w", audio.ErrQueueEmpty)
	backend.toggleErr = audio.ErrNoTrack
	for action, code := range map[string]string{"next": "queueEmpty", "toggle": "noTrack"} {
		response, err := postJSON(client, server.URL+"/api/player", cookies, `{"action":"`+action+`"}`, true)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]string
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if response.StatusCode != http.StatusConflict || body["error"] != code || body["message"] != "" {
			t.Errorf("%s = %d %v, want 409 %q without a raw message", action, response.StatusCode, body, code)
		}
	}
}

func TestAPIActionsReachBackend(t *testing.T) {
	server, backend := testServer(t)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		path    string
		payload string
		call    string
	}{
		{"/api/request", `{"songId":"song1","singer":"Alex","playNext":true}`, ""},
		{"/api/queue", `{"action":"play","id":"q1"}`, "playEntry"},
		{"/api/queue", `{"action":"remove","id":"q1"}`, "removeEntry"},
		{"/api/queue", `{"action":"move","id":"q1","delta":-1}`, "moveEntry"},
		{"/api/player", `{"action":"toggle"}`, "toggle"},
		{"/api/player", `{"action":"next"}`, "next"},
		{"/api/player", `{"action":"seek","ms":1000}`, "seek"},
		{"/api/player", `{"action":"volume","level":0.5}`, "volume"},
		{"/api/player", `{"action":"pitch","semitones":2}`, "pitch"},
		{"/api/player", `{"action":"tempo","rate":1.2}`, "tempo"},
		{"/api/player", `{"action":"stems","vocals":0.4,"accompaniment":0.8}`, "stems"},
		{"/api/lyrics/offset", `{"songId":"song1","deltaMs":500}`, "lyricsOffset"},
		{"/api/mic/control", `{"gain":1.2,"reverb":0.2}`, "micLevels"},
		{"/api/mic/control", `{"popFilter":false}`, "micPop"},
	}
	for _, test := range tests {
		response, err := postJSON(client, server.URL+test.path, cookies, test.payload, true)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s %s status = %d", test.path, test.payload, response.StatusCode)
		}
		if test.call != "" {
			backend.mu.Lock()
			found := false
			for _, call := range backend.calls {
				found = found || call == test.call
			}
			backend.mu.Unlock()
			if !found {
				t.Fatalf("%s did not reach backend call %s", test.path, test.call)
			}
		}
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.requests) != 1 || backend.requests[0] != [3]string{"song1", "Alex", "next"} {
		t.Fatalf("requests = %#v", backend.requests)
	}
}

func TestSearchAndStateEndpoints(t *testing.T) {
	server, _ := testServer(t)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/api/search?q=song", nil)
	request.Header.Set("Cookie", cookieHeader(cookies))
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var search struct {
		Results []struct {
			ID    string `json:"id"`
			Cover string `json:"cover"`
		} `json:"results"`
	}
	if err := json.NewDecoder(response.Body).Decode(&search); err != nil {
		t.Fatal(err)
	}
	if len(search.Results) != 1 || search.Results[0].ID != "song1" || search.Results[0].Cover == "" {
		t.Fatalf("search results = %#v", search.Results)
	}

	request, _ = http.NewRequest(http.MethodGet, server.URL+"/api/state", nil)
	request.Header.Set("Cookie", cookieHeader(cookies))
	response2, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response2.Body.Close()
	var state stateSnapshot
	if err := json.NewDecoder(response2.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	if state.Now == nil || state.Now.SongID != "song1" || state.Microphone.Level != 0.5 || state.Lyrics == nil {
		t.Fatalf("state = %#v", state)
	}
}

func TestSSEStateUpdates(t *testing.T) {
	server, backend := testServer(t)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/events", nil)
	request.Header.Set("Cookie", cookieHeader(cookies))
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("events status = %d", response.StatusCode)
	}
	reader := bufio.NewReader(response.Body)
	first := readSSEData(t, reader)
	if !strings.Contains(first, `"songId":"song1"`) {
		t.Fatalf("first event = %s", first)
	}
	backend.mu.Lock()
	backend.queue = append(backend.queue, model.QueueItem{ID: "q1", SongID: "song1", Title: ptr("Song One")})
	backend.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		event := readSSEData(t, reader)
		if strings.Contains(event, `"id":"q1"`) {
			return
		}
	}
	t.Fatal("queue update did not arrive over SSE")
}

func readSSEData(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		}
	}
}

func TestPCMFraming(t *testing.T) {
	decoded := decodePCM16LE([]byte{0x00, 0x80, 0x00, 0x00, 0xff, 0x7f})
	if len(decoded) != 3 || decoded[0] != -1 || decoded[1] != 0 || math.Abs(float64(decoded[2]-1)) > 0.0001 {
		t.Fatalf("decoded PCM = %#v", decoded)
	}
	encoded := encodePCM16LE([]float32{0, 0.5, -0.5})
	roundTrip := decodePCM16LE(encoded)
	if len(roundTrip) != 3 || roundTrip[0] != 0 || roundTrip[1] < 0.499 || roundTrip[1] > 0.501 || roundTrip[2] < -0.501 || roundTrip[2] > -0.499 {
		t.Fatalf("round trip PCM = %#v", roundTrip)
	}
}

func TestMicrophoneWebSocketPCM(t *testing.T) {
	server, backend := testServer(t)
	_, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/mic"
	config, err := websocket.NewConfig(wsURL, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	config.Header.Set("Cookie", cookieHeader(cookies))
	config.TlsConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
	conn, err := config.DialContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := websocket.Message.Send(conn, `{"type":"hello","version":1,"sampleRate":48000,"name":" Alex "}`); err != nil {
		t.Fatal(err)
	}
	var ready string
	if err := websocket.Message.Receive(conn, &ready); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ready, `"ready"`) {
		t.Fatalf("websocket greeting = %s", ready)
	}
	payload := encodePCM16LE([]float32{0, 0.5, -0.5})
	if err := websocket.Message.Send(conn, payload); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		backend.mu.Lock()
		frames := len(backend.pcm)
		backend.mu.Unlock()
		if frames > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.micName != "Alex" {
		t.Fatalf("microphone name = %q", backend.micName)
	}
	if len(backend.pcmRates) != 1 || backend.pcmRates[0] != 48000 || len(backend.pcm) != 1 || len(backend.pcm[0]) != 3 {
		t.Fatalf("pcm frames rates=%v frames=%v", backend.pcmRates, backend.pcm)
	}
}

func TestInvalidIDsRejected(t *testing.T) {
	server, _ := testServer(t)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	response, err := postJSON(client, server.URL+"/api/request", cookies, `{"songId":"../secret","playNext":false}`, true)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid song id status = %d", response.StatusCode)
	}
	if validID("../secret", maxSongIDBytes) {
		t.Fatal("path-like id accepted")
	}
}

func TestPhoneI18nKeysExist(t *testing.T) {
	translator := i18n.Must("en")
	for _, key := range phoneI18nKeys {
		if translator.T(key) == key {
			t.Errorf("missing English phone key %s", key)
		}
	}
	server, _ := testServer(t)
	var body struct{ Strings map[string]string }
	phoneGet(t, server.Client(), server.URL+"/api/i18n?lang=ru", &body)
	for _, suffix := range []string{"one", "few", "many", "other"} {
		if !strings.Contains(body.Strings["phone.connect.tooManyTries_"+suffix], "{{count}}") {
			t.Errorf("phone strings lack the Russian %s plural", suffix)
		}
	}
}

func TestPhoneStemLevelsControlPreviewStems(t *testing.T) {
	server, backend := testServer(t)
	backend.playback.HasStems = false
	backend.playback.PreviewStems = []model.PreviewStemChannel{
		{ID: "ins", Role: model.PreviewStemRoleAccompaniment, Volume: 1},
		{ID: "lead", Role: model.PreviewStemRoleLeadVocal, Volume: 0.8},
		{ID: "backing", Role: model.PreviewStemRoleBackingVocal, Volume: 0.4},
	}
	now := buildStateWithCache(context.Background(), backend, "en", false, &derivedLyricsCache{}).Now
	if !now.Stems || now.Vocals != 0.8 || now.Accompaniment != 1 {
		t.Fatalf("preview stem state = %+v", now)
	}
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	response, err := postJSON(client, server.URL+"/api/player", cookies, `{"action":"stems","vocals":0.4,"accompaniment":1}`, true)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	want := []string{"preview stem ins 1.00", "preview stem lead 0.40", "preview stem backing 0.20"}
	if !slices.Equal(backend.calls, want) {
		t.Fatalf("calls = %v, want %v", backend.calls, want)
	}
}

func TestAccompanimentValueUsesStemMode(t *testing.T) {
	levels := model.StemLevels{Accompaniment: 0.4, Drums: 0.8, Bass: 0.5, Other: 0.6}
	if got := accompanimentValue(levels, model.StemModeTwo); got != 0.4 {
		t.Fatalf("two-stem accompaniment = %v", got)
	}
	if got := accompanimentValue(levels, model.StemModeFour); got != 0.8 {
		t.Fatalf("four-stem accompaniment = %v", got)
	}
	setAccompanimentValue(&levels, model.StemModeFour, 0.4)
	if levels.Drums != 0.4 || levels.Bass != 0.25 || levels.Other != 0.3 {
		t.Fatalf("scaled four-stem levels = %#v", levels)
	}
}

type browseLibraryStub struct {
	searched bool
}

func (l *browseLibraryStub) ListSongs(context.Context) ([]model.Song, error) {
	title := "Browse Me"
	return []model.Song{{Hash: "browse", Title: &title}}, nil
}
func (l *browseLibraryStub) SearchLibrary(context.Context, string) ([]model.Song, error) {
	l.searched = true
	return nil, nil
}
func (l *browseLibraryStub) GetSong(context.Context, string) (*model.Song, error) {
	return nil, nil
}
func (l *browseLibraryStub) CoverArt(context.Context, string, model.CoverArtSize) ([]byte, error) {
	return nil, nil
}
func (l *browseLibraryStub) RotationState(context.Context) (model.RotationState, error) {
	return model.RotationState{}, nil
}

func TestEmptyLibrarySearchBrowsesSongs(t *testing.T) {
	library := &browseLibraryStub{}
	backend := NewBackend(library, nil, nil, nil, nil)
	songs, err := backend.SearchLibrary(context.Background(), " ")
	if err != nil {
		t.Fatal(err)
	}
	if library.searched || len(songs) != 1 || songs[0].Hash != "browse" {
		t.Fatalf("empty search used text search or returned %#v", songs)
	}
}

func TestSearchEndpointUsesRankedLibrarySearch(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if _, err := svc.AddLocalLibrary(ctx, filepath.Join(t.TempDir(), "Library")); err != nil {
		t.Fatal(err)
	}
	db, _, err := svc.ActiveLibraryDatabase()
	if err != nil {
		t.Fatal(err)
	}
	songs := []*model.Song{
		{Hash: "artist-hit", Title: ptr("Other"), Artist: ptr("Earf Artist"), FilePath: ptr("media/other.mp3"), ImportedAt: 2, AudioSourceKind: model.AudioSourceOriginal},
		{Hash: "title-hit", Title: ptr("Earfquake"), Artist: ptr("Tyler, The Creator"), FilePath: ptr("media/earfquake.mp3"), ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal},
		{Hash: "title-newer", Title: ptr("Earf Again"), Artist: ptr("Someone"), FilePath: ptr("media/earf-again.mp3"), ImportedAt: 3, AudioSourceKind: model.AudioSourceOriginal},
	}
	for _, song := range songs {
		if err := db.UpsertSong(ctx, song); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecordMutation(ctx); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewTLSServer(newPhoneServer(NewBackend(svc, nil, nil, nil, nil), testToken, func() string { return "en" }, nil))
	t.Cleanup(server.Close)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/api/search?q=earf", nil)
	request.Header.Set("Cookie", cookieHeader(cookies))
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var search struct {
		Results []struct {
			ID string `json:"id"`
		} `json:"results"`
	}
	if err := json.NewDecoder(response.Body).Decode(&search); err != nil {
		t.Fatal(err)
	}
	if len(search.Results) != 3 || search.Results[0].ID != "title-newer" || search.Results[1].ID != "title-hit" || search.Results[2].ID != "artist-hit" {
		t.Fatalf("ranked search results = %#v", search.Results)
	}
}

func TestStateShowsSingerInputWhenRotationHasSingers(t *testing.T) {
	backend := newFakeBackend()
	backend.rotation = model.RotationState{SingerNames: []string{"Alex"}}
	state := buildState(context.Background(), backend, "en", false)
	if !state.Rotation.Active {
		t.Fatal("rotation with singers did not enable the phone singer input")
	}
}

func TestStateSuppressesRomanizationThatDuplicatesLyrics(t *testing.T) {
	backend := newFakeBackend()
	duplicate := " Don't STOP "
	useful := "  nǐ hǎo  "
	backend.lyricsDoc.Lines = []model.LyricLine{
		{TimeMS: 0, Text: "Don’t stop!", Roman: &duplicate},
		{TimeMS: 1000, Text: "你好", Roman: &useful},
	}
	state := buildState(context.Background(), backend, "en", false)
	if state.Lyrics == nil || len(state.Lyrics.Lines) != 2 {
		t.Fatalf("lyrics state = %#v", state.Lyrics)
	}
	if state.Lyrics.Lines[0].Roman != "" {
		t.Fatalf("duplicate romanization was sent to the phone: %q", state.Lyrics.Lines[0].Roman)
	}
	if state.Lyrics.Lines[1].Roman != "nǐ hǎo" {
		t.Fatalf("useful romanization = %q", state.Lyrics.Lines[1].Roman)
	}
}

type sseMessage struct {
	event string
	data  string
}

func readSSEMessage(t *testing.T, reader *bufio.Reader) sseMessage {
	t.Helper()
	var msg sseMessage
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if msg.data != "" {
				return msg
			}
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			msg.event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			msg.data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func TestSSESharedBroadcasterLifecycle(t *testing.T) {
	backend := newFakeBackend()
	ps := newPhoneServer(backend, testToken, func() string { return "en" }, nil)
	ps.sseInterval = 20 * time.Millisecond
	server := httptest.NewTLSServer(ps)
	t.Cleanup(func() {
		ps.close()
		server.Close()
	})

	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}

	openStream := func() (context.CancelFunc, *http.Response, *bufio.Reader) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/events", nil)
		req.Header.Set("Cookie", cookieHeader(cookies))
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		reader := bufio.NewReader(resp.Body)
		_ = readSSEMessage(t, reader)
		return cancel, resp, reader
	}

	cancel1, resp1, _ := openStream()
	ps.mu.Lock()
	stop1 := ps.broadcasterStop
	ps.mu.Unlock()
	if stop1 == nil {
		t.Fatal("broadcaster did not start for first client")
	}

	cancel2, resp2, _ := openStream()
	ps.mu.Lock()
	stop2 := ps.broadcasterStop
	ps.mu.Unlock()
	if stop2 != stop1 {
		t.Fatal("second client started a duplicate broadcaster")
	}

	// Closing client 1 keeps the shared broadcaster alive for client 2.
	cancel1()
	resp1.Body.Close()
	deadline := time.Now().Add(time.Second)
	for ps.clientCount() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ps.clientCount() != 1 {
		t.Fatalf("clientCount = %d, want 1", ps.clientCount())
	}
	ps.mu.Lock()
	stillRunning := ps.broadcasterStop != nil
	ps.mu.Unlock()
	if !stillRunning {
		t.Fatal("broadcaster stopped while second client was still connected")
	}

	// Closing the last client stops the broadcaster cleanly.
	cancel2()
	resp2.Body.Close()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		ps.mu.Lock()
		stopped := ps.broadcasterStop == nil && len(ps.trusted.clients) == 0
		ps.mu.Unlock()
		if stopped {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	ps.mu.Lock()
	if ps.broadcasterStop != nil {
		ps.mu.Unlock()
		t.Fatal("broadcaster did not stop after last client disconnected")
	}
	ps.mu.Unlock()

	done := make(chan struct{})
	go func() {
		ps.broadcasterWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("broadcaster goroutine did not exit cleanly")
	}

	// Reconnecting after all clients disconnected restarts the broadcaster,
	// immediately delivers a full snapshot reflecting changes made while
	// disconnected, and resumes live timing updates.
	backend.mu.Lock()
	backend.playback.PositionMS = 4200
	backend.lyricsDoc.Lines = []model.LyricLine{{TimeMS: 0, Text: "after reconnect"}}
	backend.mu.Unlock()

	cancel3, resp3, reader3 := openStream()
	defer func() {
		cancel3()
		resp3.Body.Close()
	}()
	ps.mu.Lock()
	restarted := ps.broadcasterStop != nil
	ps.mu.Unlock()
	if !restarted {
		t.Fatal("broadcaster did not restart after client reconnected")
	}

	// Reconnecting again while another client is active immediately receives a
	// fresh full state snapshot and continues receiving ticks.
	cancel4, resp4, reader4 := openStream()
	defer func() {
		cancel4()
		resp4.Body.Close()
	}()
	backend.mu.Lock()
	backend.playback.PositionMS = 4800
	backend.mu.Unlock()
	for name, r := range map[string]*bufio.Reader{"client3": reader3, "client4": reader4} {
		msg := readSSEMessage(t, r)
		if msg.event != "tick" {
			t.Fatalf("%s expected tick after reconnect, got event=%q data=%s", name, msg.event, msg.data)
		}
		var tick tickPayload
		if err := json.Unmarshal([]byte(msg.data), &tick); err != nil {
			t.Fatal(err)
		}
		if tick.PositionMS != 4800 {
			t.Fatalf("%s tick positionMs = %d, want 4800", name, tick.PositionMS)
		}
	}
}

func TestSSEReconnectDeliversFullSnapshot(t *testing.T) {
	backend := newFakeBackend()
	ps := newPhoneServer(backend, testToken, func() string { return "en" }, nil)
	ps.sseInterval = 20 * time.Millisecond
	server := httptest.NewTLSServer(ps)
	t.Cleanup(func() {
		ps.close()
		server.Close()
	})

	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}

	connect := func() (context.CancelFunc, *http.Response, *bufio.Reader, stateSnapshot) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/events", nil)
		req.Header.Set("Cookie", cookieHeader(cookies))
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		reader := bufio.NewReader(resp.Body)
		msg := readSSEMessage(t, reader)
		if msg.event != "" {
			cancel()
			resp.Body.Close()
			t.Fatalf("expected initial full state snapshot, got event=%q data=%s", msg.event, msg.data)
		}
		var snap stateSnapshot
		if err := json.Unmarshal([]byte(msg.data), &snap); err != nil {
			cancel()
			resp.Body.Close()
			t.Fatal(err)
		}
		return cancel, resp, reader, snap
	}

	cancel1, resp1, _, initial := connect()
	if initial.Now == nil || initial.Now.PositionMS != 1000 || initial.Lyrics == nil || len(initial.Lyrics.Lines) != 1 || initial.Lyrics.Lines[0].Text != "first" {
		cancel1()
		resp1.Body.Close()
		t.Fatalf("unexpected initial snapshot: %+v", initial)
	}

	// Disconnect, mutate playback timing and lyrics while disconnected, then reconnect.
	cancel1()
	resp1.Body.Close()
	deadline := time.Now().Add(time.Second)
	for ps.clientCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	backend.mu.Lock()
	backend.playback.PositionMS = 9000
	backend.lyricsDoc.OffsetMS = 250
	backend.lyricsDoc.Lines = []model.LyricLine{{TimeMS: 0, Text: "reconnected line"}}
	backend.mu.Unlock()

	cancel2, resp2, _, reconnected := connect()
	defer func() {
		cancel2()
		resp2.Body.Close()
	}()
	if reconnected.Now == nil || reconnected.Now.PositionMS != 9000 {
		t.Fatalf("reconnected playback = %+v, want positionMs=9000", reconnected.Now)
	}
	if reconnected.Lyrics == nil || reconnected.Lyrics.OffsetMS != 250 || len(reconnected.Lyrics.Lines) != 1 || reconnected.Lyrics.Lines[0].Text != "reconnected line" {
		t.Fatalf("reconnected lyrics = %+v", reconnected.Lyrics)
	}
}

func TestSSESplitEventsTickVsState(t *testing.T) {
	backend := newFakeBackend()
	ps := newPhoneServer(backend, testToken, func() string { return "en" }, nil)
	ps.sseInterval = 25 * time.Millisecond
	server := httptest.NewTLSServer(ps)
	t.Cleanup(func() {
		ps.close()
		server.Close()
	})

	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/events", nil)
	req.Header.Set("Cookie", cookieHeader(cookies))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	first := readSSEMessage(t, reader)
	if first.event != "" || !strings.Contains(first.data, `"songId":"song1"`) || !strings.Contains(first.data, `"lyrics":`) {
		t.Fatalf("expected full initial state snapshot, got event=%q data=%s", first.event, first.data)
	}

	// Normal timing updates (position, pause/resume, tempo) emit lightweight tick events.
	backend.mu.Lock()
	backend.playback.PositionMS = 2500
	backend.playback.IsPlaying = false
	backend.playback.TempoRate = 1.25
	backend.mu.Unlock()
	tickMsg := readSSEMessage(t, reader)
	if tickMsg.event != "tick" {
		t.Fatalf("expected tick event, got event=%q data=%s", tickMsg.event, tickMsg.data)
	}
	if strings.Contains(tickMsg.data, `"lyrics"`) || strings.Contains(tickMsg.data, `"queue"`) {
		t.Fatalf("tick event leaked structural fields: %s", tickMsg.data)
	}
	var tick tickPayload
	if err := json.Unmarshal([]byte(tickMsg.data), &tick); err != nil {
		t.Fatal(err)
	}
	if !tick.HasNow || tick.PositionMS != 2500 || tick.Playing || tick.Tempo != 1.25 {
		t.Fatalf("unexpected tick payload: %+v", tick)
	}

	// Lyrics timing offset adjustment via /api/lyrics/offset emits a full state snapshot.
	offsetResp, err := postJSON(client, server.URL+"/api/lyrics/offset", cookies, `{"songId":"song1","deltaMs":500}`, true)
	if err != nil {
		t.Fatal(err)
	}
	offsetResp.Body.Close()
	if offsetResp.StatusCode != http.StatusOK {
		t.Fatalf("lyrics offset status = %d", offsetResp.StatusCode)
	}
	offsetMsg := readSSEMessage(t, reader)
	if offsetMsg.event != "" {
		t.Fatalf("expected full state snapshot on lyrics offset update, got event=%q data=%s", offsetMsg.event, offsetMsg.data)
	}
	var offsetSnap stateSnapshot
	if err := json.Unmarshal([]byte(offsetMsg.data), &offsetSnap); err != nil {
		t.Fatal(err)
	}
	if offsetSnap.Lyrics == nil || offsetSnap.Lyrics.OffsetMS != 500 {
		t.Fatalf("expected updated lyrics offsetMs=500, got %+v", offsetSnap.Lyrics)
	}

	// Normal lyrics content update emits a full state snapshot with the new lines.
	backend.mu.Lock()
	backend.lyricsDoc.Lines = []model.LyricLine{
		{TimeMS: 0, Text: "updated line one"},
		{TimeMS: 3000, Text: "updated line two"},
	}
	backend.mu.Unlock()
	lyricsMsg := readSSEMessage(t, reader)
	if lyricsMsg.event != "" {
		t.Fatalf("expected full state snapshot on lyrics update, got event=%q data=%s", lyricsMsg.event, lyricsMsg.data)
	}
	var lyricsSnap stateSnapshot
	if err := json.Unmarshal([]byte(lyricsMsg.data), &lyricsSnap); err != nil {
		t.Fatal(err)
	}
	if lyricsSnap.Lyrics == nil || len(lyricsSnap.Lyrics.Lines) != 2 || lyricsSnap.Lyrics.Lines[1].Text != "updated line two" {
		t.Fatalf("expected updated lyrics lines, got %+v", lyricsSnap.Lyrics)
	}

	// Structural change (queue update) emits a full state snapshot.
	backend.mu.Lock()
	backend.queue = append(backend.queue, model.QueueItem{ID: "q99", SongID: "song1", Title: ptr("Song One")})
	backend.mu.Unlock()
	stateMsg := readSSEMessage(t, reader)
	if stateMsg.event != "" || !strings.Contains(stateMsg.data, `"id":"q99"`) {
		t.Fatalf("expected full state snapshot on queue change, got event=%q data=%s", stateMsg.event, stateMsg.data)
	}
}

func TestSSESlowClientIsolationAndCoalescing(t *testing.T) {
	c := newSSEClient()
	defer c.close()

	// Deliver a state frame followed by many ticks without draining:
	// the state frame must not be evicted, ticks coalesce to the latest one,
	// and deliver must never block.
	state1 := []byte("data: {\"v\":1}\n\n")
	tick1 := []byte("event: tick\ndata: {\"positionMs\":100}\n\n")
	tick2 := []byte("event: tick\ndata: {\"positionMs\":200}\n\n")
	c.deliver(state1, true)
	c.deliver(tick1, false)
	c.deliver(tick2, false)

	gotState, gotTick := c.takePending()
	if string(gotState) != string(state1) {
		t.Fatalf("pending state = %q, want %q", gotState, state1)
	}
	if string(gotTick) != string(tick2) {
		t.Fatalf("pending tick = %q, want %q", gotTick, tick2)
	}

	// A newer state frame supersedes an older tick frame.
	c.deliver(tick1, false)
	state2 := []byte("data: {\"v\":2}\n\n")
	c.deliver(state2, true)
	gotState, gotTick = c.takePending()
	if string(gotState) != string(state2) || gotTick != nil {
		t.Fatalf("after state supersede: state=%q tick=%q", gotState, gotTick)
	}
}

func TestPhoneWebTickHandlerSkipsLyricsAndQueue(t *testing.T) {
	data, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	if !strings.Contains(js, `eventSource.addEventListener("tick"`) {
		t.Fatal("app.js missing tick SSE event listener")
	}
	start := strings.Index(js, "function applyTick(")
	end := strings.Index(js, "function connectEvents()")
	if start < 0 || end <= start {
		t.Fatal("applyTick implementation missing")
	}
	body := js[start:end]
	if strings.Contains(body, "renderLyrics") || strings.Contains(body, "renderQueue") || strings.Contains(body, "JSON.stringify") {
		t.Fatalf("applyTick must not run lyrics or queue rendering: %s", body)
	}
}
