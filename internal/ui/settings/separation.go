package settings

import (
	"context"
	"maps"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func separationPage(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	pageTitle(store, "settings.pages.separation")
	section(store, "settings.stemMode.label", func() { stemModeRow(store) })
	section(store, "settings.modelVariant.label", func() { modelRows(store, theme, statuses, refreshStatuses) })
	section(store, "settings.runtime.label", func() { runtimeRows(store, theme) })
	section(store, "settings.executionProvider.label", func() { accelerationRow(store, theme) })
}

func stemModeRow(store *appstate.Store) {
	mode := cfgSig(store, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) })
	theme := themeOf(store)
	ui.Text(trd(store, "settings.stemMode.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3))
	option := func(value model.StemMode, titleKey, descriptionKey string) {
		row := ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3), style.Padding(8), style.Radius(7), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).OnClick(func() {
			if mode.Peek() == string(value) {
				return
			}
			mode.Set(string(value))
			persistConfig(store, tr(store, "settings.stemMode.label"), func(c *config.AppConfig) { c.StemMode = &value })
			if store.Services != nil && store.Services.Separator != nil {
				store.Services.Separator.SetStemMode(value)
			}
		})
		row.Style(style.Background(func() style.Color {
			if mode.Get() == string(value) {
				return setupAccentSoft
			}
			return style.Color{}
		}), style.BorderColor(func() style.Color {
			if mode.Get() == string(value) {
				return setupAccent
			}
			return style.Palette.Border
		}), uikit.Choice(func() bool { return mode.Get() == string(value) }, setupAccent))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
				ui.Text(trd(store, titleKey)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
				ui.Text(trd(store, descriptionKey)).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim))
			})
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0)).Children(func() {
		option(model.StemModeTwo, "settings.stemMode.twoStem", "settings.stemMode.twoStemDescription")
		option(model.StemModeFour, "settings.stemMode.fourStem", "settings.stemMode.fourStemDescription")
	})
	hideUpgrade := ui.NewSignal(store.HideUpgradeAll.Peek())
	settingRow(store, "settings.hideUpgradeAll.hide", "settings.hideUpgradeAll.description", func() {
		switchControl(store, tr(store, "settings.hideUpgradeAll.hide"), hideUpgrade)
	})
	watchChanges(hideUpgrade.Get, func(value, _ bool) {
		store.HideUpgradeAll.Set(value)
		persistConfig(store, tr(store, "settings.hideUpgradeAll.hide"), func(c *config.AppConfig) { c.HideUpgradeAll = &value })
	})
}

func runtimeReadyForModelControls(store *appstate.Store) bool {
	switch store.RuntimeStatus.Get().State {
	case model.RuntimeReady, model.RuntimeUpdateAvailable, model.RuntimeDownloadingCandidate, model.RuntimeCandidateReadyRestartRequired, model.RuntimeActivationFailedPreviousRestored:
		return true
	default:
		return false
	}
}

func runtimeGateText(store *appstate.Store) string {
	switch store.RuntimeStatus.Get().State {
	case model.RuntimeDownloading:
		return tr(store, "settings.runtime.downloading")
	case model.RuntimeInstalling:
		return tr(store, "settings.runtime.banner.installingRuntime")
	case model.RuntimeProbing:
		return tr(store, "settings.runtime.banner.checkingCompatibility")
	case model.RuntimeActivating:
		return tr(store, "settings.runtime.banner.activatingRuntime")
	case model.RuntimeCorrupt:
		return tr(store, "settings.runtime.corrupt")
	default:
		return tr(store, "settings.runtime.banner.runtimeRequired")
	}
}

func runtimeReadyForModels(state model.RuntimeBootstrapState) bool {
	switch state {
	case model.RuntimeReady, model.RuntimeDownloadingCandidate, model.RuntimeCandidateReadyRestartRequired, model.RuntimeActivationFailedPreviousRestored:
		return true
	default:
		return false
	}
}

