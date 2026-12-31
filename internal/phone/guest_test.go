package phone

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func guestService(t *testing.T) (*Service, *http.Client, *fakeBackend) {
	t.Helper()
	service, client, backend, _ := guestServiceConfigured(t, nil, true)
	return service, client, backend
}

func guestServiceConfigured(t *testing.T, configure func(*Service), requireStart bool) (*Service, *http.Client, *fakeBackend, error) {
	t.Helper()
	backend := newFakeBackend()
	backend.queue = []model.QueueItem{{ID: "before", SongID: "song2", Title: ptr("Already queued")}}
	path := filepath.Join(t.TempDir(), "cert.json")
	service := NewService(Options{Backend: backend, CertPath: path})
	t.Cleanup(service.Close)
	service.lanAddresses = func() []net.IP { return []net.IP{net.IPv4(127, 0, 0, 1)} }
	if configure != nil {
		configure(service)
	}
	_, startErr := service.ShowGuestQR()
	if requireStart && startErr != nil {
		t.Fatal(startErr)
	}
	return service, phoneClientForCertificate(t, path), backend, startErr
}

func phoneClientForCertificate(t *testing.T, path string) *http.Client {
	t.Helper()
	stored, err := readStoredCertificate(path)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(stored.CertPEM)) {
		t.Fatal("invalid phone certificate")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
		Timeout:   5 * time.Second, Jar: jar,
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func pairLink(t *testing.T, client *http.Client, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Fragment == "" {
		t.Fatal("missing phone pairing link")
	}
	token := u.Fragment
	u.Fragment = ""
	base := u.String()
	response, err := postJSON(client, base+"api/pair", nil, `{"token":`+strconvQuote(token)+`}`, true)
	if err != nil {
		t.Fatal("phone pairing failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("pairing status = %d", response.StatusCode)
	}
	return base
}

func phoneGet(t *testing.T, client *http.Client, endpoint string, result any) {
	t.Helper()
	response, err := client.Get(endpoint)
	if err != nil {
		t.Fatal("phone GET failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(result); err != nil {
		t.Fatal(err)
	}
}

func TestGuestCanSearchAndAppendWithoutStartingTrustedRemote(t *testing.T) {
	service, client, _ := guestService(t)
	status := service.Status()
	if status.Enabled || len(status.URLs) != 0 {
		t.Fatal("showing the stage QR enabled trusted pairing")
	}
	base := pairLink(t, client, status.GuestURL)
	var search struct{ Results []struct{ ID string } }
	phoneGet(t, client, base+"api/search?q=song", &search)
	if len(search.Results) != 1 || search.Results[0].ID != "song1" {
		t.Fatal("guest could not find Song One")
	}
	response, err := postJSON(client, base+"api/request", nil, `{"songId":"song1","singer":"Alex"}`, true)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("add to queue status = %d", response.StatusCode)
	}
	var state stateSnapshot
	phoneGet(t, client, base+"api/state", &state)
	if state.Now == nil || state.Now.SongID != "song1" || !state.Now.Playing || len(state.Queue) != 2 ||
		state.Queue[0].ID != "before" || state.Queue[1].SongID != "song1" || state.Queue[1].Singer != "Alex" {
		t.Fatal("guest request changed playback or did not append after the existing entry")
	}
}

func TestGuestCannotRequestSongsOutsideTheLibrary(t *testing.T) {
	service, client, backend := guestService(t)
	base := pairLink(t, client, service.Status().GuestURL)
	response, err := postJSON(client, base+"api/request", nil, `{"songId":"missing","singer":"Alex"}`, true)
	if err != nil {
		t.Fatal(err)
	}
	var failure map[string]string
	if err := json.NewDecoder(response.Body).Decode(&failure); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound || failure["error"] != "song" {
		t.Fatalf("outside-library request status = %d body = %#v", response.StatusCode, failure)
	}
	backend.mu.Lock()
	unchanged := len(backend.requests) == 0 && len(backend.queue) == 1 && backend.queue[0].ID == "before"
	backend.mu.Unlock()
	if !unchanged {
		t.Fatal("outside-library request changed the queue")
	}

	response, err = postJSON(client, base+"api/request", nil, `{"songId":"song1","singer":"Alex"}`, true)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("library request status = %d", response.StatusCode)
	}
}

func TestGuestCannotControlPlaybackOrChangeExistingQueue(t *testing.T) {
	service, client, backend := guestService(t)
	base := pairLink(t, client, service.Status().GuestURL)
	var before, after stateSnapshot
	phoneGet(t, client, base+"api/state", &before)
	for _, action := range []struct{ route, payload string }{
		{"request", `{"songId":"song1","playNext":true}`},
		{"queue", `{"action":"play","id":"before"}`},
		{"queue", `{"action":"remove","id":"before"}`},
		{"queue", `{"action":"move","id":"before","delta":1}`},
		{"player", `{"action":"toggle"}`},
		{"player", `{"action":"next"}`},
		{"player", `{"action":"seek","ms":2000}`},
		{"player", `{"action":"volume","level":0.1}`},
		{"player", `{"action":"pitch","semitones":2}`},
		{"player", `{"action":"tempo","rate":1.2}`},
		{"player", `{"action":"stems","vocals":0.4,"accompaniment":0.8}`},
		{"lyrics/offset", `{"deltaMs":500}`},
		{"mic/control", `{"gain":1}`},
	} {
		response, err := postJSON(client, base+"api/"+action.route, nil, action.payload, true)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s status = %d, want forbidden", action.route, action.payload, response.StatusCode)
		}
	}
	response, err := client.Get(base + "ws/mic")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("mic socket status = %d, want forbidden", response.StatusCode)
	}
	phoneGet(t, client, base+"api/state", &after)
	if !reflect.DeepEqual(before, after) {
		t.Error("denied actions changed phone state")
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.calls) != 0 || len(backend.requests) != 0 {
		t.Error("denied commands reached the player or queue")
	}
}

