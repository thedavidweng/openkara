package sourcehost

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/thedavidweng/openkara/internal/model"
)

// ProtocolError is the sanitized protocol error a source call returns.
type ProtocolError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (e *ProtocolError) Error() string { return e.Message }

func newProtocolError(code, message string) *ProtocolError {
	return &ProtocolError{Code: code, Message: message, Retryable: code == "network" || code == "busy" || code == "source_unavailable"}
}

func protocolErrorForCode(code string) (*ProtocolError, bool) {
	switch code {
	case "invalid_request", "invalid_resource", "incompatible_plugin", "unsupported_operation", "authentication_required", "session_expired", "challenge_expired", "invalid_cursor", "not_found", "network", "rate_limited", "busy", "cancelled", "source_disabled", "source_unavailable", "internal":
		return newProtocolError(code, "Source request failed ("+code+"). Retry, sign in, or update the source as appropriate."), true
	}
	return nil, false
}

func internalProtocolError() *ProtocolError {
	return newProtocolError("internal", "Source request failed (internal). Retry, sign in, or update the source as appropriate.")
}

func sourceUnavailableError() *ProtocolError {
	return newProtocolError("source_unavailable", "Source stopped. Retry or update the source.")
}

func stoppedAtLimitError() *ProtocolError {
	return newProtocolError("source_unavailable", "Source stopped at its time or memory limit. Retry the operation.")
}

func unsupportedOperationError() *ProtocolError {
	return newProtocolError("unsupported_operation", "This source operation is not supported.")
}

func busyError() *ProtocolError {
	return newProtocolError("busy", "Source is busy. Wait for another request to finish.")
}

func cancelledError() *ProtocolError {
	return newProtocolError("cancelled", "Source request cancelled.")
}

func invalidRequestError() *ProtocolError {
	return newProtocolError("invalid_request", "Source request is invalid.")
}

func incompatiblePluginError() *ProtocolError {
	return newProtocolError("incompatible_plugin", "Source description does not match the verified package. Install a compatible source update.")
}

const (
	describeTimeout       = 10 * time.Second
	operationTimeout      = 30 * time.Second
	engineMemoryLimit     = 64 << 20
	maxConcurrentCalls    = 16
	maxInFlightRequests   = 8
	maxResultBytes        = 1 << 20
	maxRequestBodyBytes   = 1 << 20
	maxResponseBodyBytes  = 8 << 20
	maxRedirectHops       = 5
	maxProtocolTimers     = 256
	maxProtocolTimerDelay = 60_000.0
	sourceIdleTimeout     = time.Minute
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

type pluginRuntime struct {
	rt       *moejs.Runtime
	loop     *eventloop.Loop
	mod      *moejs.Module
	manifest model.SourceManifest
	sourceID string
	host     *Host
	exports  moejs.Value

	instanceCtx context.Context
	cancelInst  context.CancelFunc
	runRelease  func(func(*moejs.Runtime))
	runFinished chan struct{}
	stopped     atomic.Bool
	stopOnce    sync.Once

	pendingMu    sync.Mutex
	pending      map[uint64]*pendingCall
	nextCallID   uint64
	pendingCount atomic.Int64

	inFlightRequests atomic.Int64
	transport        *http.Transport
	clientMu         sync.RWMutex
	client           *http.Client
	origins          []string

	storage      map[string]string
	ownerBinding string

	timerSet   moejs.Value
	timerClear moejs.Value
	timers     map[uint32]moejs.Value
	nextTimer  uint32
	timerCount atomic.Int64

	idleMu    sync.Mutex
	idleTimer *time.Timer
	lastUsed  atomic.Int64

	redactor *sourceRedactor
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

type pendingCall struct {
	done chan struct{}
	once sync.Once
	ctx  context.Context
	raw  []byte
	err  error
}

func (c *pendingCall) finish(raw []byte, err error) bool {
	first := false
	c.once.Do(func() {
		c.raw, c.err = raw, err
		close(c.done)
		first = true
	})
	return first
}

func (c *pendingCall) finished() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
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

func publicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		a, b, c := v4[0], v4[1], v4[2]
		return !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || a == 0 || a >= 240 || (a == 100 && b >= 64 && b <= 127) || (a == 192 && b == 0 && (c == 0 || c == 2)) || (a == 198 && (b == 18 || b == 19 || b == 51)) || (a == 203 && b == 0 && c == 113))
	}
	addr, err := netip.ParseAddr(ip.String())
	if err != nil {
		return false
	}
	if addr.Is4In6() {
		return publicIP(net.IP(addr.Unmap().AsSlice()))
	}
	if !addr.Is6() {
		return false
	}
	b := addr.As16()
	seg0 := binary.BigEndian.Uint16(b[0:2])
	seg1 := binary.BigEndian.Uint16(b[2:4])
	return (seg0&0xe000) == 0x2000 && !(seg0 == 0x2001 && (seg1 == 0xdb8 || seg1 < 0x0200))
}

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

