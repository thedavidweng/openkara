package sourcehost

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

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

	var authSeen, cookieSeen atomic.Value
	approvedSecond := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authSeen.Store(r.Header.Get("Authorization"))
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

	// Cross-origin redirect between two approved origins must strip Authorization & Cookie.
	req, err = http.NewRequest(http.MethodGet, approvedFirst.URL+"/redirect-approved", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer top-secret")
	req.Header.Set("Cookie", "session=abc")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("approved cross-origin redirect failed: %v", err)
	}
	res.Body.Close()
	if got, _ := authSeen.Load().(string); got != "" {
		t.Fatalf("Authorization leaked across origins: %q", got)
	}
	if got, _ := cookieSeen.Load().(string); got != "" {
		t.Fatalf("Cookie leaked across origins: %q", got)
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

func TestHostSharesHardenedTransportAcrossHTTPAndMediaClient(t *testing.T) {
	h := newTestHostWithMediaSource(t, "plugin", nil, []string{"https://cdn.example.com"}, false)

	httpClient, ok := h.http.(*http.Client)
	if !ok || httpClient == nil {
		t.Fatalf("host.http = %T, want *http.Client", h.http)
	}
	if httpClient == http.DefaultClient {
		t.Fatal("host.http must not use http.DefaultClient")
	}
	transport, ok := httpClient.Transport.(*http.Transport)
	if !ok || transport == nil {
		t.Fatalf("host.http.Transport = %T, want *http.Transport", httpClient.Transport)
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
	rt, ok := mediaClient.Transport.(mediaRoundTripper)
	if !ok {
		t.Fatalf("mediaClient.Transport = %T, want mediaRoundTripper", mediaClient.Transport)
	}
	if rt.base != h.mediaTransport {
		t.Fatal("mediaClient transport should share host.mediaTransport")
	}
}
