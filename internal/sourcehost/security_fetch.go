package sourcehost

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const maxRedirectHops = 5

type fetchError struct {
	code    string
	message string
}

func (e *fetchError) Error() string { return e.message }

func newFetchError(code, message string) *fetchError {
	return &fetchError{code: code, message: message}
}

func invalidResourceFetchError() *fetchError {
	return newFetchError("invalid_resource", "Source resource must use an approved public HTTPS origin and permitted headers.")
}
func networkFetchError() *fetchError {
	return newFetchError("network", "Source request failed. Check the network, then retry.")
}
func cancelledFetchError() *fetchError {
	return newFetchError("cancelled", "Source request cancelled.")
}

func sameOrigin(a, b *url.URL) bool {
	return canonicalOrigin(a) == canonicalOrigin(b)
}

func canonicalOrigin(u *url.URL) string {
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

var nonPublicIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
}

var (
	globalIPv6      = netip.MustParsePrefix("2000::/3")
	reservedIPv6    = netip.MustParsePrefix("2001::/23")
	documentationv6 = netip.MustParsePrefix("2001:db8::/32")
)

// PublicIP reports whether ip is a globally routable public IP address.
func PublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		for _, prefix := range nonPublicIPv4 {
			if prefix.Contains(addr) {
				return false
			}
		}
		return true
	}
	return globalIPv6.Contains(addr) && !reservedIPv6.Contains(addr) && !documentationv6.Contains(addr)
}

func publicIP(ip net.IP) bool { return PublicIP(ip) }

func privateIP(ip net.IP) bool { return !publicIP(ip) }

func loopbackIPOrName(host string, ip net.IP) bool {
	if ip != nil {
		return ip.IsLoopback()
	}
	return strings.EqualFold(strings.TrimSuffix(host, "."), "localhost")
}

func validatePluginURL(u *url.URL, allowLoopback bool) error {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("only HTTP(S) request URLs with a host are allowed")
	}
	if u.User != nil {
		return errors.New("request URL userinfo is not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("request URL has no host")
	}
	ip := net.ParseIP(host)
	loopback := loopbackIPOrName(host, ip)
	if u.Scheme == "http" && !(allowLoopback && loopback) {
		return errors.New("plain HTTP requests are not allowed")
	}
	if ip != nil && !publicIP(ip) && !(allowLoopback && ip.IsLoopback()) {
		return errors.New("private network addresses are not allowed")
	}
	if ip == nil {
		if localIP := localNameIP(host); localIP != nil && !(allowLoopback && localIP.IsLoopback()) {
			return errors.New("private network addresses are not allowed")
		}
	}
	return nil
}

func canonicalOriginString(rawurl string) (string, error) {
	u, err := url.Parse(rawurl)
	if err != nil {
		return "", err
	}
	return canonicalOrigin(u), nil
}

func originAllowed(rawurl string, origins []string) bool {
	u, err := url.Parse(rawurl)
	if err != nil {
		return false
	}
	origin := canonicalOrigin(u)
	for _, allowed := range origins {
		allowedOrigin, err := canonicalOriginString(strings.TrimSuffix(allowed, "/"))
		if err == nil && allowedOrigin == origin {
			return true
		}
	}
	return false
}

func validHeaderName(name string) bool {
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

func forbiddenHeader(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "host", "content-length", "connection", "keep-alive", "expect", "te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return strings.HasPrefix(name, "sec-") || strings.HasPrefix(name, "proxy-")
}

func validatePluginHeaders(headers map[string]string) error {
	seen := map[string]bool{}
	for name, value := range headers {
		lower := strings.ToLower(name)
		if !validHeaderName(name) || forbiddenHeader(lower) || seen[lower] || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("request headers are invalid")
		}
		seen[lower] = true
		if lower == "referer" || lower == "origin" {
			u, err := url.Parse(value)
			if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
				return errors.New("Referer and Origin must be HTTPS URLs without userinfo")
			}
		}
	}
	return nil
}

