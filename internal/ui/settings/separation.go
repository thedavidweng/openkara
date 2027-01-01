package settings

import (
	"context"
	"log"
	"maps"
	"slices"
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
	section(store, "settings.runtime.label", func() { runtimeRows(store, theme, statuses) })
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
				before := variant.Peek()
				store.RunValue(tr(store, "settings.modelVariant.download"), func(ctx context.Context) (any, error) {
					return nil, store.Services.Separator.EnsureModel(ctx, next)
				}, func(any) {
					// Another model may have been chosen during the download.
					if variant.Peek() == before {
						save()
					}
					refreshStatuses()
				})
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
			return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading
		}
		row := ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3), style.Padding(8), style.Radius(7), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).OnClick(func() {
			if disabled() || variant.Peek() == string(value) && statuses.Peek()[string(value)].Downloaded {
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
					return modelStatusText(store, statuses.Get()[string(value)])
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
		}).Label(trd(store, "settings.modelVariant.downloading")).Style(style.Width(style.Fill))
	})
	if store.Services != nil && store.Services.Separator != nil {
		modelUpdateRow(store, refreshStatuses)
	}
	localConfirmDialog(store, confirming)
}

func modelStatusText(store *appstate.Store, status model.ModelStatus) string {
	if store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading {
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
	result := ui.NewSignal("")
	check := func() {
		checkForUpdates(store, "settings.modelUpdate", result, func(ctx context.Context) (string, error) {
			next, err := store.Services.Separator.ModelUpdateReport(ctx)
			if err != nil {
				return "", err
			}
			store.Dispatch(func() { report.Set(&next) })
			return modelUpdateResultKey(next), nil
		})
	}
	settingRowDetail(store, "settings.modelUpdate.label", func() string {
		if key := result.Get(); key != "" {
			return tr(store, key)
		}
		return tr(store, "settings.modelUpdate.description")
	}, func() {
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

// modelUpdateResultKey is what a finished check says, or "" when the available
// updates are listed instead.
func modelUpdateResultKey(report model.ModelUpdateReport) string {
	key := "settings.modelVariant.notDownloaded"
	for _, update := range report.Models {
		switch update.State {
		case model.ModelUpdateAvailable:
			return ""
		case model.ModelUpdateUpToDate:
			key = "settings.modelUpdate.upToDate"
		case model.ModelUpdateInstalledWithoutIdentity:
			key = "settings.modelVariant.legacyOnDisk"
		}
	}
	return key
}

// checkForUpdates shows the progress and outcome of an update check in the row
// that started it: toasts appear in the main window, behind Settings.
func checkForUpdates(store *appstate.Store, prefix string, result *ui.Signal[string], check func(context.Context) (string, error)) {
	result.Set(prefix + ".checking")
	store.Run(tr(store, prefix+".checkButton"), func(ctx context.Context) error {
		key, err := check(ctx)
		if err != nil {
			key = prefix + ".checkFailed"
		}
		store.Dispatch(func() { result.Set(key) })
		return err
	})
}

// installRuntime installs or updates the engine. Failures arrive as the
// runtime status, which the banner and the settings row both show.
func installRuntime(store *appstate.Store) {
	if store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run(tr(store, "settings.runtime.installButton"), func(ctx context.Context) error {
		if err := store.Services.Separator.PrepareRuntime(ctx); err != nil {
			log.Printf("openkara: separation engine install failed: %v", err)
		}
		return nil
	})
}

func runtimeRows(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus]) {
	result := ui.NewSignal("")
	stateIn := func(states ...model.RuntimeBootstrapState) func() bool {
		return func() bool { return slices.Contains(states, store.RuntimeStatus.Get().State) }
	}
	watchChanges(func() model.RuntimeBootstrapState { return store.RuntimeStatus.Get().State }, func(_, _ model.RuntimeBootstrapState) { result.Set("") })
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(16), style.Padding(5, 0)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			ui.Text(func() string { return runtimeStatusText(store, store.RuntimeStatus.Get()) }).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.LineHeight(1.25))
			ui.Text(func() string {
				if key := result.Get(); key != "" {
					return tr(store, key)
				}
				return tr(store, "settings.runtime.description")
			}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
		})
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
			ui.Show(stateIn(model.RuntimeFailed, model.RuntimeActivationFailedPreviousRestored), func() {
				textButton(trd(store, "settings.about.copyDebugInfo"), func() { copyDebugInfo(store, statuses) })
			})
			ui.Show(stateIn(model.RuntimeMissing, model.RuntimeCorrupt, model.RuntimeFailed), func() {
				textButton(trd(store, "settings.runtime.installButton"), func() { installRuntime(store) })
			})
			ui.Show(stateIn(model.RuntimeUpdateAvailable), func() {
				textButton(trd(store, "settings.runtime.updateButton"), func() { installRuntime(store) })
			})
			ui.Show(stateIn(model.RuntimeCandidateReadyRestartRequired), func() {
				textButton(trd(store, "settings.runtime.restartButton"), func() { relaunchApp() })
			})
			ui.Show(stateIn(model.RuntimeReady, model.RuntimeActivationFailedPreviousRestored), func() {
				textButton(trd(store, "settings.runtime.checkButton"), func() {
					if store.Services == nil || store.Services.Separator == nil {
						return
					}
					checkForUpdates(store, "settings.runtime", result, func(ctx context.Context) (string, error) {
						report, err := store.Services.Separator.RuntimeUpdateReport(ctx)
						if err != nil || report.State != model.ModelUpdateUpToDate {
							return "", err
						}
						return "settings.runtime.upToDate", nil
					})
				})
			})
		})
	})
	ui.Show(stateIn(model.RuntimeDownloading, model.RuntimeDownloadingCandidate), func() {
		ui.ProgressBar(func() float64 {
			status := store.RuntimeStatus.Get()
			if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
				return -1
			}
			return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
		}).Label(trd(store, "settings.runtime.downloading")).Style(style.Width(style.Fill))
	})
	runtimeUpdatePolicyRow(store)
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
	if status.State == model.RuntimeReady && status.Version != "" {
		return strings.TrimRight(state, ".。") + " · " + status.Version
	}
	return state
}

func runtimeUpdatePolicyRow(store *appstate.Store) {
	policies := []config.UpdatePolicy{config.UpdateManual, config.UpdateNotify, config.UpdateAutoDownload}
	labels := []string{tr(store, "settings.runtime.updatePolicy.manual"), tr(store, "settings.runtime.updatePolicy.notify"), tr(store, "settings.runtime.updatePolicy.autoDownload")}
	current := cfgSig(store, string(config.UpdateNotify), func(c *config.AppConfig) string { return string(c.EffectiveUpdatePolicy()) })
	index := ui.NewSignal(slices.Index(policies, config.UpdatePolicy(current.Peek())))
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
			title = tr(store, "settings.executionProvider.webgpuPlain")
			description = tr(store, "settings.executionProvider.webgpuDescription")
		} else if provider == model.ExecutionProviderXNNPACK {
			title = tr(store, "settings.executionProvider.xnnpackPlain")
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
	watchChanges(func() model.ModelBootstrapState { return store.ModelBootstrap.Get().State }, func(_, _ model.ModelBootstrapState) { refresh() })
	return statuses, refresh
}
