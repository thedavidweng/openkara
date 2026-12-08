package sourcehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

type pluginSession struct {
	State   string `json:"state"`
	Account *struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"account"`
}

type pluginAuthStart struct {
	Challenge    string  `json:"challenge"`
	ExpiresAt    string  `json:"expires_at"`
	PollAfterMS  *uint32 `json:"poll_after_ms"`
	Presentation struct {
		Kind    string `json:"kind"`
		Content string `json:"content"`
		Text    string `json:"text"`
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
	if session.Account != nil && session.Account.DisplayName != "" {
		name := session.Account.DisplayName
		out.DisplayName = &name
	}
	return out
}

func (h *Host) Session(ctx context.Context, sourceID string) (model.StreamingSession, error) {
	stored, err := h.StoredSource(sourceID)
	if err != nil {
		return model.StreamingSession{}, err
	}
	if !stored.Enabled {
		return model.StreamingSession{SourceID: sourceID}, nil
	}
	secret, err := h.credentials.Get("openkara-streaming", sourceID)
	if err == nil && secret != "" {
		var credentials any
		if err := json.Unmarshal([]byte(secret), &credentials); err == nil {
			var session pluginSession
			if err := h.CallSource(ctx, sourceID, "session.restore", map[string]any{"credentials": credentials}, &session); err == nil {
				return sessionModel(sourceID, &session), nil
			}
		}
	}
	var described struct {
		Session pluginSession `json:"session"`
	}
	if err := h.CallSource(ctx, sourceID, "describe", nil, &described); err != nil {
		return model.StreamingSession{SourceID: sourceID}, nil
	}
	return sessionModel(sourceID, &described.Session), nil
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

func (h *Host) BeginSignIn(ctx context.Context, sourceID string) (model.SignInChallenge, error) {
	var started pluginAuthStart
	if err := h.CallSource(ctx, sourceID, "auth.start", map[string]any{}, &started); err != nil {
		return model.SignInChallenge{}, err
	}
	kind := model.SignInChallengeText
	switch started.Presentation.Kind {
	case "web", "webview":
		kind = model.SignInChallengeWebview
	case "qr":
		kind = model.SignInChallengeQR
	}
	return model.SignInChallenge{SourceID: sourceID, Challenge: started.Challenge, ExpiresAt: started.ExpiresAt, PollAfterMS: started.PollAfterMS, Kind: kind, Content: started.Presentation.Content, Text: started.Presentation.Text}, nil
}

func (h *Host) PollSignIn(ctx context.Context, sourceID, challengeID string) (model.AuthPollResult, error) {
	var poll pluginAuthPoll
	if err := h.CallSource(ctx, sourceID, "auth.poll", map[string]any{"challenge": challengeID}, &poll); err != nil {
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
		if len(poll.Credentials) > 0 && string(poll.Credentials) != "null" {
			if err := h.credentials.Set("openkara-streaming", sourceID, string(poll.Credentials)); err != nil {
				return result, err
			}
		}
		if h.bus != nil {
			events.Publish(h.bus, events.StreamingSignIn, session)
		}
	case "expired":
		result.State = model.AuthPollExpired
	case "cancelled":
		result.State = model.AuthPollCancelled
	default:
		return result, fmt.Errorf("unknown auth state %q", poll.State)
	}
	return result, nil
}

func (h *Host) CancelSignIn(ctx context.Context, sourceID, challengeID string) error {
	return h.CallSource(ctx, sourceID, "auth.cancel", map[string]any{"challenge": challengeID}, nil)
}

func (h *Host) SignOut(ctx context.Context, sourceID string) error {
	callErr := h.CallSource(ctx, sourceID, "auth.sign_out", map[string]any{}, nil)
	h.mu.RLock()
	if runtime := h.runtimes[sourceID]; runtime != nil {
		runtime.resetCookies()
	}
	h.mu.RUnlock()
	if err := h.credentials.Delete("openkara-streaming", sourceID); err != nil {
		return err
	}
	if callErr != nil {
		return callErr
	}
	if h.bus != nil {
		events.Publish(h.bus, events.StreamingSignIn, model.StreamingSession{SourceID: sourceID})
	}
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
	var completion WebSignInCompletion
	if err := h.CallSource(ctx, sourceID, "auth.complete", map[string]any{"challenge": challengeID, "credentials": cookieCredentials}, &completion); err != nil {
		return model.StreamingSession{}, err
	}
	if len(completion.Credentials) > 0 && string(completion.Credentials) != "null" {
		if err := h.credentials.Set("openkara-streaming", sourceID, string(completion.Credentials)); err != nil {
			return model.StreamingSession{}, err
		}
	}
	session := sessionModel(sourceID, &completion.Session)
	if h.bus != nil {
		events.Publish(h.bus, events.StreamingSignIn, session)
	}
	return session, nil
}