func validateHTTPHeader(headers http.Header, allowLoopback bool) error {
	for name, values := range headers {
		lower := strings.ToLower(name)
		if !validHeaderName(name) || forbiddenHeader(lower) {
			return errors.New("request headers are invalid")
		}
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n\x00") {
				return errors.New("request headers are invalid")
			}
			if lower == "referer" || lower == "origin" {
				u, err := url.Parse(value)
				if err != nil || u.Host == "" || u.User != nil {
					return errors.New("Referer and Origin must be HTTPS URLs without userinfo")
				}
				if u.Scheme != "https" && !(allowLoopback && u.Scheme == "http" && loopbackIPOrName(u.Hostname(), net.ParseIP(u.Hostname()))) {
					return errors.New("Referer and Origin must be HTTPS URLs without userinfo")
				}
			}
		}
	}
	return nil
}

func validateResourceHeaders(headers map[string]string, allowLoopback bool) error {
	seen := map[string]bool{}
	for name, value := range headers {
		lower := strings.ToLower(name)
		if !validHeaderName(name) || seen[lower] || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("request headers are invalid")
		}
		switch lower {
		case "referer", "user-agent", "cookie":
		default:
			return errors.New("resource descriptor header is not allowed")
		}
		seen[lower] = true
		if lower == "referer" {
			u, err := url.Parse(value)
			if err != nil || u.Host == "" || u.User != nil {
				return errors.New("Referer must be an HTTPS URL without userinfo")
			}
			if u.Scheme != "https" && !(allowLoopback && u.Scheme == "http" && loopbackIPOrName(u.Hostname(), net.ParseIP(u.Hostname()))) {
				return errors.New("Referer must be an HTTPS URL without userinfo")
			}
		}
	}
	return nil
}

// ValidateMediaRequest validates a media fetch URL and header map against the
// plugin security policy. When enforceOrigins is true, the URL's exact origin
// must appear in origins.
func ValidateMediaRequest(rawURL string, headers map[string]string, origins []string, enforceOrigins, allowLoopback bool) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return invalidResourceFetchError()
	}
	if err := validatePluginURL(u, allowLoopback); err != nil {
		return invalidResourceFetchError()
	}
	if enforceOrigins && !originAllowed(rawURL, origins) {
		return invalidResourceFetchError()
	}
	if err := validatePluginHeaders(headers); err != nil {
		return invalidResourceFetchError()
	}
	return nil
}

// ValidateResourceRequest validates a resource descriptor URL and header map
// against the plugin security policy and descriptor header allowlist (Referer,
// User-Agent, Cookie). When enforceOrigins is true, the URL's exact origin must
// appear in origins.
func ValidateResourceRequest(rawURL string, headers map[string]string, origins []string, enforceOrigins, allowLoopback bool) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return invalidResourceFetchError()
	}
	if err := validatePluginURL(u, allowLoopback); err != nil {
		return invalidResourceFetchError()
	}
	if enforceOrigins && !originAllowed(rawURL, origins) {
		return invalidResourceFetchError()
	}
	if err := validateResourceHeaders(headers, allowLoopback); err != nil {
		return invalidResourceFetchError()
	}
	return nil
}

func secureCheckRedirect(origins []string, enforceOrigins bool, allowLoopback func() bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirectHops {
			return newFetchError("network", "Source request exceeded the redirect limit.")
		}
		loopback := allowLoopback != nil && allowLoopback()
		if err := validatePluginURL(req.URL, loopback); err != nil {
			return invalidResourceFetchError()
		}
		if enforceOrigins && !originAllowed(req.URL.String(), origins) {
			return invalidResourceFetchError()
		}
		// Compare with the original request, not the previous hop: Go copies the
		// initial request headers onto every redirect, so a later same-origin hop
		// after a cross-origin hop would otherwise get the credentials back.
		if len(via) > 0 && !sameOrigin(req.URL, via[0].URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Music-User-Token")
			req.Header.Del("Media-User-Token")
			req.Header.Del("X-Apple-Music-User-Token")
			req.Header.Del("Cookie")
		}
		return nil
	}
}

type secureRoundTripper struct {
	base           http.RoundTripper
	origins        []string
	enforceOrigins bool
	allowLoopback  func() bool
}

