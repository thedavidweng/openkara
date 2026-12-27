package catalog

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

func TestArtworkIdentityAndPathMatchTauri(t *testing.T) {
	key := artworkKey("fixture", "https://example.com/art.jpg?a=1&b=2", nil)
	identity := []byte(`["fixture","https://example.com/art.jpg?a=1&b=2",{}]`)
	sum := sha256.Sum256(identity)
	if want := hex.EncodeToString(sum[:]); key != want {
		t.Fatalf("artwork key = %q, want %q", key, want)
	}
	cache := NewArtworkCache(t.TempDir(), 2, nil)
	registered := cache.Register("fixture", "https://example.com/art.jpg?a=1&b=2", nil)
	got, ok := ParseArtworkURL(registered)
	if !ok || got != key {
		t.Fatalf("registered artwork URL %q", registered)
	}
	cache.mu.Lock()
	entry := cache.entries[got]
	cache.mu.Unlock()
	if entry == nil || entry.Path != filepath.Join(cache.dir, got+".img") {
		t.Fatalf("artwork entry %#v", entry)
	}
}

func startArtworkRebindingDNS(t *testing.T, sequences map[string][]net.IP) {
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
			resp := buildArtworkDNSResponse(buf[:n], sequences, &mu, counts)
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

func buildArtworkDNSResponse(req []byte, sequences map[string][]net.IP, mu *sync.Mutex, counts map[string]int) []byte {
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
	resp = append(resp, req[0], req[1])
	resp = append(resp, 0x81, 0x80)
	resp = append(resp, 0, 1)
	ansCountPos := len(resp)
	resp = append(resp, 0, 0)
	resp = append(resp, 0, 0, 0, 0)
	resp = append(resp, req[12:qend]...)

	if qtype != 1 {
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
	resp[ansCountPos+1] = 1
	resp = append(resp, 0xc0, 0x0c)
	resp = append(resp, 0, 1, 0, 1)
	resp = append(resp, 0, 0, 0, 0)
	resp = append(resp, 0, 4, ip4[0], ip4[1], ip4[2], ip4[3])
	return resp
}

type failingRoundTripper struct {
	called atomic.Int32
}

func (f *failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	f.called.Add(1)
	return nil, errors.New("transport should not have been called")
}

func TestNewArtworkCacheConfiguresSecureTransport(t *testing.T) {
	assertSecure := func(t *testing.T, cache *ArtworkCache) {
		t.Helper()
		if cache.client == nil || cache.client == http.DefaultClient {
			t.Fatal("artwork cache must use a dedicated *http.Client, not http.DefaultClient")
		}
		if cache.client.Transport == nil || cache.client.Transport == http.DefaultTransport {
			t.Fatal("artwork client.Transport must use a dedicated hardened transport, not http.DefaultTransport")
		}
		if cache.client.CheckRedirect == nil {
			t.Fatal("artwork client.CheckRedirect must be set")
		}
	}

	assertSecure(t, NewArtworkCache(t.TempDir(), 10, nil))

	svc, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{}})
	if err != nil {
		t.Fatal(err)
	}
	assertSecure(t, svc.artwork)
}

