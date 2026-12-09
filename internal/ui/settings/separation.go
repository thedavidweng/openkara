package settings

import (
	"context"
	"maps"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func separationPage(store *uistate.AppStore, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	stemModeSection(store, theme)
	modelVariantSection(store, theme, statuses, refreshStatuses)
	runtimeSection(store, theme)
	executionProviderSection(store, theme)
}

func stemModeSection(store *uistate.AppStore, theme uikit.Theme) {
	settingsSection(store, theme, "settings.stemMode.label", "settings.stemMode.description", func() {
		enumConfigChoices(store, theme, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) }, "Save stem mode",
			func(c *config.AppConfig, value string) { mode := model.StemMode(value); c.StemMode = &mode },
			enumChoice[string]{string(model.StemModeTwo), "settings.stemMode.twoStem", "settings.stemMode.twoStemDescription"},
			enumChoice[string]{string(model.StemModeFour), "settings.stemMode.fourStem", "settings.stemMode.fourStemDescription"},
		)
		preferenceToggle(store, theme, store.HideUpgradeAll.Peek(), "settings.hideUpgradeAll.hide", "settings.hideUpgradeAll.description", "Hide upgrade all", store.HideUpgradeAll.Set, func(c *config.AppConfig, v bool) { c.HideUpgradeAll = &v })
	})
}

func modelVariantSection(store *uistate.AppStore, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	settingsSection(store, theme, "settings.modelVariant.label", "settings.modelVariant.description", func() {
		variant := cfgSig(store, string(model.ModelVariantHtdemucs), func(c *config.AppConfig) string { return string(c.EffectiveModelVariant()) })
		applyVariant := func(next model.ModelVariant) {
			save := func() {
				variant.Set(string(next))
				persistConfig(store, "Save model variant", func(c *config.AppConfig) { c.ModelVariant = &next })
			}
			if store.Services != nil && store.Services.Separator != nil {
				if status, ok := statuses.Peek()[string(next)]; !ok || !status.Downloaded {
					store.RunValue(tr(store, "settings.modelVariant.download"), func(ctx context.Context) (any, error) { return nil, store.Services.Separator.EnsureModel(ctx, next) }, func(any) { save(); refreshStatuses() })
					return
				}
			}
			save()
		}
		selectVariant := func(next model.ModelVariant) {
			if next == model.ModelVariantHtdemucsFT {
				confirm(store, tr(store, "settings.modelVariant.ftWarningTitle"), tr(store, "settings.modelVariant.ftWarningMessage"), tr(store, "settings.modelVariant.ftWarningConfirm"), true, func() { applyVariant(next) })
				return
			}
			applyVariant(next)
		}
		statusLabel := func(modelVariant model.ModelVariant) func() string {
			return func() string {
				store.Locale.Get()
				if store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading {
					return tr(store, "settings.modelVariant.downloading")
				}
				status, ok := statuses.Get()[string(modelVariant)]
				if !ok {
					return tr(store, "settings.modelVariant.statusUnavailable")
				}
				if status.Downloaded {
					text := tr(store, "settings.modelVariant.downloaded")
					if status.FileSizeBytes != nil {
						text += " (" + fmtBytes(*status.FileSizeBytes) + ")"
					}
					if status.InstalledVersion != nil {
						text += " · " + *status.InstalledVersion
					}
					return text
				}
				if status.LegacyInstallPresent {
					return tr(store, "settings.modelVariant.legacyOnDisk")
				}
				return tr(store, "settings.modelVariant.notDownloaded")
			}
		}
		pick := func(modelVariant model.ModelVariant, titleKey, descriptionKey string) settingChoice {
			return settingChoice{trd(store, titleKey), trd(store, descriptionKey), statusLabel(modelVariant), func() bool { return variant.Get() == string(modelVariant) }, func() { selectVariant(modelVariant) }}
		}
		choiceButtons(theme,
			pick(model.ModelVariantHtdemucs, "settings.modelVariant.htdemucs", "settings.modelVariant.htdemucsDescription"),
			pick(model.ModelVariantHtdemucsFT, "settings.modelVariant.htdemucsFt", "settings.modelVariant.htdemucsFtDescription"),
		)
		ui.Show(func() bool { return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading }, func() {
			uikit.ProgressBar(theme, func() float64 {
				status := store.ModelBootstrap.Get()
				if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
					return -1
				}
				return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
			})
		})
		if store.Services != nil && store.Services.Separator != nil {
			modelUpdateControls(store, theme, refreshStatuses)
		}
	})
}

