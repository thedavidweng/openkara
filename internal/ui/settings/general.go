package settings

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func generalPage(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus]) {
	pageTitle(store, "settings.pages.general")
	section(store, "settings.general.label", func() {
		languageRow(store)
		appearanceRow(store)
		preferenceToggleRows(store)
	})
	section(store, "settings.about.label", func() {
		logFile := ui.NewSignal("—")
		if store.Services != nil && store.Services.Library != nil {
			store.RunValue(tr(store, "settings.about.logFile"), func(ctx context.Context) (any, error) {
				return store.Services.Library.CopyDebugLogs(ctx)
			}, func(value any) {
				if path, ok := value.(string); ok && path != "" {
					logFile.Set(path)
				}
			})
		}
		detailLine(tr(store, "settings.about.version"), appVersionWithBuild(store))
		detailLine(tr(store, "settings.about.system"), runtime.GOOS+" · "+runtime.GOARCH)
		detailLine(tr(store, "settings.about.catalog"), func() string {
			generation, releaseID := catalogIdentity(store)
			if generation == 0 {
				return "—"
			}
			return fmt.Sprintf("%d · %s", generation, releaseID)
		})
		detailLine(tr(store, "settings.about.model"), func() string {
			variant := model.ModelVariantHtdemucs
			if configured, ok := cfgValue(store, func(c *config.AppConfig) model.ModelVariant { return c.EffectiveModelVariant() }); ok {
				variant = configured
			}
			state := store.ModelBootstrap.Get().State
			if state == "" {
				state = model.ModelBootstrapPending
			}
			return string(variant) + " · " + string(state)
		})
		detailLine(tr(store, "settings.about.modelPath"), func() string {
			if path := store.ModelBootstrap.Get().ModelPath; path != "" {
				return path
			}
			return "—"
		})
		detailLine(tr(store, "settings.runtime.runtime"), func() string {
			status := store.RuntimeStatus.Get()
			version := status.Version
			if version == "" {
				version = "—"
			}
			return string(status.State) + " · " + version
		})
		detailLine(tr(store, "settings.about.executionProvider"), func() string {
			if provider, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
				return string(provider)
			}
			return string(model.ExecutionProviderCPU)
		})
		detailLine(tr(store, "settings.about.logFile"), logFile.Get)
		ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
			ui.Text(tr(store, "settings.about.license")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.Width(110))
			ui.Text(trd(store, "settings.about.licenseName")).Style(style.FontSize(11), style.Grow(1))
			ui.Link(trd(store, "settings.about.licensesLink"), "https://github.com/thedavidweng/openkara/blob/main/LICENSE").Style(style.FontSize(11))
		})
		ui.Text(trd(store, "settings.about.reportHint")).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.3), style.Padding(4, 0))
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
			textButton(trd(store, "settings.about.copyDebugInfo"), func() { copyDebugInfo(store, statuses) })
		})
	})
	resetSection(store, theme, statuses)
}

func languageRow(store *appstate.Store) {
	locales := supportedLocales(store)
	names := make([]string, 0, len(locales))
	byName, byCode := map[string]string{}, map[string]string{}
	for _, locale := range locales {
		names = append(names, locale.name)
		byName[locale.name], byCode[locale.code] = locale.code, locale.name
	}
	selected := ui.NewSignal(byCode[store.Locale.Peek()])
	if selected.Peek() == "" && len(names) > 0 {
		selected.Set(names[0])
	}
	settingRow(store, "settings.language.label", "settings.language.description", func() {
		ui.Select(selected, names).Label(tr(store, "settings.language.label")).Style(style.Width(170))
	})
	watchChanges(selected.Get, func(name, _ string) {
		if code := byName[name]; code != "" && code != store.Locale.Peek() {
			setLocale(store, code)
		}
	})
}

func applyThemePreference(store *appstate.Store, preference config.ThemePreference) {
	store.ThemePreference.Set(preference)
	switch preference {
	case config.ThemeLight:
		store.DarkMode.Set(false)
	case config.ThemeDark:
		store.DarkMode.Set(true)
	default:
		store.DarkMode.Set(store.SystemDark())
	}
}

