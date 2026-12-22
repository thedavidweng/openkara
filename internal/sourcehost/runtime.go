package sourcehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MoeForge/moejs"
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

var protocolMessages = map[string]string{
	"internal":              "Source request failed (internal). Retry, sign in, or update the source as appropriate.",
	"source_unavailable":    "Source stopped. Retry or update the source.",
	"unsupported_operation": "This source operation is not supported.",
	"busy":                  "Source is busy. Wait for another request to finish.",
	"cancelled":             "Source request cancelled.",
	"invalid_request":       "Source request is invalid.",
	"incompatible_plugin":   "Source description does not match the verified package. Install a compatible source update.",
	"source_disabled":       "Source is disabled.",
}

func protoErr(code string) *ProtocolError {
	message, ok := protocolMessages[code]
	if !ok {
		message = "Source request failed (" + code + "). Retry, sign in, or update the source as appropriate."
	}
	return newProtocolError(code, message)
}

func protocolErrorForCode(code string) (*ProtocolError, bool) {
	switch code {
	case "invalid_request", "invalid_resource", "incompatible_plugin", "unsupported_operation", "authentication_required", "session_expired", "challenge_expired", "invalid_cursor", "not_found", "network", "rate_limited", "busy", "cancelled", "source_disabled", "source_unavailable", "internal":
		return protoErr(code), true
	}
	return nil, false
}

func stoppedAtLimitError() *ProtocolError {
	return newProtocolError("source_unavailable", "Source stopped at its time or memory limit. Retry the operation.")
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

type pluginRuntime struct {
	rt       *moejs.Runtime
	loop     *eventloop.Loop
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

	// sessionGate serializes the credential restore. sessionReady is set once
	// the engine has its saved session, cannot get it, or starts a new sign-in.
	sessionGate  chan struct{}
	sessionReady atomic.Bool

	timerSet   moejs.Value
	timerClear moejs.Value
	timers     map[uint32]moejs.Value
	timerCount atomic.Int64

	idleMu    sync.Mutex
	idleTimer *time.Timer
	lastUsed  atomic.Int64

	redactor *sourceRedactor
}

type pendingCall struct {
	id         uint64
	runtime    *pluginRuntime
	done       chan struct{}
	settled    chan struct{}
	once       sync.Once
	settleOnce sync.Once
	ctx        context.Context
	method     string
	raw        []byte
	err        error
	wdMu       sync.Mutex
	wdDisarmed bool
	watchdog   *time.Timer
	stopCancel func() bool
}

// settleLockedRelease deregisters the call the moment the module code
// settles: the concurrency slot is held until then, never just until the
// caller stops waiting.
func (c *pendingCall) releaseWatchdogs() {
	c.wdMu.Lock()
	c.wdDisarmed = true
	watchdog, stopCancel := c.watchdog, c.stopCancel
	c.watchdog, c.stopCancel = nil, nil
	c.wdMu.Unlock()
	if watchdog != nil {
		watchdog.Stop()
	}
	if stopCancel != nil {
		stopCancel()
	}
}

// armWatchdogs installs the call's watchdogs, or disarms them itself when
// the call already settled — shutdown can settle a call whose setup is still
// in progress, and timers registered after that settlement must not leak.
func (c *pendingCall) armWatchdogs(watchdog *time.Timer, stopCancel func() bool) {
	c.wdMu.Lock()
	if c.wdDisarmed {
		c.wdMu.Unlock()
		if watchdog != nil {
			watchdog.Stop()
		}
		if stopCancel != nil {
			stopCancel()
		}
		return
	}
	c.watchdog = watchdog
	c.stopCancel = stopCancel
	c.wdMu.Unlock()
}

// finish records the caller-visible result. It also marks the call settled:
// the module code produced a final result, so no deadline watchdog is needed.
func (c *pendingCall) finish(raw []byte, err error) bool {
	c.settle()
	first := false
	c.once.Do(func() {
		c.raw, c.err = raw, err
		close(c.done)
		first = true
	})
	return first
}

// finishWithoutSettling ends the caller-visible wait while the module code is
// still running. Per the source protocol, a cancelled call keeps its deadline
// until it settles; only a call that never settles stops the source.
func (c *pendingCall) finishWithoutSettling(err error) bool {
	first := false
	c.once.Do(func() {
		c.err = err
		close(c.done)
		first = true
	})
	return first
}

func (c *pendingCall) settle() {
	c.settleOnce.Do(func() {
		c.releaseWatchdogs()
		close(c.settled)
		if c.runtime != nil {
			c.runtime.unregisterCall(c)
		}
	})
}

func (c *pendingCall) settledYet() bool {
	select {
	case <-c.settled:
		return true
	default:
		return false
	}
}

func (c *pendingCall) finished() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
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
		sessionGate:  make(chan struct{}, 1),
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
		return nil, protoErr("incompatible_plugin")
	}
	if description.Protocol.Major != protocolMajor || description.SourceID != manifest.SourceID || description.PackageID != manifest.PackageID || description.PackageVersion != manifest.Version {
		p.closeAndWait()
		return nil, protoErr("incompatible_plugin")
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
			callErr = protoErr("cancelled")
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
		return nil, protoErr("invalid_request")
	}
	exempt := control || method == "auth.cancel" || method == "auth.sign_out"
	if !exempt && p.pendingCount.Load() >= maxConcurrentCalls {
		return nil, protoErr("busy")
	}
	call := &pendingCall{done: make(chan struct{}), settled: make(chan struct{}), ctx: ctx, method: method, runtime: p}
	p.pendingMu.Lock()
	if p.stopped.Load() {
		p.pendingMu.Unlock()
		return nil, protoErr("source_unavailable")
	}
	p.nextCallID++
	call.id = p.nextCallID
	p.pending[p.nextCallID] = call
	p.pendingCount.Add(1)
	p.pendingMu.Unlock()
	p.touch()
	return call, nil
}