func TestTrustedAndGuestPairingsStayIndependentInOneBrowser(t *testing.T) {
	service, client, _ := guestService(t)
	guestLink := service.Status().GuestURL
	guestBase := pairLink(t, client, guestLink)
	status, err := service.Start()
	if err != nil || !status.Enabled || len(status.URLs) == 0 || status.GuestURL != guestLink {
		t.Fatal("starting the trusted remote changed the stage link")
	}
	trustedBase := pairLink(t, client, status.URLs[0])
	guest, _ := url.Parse(guestLink)
	trusted, _ := url.Parse(status.URLs[0])
	if guest.Host != trusted.Host || guest.Fragment == trusted.Fragment {
		t.Fatal("pairings must share the listener but have separate credentials")
	}
	response, err := postJSON(client, trustedBase+"api/pair", nil, `{"token":`+strconvQuote(guest.Fragment)+`}`, true)
	if err != nil {
		t.Fatal("trusted pairing failed")
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Error("the stage token paired a trusted browser")
	}
	for _, tc := range []struct {
		base string
		want int
	}{{guestBase, http.StatusForbidden}, {trustedBase, http.StatusOK}} {
		response, err := postJSON(client, tc.base+"api/player", nil, `{"action":"next"}`, true)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.want {
			t.Fatalf("player status = %d, want %d", response.StatusCode, tc.want)
		}
	}
	if status := service.Stop(); status.Enabled || len(status.URLs) != 0 || status.GuestURL != guestLink {
		t.Fatal("turning off trusted remote ended guest pairing")
	}
	var state stateSnapshot
	phoneGet(t, client, guestBase+"api/state", &state)
}

func TestGuestSearchCoverOpensWithGuestCookie(t *testing.T) {
	service, client, _ := guestService(t)
	base := pairLink(t, client, service.Status().GuestURL)
	var search struct{ Results []struct{ Cover string } }
	phoneGet(t, client, base+"api/search?q=song", &search)
	if len(search.Results) != 1 || search.Results[0].Cover == "" {
		t.Fatal("expected one song with artwork")
	}
	u, _ := url.Parse(base)
	cover, err := u.Parse(search.Results[0].Cover)
	if err != nil || cover.Host != u.Host {
		t.Fatal("invalid guest cover location")
	}
	response, err := client.Get(cover.String())
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("guest cover request failed with status %d", response.StatusCode)
	}
}

