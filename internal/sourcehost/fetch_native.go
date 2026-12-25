//go:build !js

package sourcehost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
)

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
