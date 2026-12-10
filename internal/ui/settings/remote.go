package settings

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type remoteConnectResult struct {
	roots []model.RemoteLibraryCandidate
	err   error
}

func remoteWizardDialog(store *appstate.Store, d *appstate.RemoteWizardDialog) {
	theme := themeOf(store)
	provider := ui.NewSignal(string(d.Provider))
	displayName := ui.NewSignal(d.DisplayName)
	serverURL := ui.NewSignal(d.ServerURL)
	username := ui.NewSignal("")
	password := ui.NewSignal("")
	status := ui.NewSignal("")
	candidates := ui.NewSignalFunc[[]model.RemoteLibraryCandidate](nil, nil)
	busy := ui.NewSignal(false)

	connectionConfig := func() model.RemoteConnectionConfig {
		config := model.RemoteConnectionConfig{Type: model.RemoteProvider(provider.Peek()), ServerURL: strings.TrimSpace(serverURL.Peek())}
		if config.Type == model.RemoteProviderWebDAV {
			config.OAuthClientID = strings.TrimSpace(username.Peek())
			config.WebDAVPassword = password.Peek()
		}
		return config
	}
	connect := func() {
		if store.Services == nil || store.Services.Remote == nil || busy.Peek() {
			return
		}
		config := connectionConfig()
		if config.Type == "" {
			status.Set(tr(store, "setup.openRemoteLibrary"))
			return
		}
		if config.Type == model.RemoteProviderWebDAV && config.ServerURL == "" {
			status.Set(tr(store, "settings.library.webdavEnterServerUrl"))
			return
		}
		busy.Set(true)
		status.Set(tr(store, "settings.library.connecting"))
		remote := store.Services.Remote
		store.RunValue(tr(store, "settings.library.addRemoteLibrary"), func(ctx context.Context) (any, error) {
			roots, err := awaitRemoteAuth(ctx, store, remote, config)
			return remoteConnectResult{roots, err}, nil
		}, func(value any) {
			result, _ := value.(remoteConnectResult)
			busy.Set(false)
			if result.err != nil {
				status.Set(result.err.Error())
				store.ReportError(tr(store, "settings.library.addRemoteLibrary"), result.err)
				return
			}
			candidates.Set(result.roots)
			if len(result.roots) == 0 {
				status.Set("")
			} else {
				status.Set(tr(store, "settings.library.existingRemoteLibraries"))
			}
		})
	}
	addCandidate := func(candidate model.RemoteLibraryCandidate) {
		if store.Services == nil || store.Services.Remote == nil {
			return
		}
		config := connectionConfig()
		busy.Set(true)
		store.RunValue(tr(store, "settings.library.addRemoteLibrary"), func(ctx context.Context) (any, error) {
			_, err := store.Services.Remote.AddRemoteLibrary(ctx, candidate, config)
			return err, nil
		}, func(value any) {
			busy.Set(false)
			if err, _ := value.(error); err != nil {
				store.ReportError(tr(store, "settings.library.addRemoteLibrary"), err)
				return
			}
			store.CloseDialog()
			store.Notify(appstate.ToastSuccess, tr(store, "settings.library.addRemoteLibrary"), tr(store, "settings.library.remoteLibraryConnected"))
			store.RefreshLibrary()
		})
	}

	modal(store, tr(store, "settings.library.addRemoteLibrary"), 500, func() {
		ui.Show(func() bool { return provider.Get() == "" }, func() {
			providers := []struct {
				provider model.RemoteProvider
				name     string
			}{
				{model.RemoteProviderGoogleDrive, tr(store, "setup.remoteProvider.googleDrive.title")},
				{model.RemoteProviderDropbox, tr(store, "setup.remoteProvider.dropbox.title")},
				{model.RemoteProviderWebDAV, tr(store, "setup.remoteProvider.webdav.title")},
			}
			for _, item := range providers {
				item := item
				uikit.Button(theme, item.name, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Icon: uikit.IconCloud, OnClick: func() { provider.Set(string(item.provider)) }}).Style(style.Width(style.Fill), style.Justify(style.Start))
			}
		}, func() {
			if provider.Get() == string(model.RemoteProviderWebDAV) {
				labeledField(store, theme, "settings.library.webdavServerUrl", serverURL, "https://")
				labeledField(store, theme, "settings.library.webdavUsername", username, "")
				labeledField(store, theme, "settings.library.webdavPassword", password, "")
				labeledField(store, theme, "settings.library.webdavLibraryPath", displayName, tr(store, "settings.library.remoteLibraryDisplayName"))
			} else {
				labeledField(store, theme, "settings.library.displayName", displayName, tr(store, "settings.library.remoteLibraryDisplayName"))
				ui.Text(func() string {
					if provider.Get() == string(model.RemoteProviderGoogleDrive) {
						return tr(store, "settings.library.googleDriveBundledDescription")
					}
					return tr(store, "settings.library.dropboxBundledDescription")
				}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			}
			uikit.Row(theme.Spacing.SM,
				func() {
					labels := map[string]string{
						string(model.RemoteProviderGoogleDrive): tr(store, "settings.library.connectGoogleDrive"),
						string(model.RemoteProviderDropbox):     tr(store, "settings.library.connectDropbox"),
						string(model.RemoteProviderWebDAV):      tr(store, "settings.library.connectWebdavLibrary"),
					}
					uikit.Button(theme, labels[provider.Get()], uikit.ButtonOptions{Icon: uikit.IconCloud, Disabled: busy.Get, Loading: busy, OnClick: connect})
				},
				func() {
					uikit.Button(theme, trd(store, "setup.back"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { provider.Set("") }})
				},
			).Style(style.Align(style.Center))
			ui.Text(status.Get).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			ui.For(candidates, func(candidate model.RemoteLibraryCandidate) string {
				return string(candidate.Provider) + "/" + candidate.RemoteRootLocator
			}, func(candidate model.RemoteLibraryCandidate) {
				uikit.Row(theme.Spacing.SM,
					func() {
						uikit.Col(2,
							func() {
								ui.Text(candidate.DisplayName).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
							},
							func() {
								ui.Text(candidate.RemotePathDisplay).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
							},
						).Style(style.Grow(1), style.MinWidth(0.01))
					},
					func() {
						smallButton(theme, trd(store, "settings.library.openRemoteLibrary"), "", func() { addCandidate(candidate) })
					},
				).Style(style.Width(style.Fill), style.Align(style.Center), style.Padding(theme.Spacing.SM), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD))
			})
			ui.Show(func() bool { return len(candidates.Get()) > 0 || !busy.Get() }, func() {
				uikit.Button(theme, trd(store, "settings.library.createRemoteLibraryAndStartMirror"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconPlus, OnClick: func() {
					name := strings.TrimSpace(displayName.Peek())
					if name == "" {
						name = tr(store, "settings.library.remoteLibraryDisplayName")
					}
					addCandidate(model.RemoteLibraryCandidate{Provider: model.RemoteProvider(provider.Get()), DisplayName: name})
				}})
			})
		})
	}, func() { closeDialogButton(store, theme, trd(store, "common.cancel")) })
}