func secureDialContext(allowLoopback bool) func(context.Context, string, string) (net.Conn, error) {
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
		for _, ip := range addresses {
			if !publicIP(ip) && !(allowLoopback && ip.IsLoopback()) {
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
	if err != nil || validatePluginURL(u, p.host.loopback) != nil {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	if !originAllowed(request.URL, p.origins) {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	if err := validatePluginHeaders(request.Headers); err != nil {
		return pluginFetchResponse{}, invalidResourceFetchError()
	}
	if len(bodyBytes) > maxRequestBodyBytes {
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

func strictString(r *moejs.Realm, value moejs.Value) (string, error) {
	converted, err := r.ToGoStrict(value)
	if err != nil {
		return "", err
	}
	text, ok := converted.(string)
	if !ok {
		return "", r.TypeError("expected a string")
	}
	return text, nil
}

func storageSize(entries map[string]string) int {
	total := 0
	for key, value := range entries {
		total += len(key) + len(value)
	}
	return total
}

func callableValue(v moejs.Value) bool {
	return v.IsObject() && v.AsObject().IsCallable()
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

func setObjectProperty(rt *moejs.Runtime, object *engine.Object, key string, value moejs.Value) error {
	return object.SetProp(rt.Realm(), rt.Realm().KeyFromGoString(key), value)
}

func setObjectGoValue(rt *moejs.Runtime, object *engine.Object, key string, value any) error {
	converted, err := rt.FromGo(value)
	if err != nil {
		return err
	}
	return setObjectProperty(rt, object, key, converted)
}

func fetchResponseValue(rt *moejs.Runtime, response pluginFetchResponse, responseType string) (moejs.Value, error) {
	object := rt.Realm().NewObject()
	if err := setObjectGoValue(rt, object, "status", response.Status); err != nil {
		return moejs.Undefined(), err
	}
	if err := setObjectGoValue(rt, object, "url", response.URL); err != nil {
		return moejs.Undefined(), err
	}
	if err := setObjectGoValue(rt, object, "headers", response.Headers); err != nil {
		return moejs.Undefined(), err
	}
	if err := setObjectGoValue(rt, object, "setCookies", response.SetCookies); err != nil {
		return moejs.Undefined(), err
	}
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
	if err := setObjectProperty(rt, object, "body", body); err != nil {
		return moejs.Undefined(), err
	}
	return engine.ObjectValue(object), nil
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

type sourceRedactor struct {
	mu      sync.Mutex
	secrets map[string]bool
	window  time.Time
	count   int
	warned  bool
}

func newSourceRedactor() *sourceRedactor {
	return &sourceRedactor{secrets: map[string]bool{}, window: time.Now()}
}

func (r *sourceRedactor) remember(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, value := range values {
		if len([]rune(value)) >= 4 && len(r.secrets) < 1024 {
			r.secrets[value] = true
		}
	}
}

func collectStrings(value any, out *map[string]bool) {
	switch typed := value.(type) {
	case string:
		if typed != "" {
			(*out)[typed] = true
		}
	case []any:
		for _, item := range typed {
			collectStrings(item, out)
		}
	case map[string]any:
		for _, item := range typed {
			collectStrings(item, out)
		}
	}
}

func (r *sourceRedactor) rememberCredentials(value any) {
	object, ok := value.(map[string]any)
	if !ok {
		return
	}
	credentials, ok := object["credentials"]
	if !ok {
		return
	}
	secrets := map[string]bool{}
	collectStrings(credentials, &secrets)
	list := make([]string, 0, len(secrets))
	for secret := range secrets {
		list = append(list, secret)
	}
	r.remember(list...)
}

func truncateLogText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func redactURLs(text string) string {
	var output strings.Builder
	rest := text
	for {
		httpIndex := strings.Index(rest, "http://")
		httpsIndex := strings.Index(rest, "https://")
		start := -1
		switch {
		case httpsIndex >= 0 && (httpIndex < 0 || httpsIndex < httpIndex):
			start = httpsIndex
		case httpIndex >= 0:
			start = httpIndex
		}
		if start < 0 {
			output.WriteString(rest)
			break
		}
		end := len(rest)
		for index, char := range rest[start:] {
			if char <= ' ' || strings.ContainsRune("\"'<>`", char) {
				end = start + index
				break
			}
		}
		link := rest[start:end]
		output.WriteString(rest[:start])
		if cut := strings.IndexAny(link, "?#"); cut >= 0 {
			output.WriteString(link[:cut])
			output.WriteString("?[redacted]")
		} else {
			output.WriteString(link)
		}
		rest = rest[end:]
	}
	return output.String()
}

func sensitiveFieldName(name string) bool {
	name = strings.ToLower(name)
	for _, part := range []string{"authorization", "cookie", "credential", "csrf", "key", "pass", "secret", "session", "sign", "token"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

func (r *sourceRedactor) redactString(value string) string {
	r.mu.Lock()
	secrets := make([]string, 0, len(r.secrets))
	for secret := range r.secrets {
		secrets = append(secrets, secret)
	}
	r.mu.Unlock()
	for _, secret := range secrets {
		value = strings.ReplaceAll(value, secret, "[redacted]")
	}
	return redactURLs(value)
}

func (r *sourceRedactor) sanitizeFields(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if sensitiveFieldName(key) {
				out[key] = "[redacted]"
			} else {
				out[key] = r.sanitizeFields(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = r.sanitizeFields(item)
		}
		return out
	case string:
		return r.redactString(typed)
	default:
		return value
	}
}

func (r *sourceRedactor) allow() (bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if now.Sub(r.window) >= time.Minute {
		r.window, r.count, r.warned = now, 0, false
	}
	if r.count < 100 {
		r.count++
		return true, false
	}
	if !r.warned {
		r.warned = true
		return true, true
	}
	return false, false
}

func (r *sourceRedactor) record(sourceID, level, message string, fields any) {
	allowed, warning := r.allow()
	if !allowed {
		return
	}
	if warning {
		message = "Source log rate limit reached; later records in this minute are dropped."
		fields = nil
	}
	message = truncateLogText(r.redactString(message), 1024)
	fieldText := "{}"
	if fields != nil {
		if data, err := json.Marshal(r.sanitizeFields(fields)); err == nil {
			fieldText = truncateLogText(string(data), 4096)
		}
	}
	log.Printf("openkara::streaming_source source=%s level=%s message=%q fields=%s", sourceID, level, message, fieldText)
}

func (p *pluginRuntime) installGlobals() error {
	storage := map[string]any{
		"get": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := strictString(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			if value, ok := p.storage[key]; ok {
				return moejs.String(value), nil
			}
			return moejs.Undefined(), nil
		}),
		"set": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := strictString(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			value, err := strictString(r, moejs.Arg(args, 1))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(key) == 0 || len(key) > 256 {
				return moejs.Undefined(), errors.New("storage keys must be 1 to 256 bytes")
			}
			next := make(map[string]string, len(p.storage)+1)
			for existingKey, existingValue := range p.storage {
				next[existingKey] = existingValue
			}
			next[key] = value
			if storageSize(next) > 1024*1024 {
				return moejs.Undefined(), errors.New("source storage is full")
			}
			p.storage = next
			return moejs.Undefined(), p.saveStorage()
		}),
		"remove": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := strictString(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			delete(p.storage, key)
			return moejs.Undefined(), p.saveStorage()
		}),
		"clear": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			p.storage = map[string]string{}
			return moejs.Undefined(), p.saveStorage()
		}),
		"keys": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			keys := make([]string, 0, len(p.storage))
			for key := range p.storage {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			return r.FromGo(keys)
		}),
	}
	logAPI := map[string]any{}
	for _, level := range []string{"debug", "info", "warn", "error"} {
		level := level
		logAPI[level] = moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			messageValue := moejs.Arg(args, 0)
			message := ""
			if messageValue.IsString() {
				message = messageValue.AsString().GoString()
			} else if data, err := p.rt.AppendJSON(nil, messageValue); err == nil {
				message = string(data)
			}
			var fields any
			if len(args) > 1 && !args[1].IsUndefined() && !args[1].IsNull() {
				fields, _ = p.rt.ToGo(args[1])
			}
			p.redactor.record(p.sourceID, level, message, fields)
			return moejs.Undefined(), nil
		})
	}
	openkara := map[string]any{
		"request": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			promise, settle := p.loop.NewPromise()
			request, body, err := decodeFetchRequest(p.rt, r, moejs.Arg(args, 0))
			if err == nil && !p.acquireRequestSlot() {
				err = newFetchError("busy", "Too many source requests are in flight.")
			}
			if err != nil {
				settle(func(rt *moejs.Runtime) (moejs.Value, error) {
					return moejs.Undefined(), jsRejectionError(rt, err)
				})
				return promise, nil
			}
			go func() {
				defer p.inFlightRequests.Add(-1)
				response, fetchErr := p.performFetch(p.instanceCtx, request, body)
				settle(func(rt *moejs.Runtime) (moejs.Value, error) {
					if fetchErr != nil {
						return moejs.Undefined(), jsRejectionError(rt, fetchErr)
					}
					return fetchResponseValue(rt, response, request.ResponseType)
				})
			}()
			return promise, nil
		}),
		"storage":  storage,
		"log":      logAPI,
		"crypto":   p.cryptoAPI(),
		"encoding": p.encodingAPI(),
	}
	if err := p.rt.SetGlobal("openkara", openkara); err != nil {
		return err
	}
	return nil
}

