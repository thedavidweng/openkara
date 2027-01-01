package settings

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type cloudLibraryFlow struct {
	provider    *ui.Signal[model.RemoteProvider]
	displayName *ui.Signal[string]
	serverURL   *ui.Signal[string]
	rootPath    *ui.Signal[string]
	username    *ui.Signal[string]
	password    *ui.Signal[string]
	status      *ui.Signal[string]
	authURL     *ui.Signal[string]
	busy        *ui.Signal[bool]
	mirror      *ui.Signal[bool]
	done        func()
	cancel      func()
	reauthorize *model.RegisteredLibrary
	confirming  *ui.Signal[*confirmRequest]
}

func newCloudLibraryFlow(store *appstate.Store, done func()) *cloudLibraryFlow {
	return &cloudLibraryFlow{
		provider: ui.NewSignal(model.RemoteProviderGoogleDrive), displayName: ui.NewSignal(""), serverURL: ui.NewSignal(""), rootPath: ui.NewSignal(""), username: ui.NewSignal(""), password: ui.NewSignal(""),
		status: ui.NewSignal(""), authURL: ui.NewSignal(""), busy: ui.NewSignal(false), mirror: ui.NewSignal(false), done: done,
		confirming: ui.NewSignal[*confirmRequest](nil),
	}
}

func newReauthorizeCloudLibraryFlow(store *appstate.Store, lib *model.RegisteredLibrary, done func()) *cloudLibraryFlow {
	flow := newCloudLibraryFlow(store, done)
	flow.reauthorize = lib
	flow.displayName.Set(lib.DisplayName)
	if lib.Provider != nil {
		flow.provider.Set(*lib.Provider)
	}
	if lib.ConnectionConfig != nil {
		flow.serverURL.Set(lib.ConnectionConfig.ServerURL)
		flow.username.Set(lib.ConnectionConfig.CredentialKey)
	}
	return flow
}

func activeLocalLibrary(store *appstate.Store) *model.RegisteredLibrary {
	registry := store.LibraryStatus.Get().Registry
	for i := range registry.Libraries {
		lib := &registry.Libraries[i]
		if registry.ActiveLibraryID != nil && lib.ID == *registry.ActiveLibraryID && lib.Kind == model.LibraryKindLocal {
			return lib
		}
	}
	return nil
}

func remoteConnectLabel(store *appstate.Store, provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return tr(store, "settings.library.connectGoogleDrive")
	case model.RemoteProviderDropbox:
		return tr(store, "settings.library.connectDropbox")
	default:
		return tr(store, "settings.library.connect")
	}
}