func TestGuestStreamIdentifiesGuestWithoutMicData(t *testing.T) {
	service, client, _ := guestService(t)
	base := pairLink(t, client, service.Status().GuestURL)
	response, err := client.Get(base + "api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	first := readSSEData(t, bufio.NewReader(response.Body))
	var event struct {
		Guest      bool
		Microphone *microphoneState
		Queue      []queueState
	}
	if err := json.Unmarshal([]byte(first), &event); err != nil {
		t.Fatal(err)
	}
	if !event.Guest || event.Microphone != nil || len(event.Queue) != 1 || event.Queue[0].ID != "before" {
		t.Fatal("guest state did not identify the guest and its queue separately from the trusted microphone")
	}
	if service.Status().Clients != 0 {
		t.Fatal("guest appeared in the trusted remote connection count")
	}
}

func TestGuestLinkPairsOverPlainHTTPWithoutSecureCookie(t *testing.T) {
	service, _, _ := guestService(t)
	u, err := url.Parse(service.Status().GuestURL)
	if err != nil || u.Scheme != "http" {
		t.Fatal("guest link does not use plain HTTP")
	}
	token := u.Fragment
	u.Fragment = ""
	response, err := postJSON(http.DefaultClient, u.String()+"api/pair", nil, `{"token":`+strconvQuote(token)+`}`, true)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	cookies := response.Cookies()
	if response.StatusCode != http.StatusOK || len(cookies) != 1 || cookies[0].Name != guestCookie {
		t.Fatalf("plain HTTP guest pairing failed: status %d", response.StatusCode)
	}
	if cookies[0].Secure {
		t.Fatal("plain HTTP guest cookie is marked Secure, so the browser would drop it")
	}
}

func TestTrustedRoutesRedirectPlainHTTPToTLS(t *testing.T) {
	service, _, _ := guestService(t)
	status, err := service.Start()
	if err != nil || len(status.URLs) == 0 {
		t.Fatal("trusted remote did not start")
	}
	u, err := url.Parse(status.URLs[0])
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{"/", "/api/state", "/ws/mic"} {
		response, err := client.Get("http://" + u.Host + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusPermanentRedirect || response.Header.Get("Location") != "https://"+u.Host+path {
			t.Fatalf("plain HTTP %s = %d %q, want a redirect to TLS", path, response.StatusCode, response.Header.Get("Location"))
		}
	}
}

// TestGuestBrowser uses the phone page in a real browser. CI runs it; to run it
// locally, set OPENKARA_TEST_BROWSER=1 after "pnpm install" and
// "pnpm exec playwright-core install --only-shell chromium".
func TestGuestBrowser(t *testing.T) {
	if os.Getenv("OPENKARA_TEST_BROWSER") == "" {
		t.Skip("requires OPENKARA_TEST_BROWSER")
	}
	service, _, backend := guestService(t)
	backend.songs = append(backend.songs, model.Song{Hash: "song3", Title: ptr("Song Three"), Artist: ptr("Artist"), DurationMS: 120000})
	// Enough timed lines that following has something to scroll.
	backend.lyricsDoc.Lines = nil
	for i := range 120 {
		start := uint64(i) * 1000
		backend.lyricsDoc.Lines = append(backend.lyricsDoc.Lines, model.LyricLine{
			TimeMS: start,
			Text:   fmt.Sprintf("世 界 %d", i),
			Words: []model.LyricWord{
				{TimeMS: start, EndMS: start + 400, Text: "世", Roman: ptr("se")},
				{TimeMS: start + 400, EndMS: start + 900, Text: "界", Roman: ptr("kai")},
				{TimeMS: start + 900, EndMS: start + 1000, Text: fmt.Sprintf("%d", i)},
			},
		})
	}
	// One online source whose download waits until the phone dismisses it.
	catalogFake := newFakeCatalog()
	catalogFake.tracks["remote1"] = model.StreamingTrack{SourceID: "tube", RemoteTrackID: "remote1", Title: "Remote One", Artist: "Singer"}
	service.requests = newRequestQueue(backend, catalogFake, newFakeSeparator(), func() bool { return false })
	service.mu.Lock()
	server := service.running.server
	service.mu.Unlock()
	server.requests, server.catalog = service.requests, catalogFake
	server.sources = fakeSources{[]model.StreamingSource{testSource("tube", "search", "import", "playlists", "playlist_tracks")}}
	server.youTube = func() bool { return true }
	status, err := service.Start()
	if err != nil || len(status.URLs) == 0 {
		t.Fatal("trusted remote unavailable")
	}
	links, err := json.Marshal(map[string]string{"guest": status.GuestURL, "trusted": status.URLs[0], "code": status.GuestCode})
	if err != nil {
		t.Fatal("cannot prepare links")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/guest.cjs")
	cmd.Stdin = bytes.NewReader(links)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		t.Fatal("phone browser check failed to start")
	}
	// Browser diagnostics can contain sensitive URLs. Only accept known
	// checkpoints and permission requests from the browser driver.
	backend.mu.Lock()
	savedPlayback := backend.playback
	savedLyrics := backend.lyricsDoc
	backend.mu.Unlock()
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		step := lines.Text()
		switch step {
		case "stop playback":
			backend.mu.Lock()
			backend.playback = model.PlaybackSnapshot{}
			backend.mu.Unlock()
		case "resume playback":
			backend.mu.Lock()
			backend.playback = savedPlayback
			backend.mu.Unlock()
		case "short lyrics":
			backend.mu.Lock()
			backend.lyricsDoc = model.LyricsDocument{
				SongID: "song-short",
				Lines: []model.LyricLine{
					{TimeMS: 0, Text: "Short line 0"},
					{TimeMS: 1000, Text: "Short line 1"},
					{TimeMS: 2000, Text: "Short line 2"},
				},
			}
			backend.mu.Unlock()
		case "empty lyrics":
			backend.mu.Lock()
			backend.lyricsDoc = model.LyricsDocument{SongID: "song-empty"}
			backend.mu.Unlock()
		case "restore lyrics":
			backend.mu.Lock()
			backend.lyricsDoc = savedLyrics
			backend.mu.Unlock()
		case "progress":
			percent := uint8(40)
			service.ImportProgress(model.StreamingImportEvent{SourceID: "tube", RemoteTrackID: "remote1", State: model.StreamingImportTrackState{Kind: "downloading", Percent: &percent}})
		case "grant", "restrict":
			if err := service.SetGuestFullControl(step == "grant"); err != nil {
				t.Error("host could not change guest permission")
			}
			// The browser check opens both together.
			for _, source := range []string{"tube", model.GuestSourceYouTube} {
				if err := service.SetGuestSource(source, step == "grant"); err != nil {
					t.Error("host could not change guest sources")
				}
			}
		case "allow microphone":
			for _, request := range service.Status().MicRequests {
				if request.Name == "Alex" {
					service.AnswerGuestMic(request.ID, true)
				}
			}
		case "close microphone":
			if err := service.SetGuestMicrophone(model.GuestMicrophoneOff); err != nil {
				t.Error("host could not turn off guest microphones")
			}
		case "open browser", "pair from the stage and show songs", "search and add to queue", "check request-only queue", "check request-only now playing", "pair Settings remote in a second tab", "reopen guest tab without trusted controls",
			"grant guest controls", "check guest queue controls", "reorder from the sheet and by dragging", "pause lyric following while the user scrolls", "seek from a lyric line", "check guest transport", "reject stale guest tap", "downgrade guest", "request after downgrade", "recover guest stream", "hide controls offline", "restore controls online",
			"browse a source", "request a YouTube link", "ask for the microphone on a secure page",
			"connect with the stage code", "fit a small phone", "read text on a phone", "scroll the mic panel on small viewports", "leave no hover style after a tap", "fit a sheet on a small phone", "follow the browser language", "show ended session",
			"hide sources without permission", "request an online song", "follow progress by tick", "dismiss a request", "pick a source before the downgrade",
			"check lyric ruby and host labels", "check lyric contrast in normal and focus modes", "check lyrics in forced colors", "check control contrast", "check slider accessibility", "reflow short viewports",
			"preserve focus when guest mic closes", "keep focused lyrics clear of scroll masks", "preserve focus on lyric updates", "preserve focus when playback stops":
			t.Errorf("phone browser check failed at %s", step)
		default:
			t.Error("unexpected phone browser output")
		}
	}
	if err := cmd.Wait(); err != nil || lines.Err() != nil {
		t.Fatal("phone browser check failed")
	}
	if len(catalogFake.canceled) != 1 {
		t.Error("dismissing did not cancel the download")
	}
}