func (p *pluginRuntime) installProtocolTimers() error {
	global := engine.ObjectValue(p.rt.Realm().Global)
	originalSet, err := p.rt.Get(global, "setTimeout")
	if err != nil {
		return err
	}
	originalClear, err := p.rt.Get(global, "clearTimeout")
	if err != nil {
		return err
	}
	if !callableValue(originalSet) || !callableValue(originalClear) {
		return errors.New("event loop timers are unavailable")
	}
	p.timerSet, p.timerClear = originalSet, originalClear
	p.timers = map[uint32]moejs.Value{}
	setTimeout := p.rt.Function("setTimeout", 2, moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
		callback := moejs.Arg(args, 0)
		if !callableValue(callback) {
			return moejs.Undefined(), r.TypeError("setTimeout callback must be a function")
		}
		if len(p.timers) >= maxProtocolTimers {
			return moejs.Undefined(), r.RangeError("too many pending timers")
		}
		delay := 0.0
		if len(args) > 1 {
			converted, err := r.ToNumber(args[1])
			if err != nil {
				return moejs.Undefined(), err
			}
			if !math.IsNaN(converted) && !math.IsInf(converted, 0) && converted > 0 {
				delay = math.Min(converted, maxProtocolTimerDelay)
			}
		}
		id := uint32(0)
		for i := 0; i < maxProtocolTimers; i++ {
			p.nextTimer++
			if p.nextTimer == 0 {
				p.nextTimer = 1
			}
			if _, exists := p.timers[p.nextTimer]; !exists {
				id = p.nextTimer
				break
			}
		}
		if id == 0 {
			return moejs.Undefined(), r.RangeError("too many pending timers")
		}
		wrapped := p.rt.Function("timer", 0, moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if _, exists := p.timers[id]; !exists {
				return moejs.Undefined(), nil
			}
			delete(p.timers, id)
			p.timerCount.Add(-1)
			_, err := p.rt.CallFunction(callback, moejs.Undefined())
			return moejs.Undefined(), err
		}))
		timeout, err := p.rt.CallFunction(p.timerSet, moejs.Undefined(), wrapped, moejs.Number(delay))
		if err != nil {
			return moejs.Undefined(), err
		}
		p.timers[id] = timeout
		p.timerCount.Add(1)
		return moejs.Number(float64(id)), nil
	}))
	clearTimeout := p.rt.Function("clearTimeout", 1, moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
		value := moejs.Arg(args, 0)
		if !value.IsNumber() {
			return moejs.Undefined(), nil
		}
		id := uint32(value.AsNumber())
		timeout, exists := p.timers[id]
		if !exists {
			return moejs.Undefined(), nil
		}
		delete(p.timers, id)
		p.timerCount.Add(-1)
		_, err := p.rt.CallFunction(p.timerClear, moejs.Undefined(), timeout)
		return moejs.Undefined(), err
	}))
	globalObject := p.rt.Realm().Global
	for name, value := range map[string]moejs.Value{"setTimeout": setTimeout, "clearTimeout": clearTimeout} {
		if err := globalObject.SetProp(p.rt.Realm(), p.rt.Realm().KeyFromGoString(name), value); err != nil {
			return err
		}
	}
	for _, name := range []string{"setInterval", "clearInterval", "setImmediate", "clearImmediate"} {
		if err := globalObject.SetProp(p.rt.Realm(), p.rt.Realm().KeyFromGoString(name), moejs.Undefined()); err != nil {
			return err
		}
	}
	// Some moejs intrinsics are locked by the shared-intrinsics realm and cannot
	// be removed. Delete what can be deleted; the protocol-facing timer surface
	// above is always hidden or replaced.
	for _, name := range []string{"queueMicrotask", "TextEncoder", "TextDecoder", "structuredClone", "atob", "btoa"} {
		_ = globalObject.DeletePropertyOrThrow(p.rt.Realm(), p.rt.Realm().KeyFromGoString(name))
	}
	return nil
}

