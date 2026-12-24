package phone

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/net/websocket"
)

func TestGuestMicrophoneNeedsTheHost(t *testing.T) {
	rig := newOnlineRig(t)
	guest, other := rig.phone(t, true), rig.phone(t, true)
	status := func(phone func(string, string) (int, string), want string) {
		t.Helper()
		if _, body := phone("api/mic", ""); body != `{"status":"`+want+`"}`+"\n" {
			t.Fatalf("microphone = %s, want %s", body, want)
		}
	}
	ask := func() string {
		t.Helper()
		if code, body := guest("api/mic/request", `{"name":" Alex "}`); code != http.StatusOK {
			t.Fatalf("ask = %d %s", code, body)
		}
		pending := rig.server.pendingMicRequests()
		if len(pending) != 1 || pending[0].Name != "Alex" {
			t.Fatalf("pending = %+v", pending)
		}
		return pending[0].ID
	}
	status(guest, "ask")
	id := ask()
	ask() // asking twice keeps one request
	status(guest, "waiting")
	if code, _ := guest("ws/mic", ""); code != http.StatusForbidden {
		t.Fatalf("socket before the answer = %d", code)
	}
	rig.server.answerMicRequest(id, false)
	status(guest, "denied")
	rig.server.answerMicRequest(ask(), true)
	status(guest, "allowed")
	status(other, "ask")
	rig.server.setGuestPolicy(guestPolicy{mic: model.GuestMicrophoneOff})
	status(guest, "off")
	if code, body := guest("api/mic/request", `{"name":"Alex"}`); code != http.StatusOK || body != `{"status":"off"}`+"\n" {
		t.Fatalf("ask while off = %d %s", code, body)
	}
	rig.server.setGuestPolicy(guestPolicy{mic: model.GuestMicrophoneAsk})
	status(guest, "ask")
	rig.server.setGuestPolicy(guestPolicy{mic: model.GuestMicrophoneAllow})
	status(other, "allowed")
}

func TestHostTakesTheMicrophoneBackFromAGuest(t *testing.T) {
	for name, revoke := range map[string]func(*phoneServer){
		"turned off":    func(s *phoneServer) { s.setGuestPolicy(guestPolicy{mic: model.GuestMicrophoneOff}) },
		"session ended": func(s *phoneServer) { s.setToken(&s.guest, "") },
	} {
		t.Run(name, func(t *testing.T) {
			server, backend := testServer(t)
			phone := server.Config.Handler.(*phoneServer)
			phone.setToken(&phone.guest, testGuestToken)
			phone.setGuestPolicy(guestPolicy{mic: model.GuestMicrophoneAllow})
			paired, err := postJSON(server.Client(), server.URL+guestPath+"api/pair", nil, `{"token":"`+testGuestToken+`"}`, false)
			if err != nil {
				t.Fatal(err)
			}
			paired.Body.Close()
			config, err := websocket.NewConfig("wss"+server.URL[len("https"):]+guestPath+"ws/mic", server.URL)
			if err != nil {
				t.Fatal(err)
			}
			config.TlsConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
			config.Header.Set("Cookie", cookieHeader(paired.Cookies()))
			conn, err := websocket.DialConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			var reply string
			if websocket.Message.Send(conn, `{"type":"hello","version":1,"sampleRate":48000}`) != nil || websocket.Message.Receive(conn, &reply) != nil || reply != `{"type":"ready"}` {
				t.Fatalf("hello = %q", reply)
			}
			revoke(phone)
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			if err := websocket.Message.Receive(conn, &reply); err == nil {
				t.Fatalf("still connected: %q", reply)
			}
			waitForCondition(t, 2*time.Second, "microphone release", func() bool { return !phone.micConnected() })
			waitForCondition(t, 2*time.Second, "the voice to close", func() bool {
				backend.mu.Lock()
				defer backend.mu.Unlock()
				return slices.Contains(backend.calls, "micOpen") && slices.Contains(backend.calls, "micClose")
			})
		})
	}
}

func TestSeveralPhonesSingAtOnce(t *testing.T) {
	server, backend := testServer(t)
	client, cookies, err := pairClient(t, server, testToken)
	if err != nil {
		t.Fatal(err)
	}
	join := func() (*websocket.Conn, string) {
		config, err := websocket.NewConfig("wss"+server.URL[len("https"):]+"/ws/mic", server.URL)
		if err != nil {
			t.Fatal(err)
		}
		config.TlsConfig = client.Transport.(*http.Transport).TLSClientConfig
		config.Header.Set("Cookie", cookieHeader(cookies))
		conn, err := websocket.DialConfig(config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		var reply string
		if err := websocket.Message.Send(conn, `{"type":"hello","version":1,"sampleRate":48000}`); err != nil {
			t.Fatal(err)
		}
		if err := websocket.Message.Receive(conn, &reply); err != nil {
			t.Fatal(err)
		}
		return conn, reply
	}
	const ready, busy = `{"type":"ready"}`, `{"type":"error","reason":"busy"}`
	var singers []*websocket.Conn
	for i := range audio.MaxPhoneVoices {
		conn, reply := join()
		if reply != ready {
			t.Fatalf("phone %d = %s", i+1, reply)
		}
		singers = append(singers, conn)
	}
	if _, reply := join(); reply != busy {
		t.Fatalf("one phone too many = %s", reply)
	}
	_ = singers[0].Close()
	waitForCondition(t, 2*time.Second, "a free microphone", func() bool {
		_, reply := join()
		return reply == ready
	})

	backend.mu.Lock()
	backend.micOff = true
	backend.mu.Unlock()
	if err := websocket.Message.Send(singers[1], encodePCM16LE([]float32{0.5})); err != nil {
		t.Fatal(err)
	}
	var reply string
	if err := websocket.Message.Receive(singers[1], &reply); err != nil || reply != `{"type":"error","reason":"off"}` {
		t.Fatalf("after the host turned microphones off: %q %v", reply, err)
	}
}