func modelUpdateControls(store *uistate.AppStore, theme uikit.Theme, refreshStatuses func()) {
	report := ui.NewSignalFunc[*model.ModelUpdateReport](nil, nil)
	check := func() {
		store.RunValue(tr(store, "settings.modelUpdate.checkButton"), func(ctx context.Context) (any, error) { return store.Services.Separator.ModelUpdateReport(ctx) }, func(value any) {
			if updateReport, ok := value.(model.ModelUpdateReport); ok {
				report.Set(&updateReport)
			}
		})
	}
	smallButton(theme, trd(store, "settings.modelUpdate.checkButton"), uikit.IconRefresh, check).Style(style.AlignSelf(style.Start))
	ui.Dynamic(func() {
		current := report.Get()
		if current == nil {
			return
		}
		updates := []model.ModelUpdateCheck{}
		for _, item := range current.Models {
			if item.State == model.ModelUpdateAvailable {
				updates = append(updates, item)
			}
		}
		if len(updates) == 0 {
			ui.Text(trd(store, "settings.modelUpdate.upToDate")).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
			return
		}
		for _, update := range updates {
			update := update
			variantName := tr(store, "settings.modelVariant.htdemucs")
			if update.Variant == string(model.ModelVariantHtdemucsFT) {
				variantName = tr(store, "settings.modelVariant.htdemucsFt")
			}
			version := update.AvailableVersion
			if update.InstalledVersion != nil {
				version = *update.InstalledVersion + " → " + update.AvailableVersion
			}
			insetPanel(theme, func() {
				ui.Text(tr(store, "settings.modelUpdate.updateAvailable", map[string]any{"variant": variantName, "version": update.AvailableVersion})).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
				ui.Text(version+" · "+fmtBytes(update.AvailableBytes)).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
				smallButton(theme, trd(store, "settings.modelUpdate.updateButton"), uikit.IconDownload, func() {
					store.RunValue(tr(store, "settings.modelUpdate.updateButton"), func(ctx context.Context) (any, error) {
						return nil, store.Services.Separator.InstallModelUpdate(ctx, model.ModelVariant(update.Variant))
					}, func(any) { refreshStatuses(); check() })
				}).Style(style.AlignSelf(style.Start))
			})
		}
	})
}

func runtimeSection(store *uistate.AppStore, theme uikit.Theme) {
	settingsSection(store, theme, "settings.runtime.label", "settings.runtime.description", func() {
		ui.Text(func() string {
			store.Locale.Get()
			status := store.RuntimeStatus.Get()
			keys := map[model.RuntimeBootstrapState]string{
				model.RuntimeReady: "settings.runtime.statusReady", model.RuntimeMissing: "settings.runtime.statusMissing", model.RuntimeCorrupt: "settings.runtime.corrupt",
				model.RuntimeActivationFailedPreviousRestored: "settings.runtime.activationFailedPreviousRestored",
				model.RuntimeDownloading:                      "settings.runtime.downloading", model.RuntimeDownloadingCandidate: "settings.runtime.downloadingCandidate",
			}
			state := string(status.State)
			if key, ok := keys[status.State]; ok {
				state = tr(store, key)
			} else if status.State == model.RuntimeCandidateReadyRestartRequired {
				state = tr(store, "settings.runtime.candidateReadyRestartRequired", map[string]any{"version": strv(status.CandidateVersion, "")})
			}
			lines := []string{state}
			if status.Version != "" {
				lines = append(lines, tr(store, "settings.runtime.version", map[string]any{"version": status.Version}))
			}
			if status.Error != nil {
				lines = append(lines, status.Error.Message)
			}
			return strings.Join(lines, "\n")
		}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		ui.Show(func() bool {
			state := store.RuntimeStatus.Get().State
			return state == model.RuntimeDownloading || state == model.RuntimeDownloadingCandidate
		}, func() {
			uikit.ProgressBar(theme, func() float64 {
				status := store.RuntimeStatus.Get()
				if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
					return -1
				}
				return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
			})
		})
		if store.Services != nil && store.Services.Separator != nil {
			runtimeUpdateControls(store, theme)
		}
	})
}

