package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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
