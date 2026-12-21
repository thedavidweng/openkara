package phone

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestSilentConnectionDoesNotStallOtherPhones(t *testing.T) {
	service, _, _ := guestService(t)
	u, err := url.Parse(service.Status().GuestURL)
	if err != nil {
		t.Fatal(err)
	}
	silent, err := net.Dial("tcp4", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	client := &http.Client{Timeout: time.Second}
	response, err := client.Get("http://" + u.Host + guestPath)
	if err != nil {
		t.Fatal("a silent connection blocked the next phone:", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("guest page status = %d", response.StatusCode)
	}
}

// A phone that never accepted the certificate cannot follow a redirect to
// HTTPS, so every asset of the guest page must load over plain HTTP.
func TestGuestPageAssetsLoadOverPlainHTTP(t *testing.T) {
	service, _, _ := guestService(t)
	page, err := url.Parse(service.Status().GuestURL)
	if err != nil {
		t.Fatal(err)
	}
	page.Fragment = ""
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(page.String())
	if err != nil {
		t.Fatal(err)
	}
	html, _ := io.ReadAll(response.Body)
	response.Body.Close()
	assets := regexp.MustCompile(`(?:href|src)="([^"]+)"`).FindAllStringSubmatch(string(html), -1)
	if len(assets) == 0 {
		t.Fatal("guest page references no assets")
	}
	for _, match := range assets {
		asset, err := page.Parse(match[1])
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Get(asset.String())
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("guest asset %s = %d over plain HTTP", asset.Path, response.StatusCode)
		}
	}
}

func TestGuestPageServesHomeScreenAssets(t *testing.T) {
	service, _, _ := guestService(t)
	page, err := url.Parse(service.Status().GuestURL)
	if err != nil {
		t.Fatal(err)
	}
	page.Fragment = ""
	for name, contentType := range map[string]string{
		"manifest.webmanifest": "application/manifest+json", "favicon-32.png": "image/png",
		"apple-touch-icon.png": "image/png", "icon-192.png": "image/png", "icon-512.png": "image/png",
	} {
		response, err := http.Get(page.JoinPath(name).String())
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != contentType || len(body) == 0 {
			t.Errorf("%s = %d %q over plain HTTP", name, response.StatusCode, response.Header.Get("Content-Type"))
		}
		if strings.HasSuffix(name, ".png") && !strings.Contains(response.Header.Get("Cache-Control"), "max-age=604800") {
			t.Errorf("%s is not cached long-term", name)
		}
	}
}