func cloudLibraryFlowView(store *appstate.Store, flow *cloudLibraryFlow) {
	provider := flow.provider.Get()
	if flow.reauthorize == nil {
		modeCard := func(mirror bool, titleKey, detail string) {
			row := ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Style(style.Grow(1), style.MinWidth(0.01), style.Gap(8), style.Padding(7, 8), style.Radius(7)).OnClick(func() { flow.mirror.Set(mirror) })
			row.Style(style.Background(func() style.Color {
				if flow.mirror.Get() == mirror {
					return style.Palette.SurfaceHover
				}
				return style.Color{}
			}), style.Dynamic(func() style.Attr {
				if uikit.Tactile.Get() && flow.mirror.Get() == mirror {
					return uikit.RaisedFace
				}
				return style.Of()
			}))
			row.Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
					ui.Text(trd(store, titleKey)).Style(style.FontSize(13), style.TextColor(style.Palette.Text))
					ui.Text(detail).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
				})
			})
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), uikit.Tactilely(uikit.Well, style.Padding(3), style.Radius(10), style.Gap(3))).Children(func() {
			modeCard(false, "settings.library.openRemoteLibrary", tr(store, "settings.library.openRemoteLibraryDescription"))
			mirrorDetail := tr(store, "settings.library.mirrorActiveLocalDescriptionNoLocal")
			if lib := activeLocalLibrary(store); lib != nil {
				mirrorDetail = tr(store, "settings.library.mirrorActiveLocalDescriptionWithName", map[string]any{"displayName": lib.DisplayName})
			}
			modeCard(true, "settings.library.createAndMirrorActiveLocal", mirrorDetail)
		})
	}
	if flow.reauthorize == nil {
		field(store, "settings.library.displayName", flow.displayName, tr(store, "settings.library.remoteLibraryDisplayName"))
	}
	// Reauthorizing reuses the saved folder, so the folder notes do not apply.
	if flow.reauthorize == nil {
		switch provider {
		case model.RemoteProviderGoogleDrive:
			ui.Text(trd(store, "settings.library.googleDriveBundledDescription")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
		case model.RemoteProviderDropbox:
			ui.Text(trd(store, "settings.library.dropboxBundledDescription")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
		}
	}
	if provider == model.RemoteProviderWebDAV {
		field(store, "settings.library.webdavServerUrl", flow.serverURL, "https://")
		field(store, "settings.library.webdavLibraryPath", flow.rootPath, "/OpenKara")
		ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3)).Children(func() {
				ui.Text(trd(store, "settings.library.webdavUsername")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				ui.TextInput(flow.username).Autofill(ui.AutofillUsername).Label(tr(store, "settings.library.webdavUsername")).Style(style.Width(style.Fill))
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3)).Children(func() {
				ui.Text(trd(store, "settings.library.webdavPassword")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				ui.TextInput(flow.password).Password(true).Autofill(ui.AutofillPassword).Label(tr(store, "settings.library.webdavPassword")).Style(style.Width(style.Fill))
			})
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
		if flow.cancel != nil {
			uikit.PlainButton(trd(store, "common.close")).OnClick(flow.cancel)
		}
		uikit.PrimaryButton(func() string {
			store.Locale.Get()
			if flow.busy.Get() {
				return tr(store, "settings.library.connecting")
			}
			if flow.mirror.Get() {
				return tr(store, "settings.library.createRemoteLibraryAndStartMirror")
			}
			return remoteConnectLabel(store, provider)
		}).Disabled(flow.busy.Get).OnClick(func() { connectCloudLibrary(store, flow) })
	})
	ui.Show(func() bool { return flow.status.Get() != "" }, func() {
		ui.Text(flow.status.Get).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
	})
	ui.Show(func() bool { return flow.busy.Get() && flow.authURL.Get() != "" }, func() {
		textButton(trd(store, reopenSignInKey(provider)), func() {
			url := flow.authURL.Peek()
			store.Run(tr(store, reopenSignInKey(provider)), func(ctx context.Context) error {
				return store.Services.Remote.OpenAuthorizationURL(ctx, url)
			})
		})
	})
	localConfirmDialog(store, flow.confirming)
}

func reopenSignInKey(provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return "settings.library.openGoogleBrowserSignInAgain"
	case model.RemoteProviderDropbox:
		return "settings.library.openDropboxBrowserSignInAgain"
	default:
		return "settings.library.openBrowserSignInAgain"
	}
}

func signInOpenedText(store *appstate.Store, provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return tr(store, "settings.library.googleSignInOpened")
	case model.RemoteProviderDropbox:
		return tr(store, "settings.library.dropboxSignInOpened")
	default:
		return tr(store, "settings.library.connecting")
	}
}

type remoteConnectResult struct {
	sessionID string
	err       error
}

func cloudConnection(flow *cloudLibraryFlow) model.RemoteConnectionConfig {
	provider := flow.provider.Peek()
	cfg := model.RemoteConnectionConfig{Type: provider, ServerURL: strings.TrimSpace(flow.serverURL.Peek())}
	if provider == model.RemoteProviderWebDAV {
		cfg.CredentialKey = strings.TrimSpace(flow.username.Peek())
		cfg.WebDAVPassword = flow.password.Peek()
	}
	return cfg
}

