//go:build !js

package sourcehost

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
)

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

func (p *pluginRuntime) installGlobals() error {
	strictArg := func(r *moejs.Realm, args []moejs.Value, index int) (string, error) {
		return strictString(r, moejs.Arg(args, index))
	}
	persist := func(next map[string]string) (moejs.Value, error) {
		p.storage = next
		return moejs.Undefined(), p.saveStorage()
	}
	storage := map[string]any{
		"get": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			key, err := strictArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			if value, ok := p.storage[key]; ok {
				return moejs.String(value), nil
			}
			return moejs.Undefined(), nil
		}),
		"set": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			key, err := strictArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			value, err := strictArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(key) == 0 || len(key) > 256 {
				return moejs.Undefined(), errors.New("storage keys must be 1 to 256 bytes")
			}
			next := maps.Clone(p.storage)
			next[key] = value
			if storageSize(next) > 1024*1024 {
				return moejs.Undefined(), errors.New("source storage is full")
			}
			return persist(next)
		}),
		"remove": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			key, err := strictArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			delete(p.storage, key)
			return persist(p.storage)
		}),
		"clear": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			return persist(map[string]string{})
		}),
		"keys": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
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
		for candidate := uint32(1); candidate <= maxProtocolTimers; candidate++ {
			if _, exists := p.timers[candidate]; !exists {
				id = candidate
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
	setGlobal := func(name string, value moejs.Value) error {
		return globalObject.SetProp(p.rt.Realm(), p.rt.Realm().KeyFromGoString(name), value)
	}
	for name, value := range map[string]moejs.Value{"setTimeout": setTimeout, "clearTimeout": clearTimeout, "setInterval": moejs.Undefined(), "clearInterval": moejs.Undefined(), "setImmediate": moejs.Undefined(), "clearImmediate": moejs.Undefined()} {
		if err := setGlobal(name, value); err != nil {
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

func coerceString(r *moejs.Realm, value moejs.Value) (string, error) {
	text, err := r.ToString(value)
	if err != nil {
		return "", err
	}
	return text.GoString(), nil
}

func scalarString(r *moejs.Realm, args []moejs.Value, index int) (string, error) {
	return coerceString(r, moejs.Arg(args, index))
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

func native(fn func(*moejs.Realm, []moejs.Value) (moejs.Value, error)) moejs.NativeFunc {
	return func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (value moejs.Value, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				if recoveredErr, ok := recovered.(error); ok {
					value, err = moejs.Undefined(), recoveredErr
				} else {
					panic(recovered)
				}
			}
		}()
		return fn(r, args)
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func must2[A, B any](a A, b B, err error) (A, B) {
	if err != nil {
		panic(err)
	}
	return a, b
}

func (p *pluginRuntime) property(object moejs.Value, name string) (moejs.Value, error) {
	return p.rt.Get(object, name)
}

func optionalBytesProperty(p *pluginRuntime, object moejs.Value, name string) ([]byte, bool, error) {
	value, err := p.property(object, name)
	if err != nil || value.IsUndefined() || value.IsNull() {
		return nil, false, err
	}
	data, err := bytesValue(p.rt.Realm(), value)
	return data, true, err
}

func stringProperty(p *pluginRuntime, object moejs.Value, name string) (string, error) {
	value, err := p.property(object, name)
	if err != nil {
		return "", err
	}
	return coerceString(p.rt.Realm(), value)
}

func boolProperty(p *pluginRuntime, object moejs.Value, name string, fallback bool) (bool, error) {
	value, err := p.property(object, name)
	if err != nil || value.IsUndefined() || value.IsNull() {
		return fallback, err
	}
	var out bool
	err = p.rt.Unmarshal(value, &out)
	return out, err
}