func TestArtworkCacheLoadsSuccessfullyThroughDefaultClient(t *testing.T) {
	var hits atomic.Int32
	var seenHeader atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seenHeader.Store(r.Header.Get("X-Artwork-Token"))
		w.Header().Set("content-type", "image/png")
		_, _ = w.Write([]byte("png-bytes-default-client"))
	}))
	t.Cleanup(srv.Close)

	// 1. Direct NewArtworkCache(..., nil) using the default shared client.
	cache := NewArtworkCache(t.TempDir(), 10, nil)
	cache.allowLoopback = true
	reg := cache.Register("test-plugin", srv.URL+"/cover.png", map[string]string{"X-Artwork-Token": "ok"})
	data, mime, err := cache.Load(context.Background(), reg)
	if err != nil {
		t.Fatalf("ArtworkCache.Load failed through default client: %v", err)
	}
	if string(data) != "png-bytes-default-client" || mime != "image/png" {
		t.Fatalf("got (%q, %q), want (%q, %q)", data, mime, "png-bytes-default-client", "image/png")
	}
	if got, _ := seenHeader.Load().(string); got != "ok" {
		t.Fatalf("X-Artwork-Token = %q, want %q", got, "ok")
	}
	// Second load must be served from disk cache without hitting the server again.
	data2, mime2, err := cache.Load(context.Background(), reg)
	if err != nil || string(data2) != "png-bytes-default-client" || mime2 != "image/png" {
		t.Fatalf("cached load got (%q, %q, %v)", data2, mime2, err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("artwork server hits = %d, want 1", got)
	}

	// 2. Through catalog.New with opts.HTTP == nil and AllowLoopbackHTTP == true.
	svc, err := New(Options{
		DataRoot:          t.TempDir(),
		Source:            &fakeSource{},
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	svcReg := svc.artwork.Register("test-plugin", srv.URL+"/cover-svc.png", nil)
	svcData, svcMIME, err := svc.artwork.Load(context.Background(), svcReg)
	if err != nil {
		t.Fatalf("catalog.New artwork Load failed through default client: %v", err)
	}
	if string(svcData) != "png-bytes-default-client" || svcMIME != "image/png" {
		t.Fatalf("catalog.New artwork got (%q, %q)", svcData, svcMIME)
	}
}

func TestArtworkCacheBlocksDNSRebindingToLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("content-type", "image/png")
		_, _ = w.Write([]byte("loopback-secret"))
	}))
	t.Cleanup(srv.Close)

	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}

	startArtworkRebindingDNS(t, map[string][]net.IP{
		"rebind-art.test": {net.IPv4(93, 184, 216, 34), net.IPv4(127, 0, 0, 1)},
	})

	// Simulate an initial public DNS resolution before the fetch rebinds to loopback.
	initialIPs, err := net.DefaultResolver.LookupIP(context.Background(), "ip", "rebind-art.test")
	if err != nil || len(initialIPs) != 1 || !sourcehost.PublicIP(initialIPs[0]) {
		t.Fatalf("initial DNS lookup = (%v, %v), want single public IP", initialIPs, err)
	}

	cache := NewArtworkCache(t.TempDir(), 10, nil)
	reg := cache.Register("test-plugin", fmt.Sprintf("https://rebind-art.test:%s/marker", port), nil)
	_, _, err = cache.Load(context.Background(), reg)
	if err == nil {
		t.Fatal("expected ArtworkCache.Load to fail on DNS rebinding to loopback")
	}
	if !strings.Contains(err.Error(), "non-public address") {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("loopback HTTP server received %d requests via DNS rebinding, want 0", got)
	}
}

func TestArtworkCacheRejectsNonPublicIPsSchemesAndUserinfoBeforeTransport(t *testing.T) {
	rt := &failingRoundTripper{}
	cache := NewArtworkCache(t.TempDir(), 10, &http.Client{Transport: rt})

	cases := []struct {
		name    string
		url     string
		headers map[string]string
	}{
		{name: "cgnat_http", url: "http://100.64.0.1/cgnat-marker"},
		{name: "cgnat_https", url: "https://100.64.0.1/cgnat-marker"},
		{name: "this_network", url: "https://0.0.0.1/img"},
		{name: "ietf_protocol", url: "https://192.0.0.1/img"},
		{name: "benchmarking", url: "https://198.18.0.1/img"},
		{name: "doc_ipv6", url: "https://[2001:db8::1]/img"},
		{name: "loopback", url: "https://127.0.0.1/img"},
		{name: "local_hostname", url: "https://printer.local/img"},
		{name: "plain_http_public", url: "http://93.184.216.34/img"},
		{name: "file_scheme", url: "file:///etc/passwd"},
		{name: "ftp_scheme", url: "ftp://93.184.216.34/img"},
		{name: "userinfo", url: "https://user:pass@93.184.216.34/img"},
		{name: "forbidden_header", url: "https://cdn.example.com/img.png", headers: map[string]string{"Sec-Test-Forbidden": "1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := cache.Register("test-plugin", tc.url, tc.headers)
			_, _, err := cache.Load(context.Background(), reg)
			if err == nil {
				t.Fatalf("expected %q to be rejected", tc.url)
			}
		})
	}
	if got := rt.called.Load(); got != 0 {
		t.Fatalf("transport was called %d times, want 0", got)
	}
}