func modelRows(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	ui.Text(trd(store, "settings.modelVariant.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3))
	confirming := ui.NewSignal[*confirmRequest](nil)
	variant := cfgSig(store, string(model.ModelVariantHtdemucs), func(c *config.AppConfig) string { return string(c.EffectiveModelVariant()) })
	apply := func(next model.ModelVariant) {
		save := func() {
			variant.Set(string(next))
			persistConfig(store, tr(store, "settings.modelVariant.label"), func(c *config.AppConfig) { c.ModelVariant = &next })
			if store.Services != nil && store.Services.Separator != nil {
				store.Services.Separator.SetModelVariant(next)
			}
		}
		if store.Services != nil && store.Services.Separator != nil {
			if status, ok := statuses.Peek()[string(next)]; !ok || !status.Downloaded {
				store.RunValue(tr(store, "settings.modelVariant.download"), func(ctx context.Context) (any, error) {
					return nil, store.Services.Separator.EnsureModel(ctx, next)
				}, func(any) { save(); refreshStatuses() })
				return
			}
		}
		save()
	}
	choose := func(next model.ModelVariant) {
		if next == model.ModelVariantHtdemucsFT {
			askConfirm(confirming, tr(store, "settings.modelVariant.ftWarningTitle"), tr(store, "settings.modelVariant.ftWarningMessage"), tr(store, "settings.modelVariant.ftWarningConfirm"), true, func() { apply(next) })
			return
		}
		apply(next)
	}
	option := func(value model.ModelVariant, titleKey, descriptionKey string) {
		disabled := func() bool {
			return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading || !runtimeReadyForModels(store.RuntimeStatus.Get().State)
		}
		row := ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3), style.Padding(8), style.Radius(7), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).OnClick(func() {
			if disabled() || variant.Peek() == string(value) {
				return
			}
			choose(value)
		})
		row.Style(style.Background(func() style.Color {
			if variant.Get() == string(value) {
				return setupAccentSoft
			}
			return style.Color{}
		}), style.BorderColor(func() style.Color {
			if variant.Get() == string(value) {
				return setupAccent
			}
			return style.Palette.Border
		}), uikit.Choice(func() bool { return variant.Get() == string(value) }, setupAccent), style.Opacity(func() float64 {
			if disabled() {
				return 0.5
			}
			return 1
		}))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
				ui.Text(trd(store, titleKey)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
				ui.Text(trd(store, descriptionKey)).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim))
				ui.Text(func() string {
					store.Locale.Get()
					return modelStatusText(store, statuses.Get()[string(value)], runtimeReadyForModels(store.RuntimeStatus.Get().State))
				}).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
			})
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0)).Children(func() {
		option(model.ModelVariantHtdemucs, "settings.modelVariant.htdemucs", "settings.modelVariant.htdemucsDescription")
		option(model.ModelVariantHtdemucsFT, "settings.modelVariant.htdemucsFt", "settings.modelVariant.htdemucsFtDescription")
	})
	ui.Show(func() bool { return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading }, func() {
		ui.ProgressBar(func() float64 {
			status := store.ModelBootstrap.Get()
			if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
				return -1
			}
			return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
		}).Style(style.Width(style.Fill))
	})
	if store.Services != nil && store.Services.Separator != nil {
		modelUpdateRow(store, refreshStatuses)
	}
	localConfirmDialog(store, confirming)
}

func modelStatusText(store *appstate.Store, status model.ModelStatus, runtimeReady bool) string {
	if !runtimeReady {
		return tr(store, "settings.modelVariant.runtimeRequired")
	}
	if store.ModelBootstrap.Peek().State == model.ModelBootstrapDownloading {
		return tr(store, "settings.modelVariant.downloading")
	}
	if status.Downloaded {
		text := tr(store, "settings.modelVariant.downloaded")
		if status.FileSizeBytes != nil {
			text += " (" + fmtBytes(*status.FileSizeBytes) + ")"
		}
		if status.InstalledVersion != nil && *status.InstalledVersion != "" {
			text += " · " + *status.InstalledVersion
		}
		return text
	}
	if status.LegacyInstallPresent {
		text := tr(store, "settings.modelVariant.legacyOnDisk")
		if status.FileSizeBytes != nil {
			text += " (" + fmtBytes(*status.FileSizeBytes) + ")"
		}
		return text
	}
	return tr(store, "settings.modelVariant.notDownloaded")
}

func modelUpdateRow(store *appstate.Store, refreshStatuses func()) {
	report := ui.NewSignalFunc[*model.ModelUpdateReport](nil, nil)
	check := func() {
		store.RunValue(tr(store, "settings.modelUpdate.checkButton"), func(ctx context.Context) (any, error) {
			return store.Services.Separator.ModelUpdateReport(ctx)
		}, func(value any) {
			if next, ok := value.(model.ModelUpdateReport); ok {
				report.Set(&next)
			}
		})
	}
	settingRow(store, "settings.modelUpdate.label", "settings.modelUpdate.description", func() {
		textButton(trd(store, "settings.modelUpdate.checkButton"), check)
	})
	ui.Dynamic(func() {
		current := report.Get()
		if current == nil {
			return
		}
		for _, update := range current.Models {
			if update.State != model.ModelUpdateAvailable {
				continue
			}
			update := update
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(4, 0)).Children(func() {
				ui.Text(tr(store, "settings.modelUpdate.updateAvailable", map[string]any{"variant": update.Variant, "version": update.AvailableVersion})).Style(style.FontSize(12), style.Grow(1))
				textButton(trd(store, "settings.modelUpdate.updateButton"), func() {
					store.RunValue(tr(store, "settings.modelUpdate.updateButton"), func(ctx context.Context) (any, error) {
						return nil, store.Services.Separator.InstallModelUpdate(ctx, model.ModelVariant(update.Variant))
					}, func(any) { refreshStatuses(); check() })
				})
			})
		}
	})
}

