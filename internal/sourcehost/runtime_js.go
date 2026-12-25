//go:build js

package sourcehost

import (
	"context"
	"sync/atomic"

	"github.com/thedavidweng/openkara/internal/model"
)

// The website preview has no way to install a source, so its build leaves out
// the plugin engine and starting one always fails.
type pluginRuntime struct {
	stopped          atomic.Bool
	pendingCount     atomic.Int64
	inFlightRequests atomic.Int64
	sessionGate      chan struct{}
	sessionReady     atomic.Bool
}

func newPluginRuntime(context.Context, *Host, string, string, model.SourceManifest, string) (*pluginRuntime, error) {
	return nil, protoErr("source_unavailable")
}

func (p *pluginRuntime) call(context.Context, string, any, bool) ([]byte, error) {
	return nil, protoErr("source_unavailable")
}

func (p *pluginRuntime) abort()        {}
func (p *pluginRuntime) closeAndWait() {}
func (p *pluginRuntime) resetCookies() {}
