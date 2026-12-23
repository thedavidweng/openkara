package phone

import (
	"context"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// trustedPhone enables Settings pairing next to the guest session and pairs one
// phone with it.
func trustedPhone(t *testing.T, service *Service, guest *http.Client) (client *http.Client, base, token string) {
	t.Helper()
	started, err := service.Start()
	if err != nil || len(started.URLs) == 0 {
		t.Fatal("trusted remote unavailable")
	}
	client = otherPhone(t, guest)
	_, token = linkParts(t, started.URLs[0])
	return client, pairLink(t, client, started.URLs[0]), token
}

func dialMic(t *testing.T, client *http.Client, base string) *websocket.Conn {
	t.Helper()
	config, err := websocket.NewConfig("wss"+strings.TrimPrefix(base, "https")+"ws/mic", base)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodGet, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range client.Jar.Cookies(request.URL) {
		config.Header.Add("Cookie", cookie.String())
	}
	config.TlsConfig = client.Transport.(*http.Transport).TLSClientConfig.Clone()
	conn, err := config.DialContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	return conn
}

func micReply(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	if err := websocket.Message.Send(conn, `{"type":"hello","version":1,"sampleRate":48000}`); err != nil {
		t.Fatal(err)
	}
	var reply string
	if err := websocket.Message.Receive(conn, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestRenewDisconnectsTrustedPhonesButNotGuests(t *testing.T) {
	service, guest, _ := guestService(t)
	guestLink := service.Status().GuestURL
	guestBase := pairLink(t, guest, guestLink)
	guestResponse, guestStream := openEventStream(t, guest, guestBase)
	defer guestResponse.Body.Close()
	trusted, base, oldToken := trustedPhone(t, service, guest)
	response, _ := openEventStream(t, trusted, base)
	mic := dialMic(t, trusted, base)
	if reply := micReply(t, mic); !strings.Contains(reply, `"ready"`) {
		t.Fatalf("microphone greeting = %s", reply)
	}

	renewed, err := service.Renew()
	if err != nil || len(renewed.URLs) == 0 {
		t.Fatal("renew did not return a link", err)
	}
	if _, newToken := linkParts(t, renewed.URLs[0]); newToken == oldToken {
		t.Fatal("renew kept the old token")
	}
	if renewed.Clients != 0 || renewed.GuestURL != guestLink {
		t.Fatalf("renewed status = %#v", renewed)
	}
	waitBodyEOFWithin(t, response.Body, 2*time.Second)
	var message string
	if err := websocket.Message.Receive(mic, &message); err != io.EOF {
		t.Fatalf("microphone socket after renew: %v", err)
	}
	waitForCondition(t, 2*time.Second, "the microphone to be released", func() bool { return !service.Status().MicActive })
	state, err := trusted.Get(base + "api/state")
	if err != nil {
		t.Fatal(err)
	}
	state.Body.Close()
	if state.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session status = %d, want 401", state.StatusCode)
	}
	pair, err := trusted.Post(base+"api/pair", "application/json", strings.NewReader(`{"token":`+strconvQuote(oldToken)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	pair.Body.Close()
	if pair.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old link pairing status = %d, want 401", pair.StatusCode)
	}
	newBase := pairLink(t, trusted, renewed.URLs[0])
	var snapshot stateSnapshot
	phoneGet(t, trusted, newBase+"api/state", &snapshot)

	phoneGet(t, guest, guestBase+"api/state", &snapshot)
	if err := service.SetGuestFullControl(true); err != nil {
		t.Fatal(err)
	}
	waitSSEEventContaining(t, guestStream, `"guestFullControl":true`, 2*time.Second)
}

func TestRenewRejectsMicrophoneSocketStillSayingHello(t *testing.T) {
	service, guest, _ := guestService(t)
	trusted, base, _ := trustedPhone(t, service, guest)
	mic := dialMic(t, trusted, base)
	if _, err := service.Renew(); err != nil {
		t.Fatal(err)
	}
	if reply := micReply(t, mic); !strings.Contains(reply, `"token"`) {
		t.Fatalf("revoked phone took the microphone: %s", reply)
	}
}

func TestRenewRejectsPendingTrustedWrites(t *testing.T) {
	for path, body := range map[string]string{
		"api/mic/control":   `{"enabled":true}`,
		"api/lyrics/offset": `{"songId":"song1","deltaMs":500}`,
	} {
		t.Run(path, func(t *testing.T) {
			service, guest, backend := guestService(t)
			trusted, base, _ := trustedPhone(t, service, guest)
			transport := trusted.Transport.(*http.Transport).Clone()
			transport.ExpectContinueTimeout = 3 * time.Second
			trusted.Transport = transport
			t.Cleanup(transport.CloseIdleConnections)

			reader, writer := io.Pipe()
			t.Cleanup(func() { _ = writer.Close() })
			continued := make(chan struct{})
			ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{Got100Continue: func() { close(continued) }})
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, reader)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set(controlHeader, controlHeaderIn)
			request.Header.Set("Expect", "100-continue")
			status := make(chan int, 1)
			go func() {
				response, err := trusted.Do(request)
				if err != nil {
					status <- 0
					return
				}
				response.Body.Close()
				status <- response.StatusCode
			}()
			select {
			case <-continued:
			case <-time.After(2 * time.Second):
				t.Fatal("server did not start reading the request body")
			}
			if _, err := service.Renew(); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(writer, body); err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
			if got := <-status; got != http.StatusUnauthorized {
				t.Fatalf("pending write status = %d, want 401", got)
			}
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if len(backend.calls) != 0 {
				t.Fatalf("revoked write reached the backend: %v", backend.calls)
			}
		})
	}
}