func appearanceRow(store *appstate.Store) {
	preferences := []config.ThemePreference{config.ThemeSystem, config.ThemeLight, config.ThemeDark}
	labels := []string{tr(store, "settings.appearance.system"), tr(store, "settings.appearance.light"), tr(store, "settings.appearance.dark")}
	initial := 0
	for i, preference := range preferences {
		if store.ThemePreference.Peek() == preference {
			initial = i
		}
	}
	index := ui.NewSignal(initial)
	settingRow(store, "settings.appearance.label", "settings.appearance.description", func() {
		ui.Segmented(index, labels...).Label(tr(store, "settings.appearance.label"))
	})
	watchChanges(index.Get, func(i, _ int) {
		if i < 0 || i >= len(preferences) {
			return
		}
		preference := preferences[i]
		applyThemePreference(store, preference)
		persistConfig(store, tr(store, "settings.appearance.label"), func(c *config.AppConfig) { c.ThemePreference = &preference })
	})
}

func preferenceToggleRows(store *appstate.Store) {
	hideBatch := ui.NewSignal(store.HideBatchSeparate.Peek())
	settingRow(store, "settings.hideBatchSeparate.hide", "settings.hideBatchSeparate.description", func() {
		switchControl(store, tr(store, "settings.hideBatchSeparate.hide"), hideBatch)
	})
	watchChanges(hideBatch.Get, func(value, _ bool) {
		store.HideBatchSeparate.Set(value)
		persistConfig(store, tr(store, "settings.hideBatchSeparate.hide"), func(c *config.AppConfig) { c.HideBatchSeparate = &value })
	})

	disableBackdrop := ui.NewSignal(!store.CoverArtBackdrop.Peek())
	settingRow(store, "settings.coverArtBackdrop.hide", "settings.coverArtBackdrop.description", func() {
		switchControl(store, tr(store, "settings.coverArtBackdrop.hide"), disableBackdrop)
	})
	watchChanges(disableBackdrop.Get, func(value, _ bool) {
		enabled := !value
		store.CoverArtBackdrop.Set(enabled)
		persistConfig(store, tr(store, "settings.coverArtBackdrop.hide"), func(c *config.AppConfig) { c.CoverArtBackdrop = &enabled })
	})

	blur := ui.NewSignal(store.LyricsBlur.Peek())
	settingRow(store, "settings.lyricsBlurInactive.enable", "settings.lyricsBlurInactive.description", func() {
		switchControl(store, tr(store, "settings.lyricsBlurInactive.enable"), blur)
	})
	watchChanges(blur.Get, func(value, _ bool) {
		store.LyricsBlur.Set(value)
		persistConfig(store, tr(store, "settings.lyricsBlurInactive.enable"), func(c *config.AppConfig) { c.LyricsBlurInactive = &value })
	})
}

func appVersionWithBuild(store *appstate.Store) string {
	version := mygo.App.Version()
	if version == "" {
		version = "dev"
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				revision := setting.Value
				if len(revision) > 12 {
					revision = revision[:12]
				}
				return version + " (" + tr(store, "settings.about.build") + " " + revision + ")"
			}
		}
	}
	return version
}

func catalogIdentity(store *appstate.Store) (uint64, string) {
	if store.Services != nil && store.Services.Separator != nil {
		return store.Services.Separator.CatalogIdentity()
	}
	catalog, err := separator.EmbeddedCatalog()
	if err != nil || catalog == nil {
		return 0, ""
	}
	return catalog.Generation, catalog.ReleaseID
}

