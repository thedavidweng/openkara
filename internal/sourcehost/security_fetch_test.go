package sourcehost

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

func newTestHostWithMediaSource(t *testing.T, sourceID string, resourceOrigins, mediaOrigins []string, allowLoopback bool) *Host {
	t.Helper()
	h, err := New(Options{
		DataRoot:          filepath.Join(t.TempDir(), "streaming-sources"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: allowLoopback,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.state.Sources[sourceID] = storedSource{
		Enabled: true,
		Active: &storedRelease{
			Manifest: model.SourceManifest{
				SourceID:        sourceID,
				PackageID:       "org.openkara." + sourceID,
				Version:         "1.0.0",
				ResourceOrigins: resourceOrigins,
				MediaOrigins:    mediaOrigins,
			},
		},
	}
	h.mu.Unlock()
	return h
}

func TestHostValidateMediaRequestAndClientPolicy(t *testing.T) {
	h := newTestHostWithMediaSource(
		t,
		"plugin",
		[]string{"https://api.example.com"},
		[]string{"https://cdn.example.com"},
		false,
	)

	// Compliant media origin + permitted headers pass validation.
	if err := h.ValidateMediaRequest("plugin", "https://cdn.example.com/audio.flac", map[string]string{
		"Authorization": "Bearer secret",
		"Referer":       "https://api.example.com/track/1",
	}); err != nil {
		t.Fatalf("expected valid media request to pass, got %v", err)
	}

	rejected := []struct {
		name    string
		url     string
		headers map[string]string
	}{
		{"plain http public", "http://cdn.example.com/audio.flac", nil},
		{"loopback http", "http://127.0.0.1:8080/secret", nil},
		{"loopback https", "https://127.0.0.1/secret", nil},
		{"loopback ipv6", "https://[::1]/secret", nil},
		{"localhost", "https://localhost/secret", nil},
		{"local suffix", "https://printer.local/secret", nil},
		{"rfc1918 10/8", "https://10.0.0.1/secret", nil},
		{"rfc1918 172.16/12", "https://172.16.0.5/secret", nil},
		{"rfc1918 192.168/16", "https://192.168.1.1/secret", nil},
		{"link-local metadata", "https://169.254.169.254/latest/meta-data", nil},
		{"userinfo", "https://user:pass@cdn.example.com/audio.flac", nil},
		{"unapproved https origin", "https://evil.example.com/audio.flac", nil},
		{"resource origin not in media_origins", "https://api.example.com/audio.flac", nil},
		{"forbidden Sec header", "https://cdn.example.com/audio.flac", map[string]string{"Sec-Test-Forbidden": "1"}},
		{"forbidden Proxy header", "https://cdn.example.com/audio.flac", map[string]string{"Proxy-Authorization": "Basic x"}},
		{"forbidden Host header", "https://cdn.example.com/audio.flac", map[string]string{"Host": "internal.example"}},
		{"forbidden Connection header", "https://cdn.example.com/audio.flac", map[string]string{"Connection": "keep-alive"}},
		{"non-https Referer", "https://cdn.example.com/audio.flac", map[string]string{"Referer": "http://127.0.0.1/"}},
		{"crlf header value", "https://cdn.example.com/audio.flac", map[string]string{"X-Test": "a\r\nb"}},
		{"duplicate case-insensitive header", "https://cdn.example.com/audio.flac", map[string]string{"X-Test": "1", "x-test": "2"}},
	}

	client, err := h.MediaClient("plugin")
	if err != nil {
		t.Fatalf("MediaClient: %v", err)
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			if err := h.ValidateMediaRequest("plugin", tc.url, tc.headers); err == nil {
				t.Fatalf("ValidateMediaRequest(%q, %v) succeeded, want error", tc.url, tc.headers)
			}
			req, err := http.NewRequest(http.MethodGet, tc.url, nil)
			if err != nil {
				return
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if res, err := client.Do(req); err == nil {
				res.Body.Close()
				t.Fatalf("client.Do(%q, %v) succeeded, want error", tc.url, tc.headers)
			}
		})
	}
}

func TestHostMediaClientBlocksRedirectsAndStripsCrossOriginCredentials(t *testing.T) {
	var forbiddenHits atomic.Int32
	forbiddenTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forbiddenHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer forbiddenTarget.Close()

	var authSeen, cookieSeen, musicSeen atomic.Value
	approvedSecond := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authSeen.Store(r.Header.Get("Authorization"))
		musicSeen.Store(r.Header.Get("Music-User-Token"))
		cookieSeen.Store(r.Header.Get("Cookie"))
		_, _ = w.Write([]byte("ok"))
	}))
	defer approvedSecond.Close()

	approvedFirst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-unapproved":
			http.Redirect(w, r, forbiddenTarget.URL+"/secret", http.StatusFound)
		case "/redirect-approved":
			http.Redirect(w, r, approvedSecond.URL+"/media", http.StatusFound)
		default:
			_, _ = w.Write([]byte("direct"))
		}
	}))
	defer approvedFirst.Close()

	// AllowLoopbackHTTP: true so our local httptest origins can be declared as
	// approved media_origins while testing origin enforcement and credential stripping.
	h := newTestHostWithMediaSource(
		t,
		"plugin",
		nil,
		[]string{approvedFirst.URL, approvedSecond.URL},
		true,
	)
	client, err := h.MediaClient("plugin")
	if err != nil {
		t.Fatal(err)
	}

	// Redirect to an unapproved loopback server must be rejected with 0 hits.
	req, err := http.NewRequest(http.MethodGet, approvedFirst.URL+"/redirect-unapproved", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := client.Do(req); err == nil {
		res.Body.Close()
		t.Fatal("expected redirect to unapproved origin to fail")
	}
	if hits := forbiddenHits.Load(); hits != 0 {
		t.Fatalf("forbidden redirect target received %d hits, want 0", hits)
	}

	// Cross-origin redirect between two approved origins must strip credentials.
	req, err = http.NewRequest(http.MethodGet, approvedFirst.URL+"/redirect-approved", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer top-secret")
	req.Header.Set("Music-User-Token", "fixture")
	req.Header.Set("Cookie", "session=abc")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("approved cross-origin redirect failed: %v", err)
	}
	res.Body.Close()
	if got, _ := authSeen.Load().(string); got != "" {
		t.Fatalf("Authorization leaked across origins: %q", got)
	}
	if got, _ := musicSeen.Load().(string); got != "" {
		t.Fatal("Music-User-Token leaked across origins")
	}
	if got, _ := cookieSeen.Load().(string); got != "" {
		t.Fatalf("Cookie leaked across origins: %q", got)
	}

	// A → B → B: the second hop stays on B, but Go re-copies the initial headers,
	// so B must still not receive credentials that left the original origin.
	var chainMusic []string
	var chainSecond *httptest.Server
	chainSecond = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chainMusic = append(chainMusic, r.Header.Get("Music-User-Token"))
		if r.URL.Path == "/first" {
			http.Redirect(w, r, chainSecond.URL+"/second", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer chainSecond.Close()
	chainFirst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, chainSecond.URL+"/first", http.StatusFound)
	}))
	defer chainFirst.Close()
	chainHost := newTestHostWithMediaSource(t, "plugin", nil, []string{chainFirst.URL, chainSecond.URL}, true)
	chainClient, err := chainHost.MediaClient("plugin")
	if err != nil {
		t.Fatal(err)
	}
	req, err = http.NewRequest(http.MethodGet, chainFirst.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Music-User-Token", "fixture")
	res, err = chainClient.Do(req)
	if err != nil {
		t.Fatalf("A to B to B redirect failed: %v", err)
	}
	res.Body.Close()
	if len(chainMusic) != 2 {
		t.Fatalf("second origin received %d requests, want 2", len(chainMusic))
	}
	for i, got := range chainMusic {
		if got != "" {
			t.Fatalf("Music-User-Token leaked to second origin on request %d: %q", i+1, got)
		}
	}

	// With AllowLoopbackHTTP disabled (production default), even a declared loopback
	// origin must be rejected with 0 hits.
	prodHost := newTestHostWithMediaSource(t, "plugin", nil, []string{forbiddenTarget.URL}, false)
	prodClient, err := prodHost.MediaClient("plugin")
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodGet, forbiddenTarget.URL+"/direct", nil)
	if res, err := prodClient.Do(req); err == nil {
		res.Body.Close()
		t.Fatal("expected production client to reject loopback HTTP")
	}
	if hits := forbiddenHits.Load(); hits != 0 {
		t.Fatalf("loopback server received %d hits under production policy, want 0", hits)
	}
}

