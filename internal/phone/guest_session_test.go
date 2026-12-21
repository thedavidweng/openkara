package phone

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type sseReadResult struct {
	data string
	err  error
}

func readSSEEvent(reader *bufio.Reader) (string, error) {
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(line, "data: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "data: ")), nil
		}
	}
}

func readSSEEventWithin(t *testing.T, reader *bufio.Reader, timeout time.Duration) string {
	t.Helper()
	result := make(chan sseReadResult, 1)
	go func() {
		data, err := readSSEEvent(reader)
		result <- sseReadResult{data: data, err: err}
	}()
	select {
	case read := <-result:
		if read.err != nil {
			t.Fatal(read.err)
		}
		return read.data
	case <-time.After(timeout):
		t.Fatal("timed out waiting for a state stream event")
		return ""
	}
}

func waitSSEEventContaining(t *testing.T, reader *bufio.Reader, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		event := readSSEEventWithin(t, reader, time.Until(deadline))
		if strings.Contains(event, want) {
			return
		}
	}
	t.Fatalf("state stream did not deliver an event containing %s", want)
}

func waitBodyEOFWithin(t *testing.T, body io.ReadCloser, timeout time.Duration) {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, body)
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(timeout):
		t.Fatal("state stream did not reach EOF")
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func openEventStream(t *testing.T, client *http.Client, base string) (*http.Response, *bufio.Reader) {
	t.Helper()
	response, err := client.Get(base + "api/events")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		t.Fatalf("events status = %d", response.StatusCode)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	reader := bufio.NewReader(response.Body)
	_ = readSSEEventWithin(t, reader, 2*time.Second)
	return response, reader
}

func linkParts(t *testing.T, link string) (base, token string) {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Fragment == "" {
		t.Fatal("missing phone pairing link")
	}
	token = u.Fragment
	u.Fragment = ""
	return u.String(), token
}

func TestClosedServiceDoesNotReopen(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(Options{Config: cfg, Backend: newFakeBackend(), CertPath: filepath.Join(t.TempDir(), "cert.json")})
	service.lanAddresses = func() []net.IP { return []net.IP{net.IPv4(127, 0, 0, 1)} }
	service.Close()

	if _, err := service.ShowGuestQR(); err == nil {
		t.Fatal("ShowGuestQR on a closed service did not fail")
	}
	if _, err := service.Start(); err == nil {
		t.Fatal("Start on a closed service did not fail")
	}
	if service.running != nil {
		t.Fatal("closed service reopened its listeners")
	}
	reopened, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Config().GuestQRVisible {
		t.Fatal("closed service saved guest_qr_visible")
	}
}

func TestGuestHideAndShowKeepLinkAndStreams(t *testing.T) {
	service, first, backend := guestService(t)
	second := otherPhone(t, first)
	link := service.Status().GuestURL
	type guestPhone struct {
		client *http.Client
		base   string
		stream *bufio.Reader
	}
	phones := make([]guestPhone, 0, 2)
	for _, client := range []*http.Client{first, second} {
		base := pairLink(t, client, link)
		response, stream := openEventStream(t, client, base)
		defer response.Body.Close()
		phones = append(phones, guestPhone{client: client, base: base, stream: stream})
	}

	hidden, err := service.HideGuestQR()
	if err != nil {
		t.Fatal(err)
	}
	if hidden.GuestURL != "" || !hidden.GuestActive || hidden.GuestVisible {
		t.Fatalf("hidden status = %#v", hidden)
	}
	for _, phone := range phones {
		var state stateSnapshot
		phoneGet(t, phone.client, phone.base+"api/state", &state)
	}

	backend.mu.Lock()
	backend.queue = append(backend.queue, model.QueueItem{ID: "after-hide", SongID: "song1", Title: ptr("Song One")})
	backend.mu.Unlock()
	for _, phone := range phones {
		waitSSEEventContaining(t, phone.stream, `"id":"after-hide"`, 2*time.Second)
	}

	shown, err := service.ShowGuestQR()
	if err != nil {
		t.Fatal(err)
	}
	if shown.GuestURL != link {
		t.Fatalf("shown guest URL = %q, want original %q", shown.GuestURL, link)
	}
}