func scalarString(r *moejs.Realm, args []moejs.Value, index int) (string, error) {
	value, err := r.ToString(moejs.Arg(args, index))
	if err != nil {
		return "", err
	}
	return value.GoString(), nil
}

func (p *pluginRuntime) storagePath() string {
	return filepath.Join(p.host.dataRoot, "source-storage", p.sourceID+".json")
}

func (p *pluginRuntime) loadStorage() error {
	data, err := os.ReadFile(p.storagePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var stored struct {
		OwnerBinding string            `json:"owner_binding"`
		Entries      map[string]string `json:"entries"`
	}
	if err := json.Unmarshal(data, &stored); err != nil || stored.OwnerBinding != p.ownerBinding {
		p.storage = map[string]string{}
		return nil
	}
	if stored.Entries != nil {
		p.storage = stored.Entries
	}
	return nil
}

func (p *pluginRuntime) saveStorage() error {
	if err := os.MkdirAll(filepath.Dir(p.storagePath()), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"owner_binding": p.ownerBinding, "entries": p.storage})
	if err != nil {
		return err
	}
	tmp := p.storagePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.storagePath())
}

func digestHash(name string) (func() hash.Hash, error) {
	switch strings.ToLower(strings.ReplaceAll(name, "-", "")) {
	case "md5":
		return md5.New, nil
	case "sha1":
		return sha1.New, nil
	case "sha256":
		return sha256.New, nil
	case "sha384":
		return sha512.New384, nil
	case "sha512":
		return sha512.New, nil
	}
	return nil, errors.New("unsupported digest algorithm")
}

func byteArrayValue(r *moejs.Realm, data []byte) (moejs.Value, error) {
	object, err := r.NewUint8Array(data, nil)
	if err != nil {
		return moejs.Undefined(), err
	}
	return engine.ObjectValue(object), nil
}

func bytesValue(r *moejs.Realm, value moejs.Value) ([]byte, error) {
	converted, err := r.ToGoStrict(value)
	if err != nil {
		return nil, err
	}
	switch data := converted.(type) {
	case string:
		return []byte(data), nil
	case []byte:
		return data, nil
	case []any:
		out := make([]byte, len(data))
		for i, item := range data {
			n, ok := item.(float64)
			if !ok || n < 0 || n > 255 {
				return nil, r.TypeError("expected a Uint8Array, an ArrayBuffer or a string")
			}
			out[i] = byte(n)
		}
		return out, nil
	default:
		return nil, r.TypeError("expected a Uint8Array, an ArrayBuffer or a string")
	}
}

func bytesArg(r *moejs.Realm, args []moejs.Value, index int) ([]byte, error) {
	return bytesValue(r, moejs.Arg(args, index))
}

func optionalBytesProperty(p *pluginRuntime, object moejs.Value, name string) ([]byte, bool, error) {
	value, err := p.rt.Get(object, name)
	if err != nil {
		return nil, false, err
	}
	if value.IsUndefined() || value.IsNull() {
		return nil, false, nil
	}
	data, err := bytesValue(p.rt.Realm(), value)
	return data, true, err
}

func stringProperty(p *pluginRuntime, object moejs.Value, name string) (string, error) {
	value, err := p.rt.Get(object, name)
	if err != nil {
		return "", err
	}
	text, err := p.rt.Realm().ToString(value)
	if err != nil {
		return "", err
	}
	return text.GoString(), nil
}

func boolProperty(p *pluginRuntime, object moejs.Value, name string, fallback bool) (bool, error) {
	value, err := p.rt.Get(object, name)
	if err != nil {
		return false, err
	}
	if value.IsUndefined() || value.IsNull() {
		return fallback, nil
	}
	var out bool
	if err := p.rt.Unmarshal(value, &out); err != nil {
		return false, err
	}
	return out, nil
}

