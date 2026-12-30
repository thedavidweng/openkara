package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/align"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func generalPage(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus]) {
	pageTitle(store, "settings.pages.general")
	section(store, "settings.general.label", func() {
		languageRow(store)
		appearanceRow(store)
		interfaceSizeRow(store)
		uiStyleRow(store)
		letterShortcutsRow(store)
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
		updateRows(store)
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
			provider := model.ExecutionProviderCPU
			if configured, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
				provider = configured
			}
			return appstate.ExecutionProviderSummary(provider)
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

func updateRows(store *appstate.Store) {
	settingRowDetail(store, "settings.about.version", func() string { return appVersionWithBuild(store) }, func() {
		if store.CheckUpdates != nil {
			textButton(trd(store, "windowChrome.checkForUpdates"), store.CheckUpdates)
		}
	})
	if store.AutomaticUpdates != nil {
		settingRow(store, "settings.about.automaticUpdates", "settings.about.automaticUpdatesDescription", func() {
			switchControl(store, tr(store, "settings.about.automaticUpdates"), store.AutomaticUpdates)
		})
	}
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
		ui.Select(selected, names).Label(tr(store, "settings.language.label")).Style(style.Width(170), uikit.Tactilely(uikit.Raised))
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
		uikit.Segmented(themeOf(store), index, tr(store, "settings.appearance.label"), labels...)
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

func interfaceSizeRow(store *appstate.Store) {
	zooms := map[string]float32{"100%": 1, "125%": 1.25, "150%": 1.5, "175%": 1.75, "200%": 2}
	selected := ui.NewSignal(fmt.Sprintf("%.0f%%", store.InterfaceZoom.Peek()*100))
	settingRow(store, "settings.interfaceSize.label", "settings.interfaceSize.description", func() {
		ui.Select(selected, slices.Sorted(maps.Keys(zooms))).Label(tr(store, "settings.interfaceSize.label")).Style(style.Width(100), uikit.Tactilely(uikit.Raised))
	})
	watchChanges(selected.Get, func(name, _ string) {
		zoom := zooms[name]
		store.InterfaceZoom.Set(zoom)
		persistConfig(store, tr(store, "settings.interfaceSize.label"), func(c *config.AppConfig) { c.InterfaceZoom = &zoom })
	})
}

func letterShortcutsRow(store *appstate.Store) {
	on := ui.NewSignal(store.LetterShortcuts.Peek())
	settingRow(store, "settings.letterShortcuts.label", "settings.letterShortcuts.description", func() {
		switchControl(store, tr(store, "settings.letterShortcuts.label"), on)
	})
	watchChanges(on.Get, func(value, _ bool) {
		store.LetterShortcuts.Set(value)
		persistConfig(store, tr(store, "settings.letterShortcuts.label"), func(c *config.AppConfig) { c.LetterShortcuts = &value })
	})
}

func uiStyleRow(store *appstate.Store) {
	styles := []config.UIStyle{config.UIStyleClassic, config.UIStyleTactile}
	labels := []string{tr(store, "settings.uiStyle.classic"), tr(store, "settings.uiStyle.tactile")}
	index := ui.NewSignal(tactileIndex(uikit.Tactile.Peek()))
	settingRow(store, "settings.uiStyle.label", "settings.uiStyle.description", func() {
		uikit.Segmented(themeOf(store), index, tr(store, "settings.uiStyle.label"), labels...)
	})
	watchChanges(index.Get, func(i, _ int) {
		chosen := styles[i]
		// Tactile already matching means the change came from elsewhere, such
		// as the intro toast, which saves its own choice.
		if uikit.Tactile.Peek() == (chosen == config.UIStyleTactile) {
			return
		}
		uikit.Tactile.Set(chosen == config.UIStyleTactile)
		seen := true
		persistConfig(store, tr(store, "settings.uiStyle.label"), func(c *config.AppConfig) { c.UIStyle, c.TactileIntroSeen = &chosen, &seen })
	})
	watchChanges(uikit.Tactile.Get, func(tactile, _ bool) { index.Set(tactileIndex(tactile)) })
}

func tactileIndex(tactile bool) int {
	if tactile {
		return 1
	}
	return 0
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

func appVersionWithBuild(store *appstate.Store) string { return appstate.AppVersionWithBuild(store) }

func catalogIdentity(store *appstate.Store) (uint64, string) { return appstate.CatalogIdentity(store) }

func debugInfoLines(store *appstate.Store, statuses *ui.Signal[map[string]model.ModelStatus]) []string {
	var values map[string]model.ModelStatus
	if statuses != nil {
		values = statuses.Peek()
	}
	return appstate.DebugInfoLines(store, values)
}

func copyDebugInfo(store *appstate.Store, statuses *ui.Signal[map[string]model.ModelStatus]) {
	var values map[string]model.ModelStatus
	if statuses != nil {
		values = statuses.Peek()
	}
	appstate.CopyDebugInfo(store, values)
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
		const deleteWordTimingModels = "settings.dangerZone.deleteWordTimingModels"
		timingModels := ui.NewSignal(uint64(0))
		if store.Services != nil && store.Services.WordTiming != nil {
			timingModels.Set(store.Services.WordTiming.InstalledSize())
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
			{deleteWordTimingModels, "settings.dangerZone.confirmDeleteWordTimingModels", "settings.dangerZone.deleteRuntimeButton", func(context.Context) error {
				if store.Services == nil || store.Services.WordTiming == nil {
					return nil
				}
				err := store.Services.WordTiming.DeleteModels()
				if errors.Is(err, align.ErrBusy) {
					err = errors.New(tr(store, "settings.dangerZone.wordTimingBusy"))
				}
				store.Dispatch(func() { timingModels.Set(store.Services.WordTiming.InstalledSize()) })
				return err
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
				if item.title == deleteWordTimingModels {
					return timingModels.Get() > 0
				}
				if item.title == "settings.dangerZone.deleteRuntime" {
					return slices.Contains([]model.RuntimeBootstrapState{model.RuntimeReady, model.RuntimeUpdateAvailable, model.RuntimeCandidateReadyRestartRequired, model.RuntimeActivationFailedPreviousRestored, model.RuntimeCorrupt}, store.RuntimeStatus.Get().State)
				}
				if variant != "" {
					status := statuses.Get()[variant]
					return status.Downloaded || status.LegacyInstallPresent
				}
				return true
			}
			detail := func() string {
				text := tr(store, description)
				if item.title == deleteWordTimingModels {
					return text + " (" + formatBytes(timingModels.Get()) + ")"
				}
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
