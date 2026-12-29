package phone

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

// plainGuestBase returns the guest root over plain HTTP, as a phone opening
// the home-screen icon sees it, without the link's token.
func plainGuestBase(t *testing.T, service *Service) string {
	t.Helper()
	u, err := url.Parse(service.Status().GuestURL)
	if err != nil || u.Scheme != "http" {
		t.Fatal("guest link does not use plain HTTP")
	}
	u.Fragment = ""
	return u.String()
}

func postCode(t *testing.T, client *http.Client, base, code string) (*http.Response, string) {
	t.Helper()
	response, errorCode, err := sendCode(client, base, code)
	if err != nil {
		t.Fatal(err)
	}
	return response, errorCode
}

// sendCode uses a fresh connection: every test serves on the default port, so
// a pooled connection from an earlier test's server would fail with EOF.
func sendCode(client *http.Client, base, code string) (*http.Response, string, error) {
	request, err := http.NewRequest(http.MethodPost, base+"api/pair", strings.NewReader(`{"code":`+strconvQuote(code)+`}`))
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(controlHeader, controlHeaderIn)
	request.Close = true
	response, err := client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	var body struct{ Error string }
	_ = json.NewDecoder(response.Body).Decode(&body)
	return response, body.Error, nil
}

func otherCode(code string) string {
	var n int
	fmt.Sscanf(code, "%d", &n)
	return fmt.Sprintf("%04d", (n+1)%10000)
}

func lockGuestCodeExpired(service *Service) {
	service.mu.Lock()
	server := service.running.server
	service.mu.Unlock()
	server.mu.Lock()
	server.guest.lockedUntil = time.Time{}
	server.mu.Unlock()
}

func TestGuestCodePairsOverPlainHTTPAndStaysOutOfPhoneResponses(t *testing.T) {
	service, _, _ := guestService(t)
	code := service.Status().GuestCode
	if !validCode(code) {
		t.Fatalf("guest code = %q, want four digits", code)
	}
	base := plainGuestBase(t, service)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}

	response, _ := postCode(t, client, base, code)
	cookies := response.Cookies()
	if response.StatusCode != http.StatusOK || len(cookies) != 1 || cookies[0].Name != guestCookie || cookies[0].Path != guestPath {
		t.Fatalf("code pairing failed: status %d", response.StatusCode)
	}
	if cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("plain HTTP code pairing cookie has the wrong flags")
	}

	for _, path := range []string{"api/state", "api/i18n"} {
		response, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s after code pairing = %d", path, response.StatusCode)
		}
		// Client strings list languages by "code", so only state is checked for the key.
		if strings.Contains(string(body), `"`+code+`"`) || path == "api/state" && strings.Contains(string(body), `"code"`) {
			t.Fatalf("%s exposes the pairing code", path)
		}
	}
	events, err := client.Get(base + "api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	if first := readSSEData(t, bufio.NewReader(events.Body)); strings.Contains(first, `"`+code+`"`) || strings.Contains(first, `"code"`) {
		t.Fatal("guest event stream exposes the pairing code")
	}
}

func TestGuestCodeRejectsWrongAndMalformedCodes(t *testing.T) {
	service, _, _ := guestService(t)
	status, err := service.Start()
	if err != nil {
		t.Fatal(err)
	}
	base := plainGuestBase(t, service)
	if response, code := postCode(t, http.DefaultClient, base, otherCode(status.GuestCode)); response.StatusCode != http.StatusForbidden || code != "wrongCode" || len(response.Cookies()) != 0 {
		t.Fatalf("wrong code = %d %q", response.StatusCode, code)
	}
	trustedBase := strings.SplitN(status.URLs[0], "#", 2)[0]
	trusted := phoneClientForCertificate(t, service.certPath)
	for _, request := range []struct{ base, body string }{
		{base, `{"code":"12345"}`},
		{base, `{"code":"12a4"}`},
		{base, `{"code":` + strconvQuote(status.GuestCode) + `,"token":"x"}`},
		{trustedBase, `{"code":` + strconvQuote(status.GuestCode) + `}`},
	} {
		client := http.DefaultClient
		if request.base == trustedBase {
			client = trusted
		}
		response, err := postJSON(client, request.base+"api/pair", nil, request.body, true)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("pairing %s at %s = %d, want format", request.body, request.base, response.StatusCode)
		}
	}
}