func startRebindingDNSServer(t *testing.T, sequences map[string][]net.IP) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}

	var mu sync.Mutex
	counts := map[string]int{}

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 512)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			resp := buildDNSResponse(buf[:n], sequences, &mu, counts)
			if resp != nil {
				_, _ = pc.WriteTo(resp, addr)
			}
		}
	}()

	origPreferGo := net.DefaultResolver.PreferGo
	origDial := net.DefaultResolver.Dial
	net.DefaultResolver.PreferGo = true
	net.DefaultResolver.Dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "udp", pc.LocalAddr().String())
	}
	t.Cleanup(func() {
		net.DefaultResolver.PreferGo = origPreferGo
		net.DefaultResolver.Dial = origDial
		_ = pc.Close()
		<-done
	})
}

func buildDNSResponse(req []byte, sequences map[string][]net.IP, mu *sync.Mutex, counts map[string]int) []byte {
	// Parse single question starting at byte 12.
	off := 12
	var labels []string
	for off < len(req) {
		l := int(req[off])
		off++
		if l == 0 {
			break
		}
		if off+l > len(req) {
			return nil
		}
		labels = append(labels, string(req[off:off+l]))
		off += l
	}
	if off+4 > len(req) {
		return nil
	}
	qtype := binary.BigEndian.Uint16(req[off : off+2])
	qend := off + 4
	name := strings.ToLower(strings.Join(labels, "."))

	resp := make([]byte, 0, qend+16)
	resp = append(resp, req[0], req[1]) // ID
	resp = append(resp, 0x81, 0x80)     // Standard response, recursion available, NOERROR
	resp = append(resp, 0, 1)           // QDCOUNT = 1
	ansCountPos := len(resp)
	resp = append(resp, 0, 0)       // ANCOUNT placeholder
	resp = append(resp, 0, 0, 0, 0) // NSCOUNT = 0, ARCOUNT = 0
	resp = append(resp, req[12:qend]...)

	if qtype != 1 { // Only answer A queries; return empty NOERROR for AAAA etc.
		return resp
	}
	seq, ok := sequences[name]
	if !ok || len(seq) == 0 {
		return resp
	}
	mu.Lock()
	idx := counts[name]
	counts[name] = idx + 1
	mu.Unlock()
	if idx >= len(seq) {
		idx = len(seq) - 1
	}
	ip4 := seq[idx].To4()
	if ip4 == nil {
		return resp
	}
	resp[ansCountPos+1] = 1                                   // ANCOUNT = 1
	resp = append(resp, 0xc0, 0x0c)                           // Pointer to question name
	resp = append(resp, 0, 1, 0, 1)                           // TYPE A, CLASS IN
	resp = append(resp, 0, 0, 0, 0)                           // TTL 0
	resp = append(resp, 0, 4, ip4[0], ip4[1], ip4[2], ip4[3]) // RDLENGTH 4 + IPv4
	return resp
}

