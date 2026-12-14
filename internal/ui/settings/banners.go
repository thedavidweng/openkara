package settings

import (
	"context"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var relaunchApp = mygo.App.Relaunch

type bannerSpec struct {
	title, message        string
	actionLabel           string
	secondaryLabel        string
	actionFn, secondaryFn func()
	progress              any
	alert                 bool
	// dismissKey marks an information-only banner the user can close for good.
	dismissKey string
}

// BannerHost renders the single highest-priority banner that is currently
// applicable and not dismissed.
func BannerHost(store *appstate.Store) ui.Element {
	root := ui.Column().Style(style.Width(style.Fill))
	root.Children(func() {
		ui.Dynamic(func() {
			if spec := activeBannerSpec(store); spec != nil {
				bannerView(store, *spec)
			}
		})
	})
	return root
}

func activeBannerSpec(store *appstate.Store) *bannerSpec {
	dismissed := store.DismissedBanners.Get()
	for _, candidate := range []func(*appstate.Store) *bannerSpec{
		priorityBannerSpec,
		streamingBannerSpec,
		bootstrapBannerSpec,
		runtimeBannerSpec,
		replacementBannerSpec,
	} {
		spec := candidate(store)
		if spec != nil && !(spec.dismissKey != "" && slices.Contains(dismissed, spec.dismissKey)) {
			return spec
		}
	}
	return nil
}

func priorityBannerSpec(store *appstate.Store) *bannerSpec {
	if store.CatalogUpgradeRequired.Get() {
		spec := &bannerSpec{title: tr(store, "updater.catalogUpgradeRequired"), alert: true}
		if store.CheckUpdates != nil {
			spec.actionLabel = tr(store, "settings.runtime.checkButton")
			spec.actionFn = store.CheckUpdates
		}
		return spec
	}
	if store.RemoteState.Get() == remote.StateChoiceNeeded && remoteSnapshotChoicePending(store) {
		return &bannerSpec{
			title: tr(store, "settings.remoteStatus.choiceNeeded"), message: tr(store, "settings.library.snapshotChoiceNeeded"),
			actionLabel: tr(store, "settings.streaming.replacementNotice.openSettings"), actionFn: func() {
				store.SettingsTab.Set(appstate.SettingsTabLibrary)
				store.SettingsOpen.Set(true)
			},
		}
	}
	if store.RemoteState.Get() == remote.StateChoiceNeeded {
		keepKey, useKey := "settings.remoteDiagnostics.conflictKeepLocal", "settings.remoteDiagnostics.conflictUseRemote"
		if runtime.GOOS != "darwin" {
			keepKey, useKey = "settings.remoteStatus.conflictKeepComputer", "settings.remoteStatus.conflictUseOther"
		}
		return &bannerSpec{
			title: tr(store, "settings.remoteStatus.choiceNeeded"), message: tr(store, "settings.remoteDiagnostics.conflictBody"),
			actionLabel: tr(store, keepKey), actionFn: func() { resolveRemoteConflict(store, true) },
			secondaryLabel: tr(store, useKey), secondaryFn: func() { resolveRemoteConflict(store, false) },
		}
	}
	return nil
}

func replacementBannerSpec(store *appstate.Store) *bannerSpec {
	retired := store.SourceReplacementNotice.Get()
	if len(retired) == 0 {
		return nil
	}
	names := make([]string, 0, len(retired))
	for _, source := range retired {
		names = append(names, source.Name)
	}
	return &bannerSpec{
		title:       tr(store, "settings.streaming.replacementNotice.title"),
		message:     tr(store, "settings.streaming.replacementNotice.body", map[string]any{"names": strings.Join(names, ", ")}),
		actionLabel: tr(store, "settings.streaming.replacementNotice.openSettings"),
		actionFn: func() {
			store.SettingsTab.Set(appstate.SettingsTabOnlineSources)
			store.SettingsOpen.Set(true)
		},
		secondaryLabel: tr(store, "settings.streaming.replacementNotice.dismiss"),
		secondaryFn: func() {
			store.SourceReplacementNotice.Set(nil)
			if store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			store.Run(tr(store, "settings.streaming.replacementNotice.dismiss"), func(ctx context.Context) error {
				return store.Services.SourceHost.DismissReplacementNotice()
			})
		},
	}
}

func bootstrapBannerSpec(store *appstate.Store) *bannerSpec {
	bootstrap := store.ModelBootstrap.Get()
	if bootstrap.State == "" || bootstrap.State == model.ModelBootstrapReady {
		return nil
	}
	spec := &bannerSpec{}
	switch bootstrap.State {
	case model.ModelBootstrapPending:
		spec.title, spec.message = tr(store, "bootstrap.modelRequired"), tr(store, "bootstrap.downloadingBackground")
	case model.ModelBootstrapDownloading:
		spec.title, spec.progress = tr(store, "bootstrap.downloadingModel"), byteProgress(bootstrap.DownloadedBytes, bootstrap.TotalBytes)
	case model.ModelBootstrapOutdated:
		spec.title, spec.message = tr(store, "bootstrap.outdatedModel"), tr(store, "bootstrap.outdatedModelHint")
		spec.actionLabel = tr(store, "settings.dangerZone.deleteModelButton")
		spec.actionFn = func() {
			if store.Services == nil || store.Services.Separator == nil {
				return
			}
			variant := model.ModelVariantHtdemucs
			if store.Services.Config != nil {
				cfg := store.Services.Config.Config()
				variant = cfg.EffectiveModelVariant()
			}
			runtimeReady := store.RuntimeStatus.Peek().State == model.RuntimeReady
			store.Run(tr(store, "settings.dangerZone.deleteModelButton"), func(ctx context.Context) error {
				if err := store.Services.Separator.DeleteModel(ctx, variant); err != nil {
					return err
				}
				if runtimeReady {
					return store.Services.Separator.EnsureModel(ctx, variant)
				}
				return nil
			})
		}
		spec.secondaryLabel = tr(store, "settings.streaming.replacementNotice.openSettings")
		spec.secondaryFn = func() { store.SettingsTab.Set(appstate.SettingsTabSeparation); store.SettingsOpen.Set(true) }
	case model.ModelBootstrapFailed:
		message := tr(store, "bootstrap.unknownError")
		if bootstrap.Error != nil {
			message = bootstrap.Error.Message
		}
		spec.title, spec.alert = tr(store, "bootstrap.downloadFailed", map[string]any{"error": message}), true
		spec.message = tr(store, "bootstrap.downloadFailedHint")
		spec.actionLabel = tr(store, "bootstrap.retryDownload")
		spec.actionFn = func() {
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
	default:
		return nil
	}
	return spec
}

func runtimeFailureBannerKeys(phase model.RuntimeBootstrapFailurePhase) (string, string) {
	switch phase {
	case model.RuntimeFailureInstall:
		return "settings.runtime.banner.installFailed", "settings.runtime.banner.installFailedHint"
	case model.RuntimeFailureProbe, model.RuntimeFailureActivate:
		return "settings.runtime.banner.loadFailed", "settings.runtime.banner.loadFailedHint"
	default:
		return "settings.runtime.banner.downloadFailed", "settings.runtime.banner.downloadFailedHint"
	}
}

func runtimeBannerSpec(store *appstate.Store) *bannerSpec {
	status := store.RuntimeStatus.Get()
	spec := &bannerSpec{}
	switch status.State {
	case model.RuntimeCandidateReadyRestartRequired:
		spec.title = tr(store, "settings.runtime.banner.updateReady")
		spec.actionLabel = tr(store, "settings.runtime.restartButton")
		spec.actionFn = func() { relaunchApp() }
	case model.RuntimeActivationFailedPreviousRestored:
		spec.title, spec.alert = tr(store, "settings.runtime.banner.activationFailed"), true
		spec.dismissKey = "runtime_activation_failed:" + status.Version
	case model.RuntimeMissing:
		spec.title, spec.message = tr(store, "settings.runtime.banner.runtimeRequired"), tr(store, "settings.runtime.banner.runtimeRequiredHint")
		spec.dismissKey = "runtime_required"
	case model.RuntimeDownloading, model.RuntimeDownloadingCandidate:
		titleKey := "settings.runtime.banner.downloadingRuntime"
		if status.State == model.RuntimeDownloadingCandidate {
			titleKey = "settings.runtime.downloadingCandidate"
		}
		spec.title, spec.progress = tr(store, titleKey), byteProgress(status.DownloadedBytes, status.TotalBytes)
	case model.RuntimeInstalling:
		spec.title = tr(store, "settings.runtime.banner.installingRuntime")
	case model.RuntimeProbing:
		spec.title = tr(store, "settings.runtime.banner.checkingCompatibility")
	case model.RuntimeActivating:
		spec.title = tr(store, "settings.runtime.banner.activatingRuntime")
	case model.RuntimeFailed, model.RuntimeCorrupt:
		message := ""
		if status.Error != nil {
			message = status.Error.Message
		}
		messageKey, hintKey := runtimeFailureBannerKeys(status.FailurePhase)
		if status.State == model.RuntimeCorrupt {
			messageKey, hintKey = "settings.runtime.banner.downloadFailed", "settings.runtime.banner.downloadFailedHint"
		}
		spec.title, spec.alert = tr(store, messageKey, map[string]any{"error": message}), true
		spec.message = tr(store, hintKey)
		spec.actionLabel = tr(store, "settings.runtime.banner.retryDownload")
		spec.actionFn = func() {
			if store.Services != nil && store.Services.Separator != nil {
				store.Run(tr(store, "settings.runtime.banner.retryDownload"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
			}
		}
	default:
		return nil
	}
	return spec
}

func streamingBannerSpec(store *appstate.Store) *bannerSpec {
	for _, source := range store.StreamingSources.Get() {
		if source.LastError != nil && strings.Contains(strings.ToLower(source.LastError.Code), "auth") {
			return &bannerSpec{title: tr(store, "catalog.streaming.signInFailed", map[string]any{"message": source.LastError.Message}), message: source.Name, alert: true}
		}
	}
	return nil
}

func bannerView(store *appstate.Store, spec bannerSpec) {
	role := ui.RoleStatus
	if spec.alert {
		role = ui.RoleAlert
	}
	box := ui.Column().Role(role).Style(style.Width(style.Fill), style.Gap(6), style.Padding(12, 16), style.Background(style.Palette.Surface), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border))
	box.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
				ui.Text(spec.title).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text))
				if spec.message != "" {
					ui.Text(spec.message).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
				}
			})
			if spec.secondaryLabel != "" {
				ui.Button(spec.secondaryLabel).OnClick(spec.secondaryFn).Style(style.MinHeight(24))
			}
			if spec.actionLabel != "" {
				ui.PrimaryButton(spec.actionLabel).OnClick(spec.actionFn).Style(style.MinHeight(24))
			}
			if spec.dismissKey != "" {
				close := tr(store, "common.close")
				uikit.IconBtn(themeOf(store), uikit.IconClose, close, func() { dismissBanner(store, spec.dismissKey) }).Tooltip(close)
			}
		})
		if spec.progress != nil {
			if value, ok := spec.progress.(func() float64); ok {
				ui.ProgressBar(value).Style(style.Width(style.Fill))
			} else if value, ok := spec.progress.(float64); ok {
				ui.ProgressBar(value).Style(style.Width(style.Fill))
			}
		}
	})
}

func dismissBanner(store *appstate.Store, key string) {
	before := slices.Clone(store.DismissedBanners.Peek())
	store.DismissedBanners.Set(append(slices.Clone(before), key))
	if err := persistConfig(store, tr(store, "common.close"), func(c *config.AppConfig) { c.DismissedBanners = append(c.DismissedBanners, key) }); err != nil {
		store.DismissedBanners.Set(before)
	}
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