func TestArtworkCacheRejectsRedirectsToNonPublicIPsSchemesAndUserinfo(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{name: "cgnat", target: "https://100.64.0.1/cgnat"},
		{name: "link_local", target: "https://169.254.169.254/latest/meta-data"},
		{name: "reserved_ipv6", target: "https://[2001:db8::1]/img"},
		{name: "local_hostname", target: "https://printer.local/img"},
		{name: "file_scheme", target: "file:///etc/passwd"},
		{name: "userinfo", target: "https://user:pass@93.184.216.34/img"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, tc.target, http.StatusFound)
			}))
			t.Cleanup(srv.Close)

			cache := NewArtworkCache(t.TempDir(), 10, nil)
			cache.allowLoopback = true
			reg := cache.Register("test-plugin", srv.URL+"/redirect", nil)
			_, _, err := cache.Load(context.Background(), reg)
			if err == nil {
				t.Fatalf("expected redirect to %q to be rejected", tc.target)
			}
		})
	}
}

func installArtworkTestPlugin(t *testing.T, host *sourcehost.Host, sourceID string, resourceOrigins, mediaOrigins []string, sourceJS string) {
	t.Helper()
	manifest := model.SourceManifest{
		ManifestVersion:        1,
		PackageID:              "org.test." + sourceID,
		Publisher:              "org.test",
		SourceID:               sourceID,
		Version:                "1.0.0",
		MinimumHostVersion:     "0.1.0",
		Protocol:               model.ProtocolDeclaration{Majors: []uint32{2}, Minor: 0},
		Runtime:                model.RuntimeRequirement{Kind: "openkara-js", Major: 1},
		Entry:                  "source.mjs",
		Name:                   "Artwork Test Source",
		Description:            "test",
		License:                "MIT",
		Capabilities:           []string{"playlists", "track_details"},
		Authentication:         map[string]any{"flow": "plugin", "presentations": []string{"text"}},
		RequiresAuthentication: []string{},
		ResourceOrigins:        resourceOrigins,
		MediaOrigins:           mediaOrigins,
	}

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"package/manifest.json", manifestJSON},
		{"package/" + manifest.Entry, []byte(sourceJS)},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: file.path, Mode: 0o644, Size: int64(len(file.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(file.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(tarBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	pkg := gzBuf.Bytes()
	sum := sha512.Sum512(pkg)

	mux := http.NewServeMux()
	mux.HandleFunc("/package.tgz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pkg)
	})
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		doc := map[string]any{
			"format_version": 1,
			"registry_id":    "org.test.registry",
			"display_name":   "Test Registry",
			"homepage":       "https://example.org",
			"packages": []any{map[string]any{
				"package_id":  manifest.PackageID,
				"source_id":   manifest.SourceID,
				"name":        manifest.Name,
				"description": manifest.Description,
				"license":     manifest.License,
				"versions": []any{map[string]any{
					"version":              manifest.Version,
					"protocol_majors":      []int{2},
					"minimum_host_version": manifest.MinimumHostVersion,
					"size":                 len(pkg),
					"integrity":            "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
					"urls":                 []string{base + "/package.tgz"},
					"resource_origins":     manifest.ResourceOrigins,
					"media_origins":        manifest.MediaOrigins,
					"capabilities":         manifest.Capabilities,
				}},
			}},
		}
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	regServer := httptest.NewServer(mux)
	t.Cleanup(regServer.Close)

	ctx := context.Background()
	if _, err := host.AddRegistry(ctx, regServer.URL+"/registry.json"); err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	if err := host.InstallSource(ctx, "org.test.registry", manifest.PackageID, manifest.Version, nil); err != nil {
		t.Fatalf("InstallSource: %v", err)
	}
	if err := host.SetSourceEnabled(ctx, sourceID, true); err != nil {
		t.Fatalf("SetSourceEnabled: %v", err)
	}
}

func TestArtworkEnforcesManifestOriginsAndHeaders(t *testing.T) {
	var undeclaredHits atomic.Int32
	undeclaredServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		undeclaredHits.Add(1)
		w.Header().Set("content-type", "image/png")
		_, _ = w.Write([]byte("undeclared-secret"))
	}))
	t.Cleanup(undeclaredServer.Close)

	var seenReferer, seenUA atomic.Value
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenReferer.Store(r.Header.Get("Referer"))
		seenUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("content-type", "image/png")
		_, _ = w.Write([]byte("media-origin-cover"))
	}))
	t.Cleanup(mediaServer.Close)

	allowedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cover-allowed":
			w.Header().Set("content-type", "image/png")
			_, _ = w.Write([]byte("resource-origin-cover"))
		case "/cover-after-disable":
			w.Header().Set("content-type", "image/png")
			_, _ = w.Write([]byte("should-not-load-disabled"))
		case "/redirect-to-undeclared":
			http.Redirect(w, r, undeclaredServer.URL+"/cover-redirect", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(allowedServer.Close)

	pluginJS := fmt.Sprintf(`export default {
  describe() {
    return {
      protocol: { major: 2, minor: 0 },
      source_id: "art-plugin",
      package_id: "org.test.art-plugin",
      package_version: "1.0.0",
      session: { state: "signed_in", account: { id: "u1", display_name: "User" } }
    };
  },
  liked_tracks() {
    return {
      items: [
        {
          id: "track-allowed",
          title: "Allowed Resource Origin",
          artists: ["Artist"],
          artwork: { url: %q, headers: {} }
        },
        {
          id: "track-media",
          title: "Allowed Media Origin",
          artists: ["Artist"],
          artwork: { url: %q, headers: { "Referer": %q, "User-Agent": "OpenKara/Test" } }
        },
        {
          id: "track-direct",
          title: "Direct Undeclared Origin",
          artists: ["Artist"],
          artwork: { url: %q, headers: { "X-Marker": "direct" } }
        },
        {
          id: "track-redirect",
          title: "Redirect To Undeclared Origin",
          artists: ["Artist"],
          artwork: { url: %q, headers: {} }
        },
        {
          id: "track-bad-header",
          title: "Disallowed Header On Allowed Origin",
          artists: ["Artist"],
          artwork: { url: %q, headers: { "X-Marker": "forbidden" } }
        },
        {
          id: "track-disable",
          title: "Loaded After Disable",
          artists: ["Artist"],
          artwork: { url: %q, headers: {} }
        }
      ],
      next_cursor: null
    };
  }
};`,
		allowedServer.URL+"/cover-allowed",
		mediaServer.URL+"/cover-media",
		allowedServer.URL+"/track/media",
		undeclaredServer.URL+"/cover-direct",
		allowedServer.URL+"/redirect-to-undeclared",
		allowedServer.URL+"/cover-allowed",
		allowedServer.URL+"/cover-after-disable",
	)

	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:          filepath.Join(t.TempDir(), "streaming-sources"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	installArtworkTestPlugin(t, host, "art-plugin", []string{allowedServer.URL}, []string{mediaServer.URL}, pluginJS)

	svc, err := New(Options{
		DataRoot:          t.TempDir(),
		Source:            host,
		Host:              host,
		MediaClient:       host,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	listing, err := svc.Browse(ctx, "art-plugin", nil)
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	byID := map[string]model.StreamingTrack{}
	for _, tr := range listing.Tracks {
		byID[tr.RemoteTrackID] = tr
	}

	// Direct undeclared artwork URL must be dropped at registration.
	if directTrack := byID["track-direct"]; directTrack.CoverURL != nil {
		_, _ = svc.Artwork(ctx, *directTrack.CoverURL)
		t.Fatalf("expected direct undeclared artwork CoverURL to be nil, got %q", *directTrack.CoverURL)
	}
	// Disallowed custom header on allowed origin must also be dropped at registration.
	if badHeaderTrack := byID["track-bad-header"]; badHeaderTrack.CoverURL != nil {
		t.Fatalf("expected artwork with disallowed header CoverURL to be nil, got %q", *badHeaderTrack.CoverURL)
	}
	// Redirect from allowed origin to undeclared origin must fail on load with 0 hits to undeclaredServer.
	if redirectTrack := byID["track-redirect"]; redirectTrack.CoverURL != nil {
		if _, err := svc.Artwork(ctx, *redirectTrack.CoverURL); err == nil {
			t.Fatal("expected redirect to undeclared origin to fail")
		}
	} else {
		t.Fatal("expected track-redirect to have a registered CoverURL before redirect check")
	}
	// Even if an undeclared URL is registered directly in ArtworkCache, Load must still reject it.
	directReg := svc.artwork.Register("art-plugin", undeclaredServer.URL+"/cover-bypass", nil)
	if _, err := svc.Artwork(ctx, directReg); err == nil {
		t.Fatal("expected direct ArtworkCache.Register to undeclared origin to be rejected on Load")
	}
	if got := undeclaredHits.Load(); got != 0 {
		t.Fatalf("undeclaredServer received %d requests, want 0", got)
	}

	// Declared resource_origins artwork loads normally.
	allowedTrack := byID["track-allowed"]
	if allowedTrack.CoverURL == nil {
		t.Fatal("expected track-allowed CoverURL to be non-nil")
	}
	data, err := svc.Artwork(ctx, *allowedTrack.CoverURL)
	if err != nil {
		t.Fatalf("expected track-allowed artwork to load, got %v", err)
	}
	if string(data) != "resource-origin-cover" {
		t.Fatalf("track-allowed artwork = %q, want %q", data, "resource-origin-cover")
	}

	// Declared media_origins artwork loads normally with allowlisted headers.
	mediaTrack := byID["track-media"]
	if mediaTrack.CoverURL == nil {
		t.Fatal("expected track-media CoverURL to be non-nil")
	}
	mediaData, err := svc.Artwork(ctx, *mediaTrack.CoverURL)
	if err != nil {
		t.Fatalf("expected track-media artwork to load, got %v", err)
	}
	if string(mediaData) != "media-origin-cover" {
		t.Fatalf("track-media artwork = %q, want %q", mediaData, "media-origin-cover")
	}
	if got, _ := seenReferer.Load().(string); got != allowedServer.URL+"/track/media" {
		t.Fatalf("Referer = %q, want %q", got, allowedServer.URL+"/track/media")
	}
	if got, _ := seenUA.Load().(string); got != "OpenKara/Test" {
		t.Fatalf("User-Agent = %q, want %q", got, "OpenKara/Test")
	}

	// Disabling the source after registration must fail closed for uncached artwork
	// while still serving already disk-cached artwork.
	disableTrack := byID["track-disable"]
	if disableTrack.CoverURL == nil {
		t.Fatal("expected track-disable CoverURL to be non-nil")
	}
	if err := host.SetSourceEnabled(ctx, "art-plugin", false); err != nil {
		t.Fatalf("SetSourceEnabled(false): %v", err)
	}
	if _, err := svc.Artwork(ctx, *disableTrack.CoverURL); err == nil {
		t.Fatal("expected uncached artwork load for disabled source to fail closed")
	}
	cachedData, err := svc.Artwork(ctx, *allowedTrack.CoverURL)
	if err != nil || string(cachedData) != "resource-origin-cover" {
		t.Fatalf("expected disk-cached artwork to remain readable after disable, got (%q, %v)", cachedData, err)
	}
}
