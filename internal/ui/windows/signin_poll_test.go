package windows

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

type scriptedPoller struct {
	errs  []error
	polls int
}

func (p *scriptedPoller) PollSignIn(context.Context, string, string) (model.AuthPollResult, error) {
	p.polls++
	if p.polls <= len(p.errs) {
		return model.AuthPollResult{}, p.errs[p.polls-1]
	}
	return model.AuthPollResult{State: model.AuthPollComplete, Session: &model.StreamingSession{SourceID: "source", SignedIn: true}}, nil
}

func pollUntilSettled(t *testing.T, poller *scriptedPoller) (signedIn bool) {
	t.Helper()
	store, poster := newTestStore(nil)
	challenge := model.SignInChallenge{SourceID: "source", Challenge: "c1", Kind: model.SignInChallengeQR}
	store.ActiveSignInChallenge.Set(&challenge)
	tester := ui.NewTester(func() { startSignInPolling(store, poller, challenge) }, 100, 100)
	defer tester.Close()
	for range 5 {
		if store.ActiveSignInChallenge.Peek() == nil {
			return store.StreamingSessions.Peek()["source"].SignedIn
		}
		tester.Advance(time.Second)
		waitForQueued(t, poster)
		poster.drain()
	}
	t.Fatal("the sign-in prompt never closed")
	return false
}

func TestSignInPollingSurvivesNetworkFailure(t *testing.T) {
	poller := &scriptedPoller{errs: []error{&sourcehost.ProtocolError{Code: "network", Retryable: true}, &sourcehost.ProtocolError{Code: "rate_limited"}}}
	if !pollUntilSettled(t, poller) || poller.polls != 3 {
		t.Fatalf("sign-in did not finish after %d polls", poller.polls)
	}
}

func TestSignInPollingClosesThePromptOnFinalFailure(t *testing.T) {
	poller := &scriptedPoller{errs: []error{&sourcehost.ProtocolError{Code: "challenge_expired"}}}
	if pollUntilSettled(t, poller) || poller.polls != 1 {
		t.Fatalf("polls = %d", poller.polls)
	}
}

func TestParseWebAuthSpecAcceptsStringSlices(t *testing.T) {
	source := &model.StreamingSource{
		SourceID: "itunes",
		Manifest: &model.SourceManifest{
			Authentication: map[string]any{
				"flow":               "web",
				"sign_in_url":        "https://music.apple.com/",
				"navigation_origins": []string{"https://music.apple.com", "https://idmsa.apple.com"},
				"cookie_names":       []string{"media-user-token"},
			},
		},
	}
	spec, err := parseWebAuthSpec(source, model.SignInChallenge{SourceID: "itunes", Content: "https://music.apple.com/"})
	if err != nil {
		t.Fatalf("parseWebAuthSpec: %v", err)
	}
	if len(spec.origins) != 2 || len(spec.cookieGroups) != 1 || spec.cookieGroups[0][0] != "media-user-token" {
		t.Fatalf("unexpected spec: %+v", spec)
	}
}
