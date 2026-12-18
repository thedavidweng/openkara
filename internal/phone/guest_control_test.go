package phone

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
)

func otherPhone(t *testing.T, client *http.Client) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: client.Transport, Timeout: client.Timeout, Jar: jar}
}

func TestBothGuestStreamsFollowPermissionWithoutPairingAgain(t *testing.T) {
	service, first, _ := guestService(t)
	link := service.Status().GuestURL
	var streams []*bufio.Reader
	for _, client := range []*http.Client{first, otherPhone(t, first)} {
		base := pairLink(t, client, link)
		response, err := client.Get(base + "api/events")
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatal("could not open guest stream")
		}
		defer response.Body.Close()
		streams = append(streams, bufio.NewReader(response.Body))
	}
	check := func(want bool) {
		t.Helper()
		for i, stream := range streams {
			var event struct {
				Guest            bool
				GuestFullControl *bool
			}
			if err := json.Unmarshal([]byte(readSSEData(t, stream)), &event); err != nil {
				t.Fatal(err)
			}
			if !event.Guest || event.GuestFullControl == nil || *event.GuestFullControl != want {
				t.Errorf("phone %d did not receive guestFullControl=%t", i+1, want)
			}
		}
	}
	check(false)
	for _, full := range []bool{true, false} {
		if err := service.SetGuestFullControl(full); err != nil {
			t.Fatal(err)
		}
		check(full)
		if service.Status().GuestURL != link {
			t.Fatal("changing permissions rotated the stage link")
		}
	}
}

func checkPhoneAction(t *testing.T, client *http.Client, endpoint, payload string, want int) {
	t.Helper()
	response, err := postJSON(client, endpoint, nil, payload, true)
	if err != nil {
		t.Fatal("phone POST failed")
	}
	response.Body.Close()
	if response.StatusCode != want {
		t.Errorf("%s status = %d, want %d", payload, response.StatusCode, want)
	}
}

func TestGuestFullControlGrantsTransportWithoutTrustedControls(t *testing.T) {
	service, client, backend := guestService(t)
	base := pairLink(t, client, service.Status().GuestURL)
	if err := service.SetGuestFullControl(true); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{`{"action":"toggle"}`, `{"action":"next"}`, `{"action":"seek","ms":2000}`} {
		checkPhoneAction(t, client, base+"api/player", action, http.StatusOK)
	}
	for _, action := range []string{
		`{"action":"volume","level":0.4}`, `{"action":"pitch","semitones":2}`,
		`{"action":"tempo","rate":1.2}`, `{"action":"stems","vocals":0.1,"accompaniment":0.3}`,
	} {
		checkPhoneAction(t, client, base+"api/player", action, http.StatusForbidden)
	}
	checkPhoneAction(t, client, base+"api/mic/control", `{"enabled":true}`, http.StatusForbidden)
	checkPhoneAction(t, client, base+"api/lyrics/offset", `{"deltaMs":500}`, http.StatusForbidden)
	response, err := client.Get(base + "ws/mic")
	if err != nil || response.StatusCode != http.StatusForbidden {
		t.Fatal("guest must not access microphone")
	}
	response.Body.Close()
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.calls) != 3 || backend.calls[0] != "toggle" || backend.calls[1] != "next" || backend.calls[2] != "seek" {
		t.Fatalf("player actions = %v, want only toggle, next and seek", backend.calls)
	}
}

func TestGuestFullControlIncludesPlayNextAndQueueManagement(t *testing.T) {
	service, client, backend := guestService(t)
	base := pairLink(t, client, service.Status().GuestURL)
	if err := service.SetGuestFullControl(true); err != nil {
		t.Fatal(err)
	}
	checkPhoneAction(t, client, base+"api/request", `{"songId":"song1","singer":"Alex","playNext":true}`, http.StatusOK)
	checkPhoneAction(t, client, base+"api/queue", `{"action":"move","id":"before","delta":-1}`, http.StatusOK)
	checkPhoneAction(t, client, base+"api/queue", `{"action":"remove","id":"before"}`, http.StatusOK)
	checkPhoneAction(t, client, base+"api/queue", `{"action":"play","id":"q1"}`, http.StatusOK)
	checkPhoneAction(t, client, base+"api/queue", `{"action":"clear","id":"q1"}`, http.StatusForbidden)
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.requests) != 1 || backend.requests[0] != [3]string{"song1", "Alex", "next"} {
		t.Fatal("guest Play Next did not insert the request")
	}
	if len(backend.calls) != 3 || backend.calls[0] != "moveEntry" || backend.calls[1] != "removeEntry" || backend.calls[2] != "playEntry" {
		t.Fatalf("queue actions = %v, want move, remove and play", backend.calls)
	}
}

func TestGuestDowngradeWhileRequestBodyIsPending(t *testing.T) {
	service, client, backend := guestService(t)
	transport := client.Transport.(*http.Transport).Clone()
	transport.ExpectContinueTimeout = 3 * time.Second
	client.Transport = transport
	base := pairLink(t, client, service.Status().GuestURL)
	for _, action := range []struct{ route, body string }{
		{"player", `{"action":"toggle"}`},
		{"queue", `{"action":"remove","id":"before"}`},
		{"request", `{"songId":"song1","playNext":true}`},
	} {
		if err := service.SetGuestFullControl(true); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, base+"api/"+action.route, strings.NewReader(action.body))
		if err != nil {
			t.Fatal("could not prepare guest action")
		}
		req.Header.Set(controlHeader, controlHeaderIn)
		req.Header.Set("Expect", "100-continue")
		// The server has authenticated the phone and started decoding.
		// Downgrade before the client sends even one byte of the body.
		changed := make(chan error, 1)
		trace := &httptrace.ClientTrace{Got100Continue: func() {
			changed <- service.SetGuestFullControl(false)
		}}
		resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
		if err != nil {
			t.Fatal("guest request failed")
		}
		resp.Body.Close()
		select {
		case err := <-changed:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("server did not acknowledge request headers")
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s accepted stale action with status %d", action.route, resp.StatusCode)
		}
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.calls) != 0 || len(backend.requests) != 0 {
		t.Error("an action reached the player or queue after the downgrade")
	}
}

func TestPermissionForTheNextSessionDoesNotEnablePairing(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		cfg, err := config.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s := NewService(Options{Config: cfg})
		t.Cleanup(s.Close)
		return s
	}
	current := open()
	if current.Status().GuestFullControl {
		t.Fatal("clean install did not default to Requests Only")
	}
	for _, full := range []bool{true, false} {
		if err := current.SetGuestFullControl(full); err != nil {
			t.Fatal(err)
		}
		current.Close()
		current = open()
		status := current.Status()
		if status.GuestFullControl != full || status.Enabled || status.GuestURL != "" {
			t.Fatalf("expected full control = %t with both pairing methods off", full)
		}
	}
}