func (p *pluginRuntime) cryptoAPI() map[string]any {
	return map[string]any{
		"digest": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			algorithm, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := bytesArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			factory, err := digestHash(algorithm)
			if err != nil {
				return moejs.Undefined(), err
			}
			h := factory()
			h.Write(data)
			return byteArrayValue(r, h.Sum(nil))
		}),
		"hmac": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			algorithm, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			key, err := bytesArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := bytesArg(r, args, 2)
			if err != nil {
				return moejs.Undefined(), err
			}
			factory, err := digestHash(algorithm)
			if err != nil {
				return moejs.Undefined(), r.TypeError("unsupported HMAC algorithm")
			}
			h := hmac.New(factory, key)
			h.Write(data)
			return byteArrayValue(r, h.Sum(nil))
		}),
		"aesEncrypt": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return p.aesCrypto(r, args, true)
		}),
		"aesDecrypt": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return p.aesCrypto(r, args, false)
		}),
		"rsaPublic": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			keyObject := moejs.Arg(args, 0)
			data, err := bytesArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			var modulus, exponent []byte
			pemValue, err := p.rt.Get(keyObject, "pem")
			if err != nil {
				return moejs.Undefined(), err
			}
			if !pemValue.IsUndefined() && !pemValue.IsNull() {
				pemText, err := scalarString(r, []moejs.Value{pemValue}, 0)
				if err != nil {
					return moejs.Undefined(), err
				}
				modulus, exponent, err = rsaPartsFromPEM(pemText)
				if err != nil {
					return moejs.Undefined(), err
				}
			} else {
				modulus, _, err = optionalBytesProperty(p, keyObject, "modulus")
				if err == nil {
					exponent, _, err = optionalBytesProperty(p, keyObject, "exponent")
				}
				if err != nil {
					return moejs.Undefined(), err
				}
			}
			out, err := rsaPublic(modulus, exponent, data)
			if err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, out)
		}),
		"randomBytes": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			var count float64
			if err := p.rt.Unmarshal(moejs.Arg(args, 0), &count); err != nil {
				return moejs.Undefined(), err
			}
			if count < 0 || count > 64<<10 {
				return moejs.Undefined(), r.TypeError("random byte request is too large")
			}
			data := make([]byte, int(count))
			if _, err := rand.Read(data); err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, data)
		}),
	}
}

func (p *pluginRuntime) encodingAPI() map[string]any {
	return map[string]any{
		"hexEncode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(hex.EncodeToString(data)), nil
		}),
		"hexDecode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := hex.DecodeString(text)
			if err != nil {
				return moejs.Undefined(), r.TypeError("hex text is invalid")
			}
			return byteArrayValue(r, data)
		}),
		"base64Encode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			urlSafe, padding := false, true
			if len(args) > 1 && !moejs.Arg(args, 1).IsUndefined() && !moejs.Arg(args, 1).IsNull() {
				options := moejs.Arg(args, 1)
				urlSafe, err = boolProperty(p, options, "urlSafe", false)
				if err == nil {
					padding, err = boolProperty(p, options, "padding", true)
				}
				if err != nil {
					return moejs.Undefined(), err
				}
			}
			encoding := base64.StdEncoding
			if urlSafe {
				encoding = base64.URLEncoding
			}
			if !padding {
				encoding = encoding.WithPadding(base64.NoPadding)
			}
			return moejs.String(encoding.EncodeToString(data)), nil
		}),
		"base64Decode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := decodeBase64Flexible(text)
			if err != nil {
				return moejs.Undefined(), r.TypeError("base64 text is invalid")
			}
			return byteArrayValue(r, data)
		}),
		"utf8Encode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, []byte(text))
		}),
		"utf8Decode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(string(data)), nil
		}),
	}
}

func decodeBase64Flexible(text string) ([]byte, error) {
	encodings := []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding}
	if strings.ContainsAny(text, "-_") {
		encodings = []*base64.Encoding{base64.URLEncoding, base64.RawURLEncoding, base64.StdEncoding, base64.RawStdEncoding}
	}
	var last error
	for _, encoding := range encodings {
		data, err := encoding.DecodeString(text)
		if err == nil {
			return data, nil
		}
		last = err
	}
	return nil, errors.New("base64 text is invalid: " + last.Error())
}

func rsaPublic(modulus, exponent, data []byte) ([]byte, error) {
	n := new(big.Int).SetBytes(modulus)
	e := new(big.Int).SetBytes(exponent)
	m := new(big.Int).SetBytes(data)
	bits := uint(n.BitLen())
	if bits < 512 || bits > 8192 || e.Cmp(big.NewInt(3)) < 0 {
		return nil, errors.New("RSA key is unsupported")
	}
	if m.Cmp(n) >= 0 {
		return nil, errors.New("RSA input must be smaller than the modulus")
	}
	out := new(big.Int).Exp(m, e, n).Bytes()
	length := int((bits + 7) / 8)
	if len(out) < length {
		padded := make([]byte, length)
		copy(padded[length-len(out):], out)
		out = padded
	}
	return out, nil
}

