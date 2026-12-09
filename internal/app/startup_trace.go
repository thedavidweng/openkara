package app

import (
	"fmt"
	"os"
	"sync"
	"time"
)

type startupTracer struct {
	enabled bool
	mu      sync.Mutex
	start   time.Time
	last    time.Time
}

var startupTrace = &startupTracer{enabled: os.Getenv("OPENKARA_STARTUP_TRACE") == "1"}

func BeginStartupTrace() {
	if !startupTrace.enabled {
		return
	}
	now := time.Now()
	startupTrace.mu.Lock()
	startupTrace.start = now
	startupTrace.last = now
	startupTrace.mu.Unlock()
}

func TraceStartup(step string) {
	if !startupTrace.enabled {
		return
	}
	now := time.Now()
	startupTrace.mu.Lock()
	if startupTrace.start.IsZero() {
		startupTrace.start = now
		startupTrace.last = now
	}
	total := now.Sub(startupTrace.start)
	delta := now.Sub(startupTrace.last)
	startupTrace.last = now
	startupTrace.mu.Unlock()
	fmt.Fprintf(os.Stderr, "startup-trace total_ms=%d delta_ms=%d step=%s\n", total.Milliseconds(), delta.Milliseconds(), step)
}
