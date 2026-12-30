package sourcehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type signInChallengeKey struct {
	sourceID    string
	challengeID string
}

type signInChallengeState uint8

const (
	signInChallengePending signInChallengeState = iota
	signInChallengeCompleted
	signInChallengeExpired
	signInChallengeCancelled
)

const (
	OfficialRegistryURL = "https://raw.githubusercontent.com/thedavidweng/openkara-sources/main/registry.json"
	OfficialRegistryID  = "org.openkara.sources"
	protocolMajor       = 2
	protocolMinor       = 5
	runtimeKind         = "openkara-js"
	runtimeMajor        = 1
	hostVersion         = "0.29.0"
	maxRegistryBytes    = 4 << 20
	maxRegistryPackages = 1000
	maxRegistryVersions = 200
	maxRegistryURLs     = 8
	maxPackageBytes     = 32 << 20
)

type signInChallengeRecord struct {
	identity  sourceIdentity
	expiresAt time.Time
	hasExpiry bool
	state     signInChallengeState
}

type pluginSession struct {
	State   string `json:"state"`
	Account *struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"account"`
	Offline *struct {
		Limit      int     `json:"limit"`
		ValidUntil *string `json:"valid_until"`
	} `json:"offline"`
}

type pluginAuthStart struct {
	Challenge    string  `json:"challenge"`
	ExpiresAt    string  `json:"expires_at"`
	PollAfterMS  *uint32 `json:"poll_after_ms"`
	Presentation struct {
		Kind            string `json:"kind"`
		Content         string `json:"content"`
		Text            string `json:"text"`
		VerificationURI string `json:"verification_uri"`
	} `json:"presentation"`
}

type pluginAuthPoll struct {
	State       string          `json:"state"`
	PollAfterMS *uint32         `json:"poll_after_ms"`
	Session     *pluginSession  `json:"session"`
	Credentials json.RawMessage `json:"credentials"`
}

func sessionModel(sourceID string, session *pluginSession) model.StreamingSession {
	out := model.StreamingSession{SourceID: sourceID}
	if session == nil {
		return out
	}
	out.SignedIn = session.State == "signed_in"
	out.Expired = session.State == "expired"
	if session.Account != nil {
		out.AccountID = session.Account.ID
		if session.Account.DisplayName != "" {
			name := session.Account.DisplayName
			out.DisplayName = &name
		}
	}
	if session.Offline != nil && session.Offline.Limit > 0 {
		out.Offline = &model.OfflineRights{Limit: session.Offline.Limit}
		if session.Offline.ValidUntil != nil {
			// Rights with an end the host cannot read are no rights.
			until, err := time.Parse(time.RFC3339, *session.Offline.ValidUntil)
			if err != nil {
				out.Offline = nil
			} else {
				out.Offline.ValidUntil = &until
			}
		}
	}
	return out
}

func parseSignInChallengeExpiry(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	expires, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return expires, true
}

func (h *Host) pruneSignInChallengesLocked(now time.Time) {
	if len(h.signInChallenges) < 256 {
		return
	}
	for key, rec := range h.signInChallenges {
		if rec.state != signInChallengePending || (rec.hasExpiry && !now.Before(rec.expiresAt)) {
			delete(h.signInChallenges, key)
		}
	}
}

func signInOrigins(manifest model.SourceManifest, allowLoopback bool) []string {
	origins := combinedOrigins(manifest)
	if manifest.Authentication == nil {
		return origins
	}
	add := func(origin string) {
		if !validExactOrigin(origin, allowLoopback) {
			return
		}
		if !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	switch raw := manifest.Authentication["navigation_origins"].(type) {
	case []any:
		for _, item := range raw {
			if origin, ok := item.(string); ok {
				add(origin)
			}
		}
	case []string:
		for _, origin := range raw {
			add(origin)
		}
	}
	return origins
}

func validateSignInURL(raw string, origins []string, allowLoopback bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid sign-in URL")
	}
	if err := validatePluginURL(u, allowLoopback); err != nil {
		return err
	}
	if !originAllowed(raw, origins) {
		return errors.New("sign-in URL origin is not allowed by source manifest")
	}
	return nil
}

func validateSignInPresentation(kind model.SignInChallengeKind, content, verificationURI string, manifest model.SourceManifest, allowLoopback bool) error {
	if verificationURI == "" {
		return nil
	}
	if kind != model.SignInChallengeQR {
		return errors.New("verification_uri is only allowed for QR sign-in challenges")
	}
	origins := signInOrigins(manifest, allowLoopback)
	if err := validateSignInURL(verificationURI, origins, allowLoopback); err != nil {
		return fmt.Errorf("invalid sign-in verification_uri: %w", err)
	}
	if err := validateSignInURL(content, origins, allowLoopback); err != nil {
		return fmt.Errorf("invalid sign-in content URL: %w", err)
	}
	return nil
}

func (h *Host) BeginSignIn(ctx context.Context, sourceID string) (model.SignInChallenge, error) {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		return builtin.BeginSignIn(ctx)
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return model.SignInChallenge{}, err
	}
	inst.runtime.sessionReady.Store(true)
	var started pluginAuthStart
	if err := h.callInstance(ctx, inst, "auth.start", map[string]any{}, &started); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			return model.SignInChallenge{}, ErrSourceChanged
		}
		return model.SignInChallenge{}, err
	}
	expiresAt, hasExpiry := parseSignInChallengeExpiry(started.ExpiresAt)
	kind := model.SignInChallengeText
	switch started.Presentation.Kind {
	case "web", "webview":
		kind = model.SignInChallengeWebview
	case "qr":
		kind = model.SignInChallengeQR
	}
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		h.mu.Unlock()
		return model.SignInChallenge{}, ErrSourceChanged
	}
	var manifest model.SourceManifest
	if inst.stored.Active != nil {
		manifest = inst.stored.Active.Manifest
	}
	if err := validateSignInPresentation(kind, started.Presentation.Content, started.Presentation.VerificationURI, manifest, h.loopback); err != nil {
		h.mu.Unlock()
		return model.SignInChallenge{}, err
	}
	if started.Challenge != "" {
		h.pruneSignInChallengesLocked(time.Now())
		h.signInChallenges[signInChallengeKey{sourceID: sourceID, challengeID: started.Challenge}] = signInChallengeRecord{
			identity:  inst.identity(),
			expiresAt: expiresAt,
			hasExpiry: hasExpiry,
			state:     signInChallengePending,
		}
	}
	h.mu.Unlock()
	return model.SignInChallenge{SourceID: sourceID, Challenge: started.Challenge, ExpiresAt: started.ExpiresAt, PollAfterMS: started.PollAfterMS, Kind: kind, Content: started.Presentation.Content, Text: started.Presentation.Text, VerificationURI: started.Presentation.VerificationURI}, nil
}

func (h *Host) checkSignInChallengeLocked(key signInChallengeKey, inst sourceInstance) error {
	if key.challengeID == "" {
		return ErrUnknownSignInChallenge
	}
	rec, ok := h.signInChallenges[key]
	if !ok {
		return ErrUnknownSignInChallenge
	}
	if rec.identity != inst.identity() {
		delete(h.signInChallenges, key)
		return ErrSourceChanged
	}
	switch rec.state {
	case signInChallengeCompleted:
		return ErrSignInChallengeCompleted
	case signInChallengeExpired:
		return ErrSignInChallengeExpired
	case signInChallengeCancelled:
		return ErrUnknownSignInChallenge
	}
	if rec.hasExpiry && !time.Now().Before(rec.expiresAt) {
		rec.state = signInChallengeExpired
		h.signInChallenges[key] = rec
		return ErrSignInChallengeExpired
	}
	return nil
}

func (h *Host) PollSignIn(ctx context.Context, sourceID, challengeID string) (model.AuthPollResult, error) {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return model.AuthPollResult{}, err
	}
	key := signInChallengeKey{sourceID: sourceID, challengeID: challengeID}
	h.mu.Lock()
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		// An expired challenge is a terminal result, not an error: callers
		// polling until a terminal state must clear their prompt.
		if errors.Is(err, ErrSignInChallengeExpired) {
			return model.AuthPollResult{State: model.AuthPollExpired}, nil
		}
		return model.AuthPollResult{}, err
	}
	h.mu.Unlock()
	var poll pluginAuthPoll
	if err := h.callInstance(ctx, inst, "auth.poll", map[string]any{"challenge": challengeID}, &poll); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			h.mu.Lock()
			delete(h.signInChallenges, key)
			h.mu.Unlock()
			return model.AuthPollResult{}, ErrSourceChanged
		}
		return model.AuthPollResult{}, err
	}
	result := model.AuthPollResult{PollAfterMS: poll.PollAfterMS}
	switch poll.State {
	case "pending":
		result.State = model.AuthPollPending
	case "complete":
		result.State = model.AuthPollComplete
		session := sessionModel(sourceID, poll.Session)
		result.Session = &session
	case "expired":
		result.State = model.AuthPollExpired
	case "cancelled":
		result.State = model.AuthPollCancelled
	default:
		if !h.sourceInstanceCurrent(inst) {
			return model.AuthPollResult{}, ErrSourceChanged
		}
		return result, fmt.Errorf("unknown auth state %q", poll.State)
	}
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		delete(h.signInChallenges, key)
		h.mu.Unlock()
		return model.AuthPollResult{}, ErrSourceChanged
	}
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		// The challenge expired while the plugin call was in flight: discard
		// the plugin's result and report the terminal expired state so callers
		// stop polling and clear their prompt.
		if errors.Is(err, ErrSignInChallengeExpired) {
			return model.AuthPollResult{State: model.AuthPollExpired}, nil
		}
		return model.AuthPollResult{}, err
	}
	rec := h.signInChallenges[key]
	switch result.State {
	case model.AuthPollComplete:
		if len(poll.Credentials) > 0 && string(poll.Credentials) != "null" {
			if err := h.saveCredential(sourceID, inst.stored.OwnerBinding, poll.Credentials); err != nil {
				h.mu.Unlock()
				return model.AuthPollResult{}, err
			}
		}
		rec.state = signInChallengeCompleted
		h.signInChallenges[key] = rec
	case model.AuthPollExpired:
		rec.state = signInChallengeExpired
		h.signInChallenges[key] = rec
	case model.AuthPollCancelled:
		rec.state = signInChallengeCancelled
		h.signInChallenges[key] = rec
	}
	h.mu.Unlock()
	if result.State == model.AuthPollComplete && result.Session != nil {
		h.publishSignIn(*result.Session)
	}
	return result, nil
}

func (h *Host) CancelSignIn(ctx context.Context, sourceID, challengeID string) error {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		return builtin.CancelSignIn(ctx, challengeID)
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return err
	}
	key := signInChallengeKey{sourceID: sourceID, challengeID: challengeID}
	h.mu.Lock()
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		return err
	}
	rec := h.signInChallenges[key]
	rec.state = signInChallengeCancelled
	h.signInChallenges[key] = rec
	h.mu.Unlock()
	if err := h.callInstance(ctx, inst, "auth.cancel", map[string]any{"challenge": challengeID}, nil); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			return ErrSourceChanged
		}
		return err
	}
	return nil
}

func (h *Host) SignOut(ctx context.Context, sourceID string) error {
	if builtin := h.builtinFor(sourceID); builtin != nil {
		if err := builtin.SignOut(ctx); err != nil {
			return err
		}
		h.publishSignIn(model.StreamingSession{SourceID: sourceID})
		return nil
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		h.mu.Lock()
		if _, exists := h.state.Sources[sourceID]; exists {
			if delErr := h.credentials.Delete("openkara-streaming", sourceID); delErr != nil {
				h.mu.Unlock()
				return delErr
			}
		}
		h.mu.Unlock()
		return err
	}
	callErr := h.callInstance(ctx, inst, "auth.sign_out", map[string]any{}, nil)
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		h.mu.Unlock()
		return ErrSourceChanged
	}
	inst.runtime.resetCookies()
	delErr := h.credentials.Delete("openkara-streaming", sourceID)
	h.mu.Unlock()
	if delErr != nil {
		return delErr
	}
	if callErr != nil {
		return callErr
	}
	h.publishSignIn(model.StreamingSession{SourceID: sourceID})
	return nil
}

type WebSignInCompletion struct {
	Session     pluginSession   `json:"session"`
	Credentials json.RawMessage `json:"credentials"`
}

func (h *Host) CompleteWebSignIn(ctx context.Context, sourceID, challengeID string, cookieCredentials map[string]string) (model.StreamingSession, error) {
	if len(cookieCredentials) == 0 {
		return model.StreamingSession{}, errors.New("cookie credentials are required")
	}
	if builtin := h.builtinFor(sourceID); builtin != nil {
		session, err := builtin.CompleteWebSignIn(ctx, challengeID, cookieCredentials)
		if err != nil {
			return model.StreamingSession{}, err
		}
		h.publishSignIn(session)
		return session, nil
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return model.StreamingSession{}, err
	}
	key := signInChallengeKey{sourceID: sourceID, challengeID: challengeID}
	h.mu.Lock()
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		return model.StreamingSession{}, err
	}
	h.mu.Unlock()
	var completion WebSignInCompletion
	if err := h.callInstance(ctx, inst, "auth.complete", map[string]any{"challenge": challengeID, "credentials": cookieCredentials}, &completion); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			h.mu.Lock()
			delete(h.signInChallenges, key)
			h.mu.Unlock()
			return model.StreamingSession{}, ErrSourceChanged
		}
		return model.StreamingSession{}, err
	}
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		delete(h.signInChallenges, key)
		h.mu.Unlock()
		return model.StreamingSession{}, ErrSourceChanged
	}
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		return model.StreamingSession{}, err
	}
	if len(completion.Credentials) > 0 && string(completion.Credentials) != "null" {
		if err := h.saveCredential(sourceID, inst.stored.OwnerBinding, completion.Credentials); err != nil {
			h.mu.Unlock()
			return model.StreamingSession{}, err
		}
	}
	rec := h.signInChallenges[key]
	rec.state = signInChallengeCompleted
	h.signInChallenges[key] = rec
	h.mu.Unlock()
	session := sessionModel(sourceID, &completion.Session)
	h.publishSignIn(session)
	return session, nil
}