func rsaPartsFromPEM(text string) ([]byte, []byte, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	var key any
	var err error
	if block.Type == "RSA PUBLIC KEY" {
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	} else {
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	}
	if err != nil {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	exponent := big.NewInt(int64(rsaKey.E)).Bytes()
	return rsaKey.N.Bytes(), exponent, nil
}

func pkcs7Pad(data []byte, size int) []byte {
	padding := size - len(data)%size
	for i := 0; i < padding; i++ {
		data = append(data, byte(padding))
	}
	return data
}

func pkcs7Unpad(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("AES input or padding is invalid")
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > len(data) {
		return nil, errors.New("AES input or padding is invalid")
	}
	for _, b := range data[len(data)-padding:] {
		if int(b) != padding {
			return nil, errors.New("AES input or padding is invalid")
		}
	}
	return data[:len(data)-padding], nil
}

func (p *pluginRuntime) aesCrypto(r *moejs.Realm, args []moejs.Value, encrypt bool) (moejs.Value, error) {
	options := moejs.Arg(args, 0)
	mode, err := stringProperty(p, options, "mode")
	if err != nil {
		return moejs.Undefined(), err
	}
	key, _, err := optionalBytesProperty(p, options, "key")
	if err != nil {
		return moejs.Undefined(), err
	}
	iv, hasIV, err := optionalBytesProperty(p, options, "iv")
	if err != nil {
		return moejs.Undefined(), err
	}
	aad, _, err := optionalBytesProperty(p, options, "aad")
	if err != nil {
		return moejs.Undefined(), err
	}
	padding := true
	paddingValue, err := p.rt.Get(options, "padding")
	if err != nil {
		return moejs.Undefined(), err
	}
	if !paddingValue.IsUndefined() && !paddingValue.IsNull() {
		text, err := scalarString(r, []moejs.Value{paddingValue}, 0)
		if err != nil {
			return moejs.Undefined(), err
		}
		switch text {
		case "pkcs7":
			padding = true
		case "none":
			padding = false
		default:
			return moejs.Undefined(), r.TypeError("padding must be pkcs7 or none")
		}
	}
	input, err := bytesArg(r, args, 1)
	if err != nil {
		return moejs.Undefined(), err
	}
	if len(key) != 16 && len(key) != 24 && len(key) != 32 {
		return moejs.Undefined(), r.TypeError("AES key must be 16, 24 or 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return moejs.Undefined(), err
	}
	if !padding && len(input)%block.BlockSize() != 0 && mode != "ctr" && mode != "gcm" {
		return moejs.Undefined(), errors.New("AES input without padding must be a multiple of 16 bytes")
	}
	var output []byte
	switch strings.ToLower(mode) {
	case "cbc":
		if !hasIV || len(iv) != block.BlockSize() {
			return moejs.Undefined(), r.TypeError("AES IV has the wrong length for this mode")
		}
		if encrypt {
			if padding {
				input = pkcs7Pad(input, block.BlockSize())
			}
			output = make([]byte, len(input))
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(output, input)
		} else {
			if len(input)%block.BlockSize() != 0 {
				return moejs.Undefined(), errors.New("AES input or padding is invalid")
			}
			output = make([]byte, len(input))
			cipher.NewCBCDecrypter(block, iv).CryptBlocks(output, input)
			if padding {
				output, err = pkcs7Unpad(output)
				if err != nil {
					return moejs.Undefined(), err
				}
			}
		}
	case "ctr":
		if !hasIV || len(iv) != block.BlockSize() {
			return moejs.Undefined(), r.TypeError("AES IV has the wrong length for this mode")
		}
		output = make([]byte, len(input))
		cipher.NewCTR(block, iv).XORKeyStream(output, input)
	case "gcm":
		if len(key) != 16 && len(key) != 32 {
			return moejs.Undefined(), errors.New("AES-GCM key must be 16 or 32 bytes")
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return moejs.Undefined(), err
		}
		if !hasIV || len(iv) != gcm.NonceSize() {
			return moejs.Undefined(), r.TypeError("AES IV has the wrong length for this mode")
		}
		if encrypt {
			output = gcm.Seal(nil, iv, input, aad)
		} else {
			output, err = gcm.Open(nil, iv, input, aad)
			if err != nil {
				return moejs.Undefined(), errors.New("AES-GCM authentication failed")
			}
		}
	case "ecb":
		if hasIV {
			return moejs.Undefined(), errors.New("AES-ECB takes no IV")
		}
		if encrypt && padding {
			input = pkcs7Pad(input, block.BlockSize())
		}
		if len(input)%block.BlockSize() != 0 {
			return moejs.Undefined(), errors.New("AES input without padding must be a multiple of 16 bytes")
		}
		output = make([]byte, len(input))
		for offset := 0; offset < len(input); offset += block.BlockSize() {
			if encrypt {
				block.Encrypt(output[offset:offset+block.BlockSize()], input[offset:offset+block.BlockSize()])
			} else {
				block.Decrypt(output[offset:offset+block.BlockSize()], input[offset:offset+block.BlockSize()])
			}
		}
		if !encrypt && padding {
			output, err = pkcs7Unpad(output)
			if err != nil {
				return moejs.Undefined(), err
			}
		}
	default:
		return moejs.Undefined(), r.TypeError("unsupported AES mode")
	}
	return byteArrayValue(r, output)
}

var errSourceInstanceStopped = errors.New("source instance stopped")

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

func newPluginRuntime(ctx context.Context, h *Host, sourceID, packageDir string, manifest model.SourceManifest, ownerBinding string) (*pluginRuntime, error) {
	if _, err := os.Lstat(filepath.Join(packageDir, ".verified-files.json")); err == nil {
		if err := verifyPackageSeal(packageDir); err != nil {
			return nil, err
		}
	}
	entry, err := manifestEntryPath(packageDir, manifest.Entry)
	if err != nil {
		return nil, err
	}
	source, err := os.ReadFile(entry)
	if err != nil {
		return nil, err
	}
	mod, err := moejs.Compile(manifest.Entry, string(source))
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	instanceCtx, cancelInst := context.WithCancel(context.Background())
	p := &pluginRuntime{
		mod:          mod,
		manifest:     manifest,
		sourceID:     sourceID,
		host:         h,
		instanceCtx:  instanceCtx,
		cancelInst:   cancelInst,
		runFinished:  make(chan struct{}),
		pending:      map[uint64]*pendingCall{},
		origins:      combinedOrigins(manifest),
		storage:      map[string]string{},
		ownerBinding: ownerBinding,
		redactor:     newSourceRedactor(),
	}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           secureDialContext(h.loopback),
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 5 * time.Second,
	}
	p.client = p.newClient(jar)
	if err := p.loadStorage(); err != nil {
		cancelInst()
		return nil, err
	}
	p.rt = moejs.NewRuntime(moejs.Options{MemoryLimit: engineMemoryLimit, DisableDynamicCode: true})
	if err := p.installGlobals(); err != nil {
		cancelInst()
		return nil, err
	}
	loop, err := eventloop.New(p.rt, eventloop.Options{})
	if err != nil {
		cancelInst()
		return nil, err
	}
	p.loop = loop
	if err := p.installProtocolTimers(); err != nil {
		cancelInst()
		return nil, err
	}
	if err := p.rt.Load(mod); err != nil && !errors.Is(err, moejs.ErrModulePending) {
		cancelInst()
		return nil, err
	}
	exports, ok := p.rt.Export("default")
	if !ok || !exports.IsObject() {
		cancelInst()
		return nil, errors.New("source default export is not an object")
	}
	p.exports = exports
	p.lastUsed.Store(time.Now().UnixNano())
	p.runRelease = p.loop.Hold()
	go func() {
		_ = p.loop.Run(nil)
		close(p.runFinished)
		if !p.stopped.Load() {
			p.abort()
		}
	}()
	offer := map[string]any{"protocol_majors": []uint32{protocolMajor}, "host_version": hostVersion}
	raw, err := p.call(ctx, "describe", offer, true)
	if err != nil {
		p.closeAndWait()
		return nil, err
	}
	var description struct {
		Protocol struct {
			Major uint32 `json:"major"`
		} `json:"protocol"`
		SourceID       string `json:"source_id"`
		PackageID      string `json:"package_id"`
		PackageVersion string `json:"package_version"`
	}
	if err := json.Unmarshal(raw, &description); err != nil {
		p.closeAndWait()
		return nil, incompatiblePluginError()
	}
	if description.Protocol.Major != protocolMajor || description.SourceID != manifest.SourceID || description.PackageID != manifest.PackageID || description.PackageVersion != manifest.Version {
		p.closeAndWait()
		return nil, incompatiblePluginError()
	}
	p.touch()
	return p, nil
}

func (p *pluginRuntime) finishStop() {
	p.loop.Interrupt(errSourceInstanceStopped)
	<-p.runFinished
	p.transport.CloseIdleConnections()
	p.host.removeRuntime(p)
	p.failAllPending(stoppedAtLimitError())
}

func (p *pluginRuntime) abort() {
	if p.stopped.CompareAndSwap(false, true) {
		p.cancelInst()
		go p.stopOnce.Do(p.finishStop)
	}
}

func (p *pluginRuntime) closeAndWait() {
	if p.stopped.CompareAndSwap(false, true) {
		p.cancelInst()
	}
	p.stopOnce.Do(p.finishStop)
}

func (h *Host) removeRuntime(p *pluginRuntime) {
	h.mu.Lock()
	if h.runtimes[p.sourceID] == p {
		delete(h.runtimes, p.sourceID)
	}
	h.mu.Unlock()
}

func (p *pluginRuntime) failAllPending(err error) {
	p.pendingMu.Lock()
	pending := make([]*pendingCall, 0, len(p.pending))
	for _, call := range p.pending {
		pending = append(pending, call)
	}
	p.pendingMu.Unlock()
	for _, call := range pending {
		callErr := err
		if call.ctx != nil && call.ctx.Err() != nil {
			callErr = cancelledError()
		}
		call.finish(nil, callErr)
	}
}

func (p *pluginRuntime) touch() {
	p.lastUsed.Store(time.Now().UnixNano())
	p.idleMu.Lock()
	if p.idleTimer == nil {
		p.idleTimer = time.AfterFunc(sourceIdleTimeout, p.idleExpired)
	} else {
		p.idleTimer.Reset(sourceIdleTimeout)
	}
	p.idleMu.Unlock()
}

func (p *pluginRuntime) idleExpired() {
	if p.pendingCount.Load() != 0 || p.inFlightRequests.Load() != 0 || p.timerCount.Load() != 0 {
		p.touch()
		return
	}
	if time.Since(time.Unix(0, p.lastUsed.Load())) >= sourceIdleTimeout {
		p.abort()
		return
	}
	p.touch()
}

func (p *pluginRuntime) registerCall(ctx context.Context, control bool, method string) (*pendingCall, error) {
	if method == "handshake" || method == "request.cancel" {
		return nil, invalidRequestError()
	}
	exempt := control || method == "auth.cancel" || method == "auth.sign_out"
	if !exempt && p.pendingCount.Load() >= maxConcurrentCalls {
		return nil, busyError()
	}
	call := &pendingCall{done: make(chan struct{}), ctx: ctx}
	p.pendingMu.Lock()
	if p.stopped.Load() {
		p.pendingMu.Unlock()
		return nil, sourceUnavailableError()
	}
	p.nextCallID++
	p.pending[p.nextCallID] = call
	p.pendingCount.Add(1)
	p.pendingMu.Unlock()
	p.touch()
	return call, nil
}

func (p *pluginRuntime) unregisterCall(call *pendingCall) {
	p.pendingMu.Lock()
	for id, candidate := range p.pending {
		if candidate == call {
			delete(p.pending, id)
			break
		}
	}
	p.pendingMu.Unlock()
	p.pendingCount.Add(-1)
	p.touch()
}

func (p *pluginRuntime) call(ctx context.Context, method string, params any, control bool) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	call, err := p.registerCall(ctx, control, method)
	if err != nil {
		return nil, err
	}
	defer p.unregisterCall(call)
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		call.finish(nil, invalidRequestError())
	} else {
		p.redactor.rememberCredentials(params)
		if method == "auth.sign_out" {
			p.resetCookies()
		}
		deadline := operationTimeout
		if method == "describe" {
			deadline = describeTimeout
		}
		go func() {
			timer := time.NewTimer(deadline)
			defer timer.Stop()
			select {
			case <-call.done:
			case <-ctx.Done():
				if call.finish(nil, cancelledError()) {
					p.abort()
				}
			case <-timer.C:
				if call.finish(nil, stoppedAtLimitError()) {
					p.abort()
				}
			}
		}()
		if !p.loop.RunOnLoop(func(rt *moejs.Runtime) {
			p.invoke(rt, call, method, paramsRaw)
		}) {
			call.finish(nil, sourceUnavailableError())
			p.abort()
		}
	}
	<-call.done
	return call.raw, call.err
}

