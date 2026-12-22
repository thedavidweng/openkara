package sourcehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func conformanceSource(methods string) string {
	return `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.0.0', session:{state:'signed_out',account:null}}; },
` + methods + `
}`
}

func installConformanceSource(t *testing.T, source string, upstream *httptest.Server) *Host {
	t.Helper()
	fixture := startRegistry(t, source, upstream)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	return h
}

func protocolErrorCode(t *testing.T, err error) string {
	t.Helper()
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) {
		t.Fatalf("error is not a ProtocolError: %T %v", err, err)
	}
	return protocolErr.Code
}

func TestProtocolPromiseChainingResolveAndReject(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true}`)
		case "/bytes":
			_, _ = w.Write([]byte{0, 1, 2, 255})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	source := conformanceSource(`
  fetchJson(params) { return openkara.request({url: params.url + '/json', responseType:'json'}).then(res => ({status: res.status, ok: res.body.ok})); },
  fetchBytes(params) { return openkara.request({url: params.url + '/bytes', responseType:'bytes'}).then(res => ({typed: res.body instanceof Uint8Array, length: res.body.length, last: res.body[3]})); },
  rejected(params) { return openkara.request({url: params.url}).catch(error => ({caught: true, code: error.code, isError: error instanceof Error})); }
`)
	h := installConformanceSource(t, source, upstream)
	ctx := context.Background()
	var jsonOut struct {
		Status int  `json:"status"`
		OK     bool `json:"ok"`
	}
	if err := h.CallSource(ctx, "fixture", "fetchJson", map[string]any{"url": upstream.URL}, &jsonOut); err != nil {
		t.Fatal(err)
	}
	if jsonOut.Status != 200 || !jsonOut.OK {
		t.Fatalf("bad json promise result %+v", jsonOut)
	}
	var bytesOut struct {
		Typed  bool `json:"typed"`
		Length int  `json:"length"`
		Last   int  `json:"last"`
	}
	if err := h.CallSource(ctx, "fixture", "fetchBytes", map[string]any{"url": upstream.URL}, &bytesOut); err != nil {
		t.Fatal(err)
	}
	if !bytesOut.Typed || bytesOut.Length != 4 || bytesOut.Last != 255 {
		t.Fatalf("bad bytes promise result %+v", bytesOut)
	}
	var rejected struct {
		Caught  bool   `json:"caught"`
		Code    string `json:"code"`
		IsError bool   `json:"isError"`
	}
	if err := h.CallSource(ctx, "fixture", "rejected", map[string]any{"url": "https://example.invalid/"}, &rejected); err != nil {
		t.Fatal(err)
	}
	if !rejected.Caught || !rejected.IsError || rejected.Code != "invalid_resource" {
		t.Fatalf("bad rejection envelope %+v", rejected)
	}
}

func TestProtocolPromiseNetworkRejectionCode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	declaredURL := upstream.URL
	source := conformanceSource(`
  rejected(params) { return openkara.request({url: params.url}).catch(error => ({code: error.code, isError: error instanceof Error})); }
`)
	h := installConformanceSource(t, source, upstream)
	upstream.Close()
	var rejected struct {
		Code    string `json:"code"`
		IsError bool   `json:"isError"`
	}
	if err := h.CallSource(context.Background(), "fixture", "rejected", map[string]any{"url": declaredURL + "/"}, &rejected); err != nil {
		t.Fatal(err)
	}
	if !rejected.IsError || rejected.Code != "network" {
		t.Fatalf("bad network rejection %+v", rejected)
	}
}

func TestProtocolSandboxThisBindingTimersAndStorage(t *testing.T) {
	source := conformanceSource(`
  marker: 'bound',
  sandbox() {
    let evalName = '', functionName = '', asyncFunctionName = '';
    try { eval('1+1'); } catch (error) { evalName = error.name; }
    try { new Function('return 1')(); } catch (error) { functionName = error.name; }
    try { new (async function(){}.constructor)('')(); } catch (error) { asyncFunctionName = error.name; }
    return {evalName, functionName, asyncFunctionName, interval: typeof setInterval, immediate: typeof setImmediate, timeout: typeof setTimeout, missingStorage: typeof openkara.storage.get('missing')};
  },
  thisTest() { return {undefinedThis: this === undefined, marker: this && this.marker}; },
  async timerTest() {
    let fired = false;
    const cancelled = setTimeout(() => { fired = true; }, 1);
    clearTimeout(cancelled);
    const id = await new Promise(resolve => { const timer = setTimeout(() => resolve(timer), 1); });
    await new Promise(resolve => setTimeout(resolve, 5));
    return {numericId: typeof id === 'number' && id > 0, cancelledType: typeof cancelled, fired};
  }
