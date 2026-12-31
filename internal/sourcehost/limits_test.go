//go:build !js

package sourcehost

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRunawayRecursionFailsOnlyItsCall(t *testing.T) {
	source := strings.Replace(pluginSource, "export default {", `
const deep = n => deep(n + 1) + 1;
const nested = {}; nested.toJSON = () => JSON.stringify(nested);
const proxied = new Proxy({}, {get: (target, key, self) => self[key]});
export default {
  recurse() { return {value: deep(0)}; },
  recurseJSON() { return nested; },
  recurseProxy() { return {value: proxied.x}; },`, 1)
	fixture := startRegistry(t, source, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	ctx := context.Background()
	var pong struct{ Value int }
	if err := h.CallSource(ctx, "fixture", "ping", map[string]any{"value": 1}, &pong); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	before := h.runtimes["fixture"]
	h.mu.Unlock()
	for _, method := range []string{"recurse", "recurseJSON", "recurseProxy"} {
		if err := h.CallSource(ctx, "fixture", method, nil, nil); err == nil {
			t.Errorf("%s returned no error", method)
		}
	}
	if err := h.CallSource(ctx, "fixture", "ping", map[string]any{"value": 1}, &pong); err != nil || pong.Value != 2 {
		t.Fatalf("the source does not answer after a stack overflow: %v", err)
	}
	h.mu.Lock()
	after := h.runtimes["fixture"]
	h.mu.Unlock()
	if before == nil || before != after {
		t.Fatal("a stack overflow stopped the source")
	}
}

func TestSilentServerFailsOnlyItsRequest(t *testing.T) {
	if responseHeaderTimeout >= operationTimeout {
		t.Fatalf("response header timeout %v is not below the call deadline %v", responseHeaderTimeout, operationTimeout)
	}
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer upstream.Close()
	defer close(release)
	source := strings.Replace(pluginSource, "export default {", `export default {
  async silent(params) {
    try { await openkara.request({url: params.url}); } catch (error) { return {code: error.code}; }
    return {code: ''};
  },`, 1)
	h := newTestHost(t)
	installFixture(t, h, startRegistry(t, source, upstream))
	ctx := context.Background()
	ping := func() {
		t.Helper()
		if err := h.CallSource(ctx, "fixture", "ping", map[string]any{"value": 1}, nil); err != nil {
			t.Fatal(err)
		}
	}
	ping()
	h.mu.Lock()
	before := h.runtimes["fixture"]
	h.mu.Unlock()
	if before.transport.ResponseHeaderTimeout != responseHeaderTimeout {
		t.Fatalf("response header timeout = %v", before.transport.ResponseHeaderTimeout)
	}
	before.transport.ResponseHeaderTimeout = 50 * time.Millisecond
	var result struct{ Code string }
	if err := h.CallSource(ctx, "fixture", "silent", map[string]any{"url": upstream.URL}, &result); err != nil || result.Code != networkFetchError().code {
		t.Fatalf("silent server gave %q, %v", result.Code, err)
	}
	ping()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.runtimes["fixture"] != before {
		t.Fatal("a silent server stopped the source")
	}
}