func TestWrongGuestCodesLockAndRotateTheCode(t *testing.T) {
	service, _, _ := guestService(t)
	notified := make(chan string, 16)
	service.SetStateHook(func(status model.PhoneRemoteStatus) { notified <- status.GuestCode })
	old := <-notified
	base := plainGuestBase(t, service)
	wrong := otherCode(old)
	for attempt := 1; attempt < maxWrongCodes; attempt++ {
		if response, code := postCode(t, http.DefaultClient, base, wrong); response.StatusCode != http.StatusForbidden || code != "wrongCode" {
			t.Fatalf("wrong code %d = %d %q", attempt, response.StatusCode, code)
		}
	}
	response, code := postCode(t, http.DefaultClient, base, wrong)
	if response.StatusCode != http.StatusTooManyRequests || code != "tooManyTries" || response.Header.Get("Retry-After") != "30" {
		t.Fatalf("fifth wrong code = %d %q Retry-After %q", response.StatusCode, code, response.Header.Get("Retry-After"))
	}
	rotated := service.Status().GuestCode
	if !validCode(rotated) || rotated == old {
		t.Fatal("lockout did not replace the code")
	}
	select {
	case shown := <-notified:
		if shown != rotated {
			t.Fatal("stage was not told the new code")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stage was not told the new code")
	}
	if response, code := postCode(t, http.DefaultClient, base, rotated); response.StatusCode != http.StatusTooManyRequests || code != "tooManyTries" || response.Header.Get("Retry-After") == "" {
		t.Fatalf("code during lockout = %d %q", response.StatusCode, code)
	}

	lockGuestCodeExpired(service)
	if response, code := postCode(t, http.DefaultClient, base, old); response.StatusCode != http.StatusForbidden || code != "wrongCode" {
		t.Fatalf("old code after lockout = %d %q", response.StatusCode, code)
	}
	if response, _ := postCode(t, http.DefaultClient, base, rotated); response.StatusCode != http.StatusOK {
		t.Fatalf("new code after lockout = %d", response.StatusCode)
	}
}

func TestConcurrentWrongGuestCodesShareOneLimit(t *testing.T) {
	service, _, _ := guestService(t)
	base := plainGuestBase(t, service)
	wrong := otherCode(service.Status().GuestCode)
	var mu sync.Mutex
	counts := map[string]int{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, errorCode, err := sendCode(&http.Client{Timeout: 5 * time.Second}, base, wrong)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			counts[errorCode]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if counts["wrongCode"] != maxWrongCodes-1 || counts["tooManyTries"] != 20-(maxWrongCodes-1) {
		t.Fatalf("concurrent wrong codes = %v", counts)
	}
}

func TestEndGuestSessionClearsTheCode(t *testing.T) {
	service, _, _ := guestService(t)
	if _, err := service.Start(); err != nil {
		t.Fatal(err)
	}
	base := plainGuestBase(t, service)
	code := service.Status().GuestCode
	status, err := service.EndGuestSession()
	if err != nil {
		t.Fatal(err)
	}
	if status.GuestCode != "" || service.running.server.guestCode() != "" {
		t.Fatal("ending the guest session kept the code")
	}
	if response, errCode := postCode(t, http.DefaultClient, base, code); response.StatusCode != http.StatusForbidden || errCode != "wrongCode" {
		t.Fatalf("code after End = %d %q", response.StatusCode, errCode)
	}
	shown, err := service.ShowGuestQR()
	if err != nil || !validCode(shown.GuestCode) {
		t.Fatal("a new guest session has no code")
	}
}

func TestGuestCodeRejectsCrossOriginSimpleRequests(t *testing.T) {
	service, _, _ := guestService(t)
	initialCode := service.Status().GuestCode
	base := plainGuestBase(t, service)
	wrong := otherCode(initialCode)

	client := &http.Client{Timeout: 5 * time.Second}
	for attempt := 1; attempt <= maxWrongCodes; attempt++ {
		req, err := http.NewRequest(http.MethodPost, base+"api/pair", strings.NewReader(`{"code":`+strconvQuote(wrong)+`}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Origin", "https://untrusted.example")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Close = true
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-origin simple POST %d = %d, want 401 or 403", attempt, resp.StatusCode)
		}
	}

	if got := service.Status().GuestCode; got != initialCode {
		t.Fatalf("guest code rotated from %q to %q after rejected cross-origin requests", initialCode, got)
	}

	// Individual CSRF / content-type checks should also reject before touching lockout state.
	for _, tc := range []struct {
		name        string
		control     bool
		contentType string
		fetchSite   string
		want        int
	}{
		{name: "missing control header", control: false, contentType: "application/json", want: http.StatusUnauthorized},
		{name: "cross-site fetch metadata", control: true, contentType: "application/json", fetchSite: "cross-site", want: http.StatusForbidden},
		{name: "non-json content type", control: true, contentType: "text/plain", want: http.StatusForbidden},
		{name: "missing content type", control: true, contentType: "", want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, base+"api/pair", strings.NewReader(`{"code":`+strconvQuote(wrong)+`}`))
			if err != nil {
				t.Fatal(err)
			}
			if tc.control {
				req.Header.Set(controlHeader, controlHeaderIn)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			req.Close = true
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("%s status = %d, want %d", tc.name, resp.StatusCode, tc.want)
			}
		})
	}

	service.mu.Lock()
	wrongCodes := service.running.server.guest.wrongCodes
	service.mu.Unlock()
	if wrongCodes != 0 {
		t.Fatalf("wrongCodes = %d after rejected requests, want 0", wrongCodes)
	}

	// Legitimate same-origin request with charset parameter and empty Sec-Fetch-Site succeeds.
	req, err := http.NewRequest(http.MethodPost, base+"api/pair", strings.NewReader(`{"code":`+strconvQuote(initialCode)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set(controlHeader, controlHeaderIn)
	req.Close = true
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legitimate pairing after rejected requests = %d, want 200", resp.StatusCode)
	}
}