func TestEndGuestSessionRevokesGuestsButNotSettingsPairing(t *testing.T) {
	service, firstGuest, backend := guestService(t)
	secondGuest := otherPhone(t, firstGuest)
	trustedClient := otherPhone(t, firstGuest)
	if err := service.SetGuestFullControl(true); err != nil {
		t.Fatal(err)
	}
	guestLink := service.Status().GuestURL
	_, oldGuestToken := linkParts(t, guestLink)
	type guestPhone struct {
		client *http.Client
		base   string
	}
	phones := make([]guestPhone, 0, 2)
	guestStreams := make([]*http.Response, 0, 2)
	for _, client := range []*http.Client{firstGuest, secondGuest} {
		base := pairLink(t, client, guestLink)
		response, _ := openEventStream(t, client, base)
		phones = append(phones, guestPhone{client: client, base: base})
		guestStreams = append(guestStreams, response)
	}
	started, err := service.Start()
	if err != nil || len(started.URLs) == 0 {
		t.Fatal("trusted remote unavailable")
	}
	trustedBase := pairLink(t, trustedClient, started.URLs[0])
	trustedResponse, trustedStream := openEventStream(t, trustedClient, trustedBase)
	defer trustedResponse.Body.Close()

	bodyReader, bodyWriter := io.Pipe()
	t.Cleanup(func() { _ = bodyReader.Close() })
	t.Cleanup(func() { _ = bodyWriter.Close() })
	request, err := http.NewRequest(http.MethodPost, phones[0].base+"api/queue", bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(controlHeader, controlHeaderIn)
	request.Header.Set("Expect", "100-continue")
	continued := make(chan struct{})
	var continueOnce sync.Once
	trace := &httptrace.ClientTrace{Got100Continue: func() { continueOnce.Do(func() { close(continued) }) }}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	type postResult struct {
		response *http.Response
		err      error
	}
	posted := make(chan postResult, 1)
	go func() {
		response, err := firstGuest.Do(request)
		posted <- postResult{response: response, err: err}
	}()
	select {
	case <-continued:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not start reading the guest request body")
	}

	ended, err := service.EndGuestSession()
	if err != nil {
		t.Fatal(err)
	}
	writeDone := make(chan error, 1)
	go func() {
		_, writeErr := bodyWriter.Write([]byte(`{"action":"remove","id":"before"}`))
		if writeErr == nil {
			writeErr = bodyWriter.Close()
		} else {
			_ = bodyWriter.Close()
		}
		writeDone <- writeErr
	}()

	for _, response := range guestStreams {
		waitBodyEOFWithin(t, response.Body, 2*time.Second)
		response.Body.Close()
	}
	select {
	case result := <-posted:
		if result.err != nil {
			t.Fatal(result.err)
		}
		defer result.response.Body.Close()
		if result.response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("pending guest queue action status = %d, want 401", result.response.StatusCode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending guest queue action did not finish")
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	if len(backend.calls) != 0 || len(backend.requests) != 0 || len(backend.queue) != 1 || backend.queue[0].ID != "before" {
		backend.mu.Unlock()
		t.Fatal("revoked guest action reached the backend queue")
	}
	backend.mu.Unlock()

	for _, phone := range phones {
		response, err := phone.client.Get(phone.base + "api/state")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("guest state status = %d, want 401", response.StatusCode)
		}
	}
	response, err := firstGuest.Post(phones[0].base+"api/pair", "application/json", strings.NewReader(`{"token":`+strconvQuote(oldGuestToken)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old token pairing status = %d, want 401", response.StatusCode)
	}
	if ended.GuestActive || ended.GuestVisible || ended.GuestURL != "" || !ended.GuestFullControl || !ended.Enabled {
		t.Fatalf("end status = %#v", ended)
	}
	var trustedState stateSnapshot
	phoneGet(t, trustedClient, trustedBase+"api/state", &trustedState)

	backend.mu.Lock()
	backend.queue = append(backend.queue, model.QueueItem{ID: "after-end", SongID: "song1", Title: ptr("Song One")})
	backend.mu.Unlock()
	waitSSEEventContaining(t, trustedStream, `"id":"after-end"`, 2*time.Second)

	shown, err := service.ShowGuestQR()
	if err != nil {
		t.Fatal(err)
	}
	_, newGuestToken := linkParts(t, shown.GuestURL)
	if newGuestToken == oldGuestToken {
		t.Fatal("showing the guest QR again reused the revoked token")
	}
}

func TestHideAndEndReportFailedSave(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions are not reliable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write in a read-only directory")
	}
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(t.TempDir(), "cert.json")
	service := NewService(Options{Config: cfg, Backend: newFakeBackend(), CertPath: certPath})
	t.Cleanup(service.Close)
	service.lanAddresses = func() []net.IP { return []net.IP{net.IPv4(127, 0, 0, 1)} }
	shown, err := service.ShowGuestQR()
	if err != nil {
		t.Fatal(err)
	}
	client := phoneClientForCertificate(t, certPath)
	base := pairLink(t, client, shown.GuestURL)
	if _, err := service.Start(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	hidden, hideErr := service.HideGuestQR()
	if hideErr == nil {
		t.Fatal("HideGuestQR did not report the failed save")
	}
	if hidden.GuestURL != "" {
		t.Fatalf("hidden guest URL = %q", hidden.GuestURL)
	}
	ended, endErr := service.EndGuestSession()
	if endErr == nil {
		t.Fatal("EndGuestSession did not report the failed save")
	}
	if ended.GuestURL != "" {
		t.Fatalf("ended guest URL = %q", ended.GuestURL)
	}
	response, err := client.Get(base + "api/state")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old guest cookie status = %d, want 401", response.StatusCode)
	}
}

func TestGuestPreferencesRestoreAfterRestart(t *testing.T) {
	for _, full := range []bool{false, true} {
		for _, mode := range []string{"visible", "hidden", "ended"} {
			t.Run(mode+"/"+map[bool]string{true: "full-control", false: "requests-only"}[full], func(t *testing.T) {
				dir := t.TempDir()
				certPath := filepath.Join(dir, "cert.json")
				loopback := func() []net.IP { return []net.IP{net.IPv4(127, 0, 0, 1)} }
				cfg, err := config.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				first := NewService(Options{Config: cfg, Backend: newFakeBackend(), CertPath: certPath})
				t.Cleanup(first.Close)
				first.lanAddresses = loopback
				if err := first.SetGuestFullControl(full); err != nil {
					t.Fatal(err)
				}
				shown, err := first.ShowGuestQR()
				if err != nil {
					t.Fatal(err)
				}
				oldClient := phoneClientForCertificate(t, certPath)
				oldBase := pairLink(t, oldClient, shown.GuestURL)
				oldURL, _ := url.Parse(oldBase)
				oldCookies := oldClient.Jar.Cookies(oldURL)
				if len(oldCookies) == 0 {
					t.Fatal("guest pairing did not store a cookie")
				}
				_, oldToken := linkParts(t, shown.GuestURL)
				switch mode {
				case "hidden":
					if _, err := first.HideGuestQR(); err != nil {
						t.Fatal(err)
					}
				case "ended":
					if _, err := first.EndGuestSession(); err != nil {
						t.Fatal(err)
					}
				}
				first.Close()

				reopenedConfig, err := config.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				second := NewService(Options{Config: reopenedConfig, Backend: newFakeBackend(), CertPath: certPath})
				t.Cleanup(second.Close)
				second.lanAddresses = loopback
				status, err := second.RestoreGuestQR()
				if err != nil {
					t.Fatal(err)
				}
				if status.GuestFullControl != full {
					t.Fatalf("restored full control = %t, want %t", status.GuestFullControl, full)
				}
				if mode != "visible" {
					if status.GuestActive || status.GuestURL != "" || second.running != nil {
						t.Fatalf("%s preference restarted listeners or guests: %#v", mode, status)
					}
					return
				}
				if status.GuestURL == "" {
					t.Fatal("visible preference did not restore a guest URL")
				}
				_, newToken := linkParts(t, status.GuestURL)
				if newToken == oldToken {
					t.Fatal("restored guest session reused a persisted token")
				}
				newBase, _ := linkParts(t, status.GuestURL)
				request, err := http.NewRequest(http.MethodGet, newBase+"api/state", nil)
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("Cookie", cookieHeader(oldCookies))
				freshClient := phoneClientForCertificate(t, certPath)
				response, err := freshClient.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if response.StatusCode != http.StatusUnauthorized {
					t.Fatalf("old guest cookie status = %d, want 401", response.StatusCode)
				}
				freshBase := pairLink(t, freshClient, status.GuestURL)
				var state stateSnapshot
				phoneGet(t, freshClient, freshBase+"api/state", &state)
				if state.GuestFullControl != full {
					t.Fatalf("restored guest snapshot full control = %t, want %t", state.GuestFullControl, full)
				}
			})
		}
	}
}

type controlledLAN struct {
	mu        sync.Mutex
	addresses []net.IP
}

func (c *controlledLAN) get() []net.IP {
	c.mu.Lock()
	defer c.mu.Unlock()
	return copyIPs(c.addresses)
}

func (c *controlledLAN) set(addresses ...net.IP) {
	c.mu.Lock()
	c.addresses = copyIPs(addresses)
	c.mu.Unlock()
}

func TestLANBindConflictFallsBackToSharedPort(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = occupied.Close() })
	oldDefaultPort := defaultPort
	defaultPort = occupied.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { defaultPort = oldDefaultPort })

	service, client, _, startErr := guestServiceConfigured(t, nil, true)
	if startErr != nil {
		t.Fatal(startErr)
	}
	u, err := url.Parse(service.Status().GuestURL)
	if err != nil || u.Port() == "" {
		t.Fatal("missing guest URL port")
	}
	if u.Port() == fmt.Sprint(occupied.Addr().(*net.TCPAddr).Port) {
		t.Fatal("guest URL reused the occupied default port")
	}
	pairLink(t, client, service.Status().GuestURL)
}