func fatalRuntimeError(err error) bool {
	var interrupted *moejs.InterruptedError
	var internal *moejs.InternalError
	return errors.As(err, &interrupted) || errors.As(err, &internal)
}

func (p *pluginRuntime) finishCallError(rt *moejs.Runtime, call *pendingCall, err error) {
	if fatalRuntimeError(err) {
		if call.finish(nil, stoppedAtLimitError()) {
			p.abort()
		}
		return
	}
	var exception *moejs.Exception
	if errors.As(err, &exception) {
		call.finish(nil, p.errorFromThrown(rt, exception.Value))
		return
	}
	call.finish(nil, internalProtocolError())
}

func (p *pluginRuntime) errorFromThrown(rt *moejs.Runtime, thrown moejs.Value) error {
	if thrown.IsObject() {
		codeValue, err := rt.Get(thrown, "code")
		if err == nil && codeValue.IsString() {
			if protocolErr, ok := protocolErrorForCode(codeValue.AsString().GoString()); ok {
				return protocolErr
			}
		}
	}
	return internalProtocolError()
}

func (p *pluginRuntime) finishValue(rt *moejs.Runtime, call *pendingCall, value moejs.Value) {
	if call.finished() {
		return
	}
	raw, err := rt.AppendJSON(nil, value)
	if err != nil {
		p.finishCallError(rt, call, err)
		return
	}
	if len(raw) > maxResultBytes {
		call.finish(nil, newProtocolError("internal", "Source result exceeds the protocol size limit. Update the source."))
		return
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err == nil {
		p.redactor.rememberCredentials(decoded)
	}
	call.finish(raw, nil)
}

func (p *pluginRuntime) attachThen(rt *moejs.Runtime, result moejs.Value, call *pendingCall) bool {
	if !result.IsObject() {
		return false
	}
	then, err := rt.Get(result, "then")
	if err != nil {
		p.finishCallError(rt, call, err)
		return true
	}
	if !callableValue(then) {
		return false
	}
	resolve := rt.Function("resolve", 1, moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
		p.finishValue(rt, call, moejs.Arg(args, 0))
		return moejs.Undefined(), nil
	}))
	reject := rt.Function("reject", 1, moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
		call.finish(nil, p.errorFromThrown(rt, moejs.Arg(args, 0)))
		return moejs.Undefined(), nil
	}))
	if _, err := rt.CallFunction(then, result, resolve, reject); err != nil {
		p.finishCallError(rt, call, err)
	}
	return true
}

