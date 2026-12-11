package settings

import (
	"context"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// BannerHost renders at most one banner whose state still has a live owner.
// There is no app-update publisher in the desktop shell, so no update banner
// exists here.
func BannerHost(store *appstate.Store) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(style.Width(style.Fill))
	root.Children(func() {
		ui.Dynamic(func() {
			var kind style.Color
			var title, message string
			var actionLabel, secondaryLabel string
			var action, secondary func()
			var progress any

			if store.CatalogUpgradeRequired.Get() {
				kind, title = theme.Danger, tr(store, "updater.catalogUpgradeRequired")
				if store.CheckUpdates != nil {
					actionLabel = tr(store, "settings.runtime.checkButton")
					action = store.CheckUpdates
				}
			} else if store.RemoteState.Get() == remote.StateChoiceNeeded {
				keepKey, useKey := "settings.remoteDiagnostics.conflictKeepLocal", "settings.remoteDiagnostics.conflictUseRemote"
				if runtime.GOOS != "darwin" {
					keepKey, useKey = "settings.remoteStatus.conflictKeepComputer", "settings.remoteStatus.conflictUseOther"
				}
				kind, title, message = theme.Warning, tr(store, "settings.remoteStatus.choiceNeeded"), tr(store, "settings.remoteDiagnostics.conflictBody")
				actionLabel, secondaryLabel = tr(store, keepKey), tr(store, useKey)
				action = func() { resolveRemoteConflict(store, true) }
				secondary = func() { resolveRemoteConflict(store, false) }
			} else if bootstrap := store.ModelBootstrap.Get(); bootstrap.State != "" {
				switch bootstrap.State {
				case model.ModelBootstrapDownloading:
					kind, title, progress = theme.Accent, tr(store, "bootstrap.downloadingModel"), byteProgress(bootstrap.DownloadedBytes, bootstrap.TotalBytes)
				case model.ModelBootstrapOutdated:
					kind, title, message = theme.Warning, tr(store, "bootstrap.outdatedModel"), tr(store, "bootstrap.outdatedModelHint")
					actionLabel = tr(store, "bootstrap.openSettingsToUpgrade")
					action = func() { store.SettingsTab.Set(appstate.SettingsTabSeparation); store.SettingsOpen.Set(true) }
				case model.ModelBootstrapFailed:
					message = tr(store, "bootstrap.unknownError")
					if bootstrap.Error != nil {
						message = bootstrap.Error.Message
					}
					kind, title = theme.Danger, tr(store, "bootstrap.downloadFailed", map[string]any{"error": message})
					message = tr(store, "bootstrap.downloadFailedHint")
					actionLabel = tr(store, "bootstrap.retryDownload")
					action = func() {
						if store.Services == nil || store.Services.Separator == nil {
							return
						}
						variant := model.ModelVariantHtdemucs
						if store.Services.Config != nil {
							cfg := store.Services.Config.Config()
							variant = cfg.EffectiveModelVariant()
						}
						store.Run(tr(store, "bootstrap.retryDownload"), func(ctx context.Context) error {
							return store.Services.Separator.EnsureModel(ctx, variant)
						})
					}
				}
			}
			if title == "" {
				switch status := store.RuntimeStatus.Get(); status.State {
				case model.RuntimeCandidateReadyRestartRequired:
					kind, title = theme.Accent, tr(store, "settings.runtime.banner.updateReady")
					actionLabel = tr(store, "settings.runtime.restartButton")
					action = func() { mygo.App.Relaunch() }
				case model.RuntimeActivationFailedPreviousRestored:
					kind, title = theme.Warning, tr(store, "settings.runtime.banner.activationFailed")
				case model.RuntimeMissing:
					kind, title, message = theme.Accent, tr(store, "settings.runtime.banner.runtimeRequired"), tr(store, "settings.runtime.banner.runtimeRequiredHint")
				case model.RuntimeDownloading, model.RuntimeDownloadingCandidate:
					titleKey := "settings.runtime.banner.downloadingRuntime"
					if status.State == model.RuntimeDownloadingCandidate {
						titleKey = "settings.runtime.downloadingCandidate"
					}
					kind, title, progress = theme.Accent, tr(store, titleKey), byteProgress(status.DownloadedBytes, status.TotalBytes)
				case model.RuntimeFailed, model.RuntimeCorrupt:
					message = ""
					if status.Error != nil {
						message = status.Error.Message
					}
					kind, title = theme.Danger, tr(store, "settings.runtime.banner.downloadFailed", map[string]any{"error": message})
					message = tr(store, "settings.runtime.banner.downloadFailedHint")
					actionLabel = tr(store, "settings.runtime.banner.retryDownload")
					action = func() {
						if store.Services != nil && store.Services.Separator != nil {
							store.Run(tr(store, "settings.runtime.banner.retryDownload"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
						}
					}
				}
			}
			if title == "" {
				for _, source := range store.StreamingSources.Get() {
					if source.LastError != nil && strings.Contains(strings.ToLower(source.LastError.Code), "auth") {
						kind, title, message = theme.Danger, tr(store, "catalog.streaming.signInFailed", map[string]any{"message": source.LastError.Message}), source.Name
						break
					}
				}
			}
			if title == "" {
				return
			}
			bannerView(kind, title, message, actionLabel, action, secondaryLabel, secondary, progress)
		})
	})
	return root
}

func bannerView(kind style.Color, title, message, actionLabel string, action func(), secondaryLabel string, secondary func(), progress any) {
	box := ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(9, 12), style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(8))
	box.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10)).Children(func() {
			ui.Box().Style(style.Width(3), style.Height(24), style.Radius(2), style.Background(kind), style.NoShrink(true))
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
				ui.Text(title).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text))
				if message != "" {
					ui.Text(message).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
				}
			})
			if secondaryLabel != "" {
				ui.Button(secondaryLabel).OnClick(secondary).Style(style.MinHeight(24))
			}
			if actionLabel != "" {
				ui.PrimaryButton(actionLabel).OnClick(action).Style(style.MinHeight(24))
			}
		})
		if progress != nil {
			if value, ok := progress.(func() float64); ok {
				ui.ProgressBar(value).Style(style.Width(style.Fill))
			} else if value, ok := progress.(float64); ok {
				ui.ProgressBar(value).Style(style.Width(style.Fill))
			}
		}
	})
}

func resolveRemoteConflict(store *appstate.Store, keepLocal bool) {
	if store.Services == nil || store.Services.Remote == nil || store.Services.Config == nil {
		return
	}
	cfg := store.Services.Config.Config()
	if cfg.ActiveLibraryID == nil {
		return
	}
	libraryID := *cfg.ActiveLibraryID
	store.Run(tr(store, "settings.remoteStatus.choiceNeeded"), func(ctx context.Context) error {
		if err := store.Services.Remote.Resolve(ctx, libraryID, keepLocal); err != nil {
			return err
		}
		store.RefreshRemote()
		return nil
	})
}
