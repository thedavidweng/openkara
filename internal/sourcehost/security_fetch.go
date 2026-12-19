package sourcehost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
)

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

type pluginFetchRequest struct {
	URL          string            `json:"url"`
	Method       string            `json:"method"`
	Headers      map[string]string `json:"headers"`
	ResponseType string            `json:"responseType"`
}

type pluginFetchResponse struct {
	Status     int
	Headers    map[string]string
	Body       []byte
	URL        string
	SetCookies []string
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

func (p *pluginRuntime) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirectHops {
		return newFetchError("network", "Source request exceeded the redirect limit.")
	}
	if err := validatePluginURL(req.URL, p.host.loopback); err != nil {
		return invalidResourceFetchError()
	}
	if !originAllowed(req.URL.String(), p.origins) {
		return invalidResourceFetchError()
	}
	if len(via) > 0 && !sameOrigin(req.URL, via[len(via)-1].URL) {
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
	}
	return nil
}

type observingRoundTripper struct {
	base     http.RoundTripper
	redactor *sourceRedactor
}

func (o observingRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := o.base.RoundTrip(request)
	if response != nil {
		for _, value := range response.Header.Values("Set-Cookie") {
			o.redactor.remember(cookieSecret(value))
		}
	}
	return response, err
}

func (p *pluginRuntime) newClient(jar http.CookieJar) *http.Client {
	return &http.Client{Transport: observingRoundTripper{base: p.transport, redactor: p.redactor}, Jar: jar, CheckRedirect: p.checkRedirect}
}

func (p *pluginRuntime) resetCookies() {
	jar, _ := cookiejar.New(nil)
	client := p.newClient(jar)
	p.clientMu.Lock()
	p.client = client
	p.clientMu.Unlock()
}

func (p *pluginRuntime) currentClient() *http.Client {
	p.clientMu.RLock()
	defer p.clientMu.RUnlock()
	return p.client
}

func (p *pluginRuntime) performFetch(ctx context.Context, request pluginFetchRequest, bodyBytes []byte) (pluginFetchResponse, error) {
	method := strings.ToUpper(request.Method)
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	u, err := url.Parse(request.URL)
	if err != nil || validatePluginURL(u, p.host.loopback) != nil || !originAllowed(request.URL, p.origins) || validatePluginHeaders(request.Headers) != nil || len(bodyBytes) > maxRequestBodyBytes {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	var body io.Reader
	if bodyBytes != nil {
		body = bytes.NewReader(bodyBytes)
	}
	reqCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, request.URL, body)
	if err != nil {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	for name, value := range request.Headers {
		req.Header.Set(name, value)
		if strings.EqualFold(name, "cookie") || strings.EqualFold(name, "authorization") {
			p.redactor.remember(value)
		}
	}
	res, err := p.currentClient().Do(req)
	if err != nil {
		var typed *fetchError
		if errors.As(err, &typed) {
			return pluginFetchResponse{}, typed
		}
		if errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled) {
			return pluginFetchResponse{}, cancelledFetchError()
		}
		return pluginFetchResponse{}, networkFetchError()
	}
	defer res.Body.Close()
	if res.ContentLength > maxResponseBodyBytes {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBodyBytes+1))
	if err != nil {
		if errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled) {
			return pluginFetchResponse{}, cancelledFetchError()
		}
		return pluginFetchResponse{}, networkFetchError()
	}
	if len(data) > maxResponseBodyBytes {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	headers := map[string]string{}
	setCookies := append([]string(nil), res.Header.Values("Set-Cookie")...)
	for _, value := range setCookies {
		p.redactor.remember(cookieSecret(value))
	}
	for name, values := range res.Header {
		if strings.EqualFold(name, "set-cookie") {
			continue
		}
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	return pluginFetchResponse{Status: res.StatusCode, Headers: headers, Body: data, URL: res.Request.URL.String(), SetCookies: setCookies}, nil
}

func cookieSecret(setCookie string) string {
	parts := strings.SplitN(setCookie, "=", 2)
	if len(parts) != 2 {
		return ""
	}
	return strings.SplitN(parts[1], ";", 2)[0]
}

func (p *pluginRuntime) acquireRequestSlot() bool {
	for {
		n := p.inFlightRequests.Load()
		if n >= maxInFlightRequests {
			return false
		}
		if p.inFlightRequests.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func codedJSError(rt *moejs.Runtime, code, message string) error {
	object := rt.Realm().NewError(engine.KindError, "%s", message)
	if err := object.SetProp(rt.Realm(), rt.Realm().KeyFromGoString("code"), moejs.String(code)); err != nil {
		return err
	}
	return rt.Realm().Throw(engine.ObjectValue(object))
}

func jsRejectionError(rt *moejs.Runtime, err error) error {
	var typed *fetchError
	if errors.As(err, &typed) {
		return codedJSError(rt, typed.code, typed.message)
	}
	return err
}

func fetchResponseValue(rt *moejs.Runtime, response pluginFetchResponse, responseType string) (moejs.Value, error) {
	var body moejs.Value
	var err error
	switch responseType {
	case "bytes":
		body, err = byteArrayValue(rt.Realm(), response.Body)
	case "json":
		body, err = rt.ParseJSON(response.Body)
	default:
		body = moejs.String(strings.ToValidUTF8(string(response.Body), "\uFFFD"))
	}
	if err != nil {
		return moejs.Undefined(), err
	}
	return rt.FromGo(map[string]any{"status": response.Status, "url": response.URL, "headers": response.Headers, "setCookies": response.SetCookies, "body": body})
}

func decodeFetchRequest(rt *moejs.Runtime, r *moejs.Realm, value moejs.Value) (pluginFetchRequest, []byte, error) {
	var request pluginFetchRequest
	if value.IsUndefined() || value.IsNull() {
		return request, nil, r.TypeError("request options are required")
	}
	if err := rt.Unmarshal(value, &request); err != nil {
		return request, nil, err
	}
	if request.Method == "" {
		request.Method = http.MethodGet
	}
	if request.ResponseType == "" {
		request.ResponseType = "text"
	}
	if request.ResponseType != "text" && request.ResponseType != "json" && request.ResponseType != "bytes" {
		return request, nil, r.TypeError("responseType must be text, json or bytes")
	}
	bodyValue, err := rt.Get(value, "body")
	if err != nil {
		return request, nil, err
	}
	if bodyValue.IsUndefined() || bodyValue.IsNull() {
		return request, nil, nil
	}
	body, err := bytesValue(r, bodyValue)
	return request, body, err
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