func connectCloudLibrary(store *appstate.Store, flow *cloudLibraryFlow) {
	if store.Services == nil || store.Services.Remote == nil || flow.busy.Peek() {
		return
	}
	cfg := cloudConnection(flow)
	if cfg.Type == model.RemoteProviderWebDAV {
		switch {
		case cfg.ServerURL == "":
			flow.status.Set(tr(store, "settings.library.webdavEnterServerUrl"))
			return
		case cfg.CredentialKey == "":
			flow.status.Set(tr(store, "settings.library.webdavEnterUsername"))
			return
		case cfg.WebDAVPassword == "":
			flow.status.Set(tr(store, "settings.library.webdavEnterPassword"))
			return
		}
	}
	flow.busy.Set(true)
	flow.status.Set(tr(store, "settings.library.connecting"))
	service := store.Services.Remote
	store.RunValue(tr(store, "settings.library.addLibraryTitle"), func(ctx context.Context) (any, error) {
		sessionID, err := awaitRemoteAuth(ctx, store, service, cfg, func(url string) {
			store.Post(func() {
				flow.authURL.Set(url)
				flow.status.Set(signInOpenedText(store, cfg.Type))
			})
		})
		return remoteConnectResult{sessionID, err}, nil
	}, func(value any) {
		result, _ := value.(remoteConnectResult)
		flow.busy.Set(false)
		flow.authURL.Set("")
		flow.status.Set("")
		if result.err != nil {
			if cfg.Type == model.RemoteProviderWebDAV {
				flow.status.Set(webDAVErrorText(store, result.err))
			} else {
				flow.status.Set(remoteConnectErrorText(store, cfg.Type, result.err))
			}
			return
		}
		name := strings.TrimSpace(flow.displayName.Peek())
		if name == "" {
			name = tr(store, "settings.library.remoteLibraryDisplayName")
		}
		candidate := model.RemoteLibraryCandidate{Provider: cfg.Type, DisplayName: name}
		if flow.reauthorize != nil {
			candidate.RemoteRootLocator = flow.reauthorize.RemoteRootLocator
			if cfg.Type == model.RemoteProviderWebDAV {
				if root := strings.TrimSpace(flow.rootPath.Peek()); root != "" {
					candidate.RemoteRootLocator = root
				}
			}
		} else if cfg.Type == model.RemoteProviderWebDAV {
			candidate.RemoteRootLocator = strings.TrimSpace(flow.rootPath.Peek())
			account := cfg.CredentialKey
			candidate.AccountID = &account
		}
		addCloudCandidate(store, flow, candidate)
	})
}

func remoteConnectErrorText(store *appstate.Store, provider model.RemoteProvider, err error) string {
	if provider == model.RemoteProviderGoogleDrive && strings.Contains(strings.ToLower(err.Error()), "oauth client id is missing") {
		return tr(store, "settings.library.googleDriveSignInNotConfigured")
	}
	return tr(store, "settings.library.remoteLibraryMissingId")
}

func webDAVErrorText(store *appstate.Store, err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "401") || strings.Contains(text, "403") || strings.Contains(text, "unauthor") || strings.Contains(text, "credential"):
		return tr(store, "settings.library.webdavSignInFailed")
	case strings.Contains(text, "no such host") || strings.Contains(text, "connection refused") || strings.Contains(text, "timeout") || strings.Contains(text, "network"):
		return tr(store, "settings.library.webdavUnreachable")
	default:
		return tr(store, "settings.library.webdavFolderFailed")
	}
}

type addCloudCandidateResult struct {
	remoteID     string
	prior        *model.LibraryRegistrySnapshot
	choiceNeeded bool
	choices      []remote.ObjectChoice
	err          error
}

var remoteConnectSnapshotChoices = func(ctx context.Context, svc *remote.Service, remoteID string) (bool, []remote.ObjectChoice) {
	state, _ := svc.Status(remoteID)
	if state != remote.StateChoiceNeeded {
		return false, nil
	}
	choices, _ := svc.SnapshotChoices(ctx, remoteID)
	return true, choices
}

