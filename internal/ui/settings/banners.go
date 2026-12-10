package settings

import (
	"context"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// BannerHost renders at most one banner, in priority order: explicit banners,
// model bootstrap, runtime state, app updates, then streaming sign-in failures.
func BannerHost(store *appstate.Store) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style().Children(func() {
		ui.Dynamic(func() {
			store.Banner.Get()
			store.ModelBootstrap.Get()
			store.RuntimeStatus.Get()
			store.StreamingSources.Get()
			store.RemoteState.Get()
			ui.Untrack(func() any {
				show := func(options uikit.BannerOptions) {
					uikit.Banner(theme, options)
				}
				if store.RemoteState.Peek() == remote.StateChoiceNeeded {
					keepKey, useKey := "settings.remoteDiagnostics.conflictKeepLocal", "settings.remoteDiagnostics.conflictUseRemote"
					if runtime.GOOS != "darwin" {
						keepKey, useKey = "settings.remoteStatus.conflictKeepComputer", "settings.remoteStatus.conflictUseOther"
					}
					show(uikit.BannerOptions{Kind: uikit.BannerWarning, Title: tr(store, "settings.remoteStatus.choiceNeeded"), Message: tr(store, "settings.remoteDiagnostics.conflictBody"), ActionLabel: tr(store, keepKey), OnAction: func() { resolveRemoteConflict(store, true) }, SecondaryActionLabel: tr(store, useKey), OnSecondaryAction: func() { resolveRemoteConflict(store, false) }})
					return nil
				}
				if banner := store.Banner.Peek(); banner != nil {
					kind := uikit.BannerInfo
					switch banner.Kind {
					case appstate.BannerWarning:
						kind = uikit.BannerWarning
					case appstate.BannerError:
						kind = uikit.BannerError
					case appstate.BannerProgress:
						kind = uikit.BannerProgress
					}
					show(uikit.BannerOptions{Kind: kind, Title: banner.Title, Message: banner.Message, ActionLabel: banner.ActionLabel, OnAction: banner.OnAction, Progress: banner.Progress, Indeterminate: banner.Indeterminate})
					return nil
				}

				switch bootstrap := store.ModelBootstrap.Peek(); bootstrap.State {
				case model.ModelBootstrapDownloading:
					show(uikit.BannerOptions{Kind: uikit.BannerProgress, Title: tr(store, "bootstrap.downloadingModel"), Progress: byteProgress(bootstrap.DownloadedBytes, bootstrap.TotalBytes)})
					return nil
				case model.ModelBootstrapOutdated:
					show(uikit.BannerOptions{Kind: uikit.BannerWarning, Title: tr(store, "bootstrap.outdatedModel"), Message: tr(store, "bootstrap.outdatedModelHint"), ActionLabel: tr(store, "bootstrap.openSettingsToUpgrade"), OnAction: func() {
						store.SettingsTab.Set(appstate.SettingsTabSeparation)
						store.SettingsOpen.Set(true)
					}})
					return nil
				case model.ModelBootstrapFailed:
					message := tr(store, "bootstrap.unknownError")
					if bootstrap.Error != nil {
						message = bootstrap.Error.Message
					}
					show(uikit.BannerOptions{Kind: uikit.BannerError, Title: tr(store, "bootstrap.downloadFailed", map[string]any{"error": message}), Message: tr(store, "bootstrap.downloadFailedHint")})
					return nil
				}

				switch runtimeStatus := store.RuntimeStatus.Peek(); runtimeStatus.State {
				case model.RuntimeCandidateReadyRestartRequired:
					show(uikit.BannerOptions{Kind: uikit.BannerInfo, Title: tr(store, "settings.runtime.banner.updateReady")})
					return nil
				case model.RuntimeActivationFailedPreviousRestored:
					show(uikit.BannerOptions{Kind: uikit.BannerWarning, Title: tr(store, "settings.runtime.banner.activationFailed")})
					return nil
				case model.RuntimeDownloading, model.RuntimeDownloadingCandidate:
					show(uikit.BannerOptions{Kind: uikit.BannerProgress, Title: tr(store, "settings.runtime.banner.downloadingRuntime"), Progress: byteProgress(runtimeStatus.DownloadedBytes, runtimeStatus.TotalBytes)})
					return nil
				case model.RuntimeFailed, model.RuntimeCorrupt:
					message := ""
					if runtimeStatus.Error != nil {
						message = runtimeStatus.Error.Message
					}
					show(uikit.BannerOptions{Kind: uikit.BannerError, Title: tr(store, "settings.runtime.banner.downloadFailed", map[string]any{"error": message}), Message: tr(store, "settings.runtime.banner.downloadFailedHint"), ActionLabel: tr(store, "settings.runtime.banner.retryDownload"), OnAction: func() {
						if store.Services != nil && store.Services.Separator != nil {
							store.Run(tr(store, "settings.runtime.banner.retryDownload"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
						}
					}})
					return nil
				}

				for _, source := range store.StreamingSources.Peek() {
					if source.LastError != nil && strings.Contains(strings.ToLower(source.LastError.Code), "auth") {
						show(uikit.BannerOptions{Kind: uikit.BannerError, Title: tr(store, "catalog.streaming.signInFailed", map[string]any{"message": source.LastError.Message}), Message: source.Name})
						return nil
					}
				}
				return nil
			})
		})
	})
	return root
}