func (p *pluginRuntime) unregisterCall(call *pendingCall) {
	p.pendingMu.Lock()
	if p.pending[call.id] == call {
		delete(p.pending, call.id)
		p.pendingCount.Add(-1)
	}
	p.pendingMu.Unlock()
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
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		call.finish(nil, protoErr("invalid_request"))
	} else {
		p.redactor.rememberCredentials(params)
		if method == "auth.sign_out" {
			p.resetCookies()
		}
		deadline := operationTimeout
		if method == "describe" {
			deadline = describeTimeout
		}
		// The host owns cancellation: the caller stops waiting when its
		// context ends, but the module code keeps running until it settles,
		// and the concurrency slot stays occupied until then. Only a call
		// still unsettled at the deadline stops the source, so one cancelled
		// call never takes down the shared instance for the others. Both
		// watchdogs are timer registrations rather than per-call goroutines;
		// settle() disarms them.
		var stopCancel func() bool
		if ctxDone := ctx.Done(); ctxDone != nil {
			stopCancel = context.AfterFunc(ctx, func() {
				// Direct, not through the event loop: a runaway invoke
				// blocking the loop must still unblock its caller, and the
				// caller-visible result is independent of module execution,
				// which settles and frees the slot on its own.
				call.finishWithoutSettling(protoErr("cancelled"))
			})
		}
		watchdog := time.AfterFunc(deadline, func() {
			if call.settledYet() {
				return
			}
			call.finishWithoutSettling(stoppedAtLimitError())
			p.abort()
		})
		call.armWatchdogs(watchdog, stopCancel)
		if !p.loop.RunOnLoop(func(rt *moejs.Runtime) {
			p.invoke(rt, call, method, paramsRaw)
		}) {
			call.finish(nil, protoErr("source_unavailable"))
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
		call.finish(nil, p.errorFromThrown(rt, call.method, exception.Value))
		return
	}
	call.finish(nil, protoErr("internal"))
}

func (p *pluginRuntime) errorFromThrown(rt *moejs.Runtime, method string, thrown moejs.Value) error {
	code, message := "", ""
	if thrown.IsObject() {
		codeValue, err := rt.Get(thrown, "code")
		if err == nil && codeValue.IsString() {
			code = codeValue.AsString().GoString()
		}
		if messageValue, err := rt.Get(thrown, "message"); err == nil && messageValue.IsString() {
			message = messageValue.AsString().GoString()
		}
	} else if thrown.IsString() {
		message = thrown.AsString().GoString()
	}
	if message == "" {
		message = "source threw a non-Error value"
	}
	if code == "" {
		code = "internal"
	}
	message = truncateLogText(p.redactor.redactString(message), 1024)
	log.Printf("openkara::streaming_source source=%s level=debug message=%q fields=%s", p.sourceID, "source call failed", truncateLogText(fmt.Sprintf(`{"method":%q,"code":%q,"error":%q}`, method, code, message), 4096))
	if protocolErr, ok := protocolErrorForCode(code); ok {
		return protocolErr
	}
	return protoErr("internal")
}

func (p *pluginRuntime) finishValue(rt *moejs.Runtime, call *pendingCall, value moejs.Value) {
	if call.finished() {
		// The caller already left (cancellation or deadline), but the module
		// code did produce its final result here, so the call has settled.
		call.settle()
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
		call.finish(nil, p.errorFromThrown(rt, call.method, moejs.Arg(args, 0)))
		return moejs.Undefined(), nil
	}))
	if _, err := rt.CallFunction(then, result, resolve, reject); err != nil {
		p.finishCallError(rt, call, err)
	}
	return true
}