func debugInfoLines(store *appstate.Store, statuses *ui.Signal[map[string]model.ModelStatus]) []string {
	version := appVersionWithBuild(store)
	system := runtime.GOOS + " · " + runtime.GOARCH
	generation, releaseID := catalogIdentity(store)
	variant := model.ModelVariantHtdemucs
	provider := model.ExecutionProviderCPU
	if store.Services != nil && store.Services.Config != nil {
		cfg := store.Services.Config.Config()
		variant = cfg.EffectiveModelVariant()
		provider = cfg.EffectiveExecutionProvider()
	}
	modelStatus := store.ModelBootstrap.Peek()
	if modelStatus.State == "" {
		modelStatus.State = model.ModelBootstrapPending
	}
	installedVersion, pinnedVersion := "—", "—"
	if statuses != nil {
		if status, ok := statuses.Peek()[string(variant)]; ok {
			if status.InstalledVersion != nil && *status.InstalledVersion != "" {
				installedVersion = *status.InstalledVersion
			}
			if status.PinnedVersion != "" {
				pinnedVersion = status.PinnedVersion
			}
		}
	}
	runtimeStatus := store.RuntimeStatus.Peek()
	runtimeVersion, runtimeArtifact, runtimeTriple, runtimePath := runtimeStatus.Version, "—", "—", "—"
	if runtimeVersion == "" {
		runtimeVersion = "—"
	}
	if runtimeStatus.ActiveArtifactID != nil && *runtimeStatus.ActiveArtifactID != "" {
		runtimeArtifact = *runtimeStatus.ActiveArtifactID
	}
	if runtimeStatus.TargetTriple != "" {
		runtimeTriple = runtimeStatus.TargetTriple
	}
	if runtimeStatus.RuntimePath != "" {
		runtimePath = runtimeStatus.RuntimePath
	}
	lines := []string{
		"OpenKara · " + tr(store, "settings.about.label"),
		tr(store, "settings.about.version") + ": " + version,
		tr(store, "settings.about.system") + ": " + system,
		tr(store, "settings.about.catalog") + ": " + fmt.Sprintf("%d · %s", generation, releaseID),
		tr(store, "settings.about.model") + ": " + string(variant) + " · " + string(modelStatus.State) + " · " + installedVersion + " · " + pinnedVersion,
		"Model file: " + modelStatus.ModelPath,
		tr(store, "settings.runtime.runtime") + ": " + string(runtimeStatus.State) + " · " + runtimeVersion + " · " + runtimeArtifact + " · " + runtimeTriple,
		"Runtime path: " + runtimePath,
		tr(store, "settings.about.executionProvider") + ": " + string(provider),
		"UI language: " + store.Locale.Peek(),
	}
	if runtimeStatus.Error != nil && runtimeStatus.Error.Message != "" {
		lines = append(lines, "Error: "+runtimeStatus.Error.Message)
	}
	return lines
}

func copyDebugInfo(store *appstate.Store, statuses *ui.Signal[map[string]model.ModelStatus]) {
	info := debugInfoLines(store, statuses)
	write := func(text string) {
		go mygo.Clipboard.WriteText(text)
		store.Notify(appstate.ToastSuccess, tr(store, "settings.about.copyDebugInfo"), tr(store, "settings.about.copied"))
	}
	base := strings.Join(info, "\n")
	if store.Services == nil || store.Services.Library == nil {
		write(base)
		return
	}
	store.RunValue(tr(store, "settings.about.copyDebugInfo"), func(ctx context.Context) (any, error) {
		logs, err := store.Services.Library.CopyDebugLogs(ctx)
		if err != nil {
			return base, nil
		}
		return base + "\n" + tr(store, "settings.about.logFile") + ": " + logs, nil
	}, func(value any) {
		if text, ok := value.(string); ok {
			write(text)
		}
	})
}

func formatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	for _, suffix := range []string{"KB", "MB", "GB"} {
		value /= unit
		if value < unit || suffix == "GB" {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%d B", bytes)
}

func resetSection(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus]) {
	confirming := ui.NewSignal[*confirmRequest](nil)
	section(store, "settings.dangerZone.label", func() {
		type action struct {
			title, confirm, button string
			run                    func(context.Context) error
		}
		forEachStem := func(ctx context.Context, drumsOnly bool, act func(context.Context, string) error) error {
			if store.Services == nil || store.Services.Separator == nil {
				return nil
			}
			statuses, err := store.Services.Separator.AllStatuses(ctx)
			if err != nil {
				return err
			}
			for songID, status := range statuses {
				if status.State == model.SeparationCompleted && (!drumsOnly || status.StemPaths.Drums != nil) {
					if err := act(ctx, songID); err != nil {
						return err
					}
				}
			}
			return nil
		}
		actions := []action{
			{"settings.dangerZone.deleteStems", "settings.confirmDeleteStems.message", "settings.dangerZone.deleteStemsButton", func(ctx context.Context) error {
				return forEachStem(ctx, false, func(ctx context.Context, id string) error { return store.Services.Separator.DeleteStems(ctx, id) })
			}},
			{"settings.dangerZone.downgradeStems", "settings.confirmDowngradeStems.message", "settings.dangerZone.downgradeStemsButton", func(ctx context.Context) error {
				return forEachStem(ctx, true, func(ctx context.Context, id string) error {
					_, err := store.Services.Separator.DowngradeStems(ctx, id)
					return err
				})
			}},
			{"settings.dangerZone.deleteLyrics", "settings.confirmDeleteLyrics.message", "settings.dangerZone.deleteLyricsButton", func(ctx context.Context) error {
				if store.Services == nil || store.Services.Lyrics == nil {
					return nil
				}
				for _, song := range store.Songs.Peek() {
					if err := store.Services.Lyrics.Delete(ctx, song.Hash); err != nil {
						return err
					}
				}
				return nil
			}},
			{"settings.dangerZone.deleteRuntime", "settings.confirmDeleteRuntime.message", "settings.dangerZone.deleteRuntimeButton", func(ctx context.Context) error {
				if store.Services == nil || store.Services.Separator == nil {
					return nil
				}
				return store.Services.Separator.DeleteRuntime(ctx)
			}},
			{"settings.dangerZone.deleteModelStandard", "settings.dangerZone.confirmDeleteModel", "settings.dangerZone.deleteModelButton", func(ctx context.Context) error {
				if store.Services == nil || store.Services.Separator == nil {
					return nil
				}
				return store.Services.Separator.DeleteModel(ctx, model.ModelVariantHtdemucs)
			}},
			{"settings.dangerZone.deleteModelHQ", "settings.dangerZone.confirmDeleteModel", "settings.dangerZone.deleteModelButton", func(ctx context.Context) error {
				if store.Services == nil || store.Services.Separator == nil {
					return nil
				}
				return store.Services.Separator.DeleteModel(ctx, model.ModelVariantHtdemucsFT)
			}},
		}
		for _, item := range actions {
			item := item
			description := item.title + "Description"
			variant := ""
			if item.title == "settings.dangerZone.deleteModelStandard" {
				variant = string(model.ModelVariantHtdemucs)
				description = "settings.dangerZone.deleteModelDescription"
			} else if item.title == "settings.dangerZone.deleteModelHQ" {
				variant = string(model.ModelVariantHtdemucsFT)
				description = "settings.dangerZone.deleteModelDescription"
			}
			visible := func() bool {
				if item.title == "settings.dangerZone.deleteRuntime" {
					return store.RuntimeStatus.Get().State == model.RuntimeReady
				}
				if variant != "" {
					status := statuses.Get()[variant]
					return status.Downloaded || status.LegacyInstallPresent
				}
				return true
			}
			detail := func() string {
				text := tr(store, description)
				if variant != "" {
					if size := statuses.Get()[variant].FileSizeBytes; size != nil {
						text += " (" + formatBytes(*size) + ")"
					}
				}
				return text
			}
			ui.Show(visible, func() {
				settingRowDetail(store, item.title, detail, func() {
					destructiveButton(trd(store, item.button), func() {
						askConfirm(confirming, tr(store, item.title), tr(store, item.confirm), tr(store, item.button), true, func() {
							store.Run(tr(store, item.title), item.run)
						})
					})
				})
			})
		}

		ui.Text(trd(store, "settings.dangerZone.note")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3), style.Padding(6, 0, 0, 0))
	})
	localConfirmDialog(store, confirming)
}