`)
	h := installConformanceSource(t, source, nil)
	ctx := context.Background()
	var sandbox struct {
		EvalName          string `json:"evalName"`
		FunctionName      string `json:"functionName"`
		AsyncFunctionName string `json:"asyncFunctionName"`
		Interval          string `json:"interval"`
		Immediate         string `json:"immediate"`
		Timeout           string `json:"timeout"`
		MissingStorage    string `json:"missingStorage"`
	}
	if err := h.CallSource(ctx, "fixture", "sandbox", nil, &sandbox); err != nil {
		t.Fatal(err)
	}
	if sandbox.EvalName == "" || sandbox.FunctionName == "" || sandbox.AsyncFunctionName == "" {
		t.Fatalf("dynamic code was not blocked: %+v", sandbox)
	}
	if sandbox.Interval != "undefined" || sandbox.Immediate != "undefined" || sandbox.Timeout != "function" || sandbox.MissingStorage != "undefined" {
		t.Fatalf("bad sandbox/storage surface %+v", sandbox)
	}
	var thisOut struct {
		UndefinedThis bool   `json:"undefinedThis"`
		Marker        string `json:"marker"`
	}
	if err := h.CallSource(ctx, "fixture", "thisTest", nil, &thisOut); err != nil {
		t.Fatal(err)
	}
	if thisOut.UndefinedThis || thisOut.Marker != "bound" {
		t.Fatalf("default export was not bound as this: %+v", thisOut)
	}
	var timerOut struct {
		NumericID     bool   `json:"numericId"`
		CancelledType string `json:"cancelledType"`
		Fired         bool   `json:"fired"`
	}
	if err := h.CallSource(ctx, "fixture", "timerTest", nil, &timerOut); err != nil {
		t.Fatal(err)
	}
	if !timerOut.NumericID || timerOut.CancelledType != "number" || timerOut.Fired {
		t.Fatalf("bad protocol timers %+v", timerOut)
	}
}

func TestProtocolNetworkIsolationRedirectsUserinfoAndHeaders(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "other") }))
	defer other.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cross" {
			http.Redirect(w, r, other.URL+"/", http.StatusFound)
			return
		}
		fmt.Fprint(w, "same")
	}))
	defer redirector.Close()
	source := conformanceSource(`
  fetch(params) { return openkara.request({url: params.url, headers: params.headers || {}}).then(res => ({status: res.status})).catch(error => ({code: error.code})); }
`)
	h := installConformanceSource(t, source, redirector)
	ctx := context.Background()
	var out struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
	}
	call := func(rawurl string, headers map[string]string) {
		t.Helper()
		out.Status, out.Code = 0, ""
		if err := h.CallSource(ctx, "fixture", "fetch", map[string]any{"url": rawurl, "headers": headers}, &out); err != nil {
			t.Fatal(err)
		}
	}
	call(redirector.URL+"/cross", nil)
	if out.Code != "invalid_resource" {
		t.Fatalf("cross-origin redirect was not rejected: %+v", out)
	}
	call(strings.Replace(redirector.URL, "http://", "http://user:pass@", 1)+"/", nil)
	if out.Code != "invalid_resource" {
		t.Fatalf("userinfo URL was not rejected: %+v", out)
	}
	call(redirector.URL+"/", map[string]string{"Content-Length": "1"})
	if out.Code != "invalid_resource" {
		t.Fatalf("forbidden framing header was not rejected: %+v", out)
	}
	call(redirector.URL+"/", map[string]string{"Referer": "http://example.invalid/"})
	if out.Code != "invalid_resource" {
		t.Fatalf("non-HTTPS Referer was not rejected: %+v", out)
	}
	call(redirector.URL+"/", map[string]string{"X-Test": "1", "x-test": "2"})
	if out.Code != "invalid_resource" {
		t.Fatalf("duplicate case-insensitive headers were not rejected: %+v", out)
	}
	if err := validatePluginURL(mustParseURL(t, "https://127.0.0.1/"), false); err == nil {
		t.Fatal("loopback SSRF should be rejected without the development override")
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSourceErrorDetailsAreLoggedAtDebugLevel(t *testing.T) {
	source := conformanceSource(`
  codedFailure() { const error = new Error('upstream secret detail'); error.code = 'rate_limited'; throw error; },
  plainFailure() { throw new Error('uncoded detail'); }
