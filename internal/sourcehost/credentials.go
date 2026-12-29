package sourcehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/thedavidweng/openkara/internal/model"
)

type storedCredentialEnvelope struct {
	OwnerBinding string          `json:"owner_binding"`
	Credentials  json.RawMessage `json:"credentials"`
}

func (h *Host) saveCredential(sourceID, ownerBinding string, raw json.RawMessage) error {
	if ownerBinding == "" {
		return errors.New("source has no owner binding")
	}
	if !json.Valid(raw) {
		return errors.New("invalid credentials payload")
	}
	encoded, err := json.Marshal(storedCredentialEnvelope{
		OwnerBinding: ownerBinding,
		Credentials:  raw,
	})
	if err != nil {
		return err
	}
	return h.credentials.Set("openkara-streaming", sourceID, string(encoded))
}

func (h *Host) loadCredential(sourceID string, stored storedSource) (any, bool) {
	if stored.OwnerBinding == "" {
		return nil, false
	}
	secret, err := h.credentials.Get("openkara-streaming", sourceID)
	if err != nil || secret == "" {
		return nil, false
	}
	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(secret), &rawObj); err == nil {
		if _, hasOwner := rawObj["owner_binding"]; hasOwner {
			var env storedCredentialEnvelope
			if err := json.Unmarshal([]byte(secret), &env); err != nil || env.OwnerBinding == "" || env.OwnerBinding != stored.OwnerBinding {
				_ = h.credentials.Delete("openkara-streaming", sourceID)
				return nil, false
			}
			var creds any
			if err := json.Unmarshal(env.Credentials, &creds); err != nil {
				return nil, false
			}
			return creds, true
		}
	}
	// Legacy un-enveloped credential from an older Go host: accept only if the
	// installed source has not replaced a retired source with a different owner,
	// and rewrite it into the owner-bound envelope format.
	if stored.Retired != nil && stored.Retired.PreviousOwnerBinding != nil && *stored.Retired.PreviousOwnerBinding != stored.OwnerBinding {
		_ = h.credentials.Delete("openkara-streaming", sourceID)
		return nil, false
	}
	var creds any
	if err := json.Unmarshal([]byte(secret), &creds); err != nil {
		return nil, false
	}
	_ = h.saveCredential(sourceID, stored.OwnerBinding, json.RawMessage(secret))
	return creds, true
}

func (h *Host) migrateTauriCredential(sourceID, ownerBinding string) {
	if ownerBinding == "" {
		return
	}
	if _, err := h.credentials.Get("openkara-streaming", sourceID); err == nil {
		return
	}
	service := tauriCredentialService
	legacyAccount := tauriCredentialAccount(ownerBinding)
	legacy, err := h.credentials.Get(service, legacyAccount)
	if err != nil || legacy == "" {
		return
	}
	var stored struct {
		OwnerBinding string            `json:"owner_binding"`
		Credentials  map[string]string `json:"credentials"`
		Entries      map[string]string `json:"entries"`
	}
	if err := json.Unmarshal([]byte(legacy), &stored); err != nil || stored.OwnerBinding != ownerBinding {
		return
	}
	legacyCredentials := stored.Credentials
	if len(legacyCredentials) == 0 {
		legacyCredentials = stored.Entries
	}
	if len(legacyCredentials) == 0 {
		return
	}
	payload, err := json.Marshal(legacyCredentials)
	if err == nil {
		_ = h.saveCredential(sourceID, ownerBinding, payload)
	}
}

func (h *Host) loadCredentialForInstance(inst sourceInstance) (any, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.sourceInstanceCurrentLocked(inst) {
		return nil, false, ErrSourceChanged
	}
	creds, ok := h.loadCredential(inst.sourceID, inst.stored)
	return creds, ok, nil
}

func (h *Host) migrateTauriCredentialForInstance(inst sourceInstance) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.sourceInstanceCurrentLocked(inst) {
		return ErrSourceChanged
	}
	h.migrateTauriCredential(inst.sourceID, inst.stored.OwnerBinding)
	return nil
}

func (h *Host) acquireSessionInstance(ctx context.Context, sourceID string) (sourceInstance, bool, error) {
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	startGen := h.sourceGenerations[sourceID]
	h.mu.RUnlock()
	if !ok {
		return sourceInstance{}, false, fmt.Errorf("source not installed: %s", sourceID)
	}
	if !stored.Enabled {
		return sourceInstance{}, false, nil
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		h.mu.RLock()
		changed := h.sourceGenerations[sourceID] != startGen
		h.mu.RUnlock()
		if changed {
			return sourceInstance{}, false, ErrSourceChanged
		}
		return sourceInstance{}, false, err
	}
	if inst.generation != startGen {
		return sourceInstance{}, false, ErrSourceChanged
	}
	return inst, true, nil
}

