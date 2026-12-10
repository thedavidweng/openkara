package settings

import (
	"context"
	"fmt"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type remoteAuthService interface {
	BeginAuth(context.Context, model.RemoteProvider, model.RemoteConnectionConfig) (model.RemoteAuthStart, error)
	PollAuth(context.Context, string) (model.RemoteAuthStatus, error)
	CancelAuth(context.Context, string) error
	OpenAuthorizationURL(context.Context, string) error
	ListRemoteRoots(context.Context, model.RemoteProvider, model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error)
}

// awaitRemoteAuth completes provider sign-in, opens consent in the browser,
// polls for completion, and lists the provider's top-level folders.
func awaitRemoteAuth(ctx context.Context, store *appstate.Store, service remoteAuthService, cfg model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	start, err := service.BeginAuth(ctx, cfg.Type, cfg)
	if err != nil {
		return nil, err
	}
	if start.AuthorizationURL != nil {
		if err := service.OpenAuthorizationURL(ctx, *start.AuthorizationURL); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		auth, err := service.PollAuth(ctx, start.SessionID)
		if err != nil {
			return nil, err
		}
		switch auth.State {
		case model.RemoteAuthReady:
			return service.ListRemoteRoots(ctx, cfg.Type, cfg)
		case model.RemoteAuthFailed:
			if auth.Error != nil {
				return nil, fmt.Errorf("%s", auth.Error.Message)
			}
			return nil, fmt.Errorf("%s", tr(store, "settings.library.remoteSignInFailedUnexpectedly"))
		}
		if time.Now().After(deadline) {
			_ = service.CancelAuth(ctx, start.SessionID)
			return nil, fmt.Errorf("%s", tr(store, "settings.library.remoteSignInTimedOut"))
		}
		select {
		case <-ctx.Done():
			_ = service.CancelAuth(context.Background(), start.SessionID)
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