func TestGuestQRFollowsLANAddress(t *testing.T) {
	loopback := net.IPv4(127, 0, 0, 1)
	lan := &controlledLAN{}
	lan.set(loopback)
	service, guestClient, backend, _ := guestServiceConfigured(t, func(service *Service) {
		service.lanAddresses = lan.get
		service.lanPoll = 20 * time.Millisecond
	}, true)
	link := service.Status().GuestURL
	base := pairLink(t, guestClient, link)
	streamResponse, stream := openEventStream(t, guestClient, base)
	defer streamResponse.Body.Close()
	started, err := service.Start()
	if err != nil || len(started.URLs) == 0 {
		t.Fatal("trusted remote unavailable")
	}
	_, trustedToken := linkParts(t, started.URLs[0])

	lan.set()
	waitForCondition(t, 2*time.Second, "guest URL to disappear with the LAN", func() bool {
		status := service.Status()
		return status.GuestURL == "" && status.GuestUnavailable && status.Enabled && len(status.URLs) == 0
	})
	var state stateSnapshot
	phoneGet(t, guestClient, base+"api/state", &state)
	backend.mu.Lock()
	backend.queue = append(backend.queue, model.QueueItem{ID: "lan-offline", SongID: "song1", Title: ptr("Song One")})
	backend.mu.Unlock()
	waitSSEEventContaining(t, stream, `"id":"lan-offline"`, 2*time.Second)

	unbindable := net.ParseIP("192.0.2.1")
	lan.set(unbindable)
	deadline := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		status := service.Status()
		if status.GuestURL != "" || strings.Contains(status.GuestURL, "192.0.2.1") {
			t.Fatalf("unbindable address produced guest URL %q", status.GuestURL)
		}
		for _, rawURL := range status.URLs {
			if strings.Contains(rawURL, "192.0.2.1") {
				t.Fatalf("unbindable address produced trusted URL %q", rawURL)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if status := service.Status(); status.GuestURL != "" || len(status.URLs) != 0 {
		t.Fatalf("unbindable address produced URLs: %#v", status)
	}

	lan.set(loopback)
	waitForCondition(t, 2*time.Second, "guest URL to return with the LAN", func() bool {
		status := service.Status()
		return status.GuestURL == link && len(status.URLs) != 0 && !status.GuestUnavailable && status.Enabled
	})
	status := service.Status()
	_, currentTrustedToken := linkParts(t, status.URLs[0])
	if currentTrustedToken != trustedToken {
		t.Fatal("LAN reconciliation rotated the trusted token")
	}
}

func TestNewLANAddressWaitsForCertificate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions are not reliable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write in a read-only directory")
	}
	probe, err := net.Listen("tcp4", "127.0.0.2:0")
	if err != nil {
		t.Skipf("127.0.0.2 is not bindable on this host: %v", err)
	}
	_ = probe.Close()

	loopback := net.IPv4(127, 0, 0, 1)
	second := net.IPv4(127, 0, 0, 2)
	lan := &controlledLAN{}
	lan.set(loopback)
	service, client, _, _ := guestServiceConfigured(t, func(service *Service) {
		service.lanAddresses = lan.get
		service.lanPoll = 20 * time.Millisecond
	}, true)
	base := pairLink(t, client, service.Status().GuestURL)
	u, err := url.Parse(base)
	if err != nil || u.Port() == "" {
		t.Fatal("missing guest port")
	}
	port := u.Port()
	service.mu.Lock()
	certPath := service.certPath
	service.mu.Unlock()

	blockedDir := t.TempDir()
	if err := os.Chmod(blockedDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blockedDir, 0o700) })
	service.mu.Lock()
	service.certPath = filepath.Join(blockedDir, "cert.json")
	service.mu.Unlock()
	lan.set(second, loopback)

	dialSecond := func() error {
		conn, err := net.DialTimeout("tcp4", net.JoinHostPort(second.String(), port), 20*time.Millisecond)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	deadline := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		if guestURL := service.Status().GuestURL; strings.Contains(guestURL, second.String()) {
			t.Fatalf("uncertified address was advertised in %q", guestURL)
		}
		if err := dialSecond(); err == nil {
			t.Fatal("uncertified address accepted a connection")
		}
		time.Sleep(5 * time.Millisecond)
	}

	service.mu.Lock()
	service.certPath = certPath
	service.mu.Unlock()
	waitForCondition(t, 2*time.Second, "certified LAN address to be advertised", func() bool {
		return strings.Contains(service.Status().GuestURL, second.String())
	})
	waitForCondition(t, 2*time.Second, "certified LAN address to accept connections", func() bool {
		return dialSecond() == nil
	})
	var state stateSnapshot
	phoneGet(t, client, base+"api/state", &state)
}