func runtimeRows(store *appstate.Store, theme uikit.Theme) {
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.Padding(5, 0)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			ui.Text(trd(store, "settings.runtime.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			ui.Text(func() string { return runtimeStatusText(store, store.RuntimeStatus.Get()) }).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
		})
		ui.Show(func() bool {
			state := store.RuntimeStatus.Get().State
			return state == model.RuntimeMissing || state == model.RuntimeCorrupt || state == model.RuntimeFailed || state == model.RuntimeUpdateAvailable
		}, func() {
			textButton(func() string {
				if store.RuntimeStatus.Get().State == model.RuntimeUpdateAvailable {
					return tr(store, "settings.runtime.updateButton")
				}
				return tr(store, "settings.runtime.installButton")
			}, func() {
				if store.Services != nil && store.Services.Separator != nil {
					if store.RuntimeStatus.Peek().State == model.RuntimeUpdateAvailable {
						store.Run(tr(store, "settings.runtime.updateButton"), func(ctx context.Context) error { return store.Services.Separator.InstallRuntimeUpdate(ctx) })
					} else {
						store.Run(tr(store, "settings.runtime.installButton"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
					}
				}
			})
		})
	})
	ui.Show(func() bool {
		state := store.RuntimeStatus.Get().State
		return state == model.RuntimeDownloading || state == model.RuntimeDownloadingCandidate
	}, func() {
		ui.ProgressBar(func() float64 {
			status := store.RuntimeStatus.Get()
			if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
				return -1
			}
			return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
		}).Style(style.Width(style.Fill))
	})
	open := ui.NewSignal(false)
	ui.Collapsible(tr(store, "settings.advanced"), open, func() { runtimeAdvanced(store) }).Style(style.Width(style.Fill), style.Padding(4, 0, 0, 0))
}

func runtimeFailureStatusKey(phase model.RuntimeBootstrapFailurePhase) string {
	switch phase {
	case model.RuntimeFailureInstall:
		return "settings.runtime.installFailed"
	case model.RuntimeFailureProbe, model.RuntimeFailureActivate:
		return "settings.runtime.loadFailed"
	default:
		return "settings.runtime.downloadFailed"
	}
}

func runtimeStatusText(store *appstate.Store, status model.RuntimeStatus) string {
	keys := map[model.RuntimeBootstrapState]string{
		model.RuntimeReady: "settings.runtime.statusReady", model.RuntimeMissing: "settings.runtime.statusMissing", model.RuntimeCorrupt: "settings.runtime.corrupt",
		model.RuntimeDownloading: "settings.runtime.downloading", model.RuntimeDownloadingCandidate: "settings.runtime.downloadingCandidate",
		model.RuntimeInstalling: "settings.runtime.banner.installingRuntime", model.RuntimeProbing: "settings.runtime.banner.checkingCompatibility", model.RuntimeActivating: "settings.runtime.banner.activatingRuntime",
		model.RuntimeActivationFailedPreviousRestored: "settings.runtime.activationFailedPreviousRestored",
	}
	state := string(status.State)
	if key, ok := keys[status.State]; ok {
		state = tr(store, key)
	}
	if status.State == model.RuntimeFailed {
		state = tr(store, runtimeFailureStatusKey(status.FailurePhase))
	}
	if status.State == model.RuntimeUpdateAvailable {
		version := status.Version
		if status.CandidateVersion != nil {
			version = *status.CandidateVersion
		}
		state = tr(store, "settings.runtime.updateAvailable", map[string]any{"version": version})
	}
	lines := []string{state}
	if status.Version != "" {
		lines = append(lines, status.Version)
	}
	return strings.Join(lines, " · ")
}

