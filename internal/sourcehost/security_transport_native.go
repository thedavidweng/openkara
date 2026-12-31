//go:build !js

package sourcehost

import (
	"net/http"
	"time"
)

func newSecureTransport(allowLoopback func() bool) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           SecureDialContextFunc(allowLoopback),
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 5 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
}
