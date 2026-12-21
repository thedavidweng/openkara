package phone

import (
	"net"
	"net/http"
	"net/url"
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