func runtimeUpdateControls(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool {
		state := store.RuntimeStatus.Get().State
		return state == model.RuntimeMissing || state == model.RuntimeCorrupt
	}, func() {
		uikit.Button(theme, trd(store, "settings.runtime.installButton"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonSmall, OnClick: func() {
			store.Run(tr(store, "settings.runtime.installButton"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
		}})
	})
	row := ui.Row().Style(style.Gap(theme.Spacing.SM))
	row.Children(func() {
		smallButton(theme, trd(store, "settings.runtime.checkButton"), uikit.IconRefresh, func() {
			store.RunValue(tr(store, "settings.runtime.checkButton"), func(ctx context.Context) (any, error) { return store.Services.Separator.RuntimeUpdateReport(ctx) }, func(value any) {
				report, ok := value.(model.RuntimeUpdateReport)
				if !ok {
					return
				}
				message := tr(store, "settings.runtime.upToDate")
				if report.State == model.ModelUpdateAvailable {
					message = tr(store, "settings.runtime.updateAvailable", map[string]any{"version": report.AvailableVersion})
				}
				store.Notify(uistate.ToastInfo, tr(store, "settings.runtime.label"), message)
			})
		})
		smallButton(theme, trd(store, "settings.runtime.updateButton"), uikit.IconDownload, func() {
			store.Run(tr(store, "settings.runtime.updateButton"), func(ctx context.Context) error { return store.Services.Separator.InstallRuntimeUpdate(ctx) })
		})
	})
	uikit.CompactFieldLabel(theme, trd(store, "settings.runtime.updatePolicy.label"))
	uikit.CompactDescription(theme, trd(store, "settings.runtime.updatePolicy.description"))
	enumConfigChoices(store, theme, string(config.UpdateNotify), func(c *config.AppConfig) string { return string(c.EffectiveUpdatePolicy()) }, "Save update policy",
		func(c *config.AppConfig, value string) {
			policy := config.UpdatePolicy(value)
			c.UpdatePolicy = &policy
		},
		enumChoice[string]{string(config.UpdateManual), "settings.runtime.updatePolicy.manual", "settings.runtime.updatePolicy.manualDescription"},
		enumChoice[string]{string(config.UpdateNotify), "settings.runtime.updatePolicy.notify", "settings.runtime.updatePolicy.notifyDescription"},
		enumChoice[string]{string(config.UpdateAutoDownload), "settings.runtime.updatePolicy.autoDownload", "settings.runtime.updatePolicy.autoDownloadDescription"},
	)
}

func executionProviderSection(store *uistate.AppStore, theme uikit.Theme) {
	settingsSection(store, theme, "settings.executionProvider.label", "settings.executionProvider.description", func() {
		selected := cfgSig(store, string(config.DefaultExecutionProvider()), func(c *config.AppConfig) string { return string(c.EffectiveExecutionProvider()) })
		choices := []settingChoice{}
		for _, provider := range config.AvailableExecutionProviders() {
			provider := provider
			titleKey, descriptionKey := "settings.executionProvider.cpu", "settings.executionProvider.cpuDescription"
			switch provider {
			case model.ExecutionProviderXNNPACK:
				titleKey, descriptionKey = "settings.executionProvider.xnnpack", "settings.executionProvider.xnnpackDescription"
			case model.ExecutionProviderWebGPU:
				titleKey, descriptionKey = "settings.executionProvider.webgpu", "settings.executionProvider.webgpuDescription"
			}
			title := trd(store, titleKey)
			if provider == model.ExecutionProviderWebGPU {
				title = func() string { return "WebGPU" }
			}
			choices = append(choices, settingChoice{title, trd(store, descriptionKey), nil, func() bool { return selected.Get() == string(provider) }, func() {
				selected.Set(string(provider))
				persistConfig(store, "Save execution provider", func(c *config.AppConfig) { c.ExecutionProvider = &provider })
			}})
		}
		choiceButtons(theme, choices...)
		uikit.CompactDescription(theme, trd(store, "settings.executionProvider.note"))
	})
}

func modelStatuses(store *uistate.AppStore) (*ui.Signal[map[string]model.ModelStatus], func()) {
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
