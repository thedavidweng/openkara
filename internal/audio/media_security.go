package audio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// StreamingMediaClientProvider supplies a hardened per-source HTTP client for
// plugin-resolved media fetches (progressive previews and multitrack containers).
type StreamingMediaClientProvider interface {
	MediaClient(sourceID string) (*http.Client, error)
}

// StreamingMediaClientProviderFunc adapts a function to StreamingMediaClientProvider.
type StreamingMediaClientProviderFunc func(sourceID string) (*http.Client, error)

func (f StreamingMediaClientProviderFunc) MediaClient(sourceID string) (*http.Client, error) {
	return f(sourceID)
}

type streamingMediaRequestValidator interface {
	ValidateMediaRequest(sourceID, rawURL string, headers map[string]string) error
}

const maxMediaRedirectHops = 5

var errInvalidMediaResource = errors.New("Source resource must use an approved public HTTPS origin and permitted headers.")

var nonPublicMediaIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
}

var (
	globalMediaIPv6        = netip.MustParsePrefix("2000::/3")
	reservedMediaIPv6      = netip.MustParsePrefix("2001::/23")
	documentationMediaIPv6 = netip.MustParsePrefix("2001:db8::/32")
)

func isPublicMediaIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		for _, prefix := range nonPublicMediaIPv4 {
			if prefix.Contains(addr) {
				return false
			}
		}
		return true
	}
	return globalMediaIPv6.Contains(addr) && !reservedMediaIPv6.Contains(addr) && !documentationMediaIPv6.Contains(addr)
}

func isLocalMediaHostname(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func canonicalMediaOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		host += ":" + port
	}
	return strings.ToLower(u.Scheme) + "://" + host
}

func validateDefaultMediaURL(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errInvalidMediaResource
	}
	host := u.Hostname()
	if host == "" {
		return errInvalidMediaResource
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicMediaIP(ip) {
			return errInvalidMediaResource
		}
		return nil
	}
	if isLocalMediaHostname(host) {
		return errInvalidMediaResource
	}
	return nil
}

func validMediaHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r > 127 || r < 33 {
			return false
		}
		switch r {
		case '(', ')', '<', '>', '@', ',', ';', ':', '\\', '"', '/', '[', ']', '?', '=', '{', '}', ' ', '\t':
			return false
		}
	}
	return true
}

func forbiddenMediaHeader(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "host", "content-length", "connection", "keep-alive", "expect", "te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return strings.HasPrefix(name, "sec-") || strings.HasPrefix(name, "proxy-")
}

func validateMediaHeaders(headers map[string]string) error {
	seen := map[string]bool{}
	for name, value := range headers {
		lower := strings.ToLower(name)
		if !validMediaHeaderName(name) || forbiddenMediaHeader(lower) || seen[lower] || strings.ContainsAny(value, "\r\n\x00") {
			return errInvalidMediaResource
		}
		seen[lower] = true
		if lower == "referer" || lower == "origin" {
			u, err := url.Parse(value)
			if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
				return errInvalidMediaResource
			}
		}
	}
	return nil
}

func validateMediaHTTPHeader(headers http.Header) error {
	for name, values := range headers {
		lower := strings.ToLower(name)
		if !validMediaHeaderName(name) || forbiddenMediaHeader(lower) {
			return errInvalidMediaResource
		}
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n\x00") {
				return errInvalidMediaResource
			}
			if lower == "referer" || lower == "origin" {
				u, err := url.Parse(value)
				if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
					return errInvalidMediaResource
				}
			}
		}
	}
	return nil
}

func validateDefaultMediaRequest(rawURL string, headers map[string]string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return errInvalidMediaResource
	}
	if err := validateDefaultMediaURL(u); err != nil {
		return err
	}
	return validateMediaHeaders(headers)
}

func secureMediaDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	host = strings.Trim(host, "[]")
	var addresses []net.IP
	if ip := net.ParseIP(host); ip != nil {
		addresses = []net.IP{ip}
	} else {
		resolved, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		addresses = resolved
	}
	if len(addresses) == 0 {
		return nil, errors.New("source host did not resolve")
	}
	for _, ip := range addresses {
		if !isPublicMediaIP(ip) {
			return nil, errInvalidMediaResource
		}
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var lastErr error
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

type defaultMediaRoundTripper struct {
	base http.RoundTripper
}

func (m defaultMediaRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errInvalidMediaResource
	}
	if err := validateDefaultMediaURL(req.URL); err != nil {
		return nil, err
	}
	if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return nil, errInvalidMediaResource
	}
	if err := validateMediaHTTPHeader(req.Header); err != nil {
		return nil, err
	}
	return m.base.RoundTrip(req)
}

func newDefaultStreamingMediaClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           secureMediaDialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport: defaultMediaRoundTripper{base: transport},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxMediaRedirectHops {
				return errors.New("source request exceeded the redirect limit")
			}
			if err := validateDefaultMediaURL(req.URL); err != nil {
				return err
			}
			if len(via) > 0 && canonicalMediaOrigin(req.URL) != canonicalMediaOrigin(via[len(via)-1].URL) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
}

func isInvalidMediaResourceError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, errInvalidMediaResource) || strings.Contains(err.Error(), errInvalidMediaResource.Error())
}
