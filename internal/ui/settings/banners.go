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
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var relaunchApp = mygo.App.Relaunch

type bannerSpec struct {
	kind                  style.Color
	title, message        string
	actionLabel           string
	secondaryLabel        string
	actionFn, secondaryFn func()
	progress              any
	alert                 bool
}

// BannerHost renders independent bootstrap and runtime banners together, as
// the React shell does, plus at most one higher-priority library/remote banner.
func BannerHost(store *appstate.Store) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Gap(4))
	root.Children(func() {
		renderBannerDynamic(func() *bannerSpec { return priorityBannerSpec(store, theme) })
		renderBannerDynamic(func() *bannerSpec { return bootstrapBannerSpec(store, theme) })
		renderBannerDynamic(func() *bannerSpec { return runtimeBannerSpec(store, theme) })
		renderBannerDynamic(func() *bannerSpec { return streamingBannerSpec(store, theme) })
	})
	return root
}

func renderBannerDynamic(spec func() *bannerSpec) {
	ui.Dynamic(func() {
		if value := spec(); value != nil {
			bannerView(*value)
		}
	})
}

func priorityBannerSpec(store *appstate.Store, theme uikit.Theme) *bannerSpec {
	if store.CatalogUpgradeRequired.Get() {
		spec := &bannerSpec{kind: theme.Danger, title: tr(store, "updater.catalogUpgradeRequired"), alert: true}
		if store.CheckUpdates != nil {
			spec.actionLabel = tr(store, "settings.runtime.checkButton")
			spec.actionFn = store.CheckUpdates
		}
		return spec
	}
	if store.RemoteState.Get() == remote.StateChoiceNeeded {
		keepKey, useKey := "settings.remoteDiagnostics.conflictKeepLocal", "settings.remoteDiagnostics.conflictUseRemote"
		if runtime.GOOS != "darwin" {
			keepKey, useKey = "settings.remoteStatus.conflictKeepComputer", "settings.remoteStatus.conflictUseOther"
		}
		return &bannerSpec{
			kind: theme.Warning, title: tr(store, "settings.remoteStatus.choiceNeeded"), message: tr(store, "settings.remoteDiagnostics.conflictBody"),
			actionLabel: tr(store, keepKey), actionFn: func() { resolveRemoteConflict(store, true) },
			secondaryLabel: tr(store, useKey), secondaryFn: func() { resolveRemoteConflict(store, false) },
		}
	}
	return nil
}

func bootstrapBannerSpec(store *appstate.Store, theme uikit.Theme) *bannerSpec {
	bootstrap := store.ModelBootstrap.Get()
	if bootstrap.State == "" || bootstrap.State == model.ModelBootstrapReady {
		return nil
	}
	spec := &bannerSpec{}
	switch bootstrap.State {
	case model.ModelBootstrapPending:
		spec.kind, spec.title, spec.message = theme.Accent, tr(store, "bootstrap.modelRequired"), tr(store, "bootstrap.downloadingBackground")
	case model.ModelBootstrapDownloading:
		spec.kind, spec.title, spec.progress = theme.Accent, tr(store, "bootstrap.downloadingModel"), byteProgress(bootstrap.DownloadedBytes, bootstrap.TotalBytes)
	case model.ModelBootstrapOutdated:
		spec.kind, spec.title, spec.message = theme.Warning, tr(store, "bootstrap.outdatedModel"), tr(store, "bootstrap.outdatedModelHint")
		spec.actionLabel = tr(store, "bootstrap.openSettingsToUpgrade")
		spec.actionFn = func() { store.SettingsTab.Set(appstate.SettingsTabSeparation); store.SettingsOpen.Set(true) }
	case model.ModelBootstrapFailed:
		message := tr(store, "bootstrap.unknownError")
		if bootstrap.Error != nil {
			message = bootstrap.Error.Message
		}
		spec.kind, spec.title, spec.alert = theme.Danger, tr(store, "bootstrap.downloadFailed", map[string]any{"error": message}), true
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

func runtimeBannerSpec(store *appstate.Store, theme uikit.Theme) *bannerSpec {
	status := store.RuntimeStatus.Get()
	spec := &bannerSpec{}
	switch status.State {
	case model.RuntimeCandidateReadyRestartRequired:
		spec.kind, spec.title = theme.Accent, tr(store, "settings.runtime.banner.updateReady")
		spec.actionLabel = tr(store, "settings.runtime.restartButton")
		spec.actionFn = func() { relaunchApp() }
	case model.RuntimeActivationFailedPreviousRestored:
		spec.kind, spec.title, spec.alert = theme.Warning, tr(store, "settings.runtime.banner.activationFailed"), true
	case model.RuntimeMissing:
		spec.kind, spec.title, spec.message = theme.Accent, tr(store, "settings.runtime.banner.runtimeRequired"), tr(store, "settings.runtime.banner.runtimeRequiredHint")
	case model.RuntimeDownloading, model.RuntimeDownloadingCandidate:
		titleKey := "settings.runtime.banner.downloadingRuntime"
		if status.State == model.RuntimeDownloadingCandidate {
			titleKey = "settings.runtime.downloadingCandidate"
		}
		spec.kind, spec.title, spec.progress = theme.Accent, tr(store, titleKey), byteProgress(status.DownloadedBytes, status.TotalBytes)
	case model.RuntimeInstalling:
		spec.kind, spec.title = theme.Accent, tr(store, "settings.runtime.banner.installingRuntime")
	case model.RuntimeProbing:
		spec.kind, spec.title = theme.Accent, tr(store, "settings.runtime.banner.checkingCompatibility")
	case model.RuntimeActivating:
		spec.kind, spec.title = theme.Accent, tr(store, "settings.runtime.banner.activatingRuntime")
	case model.RuntimeFailed, model.RuntimeCorrupt:
		message := ""
		if status.Error != nil {
			message = status.Error.Message
		}
		messageKey, hintKey := runtimeFailureBannerKeys(status.FailurePhase)
		if status.State == model.RuntimeCorrupt {
			messageKey, hintKey = "settings.runtime.banner.downloadFailed", "settings.runtime.banner.downloadFailedHint"
		}
		spec.kind, spec.title, spec.alert = theme.Danger, tr(store, messageKey, map[string]any{"error": message}), true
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

func streamingBannerSpec(store *appstate.Store, theme uikit.Theme) *bannerSpec {
	for _, source := range store.StreamingSources.Get() {
		if source.LastError != nil && strings.Contains(strings.ToLower(source.LastError.Code), "auth") {
			return &bannerSpec{kind: theme.Danger, title: tr(store, "catalog.streaming.signInFailed", map[string]any{"message": source.LastError.Message}), message: source.Name, alert: true}
		}
	}
	return nil
}

func bannerView(spec bannerSpec) {
	role := ui.RoleStatus
	if spec.alert {
		role = ui.RoleAlert
	}
	box := ui.Column().Role(role).Style(style.Width(style.Fill), style.Gap(6), style.Padding(9, 12), style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(8))
	box.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10)).Children(func() {
			ui.Box().Style(style.Width(3), style.Height(24), style.Radius(2), style.Background(spec.kind), style.NoShrink(true))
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
