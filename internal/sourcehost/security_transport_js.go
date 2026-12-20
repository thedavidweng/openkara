//go:build js

package sourcehost

import (
	"net/http"
	"time"
)

// Browsers already mediate networking through Fetch. Setting DialContext on
// js/wasm switches Go's HTTP transport away from Fetch onto fake sockets, so
// the browser build keeps the validated RoundTripper/redirect policy but leaves
// dialing to the browser.
func newSecureTransport(allowLoopback func() bool) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 5 * time.Second,
	}
}