func TestGuestShownOfflineAppearsWhenNetworkReturns(t *testing.T) {
	loopback := net.IPv4(127, 0, 0, 1)
	lan := &controlledLAN{}
	service, client, _, startErr := guestServiceConfigured(t, func(service *Service) {
		service.lanAddresses = lan.get
		service.lanPoll = 20 * time.Millisecond
	}, false)
	if startErr == nil {
		t.Fatal("showing the stage QR offline did not report an error")
	}
	if status := service.Status(); status.GuestURL != "" || !status.GuestUnavailable {
		t.Fatalf("offline status = %#v", status)
	}
	lan.set(loopback)
	waitForCondition(t, 2*time.Second, "guest URL to appear when the network returns", func() bool {
		return service.Status().GuestURL != ""
	})
	pairLink(t, client, service.Status().GuestURL)
}

type closeNotifyingListener struct {
	net.Listener
	closed    chan struct{}
	closeOnce sync.Once
}

func (l *closeNotifyingListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.closed) })
	return err
}

func TestDroppingAVanishedLANListenerKeepsPairings(t *testing.T) {
	service, client, _, _ := guestServiceConfigured(t, func(service *Service) {
		service.lanPoll = 20 * time.Millisecond
	}, true)
	base := pairLink(t, client, service.Status().GuestURL)
	// A real listener labelled with an address the next poll no longer reports.
	raw, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &closeNotifyingListener{Listener: raw, closed: make(chan struct{})}
	vanished := &phoneListener{listener: wrapped, address: net.ParseIP("192.0.2.7")}
	service.mu.Lock()
	service.running.listeners = append(service.running.listeners, vanished)
	service.running.serve(vanished)
	service.mu.Unlock()
	waitForCondition(t, 2*time.Second, "vanished listener to close", func() bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return !hasLANListener(service.running.listeners, vanished.address)
	})
	select {
	case <-wrapped.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("vanished listener was not closed")
	}
	waitForCondition(t, 2*time.Second, "dialing the vanished listener to fail", func() bool {
		conn, err := net.DialTimeout("tcp4", raw.Addr().String(), 20*time.Millisecond)
		if err != nil {
			return true
		}
		_ = conn.Close()
		return false
	})
	var state stateSnapshot
	phoneGet(t, client, base+"api/state", &state)
	if service.Status().GuestURL == "" {
		t.Fatal("closing one LAN listener ended the guest session")
	}
}

func TestStateHookReceivesGuestSessionOpenedBeforeSubscribing(t *testing.T) {
	service, _, _ := guestService(t)
	var got model.PhoneRemoteStatus
	service.SetStateHook(func(status model.PhoneRemoteStatus) { got = status })
	if got.GuestURL == "" || got.GuestURL != service.Status().GuestURL {
		t.Fatal("a late subscriber did not receive the restored guest QR")
	}
}
