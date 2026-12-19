package sourcehost

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport == nil {
		t.Fatalf("client.Transport = %T, want dedicated *http.Transport", client.Transport)
	}
	if transport == http.DefaultTransport {
		t.Fatal("client.Transport must not use http.DefaultTransport")
	}
	if transport.Proxy != nil {
		t.Fatal("client.Transport.Proxy must be nil")
	}
	if transport.DialContext == nil {
		t.Fatal("client.Transport.DialContext must be set")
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