func TestNewConfiguresSecureTransport(t *testing.T) {
	host, err := New(Options{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	client, ok := host.http.(*http.Client)
	if !ok {
		t.Fatalf("host.http = %T, want *http.Client", host.http)
	}
	if client == http.DefaultClient {
		t.Fatal("host.http must not use http.DefaultClient")
	}
	if client.CheckRedirect == nil {
		t.Fatal("host.http.CheckRedirect must be set")
	}
	rt, ok := client.Transport.(secureRoundTripper)
	if !ok {
		t.Fatalf("client.Transport = %T, want secureRoundTripper", client.Transport)
	}
	transport, ok := rt.base.(*http.Transport)
	if !ok || transport == nil {
		t.Fatalf("secureRoundTripper.base = %T, want dedicated *http.Transport", rt.base)
	}
	if transport == http.DefaultTransport {
		t.Fatal("client.Transport must not use http.DefaultTransport")
	}
	if transport != host.mediaTransport {
		t.Fatal("host.http must share host.mediaTransport")
	}
	if transport.Proxy != nil {
		t.Fatal("client.Transport.Proxy must be nil")
	}
	if transport.DialContext == nil {
		t.Fatal("client.Transport.DialContext must be set")
	}
}

func TestAddRegistrySucceedsThroughDefaultClient(t *testing.T) {
	fixture := startRegistry(t, `export default {};`, nil)

	host, err := New(Options{
		DataRoot:          filepath.Join(t.TempDir(), "streaming-sources"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	registryURL := fixture.server.URL + "/registry.json"
	registries, err := host.AddRegistry(context.Background(), registryURL)
	if err != nil {
		t.Fatalf("AddRegistry failed through default client: %v", err)
	}
	var found bool
	for _, reg := range registries {
		if reg.URL != registryURL {
			continue
		}
		found = true
		if reg.LastError != nil {
			t.Fatalf("registry recorded unexpected error: %+v", reg.LastError)
		}
		if reg.RegistryID != fixture.registryID || reg.DisplayName != "Test Registry" || reg.RefreshedAt == nil {
			t.Fatalf("unexpected registry payload: %+v", reg)
		}
	}
	if !found {
		t.Fatalf("added registry %q not found in list", registryURL)
	}

	// Also verify a valid redirect through the default client succeeds. A
	// second host is required because adding the same registry ID under a
	// second URL is rejected as an identity conflict by design.
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, registryURL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	host, err = New(Options{
		DataRoot:          filepath.Join(t.TempDir(), "streaming-sources"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	redirectURL := redirector.URL + "/redirect.json"
	registries, err = host.AddRegistry(context.Background(), redirectURL)
	if err != nil {
		t.Fatalf("AddRegistry via redirect failed: %v", err)
	}
	found = false
	for _, reg := range registries {
		if reg.URL != redirectURL {
			continue
		}
		found = true
		if reg.LastError != nil {
			t.Fatalf("redirected registry recorded unexpected error: %+v", reg.LastError)
		}
		if reg.RegistryID != fixture.registryID || reg.DisplayName != "Test Registry" || reg.RefreshedAt == nil {
			t.Fatalf("unexpected redirected registry payload: %+v", reg)
		}
	}
	if !found {
		t.Fatalf("redirected registry %q not found in list", redirectURL)
	}
}

func TestAddRegistryBlocksDNSRebindingToLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	var dialHits atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			dialHits.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })

	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	startRebindingDNSServer(t, map[string][]net.IP{
		"rebind-reg.test": {net.IPv4(93, 184, 216, 34), net.IPv4(127, 0, 0, 1)},
	})

	// Simulate an initial public DNS resolution before the fetch rebinds to loopback.
	initialIPs, err := net.DefaultResolver.LookupIP(context.Background(), "ip", "rebind-reg.test")
	if err != nil || len(initialIPs) != 1 || !PublicIP(initialIPs[0]) {
		t.Fatalf("initial DNS lookup = (%v, %v), want single public IP", initialIPs, err)
	}

	host, err := New(Options{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	registryURL := fmt.Sprintf("https://rebind-reg.test:%s/registry.json", port)
	registries, err := host.AddRegistry(context.Background(), registryURL)
	if err != nil {
		t.Fatalf("AddRegistry returned unexpected error: %v", err)
	}
	if got := dialHits.Load(); got != 0 {
		t.Fatalf("loopback listener received %d connections via DNS rebinding, want 0", got)
	}
	var found bool
	for _, reg := range registries {
		if reg.URL == registryURL {
			found = true
			if reg.LastError == nil || !strings.Contains(reg.LastError.Message, "non-public address") {
				t.Fatalf("expected non-public address error on registry, got %+v", reg.LastError)
			}
		}
	}
	if !found {
		t.Fatalf("added registry %q not found in list", registryURL)
	}
}

func TestFetchBytesBlocksRedirectToNonPublicIP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://100.64.0.1/registry.json", http.StatusFound)
	}))
	t.Cleanup(server.Close)

	host := newTestHost(t)
	_, err := host.fetchBytes(context.Background(), server.URL+"/start", 1024)
	if err == nil {
		t.Fatal("expected redirect to CGNAT 100.64.0.1 to be rejected")
	}
}

func TestHostSharesHardenedTransportAcrossHTTPAndMediaClient(t *testing.T) {
	h := newTestHostWithMediaSource(t, "plugin", nil, []string{"https://cdn.example.com"}, false)

	httpClient, ok := h.http.(*http.Client)
	if !ok || httpClient == nil {
		t.Fatalf("host.http = %T, want *http.Client", h.http)
	}
	if httpClient == http.DefaultClient {
		t.Fatal("host.http must not use http.DefaultClient")
	}
	httpRT, ok := httpClient.Transport.(secureRoundTripper)
	if !ok {
		t.Fatalf("host.http.Transport = %T, want secureRoundTripper", httpClient.Transport)
	}
	transport, ok := httpRT.base.(*http.Transport)
	if !ok || transport == nil {
		t.Fatalf("host.http.Transport base = %T, want *http.Transport", httpRT.base)
	}
	if transport == http.DefaultTransport {
		t.Fatal("host.http.Transport must not use http.DefaultTransport")
	}
	if transport != h.mediaTransport {
		t.Fatal("host.http.Transport should share host.mediaTransport")
	}
	if transport.Proxy != nil {
		t.Fatal("shared transport Proxy must be nil")
	}
	if transport.DialContext == nil {
		t.Fatal("shared transport DialContext must be set")
	}

	mediaClient, err := h.MediaClient("plugin")
	if err != nil {
		t.Fatalf("MediaClient: %v", err)
	}
	rt, ok := mediaClient.Transport.(secureRoundTripper)
	if !ok {
		t.Fatalf("mediaClient.Transport = %T, want secureRoundTripper", mediaClient.Transport)
	}
	if rt.base != h.mediaTransport {
		t.Fatal("mediaClient transport should share host.mediaTransport")
	}

	resourceClient, err := h.ResourceClient("plugin")
	if err != nil {
		t.Fatalf("ResourceClient: %v", err)
	}
	resRT, ok := resourceClient.Transport.(secureRoundTripper)
	if !ok {
		t.Fatalf("resourceClient.Transport = %T, want secureRoundTripper", resourceClient.Transport)
	}
	if resRT.base != h.mediaTransport {
		t.Fatal("resourceClient transport should share host.mediaTransport")
	}
}

func TestHostValidateResourceRequestAndClientPolicy(t *testing.T) {
	h := newTestHostWithMediaSource(
		t,
		"plugin",
		[]string{"https://api.example.com"},
		[]string{"https://cdn.example.com"},
		false,
	)

	// Both resource_origins and media_origins are permitted with allowlisted descriptor headers.
	for _, rawURL := range []string{
		"https://api.example.com/cover.png",
		"https://cdn.example.com/cover.png",
	} {
		if err := h.ValidateResourceRequest("plugin", rawURL, map[string]string{
			"Referer":    "https://api.example.com/track/1",
			"User-Agent": "OpenKara/test",
			"Cookie":     "session=abc",
		}); err != nil {
			t.Fatalf("expected valid resource request %q to pass, got %v", rawURL, err)
		}
	}

	rejected := []struct {
		name    string
		url     string
		headers map[string]string
	}{
		{"plain http public", "http://cdn.example.com/cover.png", nil},
		{"loopback https", "https://127.0.0.1/cover.png", nil},
		{"userinfo", "https://user:pass@cdn.example.com/cover.png", nil},
		{"undeclared origin", "https://evil.example.com/cover.png", nil},
		{"arbitrary custom header", "https://cdn.example.com/cover.png", map[string]string{"X-Marker": "1"}},
		{"authorization header not allowlisted", "https://cdn.example.com/cover.png", map[string]string{"Authorization": "Bearer secret"}},
		{"forbidden Sec header", "https://cdn.example.com/cover.png", map[string]string{"Sec-Test-Forbidden": "1"}},
		{"non-https Referer", "https://cdn.example.com/cover.png", map[string]string{"Referer": "http://api.example.com/"}},
		{"crlf header value", "https://cdn.example.com/cover.png", map[string]string{"User-Agent": "ok\r\nX-Injected: 1"}},
		{"duplicate case-insensitive header", "https://cdn.example.com/cover.png", map[string]string{"Cookie": "a=1", "cookie": "b=2"}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			if err := h.ValidateResourceRequest("plugin", tc.url, tc.headers); err == nil {
				t.Fatalf("ValidateResourceRequest(%q, %v) succeeded, want error", tc.url, tc.headers)
			}
		})
	}

	// Disabled or unknown sources must fail closed.
	if err := h.ValidateResourceRequest("unknown", "https://cdn.example.com/cover.png", nil); err == nil {
		t.Fatal("expected unknown source ValidateResourceRequest to fail")
	}
	if _, err := h.ResourceClient("unknown"); err == nil {
		t.Fatal("expected unknown source ResourceClient to fail")
	}
	h.mu.Lock()
	s := h.state.Sources["plugin"]
	s.Enabled = false
	h.state.Sources["plugin"] = s
	h.mu.Unlock()
	if err := h.ValidateResourceRequest("plugin", "https://cdn.example.com/cover.png", nil); err == nil {
		t.Fatal("expected disabled source ValidateResourceRequest to fail")
	}
	if _, err := h.ResourceClient("plugin"); err == nil {
		t.Fatal("expected disabled source ResourceClient to fail")
	}
}

func TestHostResourceClientBlocksUndeclaredRedirectsAndStripsCookies(t *testing.T) {
	var undeclaredHits atomic.Int32
	undeclared := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		undeclaredHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer undeclared.Close()

	var cookieSeen atomic.Value
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookieSeen.Store(r.Header.Get("Cookie"))
		_, _ = w.Write([]byte("media-cover"))
	}))
	defer mediaServer.Close()

	resourceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-undeclared":
			http.Redirect(w, r, undeclared.URL+"/secret", http.StatusFound)
		case "/redirect-media":
			http.Redirect(w, r, mediaServer.URL+"/cover.png", http.StatusFound)
		default:
			_, _ = w.Write([]byte("resource-cover"))
		}
	}))
	defer resourceServer.Close()

	h := newTestHostWithMediaSource(
		t,
		"plugin",
		[]string{resourceServer.URL},
		[]string{mediaServer.URL},
		true,
	)
	client, err := h.ResourceClient("plugin")
	if err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodGet, resourceServer.URL+"/redirect-undeclared", nil)
	if res, err := client.Do(req); err == nil {
		res.Body.Close()
		t.Fatal("expected redirect to undeclared origin to fail")
	}
	if got := undeclaredHits.Load(); got != 0 {
		t.Fatalf("undeclared server received %d hits, want 0", got)
	}

	req, _ = http.NewRequest(http.MethodGet, resourceServer.URL+"/redirect-media", nil)
	req.Header.Set("Cookie", "session=secret")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("approved resource->media redirect failed: %v", err)
	}
	res.Body.Close()
	if got, _ := cookieSeen.Load().(string); got != "" {
		t.Fatalf("Cookie leaked across origins: %q", got)
	}
}