`)
	h := installConformanceSource(t, source, nil)
	var logs bytes.Buffer
	oldOutput := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldOutput)
		log.SetFlags(oldFlags)
	})

	err := h.CallSource(context.Background(), "fixture", "codedFailure", nil, nil)
	if protocolErrorCode(t, err) != "rate_limited" {
		t.Fatalf("wrong coded error: %v", err)
	}
	if strings.Contains(err.Error(), "upstream secret detail") {
		t.Fatalf("source error message leaked to caller: %q", err.Error())
	}
	text := logs.String()
	if !strings.Contains(text, "level=debug") || !strings.Contains(text, `"method":"codedFailure"`) || !strings.Contains(text, `"code":"rate_limited"`) || !strings.Contains(text, "upstream secret detail") {
		t.Fatalf("source error was not diagnosable from debug log: %q", text)
	}

	logs.Reset()
	err = h.CallSource(context.Background(), "fixture", "plainFailure", nil, nil)
	if protocolErrorCode(t, err) != "internal" {
		t.Fatalf("wrong uncoded error: %v", err)
	}
	if !strings.Contains(logs.String(), "uncoded detail") {
		t.Fatalf("uncoded source error was not logged: %q", logs.String())
	}
}

func TestProtocolErrorsResultCapUnsupportedAndStartupDescribe(t *testing.T) {
	source := conformanceSource(`
  authError() { const error = new Error('secret upstream token'); error.code = 'authentication_required'; throw error; },
  unknownError() { throw new Error('secret upstream token'); },
  bigResult() { return {text: 'x'.repeat(1024 * 1024)}; }
`)
	h := installConformanceSource(t, source, nil)
	ctx := context.Background()
	if err := h.CallSource(ctx, "fixture", "authError", nil, nil); protocolErrorCode(t, err) != "authentication_required" {
		t.Fatalf("wrong auth error code: %v", err)
	} else if strings.Contains(err.Error(), "secret upstream token") {
		t.Fatalf("source error message was not sanitized: %q", err.Error())
	}
	if err := h.CallSource(ctx, "fixture", "unknownError", nil, nil); protocolErrorCode(t, err) != "internal" {
		t.Fatalf("wrong unknown error code: %v", err)
	} else if strings.Contains(err.Error(), "secret upstream token") {
		t.Fatalf("unknown source error was not sanitized: %q", err.Error())
	}
	if err := h.CallSource(ctx, "fixture", "missingMethod", nil, nil); protocolErrorCode(t, err) != "unsupported_operation" {
		t.Fatalf("wrong missing-method code: %v", err)
	}
	if err := h.CallSource(ctx, "fixture", "bigResult", nil, nil); protocolErrorCode(t, err) != "internal" {
		t.Fatalf("wrong oversized-result code: %v", err)
	}

	badSource := `export default {describe(){return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'9.9.9', session:{state:'signed_out',account:null}}}}`
	badFixture := startRegistry(t, badSource, nil)
	badHost := newTestHost(t)
	if _, err := badHost.AddRegistry(ctx, badFixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := badHost.InstallSource(ctx, badFixture.registryID, badFixture.manifest.PackageID, "", nil); protocolErrorCode(t, err) != "incompatible_plugin" {
		t.Fatalf("wrong startup describe error: %v", err)
	}
	if _, err := badHost.StoredSource("fixture"); err == nil {
		t.Fatal("incompatible candidate was activated")
	}
}

func TestProtocolCancellationKeepsSharedRuntime(t *testing.T) {
	source := conformanceSource(`
  wait() { return new Promise(() => {}); },
  state() { return {fresh: true}; }
`)
	h := installConformanceSource(t, source, nil)
	ctx, cancel := context.WithCancel(context.Background())
	waitErr := make(chan error, 1)
	go func() {
		waitErr <- h.CallSource(ctx, "fixture", "wait", nil, nil)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		runtime := h.runtimes["fixture"]
		h.mu.RUnlock()
		if runtime != nil && runtime.pendingCount.Load() == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-waitErr; protocolErrorCode(t, err) != "cancelled" {
		t.Fatalf("wrong cancellation error: %v", err)
	}
	var out struct {
		Fresh bool `json:"fresh"`
	}
	if err := h.CallSource(context.Background(), "fixture", "state", nil, &out); err != nil {
		t.Fatalf("cancellation stopped the shared runtime: %v", err)
	}
	if !out.Fresh {
		t.Fatal("shared runtime returned bad state")
	}
}

func TestProtocolCancelledCallsKeepTheirSlotUntilSettled(t *testing.T) {
	source := conformanceSource(`
  wait() { setTimeout(() => {}, 60000); return new Promise(() => {}); },
  ping() { return {ok: true}; }