// awaitRemoteAuth runs provider auth to completion, opens consent when needed,
// polls until ready, then lists available remote roots.
func awaitRemoteAuth(ctx context.Context, store *appstate.Store, remote interface {
	BeginAuth(context.Context, model.RemoteProvider, model.RemoteConnectionConfig) (model.RemoteAuthStart, error)
	PollAuth(context.Context, string) (model.RemoteAuthStatus, error)
	CancelAuth(context.Context, string) error
	OpenAuthorizationURL(context.Context, string) error
	ListRemoteRoots(context.Context, model.RemoteProvider, model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error)
}, config model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	start, err := remote.BeginAuth(ctx, config.Type, config)
	if err != nil {
		return nil, err
	}
	if start.AuthorizationURL != nil {
		if err := remote.OpenAuthorizationURL(ctx, *start.AuthorizationURL); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		auth, err := remote.PollAuth(ctx, start.SessionID)
		if err != nil {
			return nil, err
		}
		switch auth.State {
		case model.RemoteAuthReady:
			return remote.ListRemoteRoots(ctx, config.Type, config)
		case model.RemoteAuthFailed:
			if auth.Error != nil {
				return nil, fmt.Errorf("%s", auth.Error.Message)
			}
			return nil, fmt.Errorf("%s", tr(store, "settings.library.remoteSignInFailedUnexpectedly"))
		}
		if time.Now().After(deadline) {
			_ = remote.CancelAuth(ctx, start.SessionID)
			return nil, fmt.Errorf("%s", tr(store, "settings.library.remoteSignInTimedOut"))
		}
		time.Sleep(500 * time.Millisecond)
	}
}
