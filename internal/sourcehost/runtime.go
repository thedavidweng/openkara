package sourcehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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