func runtimeAdvanced(store *appstate.Store) {
	if store.Services != nil && store.Services.Separator != nil {
		settingRow(store, "settings.runtime.updates", "settings.runtime.updatesDescription", func() {
			textButton(trd(store, "settings.runtime.checkButton"), func() {
				store.RunValue(tr(store, "settings.runtime.checkButton"), func(ctx context.Context) (any, error) {
					return store.Services.Separator.RuntimeUpdateReport(ctx)
				}, func(value any) {
					report, ok := value.(model.RuntimeUpdateReport)
					if !ok {
						return
					}
					message := tr(store, "settings.runtime.upToDate")
					if report.State == model.ModelUpdateAvailable {
						message = tr(store, "settings.runtime.updateAvailable", map[string]any{"version": report.AvailableVersion})
					}
					store.Notify(appstate.ToastInfo, tr(store, "settings.runtime.label"), message)
				})
			})
			textButton(trd(store, "settings.runtime.updateButton"), func() {
				store.Run(tr(store, "settings.runtime.updateButton"), func(ctx context.Context) error { return store.Services.Separator.InstallRuntimeUpdate(ctx) })
			})
		})
	}
	policies := []config.UpdatePolicy{config.UpdateManual, config.UpdateNotify, config.UpdateAutoDownload}
	labels := []string{tr(store, "settings.runtime.updatePolicy.manual"), tr(store, "settings.runtime.updatePolicy.notify"), tr(store, "settings.runtime.updatePolicy.autoDownload")}
	current := cfgSig(store, string(config.UpdateNotify), func(c *config.AppConfig) string { return string(c.EffectiveUpdatePolicy()) })
	index := ui.NewSignal(1)
	for i, policy := range policies {
		if string(policy) == current.Peek() {
			index.Set(i)
		}
	}
	settingRow(store, "settings.runtime.updatePolicy.label", "settings.runtime.updatePolicy.description", func() {
		uikit.Segmented(themeOf(store), index, tr(store, "settings.runtime.updatePolicy.label"), labels...)
	})
	watchChanges(index.Get, func(i, _ int) {
		if i < 0 || i >= len(policies) {
			return
		}
		policy := policies[i]
		persistConfig(store, tr(store, "settings.runtime.updatePolicy.label"), func(c *config.AppConfig) { c.UpdatePolicy = &policy })
	})
}

func accelerationRow(store *appstate.Store, theme uikit.Theme) {
	providers := config.AvailableExecutionProviders()
	configured := cfgSig(store, string(config.DefaultExecutionProvider()), func(c *config.AppConfig) string { return string(c.EffectiveExecutionProvider()) })
	ui.Text(trd(store, "settings.executionProvider.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3))
	option := func(provider model.ExecutionProvider) {
		title := tr(store, "settings.executionProvider.cpu")
		description := tr(store, "settings.executionProvider.cpuDescription")
		if provider == model.ExecutionProviderWebGPU {
			title = "WebGPU"
			description = tr(store, "settings.executionProvider.webgpuDescription")
		} else if provider == model.ExecutionProviderXNNPACK {
			title = tr(store, "settings.executionProvider.xnnpack")
			description = tr(store, "settings.executionProvider.xnnpackDescription")
		}
		row := ui.Row().Role(ui.RoleButton).Label(title).Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3), style.Padding(8), style.Radius(7), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).OnClick(func() {
			if configured.Peek() == string(provider) {
				return
			}
			persistConfig(store, tr(store, "settings.executionProvider.label"), func(c *config.AppConfig) { c.ExecutionProvider = &provider })
			configured.Set(string(provider))
			if store.Services != nil && store.Services.Separator != nil {
				store.Services.Separator.SetExecutionProvider(provider)
			}
		})
		row.Style(style.Background(func() style.Color {
			if configured.Get() == string(provider) {
				return setupAccentSoft
			}
			return style.Color{}
		}), style.BorderColor(func() style.Color {
			if configured.Get() == string(provider) {
				return setupAccent
			}
			return style.Palette.Border
		}), uikit.Choice(func() bool { return configured.Get() == string(provider) }, setupAccent))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
				ui.Text(title).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
				ui.Text(description).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim))
			})
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0)).Children(func() {
		for _, provider := range providers {
			option(provider)
		}
	})
	ui.Text(trd(store, "settings.executionProvider.note")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.Padding(2, 0))
}

func modelStatuses(store *appstate.Store) (*ui.Signal[map[string]model.ModelStatus], func()) {
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{}, nil)
	refresh := func() {
		if store.Services == nil || store.Services.Separator == nil {
			return
		}
		for _, variant := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
			variant := variant
			store.RunValue(tr(store, "settings.modelVariant.label"), func(ctx context.Context) (any, error) {
				status, err := store.Services.Separator.ModelStatus(ctx, &variant)
				return status, err
			}, func(value any) {
				if status, ok := value.(model.ModelStatus); ok {
					next := maps.Clone(statuses.Peek())
					next[status.Variant] = status
					statuses.Set(next)
				}
			})
		}
	}
	refresh()
	return statuses, refresh
}