func addCloudCandidate(store *appstate.Store, flow *cloudLibraryFlow, candidate model.RemoteLibraryCandidate) {
	if store.Services == nil || store.Services.Remote == nil {
		return
	}
	cfg := cloudConnection(flow)
	mirrorSourceID := ""
	mirrorSourceName := ""
	if flow.reauthorize == nil && flow.mirror.Peek() {
		if lib := activeLocalLibrary(store); lib != nil {
			mirrorSourceID = lib.ID
			mirrorSourceName = lib.DisplayName
		} else {
			flow.status.Set(tr(store, "settings.library.mirrorActiveLocalDescriptionNoLocal"))
			return
		}
	}
	if flow.reauthorize != nil {
		run := func(relocate bool) {
			flow.busy.Set(true)
			store.RunValue(tr(store, "settings.library.reauthorizeRemoteRepository"), func(ctx context.Context) (any, error) {
				reconnect := store.Services.Remote.ReauthorizeRemoteLibrary
				if relocate {
					reconnect = store.Services.Remote.RelocateRemoteLibrary
				}
				if _, err := reconnect(ctx, flow.reauthorize.ID, candidate, cfg); err != nil {
					return err, nil
				}
				if store.Services.Library != nil {
					id := flow.reauthorize.ID
					_, err := store.Services.Library.SelectLibrary(ctx, &id)
					return err, nil
				}
				return error(nil), nil
			}, func(value any) {
				flow.busy.Set(false)
				if err, _ := value.(error); err != nil {
					flow.status.Set(tr(store, "settings.library.remoteLibraryMissingId"))
					return
				}
				store.Notify(appstate.ToastSuccess, tr(store, "settings.library.reauthorizeRemoteRepository"), tr(store, "settings.library.remoteLibraryConnected"))
				store.RefreshLibrary()
				store.RefreshRemote()
				if flow.done != nil {
					flow.done()
				}
			})
		}
		rootChanged := candidate.RemoteRootLocator != flow.reauthorize.RemoteRootLocator
		if candidate.Provider == model.RemoteProviderWebDAV {
			rootChanged = strings.Trim(candidate.RemoteRootLocator, "/") != strings.Trim(flow.reauthorize.RemoteRootLocator, "/")
		}
		if rootChanged {
			askConfirm(flow.confirming,
				tr(store, "settings.library.reauthorizeRemoteRepository"),
				tr(store, "settings.library.confirmRemoteRepositoryRelocation", map[string]any{"nextLocation": candidate.RemotePathDisplay}),
				tr(store, "common.confirm"), false,
				func() { run(true) })
			return
		}
		run(false)
		return
	}
	flow.busy.Set(true)
	store.RunValue(tr(store, "settings.library.addLibraryTitle"), func(ctx context.Context) (any, error) {
		if candidate.Provider != model.RemoteProviderWebDAV {
			created, err := store.Services.Remote.CreateRemoteLibrary(ctx, candidate.Provider, cfg, candidate.DisplayName)
			if err != nil {
				return addCloudCandidateResult{err: err}, nil
			}
			candidate = created
		}
		var prior *model.LibraryRegistrySnapshot
		if store.Services.Library != nil {
			before, err := store.Services.Library.RegistrySnapshot(ctx)
			if err != nil {
				return addCloudCandidateResult{err: err}, nil
			}
			prior = &before
		}
		snapshot, err := store.Services.Remote.AddRemoteLibrary(ctx, candidate, cfg)
		if err != nil {
			return addCloudCandidateResult{err: err}, nil
		}
		remoteID := ""
		if snapshot.ActiveLibraryID != nil {
			remoteID = *snapshot.ActiveLibraryID
		}
		var choiceNeeded bool
		var choices []remote.ObjectChoice
		if remoteID != "" {
			choiceNeeded, choices = remoteConnectSnapshotChoices(ctx, store.Services.Remote, remoteID)
		}
		if !choiceNeeded && mirrorSourceID != "" {
			if remoteID == "" {
				return addCloudCandidateResult{err: errors.New("remote library id missing")}, nil
			}
			if err := store.Services.Remote.MirrorLocalLibrary(ctx, mirrorSourceID, remoteID); err != nil {
				return addCloudCandidateResult{remoteID: remoteID, err: err}, nil
			}
		}
		// The user may have switched libraries while this ran; the choices
		// then belong to a library that is no longer active.
		if choiceNeeded && store.Services.Library != nil {
			if registry, err := store.Services.Library.RegistrySnapshot(ctx); err == nil && (registry.ActiveLibraryID == nil || *registry.ActiveLibraryID != remoteID) {
				choiceNeeded, choices = false, nil
			}
		}
		return addCloudCandidateResult{remoteID: remoteID, choiceNeeded: choiceNeeded, choices: choices, prior: prior}, nil
	}, func(value any) {
		flow.busy.Set(false)
		result, _ := value.(addCloudCandidateResult)
		if result.err != nil {
			flow.status.Set(tr(store, "settings.library.remoteLibraryMissingId"))
			return
		}
		if result.choiceNeeded {
			if len(result.choices) > 0 {
				store.RemoteState.Set(remote.StateChoiceNeeded)
				store.RemoteSnapshotChoices.Set(&appstate.RemoteSnapshotChoiceSet{LibraryID: result.remoteID, Choices: result.choices, Prior: result.prior})
			}
			store.RefreshLibrary()
			if len(result.choices) == 0 {
				store.RefreshRemote()
			}
			if flow.done != nil {
				flow.done()
			}
			store.SettingsTab.Set(appstate.SettingsTabLibrary)
			store.SettingsOpen.Set(true)
			return
		}
		message := tr(store, "settings.library.remoteLibraryConnected")
		if mirrorSourceID != "" {
			message = tr(store, "settings.library.remoteLibraryCreatedAndMirroring", map[string]any{"displayName": mirrorSourceName})
		}
		store.Notify(appstate.ToastSuccess, tr(store, "settings.library.addLibraryTitle"), message)
		store.RefreshLibrary()
		store.RefreshRemote()
		if flow.done != nil {
			flow.done()
		}
	})
}