func (p *pluginRuntime) invoke(rt *moejs.Runtime, call *pendingCall, method string, paramsRaw []byte) {
	if call.finished() {
		// Cancelled before reaching the loop: no module code ever ran, so
		// nothing can outlive the deadline.
		call.settle()
		return
	}
	fn, err := rt.Get(p.exports, method)
	if err != nil {
		p.finishCallError(rt, call, err)
		return
	}
	if !callableValue(fn) {
		call.finish(nil, protoErr("unsupported_operation"))
		return
	}
	arg, err := rt.ParseJSON(paramsRaw)
	if err != nil {
		call.finish(nil, protoErr("invalid_request"))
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

// instanceSnapshot is the immutable copy-on-mutation release record handed
// to source instances. It is cloned at most once per source generation:
// every state mutation that can change instance identity bumps the source
// generation, so a cache hit means the stored source is unchanged.
type instanceSnapshot struct {
	generation uint64
	stored     storedSource
}

func (h *Host) instanceSnapshotFor(sourceID string, gen uint64, stored storedSource) storedSource {
	h.snapMu.Lock()
	defer h.snapMu.Unlock()
	if snap, ok := h.snapshots[sourceID]; ok && snap.generation == gen {
		return snap.stored
	}
	cloned := cloneJSON(stored)
	h.snapshots[sourceID] = instanceSnapshot{generation: gen, stored: cloned}
	return cloned
}

func (h *Host) dropInstanceSnapshot(sourceID string) {
	h.snapMu.Lock()
	delete(h.snapshots, sourceID)
	h.snapMu.Unlock()
}

func sameActiveRelease(a, b storedSource) bool {
	if a.OwnerBinding != b.OwnerBinding || a.RegistryID != b.RegistryID {
		return false
	}
	if a.Active == nil || b.Active == nil {
		return a.Active == b.Active
	}
	return a.Active.PackageDir == b.Active.PackageDir && a.Active.ArchiveSHA256 == b.Active.ArchiveSHA256 && a.Active.Manifest.Version == b.Active.Manifest.Version && a.Active.Manifest.PackageID == b.Active.Manifest.PackageID
}

func (h *Host) runtimeInstanceLocked(ctx context.Context, sourceID string) (sourceInstance, error) {
	for {
		h.mu.RLock()
		if h.relocating {
			h.mu.RUnlock()
			return sourceInstance{}, ErrRelocating
		}
		stored, ok := h.state.Sources[sourceID]
		gen := h.sourceGenerations[sourceID]
		if ok && stored.Active != nil && stored.Enabled {
			if p := h.runtimes[sourceID]; p != nil && !p.stopped.Load() {
				snap := h.instanceSnapshotFor(sourceID, gen, stored)
				inst := sourceInstance{sourceID: sourceID, generation: gen, stored: snap, runtime: p}
				h.mu.RUnlock()
				return inst, nil
			}
		}
		h.mu.RUnlock()
		if !ok || stored.Active == nil {
			return sourceInstance{}, fmt.Errorf("source not installed: %s", sourceID)
		}
		if !stored.Enabled {
			return sourceInstance{}, newProtocolError("source_disabled", "Source is disabled.")
		}
		manifest := stored.Active.Manifest
		p, err := newPluginRuntime(ctx, h, sourceID, stored.Active.PackageDir, manifest, stored.OwnerBinding)
		if err != nil {
			return sourceInstance{}, err
		}
		h.mu.Lock()
		current := h.runtimes[sourceID]
		latest, stillInstalled := h.state.Sources[sourceID]
		latestGen := h.sourceGenerations[sourceID]
		if current != nil && !current.stopped.Load() {
			inst := sourceInstance{sourceID: sourceID, generation: latestGen, stored: h.instanceSnapshotFor(sourceID, latestGen, latest), runtime: current}
			h.mu.Unlock()
			p.closeAndWait()
			if !stillInstalled || latest.Active == nil || !latest.Enabled {
				continue
			}
			return inst, nil
		}
		if !stillInstalled || latestGen != gen || !sameActiveRelease(stored, latest) || !latest.Enabled {
			h.mu.Unlock()
			p.closeAndWait()
			continue
		}
		h.runtimes[sourceID] = p
		inst := sourceInstance{sourceID: sourceID, generation: latestGen, stored: h.instanceSnapshotFor(sourceID, latestGen, latest), runtime: p}
		h.mu.Unlock()
		return inst, nil
	}
}

func (h *Host) runtimeLocked(ctx context.Context, sourceID string) (*pluginRuntime, error) {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return inst.runtime, nil
}

func (h *Host) callInstance(ctx context.Context, inst sourceInstance, method string, params any, out any) error {
	if params == nil {
		params = map[string]any{}
	}
	raw, err := inst.runtime.call(ctx, method, params, false)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (h *Host) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return err
	}
	if err := h.ensureSession(ctx, inst); err != nil {
		return err
	}
	err = h.callInstance(ctx, inst, method, params, out)
	var protocolErr *ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == "session_expired" && h.sourceInstanceCurrent(inst) {
		h.publishSignIn(model.StreamingSession{SourceID: sourceID, Expired: true})
	}
	return err
}