`)
	h := installConformanceSource(t, source, nil)
	ctx, cancel := context.WithCancel(context.Background())
	const calls = maxConcurrentCalls
	errs := make(chan error, calls)
	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- h.CallSource(ctx, "fixture", "wait", nil, nil)
		}()
	}
	// Each running call holds a timer. A call cancelled before the module runs
	// it frees its slot, so registration alone is not enough.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		runtime := h.runtimes["fixture"]
		h.mu.RUnlock()
		if runtime != nil && runtime.timerCount.Load() == calls {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	wg.Wait()
	close(errs)
	// Every wait call returned cancelled to its caller, but the module code
	// never settles, so the slots must stay occupied: the source is still
	// working on them and cannot admit new calls.
	h.mu.RLock()
	runtime := h.runtimes["fixture"]
	h.mu.RUnlock()
	if runtime == nil {
		t.Fatal("cancellation stopped the shared runtime")
	}
	if got := runtime.pendingCount.Load(); got != calls {
		t.Fatalf("pending count after cancellation = %d, want %d", got, calls)
	}
	if err := h.CallSource(context.Background(), "fixture", "ping", nil, nil); protocolErrorCode(t, err) != "busy" {
		t.Fatalf("call beyond still-occupied slots error = %v", err)
	}
}

func TestProtocolCancelledCallFreesSlotWhenItSettles(t *testing.T) {
	source := conformanceSource(`
  slow() { return new Promise(resolve => setTimeout(() => resolve({ok: true}), 300)); },
  ping() { return {ok: true}; }
`)
	h := installConformanceSource(t, source, nil)
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		errs <- h.CallSource(ctx, "fixture", "slow", nil, nil)
	}()
	// The timer shows that the module is running the call.
	for started := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		h.mu.RLock()
		runtime := h.runtimes["fixture"]
		h.mu.RUnlock()
		if runtime != nil && runtime.timerCount.Load() == 1 {
			break
		}
		if time.Now().After(started) {
			t.Fatal("the call did not start")
		}
	}
	cancel()
	if err := <-errs; protocolErrorCode(t, err) != "cancelled" {
		t.Fatalf("wrong cancellation error: %v", err)
	}
	// The promise settles shortly after the cancellation; the slot must be
	// freed once it does rather than being held until shutdown.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		runtime := h.runtimes["fixture"]
		h.mu.RUnlock()
		if runtime != nil && runtime.pendingCount.Load() == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.mu.RLock()
	runtime := h.runtimes["fixture"]
	h.mu.RUnlock()
	var got int64 = -1
	if runtime != nil {
		got = runtime.pendingCount.Load()
	}
	t.Fatalf("settled cancelled call never freed its slot: pending=%d", got)
}

func TestProtocolInFlightRequestLimit(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		fmt.Fprint(w, "done")
	}))
	defer upstream.Close()
	defer close(release)
	source := conformanceSource(`
  fire(params) { const promise = openkara.request({url: params.url}); promise.then(() => {}, () => {}); return {started: true}; },
  probe(params) { return openkara.request({url: params.url}).then(() => ({code: 'resolved'})).catch(error => ({code: error.code})); }
`)
	h := installConformanceSource(t, source, upstream)
	ctx := context.Background()
	for i := 0; i < maxInFlightRequests; i++ {
		if err := h.CallSource(ctx, "fixture", "fire", map[string]any{"url": upstream.URL}, nil); err != nil {
			t.Fatalf("fire %d: %v", i, err)
		}
	}
	var probe struct {
		Code string `json:"code"`
	}
	if err := h.CallSource(ctx, "fixture", "probe", map[string]any{"url": upstream.URL}, &probe); err != nil {
		t.Fatal(err)
	}
	if probe.Code != "busy" {
		t.Fatalf("ninth in-flight request code = %q", probe.Code)
	}
}

func TestProtocolConcurrentCallLimit(t *testing.T) {
	source := conformanceSource(`
  wait() { return new Promise(() => {}); },
  ping() { return {ok: true}; }
`)
	h := installConformanceSource(t, source, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const calls = maxConcurrentCalls
	errs := make(chan error, calls)
	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- h.CallSource(ctx, "fixture", "wait", nil, nil)
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		runtime := h.runtimes["fixture"]
		h.mu.RUnlock()
		if runtime != nil && runtime.pendingCount.Load() == calls {
			break
		}
		time.Sleep(time.Millisecond)
	}
	h.mu.RLock()
	runtime := h.runtimes["fixture"]
	h.mu.RUnlock()
	if runtime == nil || runtime.pendingCount.Load() != calls {
		t.Fatalf("concurrent calls did not become pending")
	}
	if err := h.CallSource(context.Background(), "fixture", "ping", nil, nil); protocolErrorCode(t, err) != "busy" {
		t.Fatalf("17th concurrent call error = %v", err)
	}
	cancel()
	wg.Wait()
	close(errs)
	for err := range errs {
		if protocolErrorCode(t, err) != "cancelled" {
			t.Fatalf("cancelled wait error = %v", err)
		}
	}
}