func (s secureRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, invalidResourceFetchError()
	}
	loopback := s.allowLoopback != nil && s.allowLoopback()
	if err := validatePluginURL(req.URL, loopback); err != nil {
		return nil, invalidResourceFetchError()
	}
	if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return nil, invalidResourceFetchError()
	}
	if s.enforceOrigins && !originAllowed(req.URL.String(), s.origins) {
		return nil, invalidResourceFetchError()
	}
	if err := validateHTTPHeader(req.Header, loopback); err != nil {
		return nil, invalidResourceFetchError()
	}
	return s.base.RoundTrip(req)
}

func newSecureHTTPClient(base http.RoundTripper, timeout time.Duration, origins []string, enforceOrigins bool, allowLoopback func() bool) *http.Client {
	if allowLoopback == nil {
		allowLoopback = func() bool { return false }
	}
	if base == nil {
		base = newSecureTransport(allowLoopback)
	}
	copied := append([]string(nil), origins...)
	return &http.Client{
		Timeout: timeout,
		Transport: secureRoundTripper{
			base:           base,
			origins:        copied,
			enforceOrigins: enforceOrigins,
			allowLoopback:  allowLoopback,
		},
		CheckRedirect: secureCheckRedirect(copied, enforceOrigins, allowLoopback),
	}
}

// NewSecureHTTPClient returns a hardened HTTP client enforcing the shared URL,
// header, redirect, and dial-time IP validation policy.
func NewSecureHTTPClient(timeout time.Duration, allowLoopback func() bool) *http.Client {
	return newSecureHTTPClient(nil, timeout, nil, false, allowLoopback)
}

// WrapSecureHTTPClient returns a shallow copy of client whose Transport and
// CheckRedirect enforce the shared URL, header, and redirect policy before
// delegating to the caller's underlying transport and redirect handler.
func WrapSecureHTTPClient(client *http.Client, allowLoopback func() bool) *http.Client {
	if allowLoopback == nil {
		allowLoopback = func() bool { return false }
	}
	if client == nil {
		return NewSecureHTTPClient(0, allowLoopback)
	}
	wrapped := *client
	base := wrapped.Transport
	if base == nil {
		base = newSecureTransport(allowLoopback)
	}
	if _, already := base.(secureRoundTripper); !already {
		wrapped.Transport = secureRoundTripper{
			base:          base,
			allowLoopback: allowLoopback,
		}
	}
	previous := wrapped.CheckRedirect
	check := secureCheckRedirect(nil, false, allowLoopback)
	wrapped.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := check(req, via); err != nil {
			return err
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &wrapped
}

// NewMediaHTTPClient returns a hardened HTTP client suitable for streaming
// large media downloads and progressive range requests without applying the
// JS fetch response size cap.
func NewMediaHTTPClient(origins []string, enforceOrigins, allowLoopback bool) *http.Client {
	return newSecureHTTPClient(nil, 0, origins, enforceOrigins, func() bool { return allowLoopback })
}

func (h *Host) mediaOriginsFor(sourceID string) ([]string, bool, error) {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		desc := builtin.Descriptor(context.Background())
		if !desc.Enabled {
			return nil, false, newProtocolError("source_disabled", "Source is disabled.")
		}
		if desc.Manifest == nil {
			return nil, h.loopback, nil
		}
		return append([]string(nil), desc.Manifest.MediaOrigins...), h.loopback, nil
	}
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	allowLoopback := h.loopback
	h.mu.RUnlock()
	if !ok || stored.Active == nil {
		return nil, false, invalidResourceFetchError()
	}
	if !stored.Enabled {
		return nil, false, newProtocolError("source_disabled", "Source is disabled.")
	}
	return append([]string(nil), stored.Active.Manifest.MediaOrigins...), allowLoopback, nil
}

// MediaClient returns a hardened per-source HTTP client that enforces the
// source's declared media_origins, public-IP dialing, redirect validation,
// cross-origin credential stripping, and header restrictions.
func (h *Host) MediaClient(sourceID string) (*http.Client, error) {
	origins, allowLoopback, err := h.mediaOriginsFor(sourceID)
	if err != nil {
		return nil, err
	}
	transport := h.mediaTransport
	if transport == nil {
		transport = newSecureTransport(func() bool { return allowLoopback })
	}
	return newSecureHTTPClient(transport, 0, origins, true, func() bool { return allowLoopback }), nil
}

