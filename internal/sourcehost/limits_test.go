//go:build !js

package sourcehost

import (
	"context"
	"strings"
	"testing"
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

func TestSilentServerFailsBeforeTheCallDeadline(t *testing.T) {
	h := newTestHost(t)
	installFixture(t, h, startRegistry(t, pluginSource, nil))
	if err := h.CallSource(context.Background(), "fixture", "ping", map[string]any{"value": 1}, nil); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	transport := h.runtimes["fixture"].transport
	h.mu.Unlock()
	if timeout := transport.ResponseHeaderTimeout; timeout <= 0 || timeout >= operationTimeout {
		t.Errorf("response header timeout = %v, call deadline = %v", timeout, operationTimeout)
	}
	if transport.IdleConnTimeout <= 0 {
		t.Error("idle connections never close")
	}
}