// restoreSession hands the saved credentials to inst's engine. saved is false
// when there are none.
func (h *Host) restoreSession(ctx context.Context, inst sourceInstance) (session model.StreamingSession, saved bool, err error) {
	creds, ok, err := h.loadCredentialForInstance(inst)
	if err == nil && !ok {
		if err = h.migrateTauriCredentialForInstance(inst); err == nil {
			creds, ok, err = h.loadCredentialForInstance(inst)
		}
	}
	if err != nil || !ok {
		return model.StreamingSession{}, false, err
	}
	var restored pluginSession
	if err := h.callInstance(ctx, inst, "session.restore", map[string]any{"credentials": creds}, &restored); err != nil {
		return model.StreamingSession{}, true, err
	}
	return sessionModel(inst.sourceID, &restored), true, nil
}

// lockSession takes the instance's session gate, or gives up with ctx.
func lockSession(ctx context.Context, p *pluginRuntime) (func(), error) {
	select {
	case p.sessionGate <- struct{}{}:
		return func() { <-p.sessionGate }, nil
	case <-ctx.Done():
		return nil, protoErr("cancelled")
	}
}

// retryableRestore reports a restore that failed before the service judged
// the credentials, so the saved sign-in still stands.
func retryableRestore(err error) bool {
	var protocolErr *ProtocolError
	return errors.As(err, &protocolErr) && (protocolErr.Retryable || protocolErr.Code == "rate_limited" || protocolErr.Code == "cancelled")
}

// ensureSession restores the saved sign-in into an engine that started without
// it, such as after an idle stop. A source that rejects the credentials still
// serves its public operations, so only a retryable failure is returned.
func (h *Host) ensureSession(ctx context.Context, inst sourceInstance) error {
	unlock, err := lockSession(ctx, inst.runtime)
	if err != nil {
		return err
	}
	defer unlock()
	if inst.runtime.sessionReady.Load() {
		return nil
	}
	session, saved, err := h.restoreSession(ctx, inst)
	if retryableRestore(err) || errors.Is(err, ErrSourceChanged) {
		return err
	}
	inst.runtime.sessionReady.Store(true)
	if !saved || !h.sourceInstanceCurrent(inst) {
		return nil
	}
	if err != nil {
		session = model.StreamingSession{SourceID: inst.sourceID, Expired: true}
	}
	h.publishSignIn(session)
	return nil
}

func (h *Host) Session(ctx context.Context, sourceID string) (model.StreamingSession, error) {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		session, err := builtin.Session(ctx)
		if err == nil {
			h.observeSession(session)
		}
		return session, err
	}
	inst, enabled, err := h.acquireSessionInstance(ctx, sourceID)
	if err != nil {
		return model.StreamingSession{}, err
	}
	if !enabled {
		return model.StreamingSession{SourceID: sourceID}, nil
	}
	unlock, err := lockSession(ctx, inst.runtime)
	if err != nil {
		return model.StreamingSession{}, err
	}
	defer unlock()
	session, saved, err := h.restoreSession(ctx, inst)
	if !h.sourceInstanceCurrent(inst) {
		return model.StreamingSession{}, ErrSourceChanged
	}
	if retryableRestore(err) {
		// The sign-in is kept, and the next source call restores it.
		return model.StreamingSession{SourceID: sourceID, SignedIn: true}, nil
	}
	inst.runtime.sessionReady.Store(true)
	if saved && err == nil {
		h.observeSession(session)
		return session, nil
	}
	var described struct {
		Session pluginSession `json:"session"`
	}
	if err := h.callInstance(ctx, inst, "describe", nil, &described); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			return model.StreamingSession{}, ErrSourceChanged
		}
		return model.StreamingSession{SourceID: sourceID}, nil
	}
	if !h.sourceInstanceCurrent(inst) {
		return model.StreamingSession{}, ErrSourceChanged
	}
	session = sessionModel(sourceID, &described.Session)
	h.observeSession(session)
	return session, nil
}

func (h *Host) StoredSource(sourceID string) (storedSource, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	stored, ok := h.state.Sources[sourceID]
	if !ok {
		return storedSource{}, fmt.Errorf("source not installed: %s", sourceID)
	}
	return cloneJSON(stored), nil
}