func combinedOrigins(manifest model.SourceManifest) []string {
	origins := append([]string(nil), manifest.ResourceOrigins...)
	for _, origin := range manifest.MediaOrigins {
		found := false
		for _, existing := range origins {
			if existing == origin {
				found = true
				break
			}
		}
		if !found {
			origins = append(origins, origin)
		}
	}
	return origins
}

func (h *Host) resourceOriginsFor(sourceID string) ([]string, bool, error) {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		desc := builtin.Descriptor(context.Background())
		if !desc.Enabled {
			return nil, false, newProtocolError("source_disabled", "Source is disabled.")
		}
		if desc.Manifest == nil {
			return nil, h.loopback, nil
		}
		return combinedOrigins(*desc.Manifest), h.loopback, nil
	}
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	allowLoopback := h.loopback
	h.mu.RUnlock()
	if !ok || stored.Active == nil {
		return nil, false, invalidResourceFetchError()
	}
	if !stored.Enabled {
		return nil, false, newProtocolError("source_disabled", "Source is disabled.")
	}
	return combinedOrigins(stored.Active.Manifest), allowLoopback, nil
}

// ResourceClient returns a hardened per-source HTTP client that enforces the
// source's declared resource_origins and media_origins, public-IP dialing,
// redirect validation, cross-origin credential stripping, and header restrictions.
func (h *Host) ResourceClient(sourceID string) (*http.Client, error) {
	origins, allowLoopback, err := h.resourceOriginsFor(sourceID)
	if err != nil {
		return nil, err
	}
	transport := h.mediaTransport
	if transport == nil {
		transport = newSecureTransport(func() bool { return allowLoopback })
	}
	return newSecureHTTPClient(transport, 0, origins, true, func() bool { return allowLoopback }), nil
}

// ValidateResourceRequest validates a resource descriptor URL and headers
// against the installed source's declared resource_origins and media_origins
// and descriptor header allowlist.
func (h *Host) ValidateResourceRequest(sourceID, rawURL string, headers map[string]string) error {
	if h.allowsBuiltinArtwork(sourceID, rawURL, headers) {
		return nil
	}
	origins, allowLoopback, err := h.resourceOriginsFor(sourceID)
	if err != nil {
		return err
	}
	return ValidateResourceRequest(rawURL, headers, origins, true, allowLoopback)
}

// ValidateMediaRequest validates a resolved media URL and headers against the
// installed source's declared media_origins and security policy.
func (h *Host) ValidateMediaRequest(sourceID, rawURL string, headers map[string]string) error {
	origins, allowLoopback, err := h.mediaOriginsFor(sourceID)
	if err != nil {
		return err
	}
	return ValidateMediaRequest(rawURL, headers, origins, true, allowLoopback)
}

// SecureDialContext returns a DialContext function that resolves the target
// host and dials only validated public IP addresses (plus loopback when allowed).
func SecureDialContext(allowLoopback bool) func(context.Context, string, string) (net.Conn, error) {
	return SecureDialContextFunc(func() bool { return allowLoopback })
}

// SecureDialContextFunc returns a DialContext function like SecureDialContext,
// evaluating allowLoopback dynamically on each dial attempt.
func SecureDialContextFunc(allowLoopback func() bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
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
		loopbackAllowed := allowLoopback != nil && allowLoopback()
		for _, ip := range addresses {
			if !PublicIP(ip) && !(loopbackAllowed && ip.IsLoopback()) {
				return nil, errors.New("source host resolves to a non-public address")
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
}

func secureDialContext(allowLoopback bool) func(context.Context, string, string) (net.Conn, error) {
	return SecureDialContext(allowLoopback)
}

// localNameIP stands for a name that needs no lookup to be known as local:
// localhost names map to loopback, and single-label names and local-network
// suffixes to a private address. Other names return nil.
func localNameIP(host string) net.IP {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return net.IPv4(127, 0, 0, 1)
	}
	if !strings.Contains(host, ".") {
		return net.IPv4(10, 0, 0, 1)
	}
	for _, suffix := range []string{".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return net.IPv4(10, 0, 0, 1)
		}
	}
	return nil
}