func (p *pluginRuntime) invoke(rt *moejs.Runtime, call *pendingCall, method string, paramsRaw []byte) {
	if call.finished() {
		return
	}
	fn, err := rt.Get(p.exports, method)
	if err != nil {
		p.finishCallError(rt, call, err)
		return
	}
	if !callableValue(fn) {
		call.finish(nil, unsupportedOperationError())
		return
	}
	arg, err := rt.ParseJSON(paramsRaw)
	if err != nil {
		call.finish(nil, invalidRequestError())
		return
	}
	result, err := rt.CallFunction(fn, p.exports, arg)
	if err != nil {
		p.finishCallError(rt, call, err)
		return
	}
	if p.attachThen(rt, result, call) {
		return
	}
	p.finishValue(rt, call, result)
}

func sameActiveRelease(a, b storedSource) bool {
	if a.Active == nil || b.Active == nil {
		return a.Active == b.Active
	}
	return a.Active.PackageDir == b.Active.PackageDir && a.Active.ArchiveSHA256 == b.Active.ArchiveSHA256 && a.Active.Manifest.Version == b.Active.Manifest.Version && a.Active.Manifest.PackageID == b.Active.Manifest.PackageID
}

func (h *Host) runtimeLocked(ctx context.Context, sourceID string) (*pluginRuntime, error) {
	for {
		h.mu.RLock()
		if p := h.runtimes[sourceID]; p != nil && !p.stopped.Load() {
			h.mu.RUnlock()
			return p, nil
		}
		stored, ok := h.state.Sources[sourceID]
		h.mu.RUnlock()
		if !ok || stored.Active == nil {
			return nil, fmt.Errorf("source not installed: %s", sourceID)
		}
		if !stored.Enabled {
			return nil, newProtocolError("source_disabled", "Source is disabled.")
		}
		manifest := stored.Active.Manifest
		p, err := newPluginRuntime(ctx, h, sourceID, stored.Active.PackageDir, manifest, stored.OwnerBinding)
		if err != nil {
			return nil, err
		}
		h.mu.Lock()
		current := h.runtimes[sourceID]
		latest, stillInstalled := h.state.Sources[sourceID]
		if current != nil && !current.stopped.Load() {
			h.mu.Unlock()
			p.closeAndWait()
			return current, nil
		}
		if !stillInstalled || !sameActiveRelease(stored, latest) || !latest.Enabled {
			h.mu.Unlock()
			p.closeAndWait()
			continue
		}
		h.runtimes[sourceID] = p
		h.mu.Unlock()
		return p, nil
	}
}

func (h *Host) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	p, err := h.runtimeLocked(ctx, sourceID)
	if err != nil {
		return err
	}
	raw, err := p.call(ctx, method, params, false)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
