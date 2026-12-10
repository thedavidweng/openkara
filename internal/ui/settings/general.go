package settings

import (
	"context"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func generalPage(store *appstate.Store, theme uikit.Theme) {
	settingsSection(store, theme, "settings.language.label", "", func() {
		appearanceSettings(store, theme)
		preferenceToggle(store, theme, store.HideBatchSeparate.Peek(), "settings.hideBatchSeparate.hide", "settings.hideBatchSeparate.description", "Save batch separation visibility", store.HideBatchSeparate.Set, func(c *config.AppConfig, v bool) { c.HideBatchSeparate = &v })
		preferenceToggle(store, theme, !store.CoverArtBackdrop.Peek(), "settings.coverArtBackdrop.hide", "settings.coverArtBackdrop.description", "Save cover art backdrop", func(v bool) { store.CoverArtBackdrop.Set(!v) }, func(c *config.AppConfig, v bool) { enabled := !v; c.CoverArtBackdrop = &enabled })
		preferenceToggle(store, theme, store.LyricsBlur.Peek(), "settings.lyricsBlurInactive.enable", "settings.lyricsBlurInactive.description", "Save lyrics blur", store.LyricsBlur.Set, func(c *config.AppConfig, v bool) { c.LyricsBlurInactive = &v })
		outputDeviceSelect(store, theme)
		localeSelect(store, theme)
	})
	settingsSection(store, theme, "settings.about.label", "settings.about.description", func() {
		aboutRows(store, theme)
		uikit.CompactDescription(theme, trd(store, "settings.about.reportHint"))
		copyDebugButton(store, theme)
	})
	dangerZoneSection(store, theme)
}

func preferenceToggle(store *appstate.Store, theme uikit.Theme, initial bool, labelKey, descriptionKey, action string, set func(bool), write func(*config.AppConfig, bool)) {
	settingToggle(store, theme, initial, labelKey, descriptionKey, func(value bool) {
		set(value)
		persistConfig(store, action, func(c *config.AppConfig) { write(c, value) })
	})
}

func appearanceSettings(store *appstate.Store, theme uikit.Theme) {
	uikit.CompactFieldLabel(theme, trd(store, "settings.appearance.label"))
	uikit.CompactDescription(theme, trd(store, "settings.appearance.description"))
	row := ui.Row().Style(style.Gap(theme.Spacing.MD), style.Wrap(true))
	row.Children(func() {
		for _, preference := range []config.ThemePreference{config.ThemeSystem, config.ThemeLight, config.ThemeDark} {
			preference := preference
			key := "settings.appearance." + string(preference)
			uikit.CompactRadioRow(theme, trd(store, key), tr(store, key), func() bool { return store.ThemePreference.Get() == preference }, func() {
				store.ThemePreference.Set(preference)
				switch preference {
				case config.ThemeLight:
					store.DarkMode.Set(false)
				case config.ThemeDark:
					store.DarkMode.Set(true)
				}
				persistConfig(store, "Save theme", func(c *config.AppConfig) { c.ThemePreference = &preference })
			})
		}
	})
}

func outputDeviceSelect(store *appstate.Store, theme uikit.Theme) {
	uikit.CompactFieldLabel(theme, trd(store, "settings.outputDevice.label"))
	output := ui.NewSignal(tr(store, "settings.outputDevice.systemDefault"))
	uikit.Select(theme, output, []string{tr(store, "settings.outputDevice.systemDefault")}).Style(style.Width(style.Fill))
}

func localeSelect(store *appstate.Store, theme uikit.Theme) {
	uikit.CompactFieldLabel(theme, trd(store, "settings.language.label"))
	locales := supportedLocales(store)
	names := make([]string, 0, len(locales))
	byName, byCode := map[string]string{}, map[string]string{}
	for _, locale := range locales {
		names = append(names, locale.name)
		byName[locale.name] = locale.code
		byCode[locale.code] = locale.name
	}
	selected := ui.NewSignal(byCode[store.Locale.Peek()])
	if selected.Peek() == "" && len(names) > 0 {
		selected.Set(names[0])
	}
	uikit.Select(theme, selected, names).Style(style.Width(style.Fill))
	ui.Watch(selected.Get, func(name, _ string) {
		if code, ok := byName[name]; ok && code != store.Locale.Peek() {
			setLocale(store, code)
		}
	})
}

func aboutRows(store *appstate.Store, theme uikit.Theme) {
	configured := func(read func(*config.AppConfig) string) func() string {
		return func() string {
			if value, ok := cfgValue(store, read); ok {
				return value
			}
			return "—"
		}
	}
	rows := []struct {
		label string
		value func() string
	}{
		{tr(store, "settings.about.version"), func() string { return mygo.App.Version() }},
		{tr(store, "settings.about.system"), func() string { return runtime.GOOS + " · " + runtime.GOARCH }},
		{tr(store, "settings.about.model"), configured(func(c *config.AppConfig) string { return string(c.EffectiveModelVariant()) })},
		{tr(store, "settings.about.runtime"), func() string {
			status := store.RuntimeStatus.Get()
			if status.Version == "" {
				return string(status.State)
			}
			return string(status.State) + " · " + status.Version
		}},
		{tr(store, "settings.about.executionProvider"), configured(func(c *config.AppConfig) string { return string(c.EffectiveExecutionProvider()) })},
	}
	for _, row := range rows {
		detailRow(theme, row.label, row.value)
	}
}

func copyDebugButton(store *appstate.Store, theme uikit.Theme) {
	uikit.Button(theme, trd(store, "settings.about.copyDebugInfo"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
		info := []string{mygo.App.Version(), runtime.GOOS + " · " + runtime.GOARCH}
		if provider, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
			info = append(info, string(provider))
		}
		if status := store.RuntimeStatus.Peek(); status.Version != "" {
			info = append(info, status.Version)
		}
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
	}}).Style(style.AlignSelf(style.Start))
}

func dangerZoneSection(store *appstate.Store, theme uikit.Theme) {
	card := uikit.Card(theme).Style(style.Width(style.Fill))
	card.Children(func() {
		ui.Text(trd(store, "settings.dangerZone.label")).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Danger))
		forEachStem := func(ctx context.Context, drumsOnly bool, act func(context.Context, string) error) error {
			if store.Services == nil || store.Services.Separator == nil {
				return nil
			}
			statuses, err := store.Services.Separator.AllStatuses(ctx)
			if err != nil {
				return err
			}
			for songID, status := range statuses {
				if status.State != model.SeparationCompleted || (drumsOnly && status.StemPaths.Drums == nil) {
					continue
				}
				if err := act(ctx, songID); err != nil {
					return err
				}
			}
			return nil
		}
		items := []struct {
			title, description, button, confirmTitle, confirmMessage string
			action                                                   func(context.Context) error
		}{
			{"settings.dangerZone.deleteStems", "settings.dangerZone.deleteStemsDescription", "settings.dangerZone.deleteStemsButton", "settings.confirmDeleteStems.title", "settings.confirmDeleteStems.message", func(ctx context.Context) error {
				return forEachStem(ctx, false, func(ctx context.Context, songID string) error {
					return store.Services.Separator.DeleteStems(ctx, songID)
				})
			}},
			{"settings.dangerZone.downgradeStems", "settings.dangerZone.downgradeStemsDescription", "settings.dangerZone.downgradeStemsButton", "settings.confirmDowngradeStems.title", "settings.confirmDowngradeStems.message", func(ctx context.Context) error {
				return forEachStem(ctx, true, func(ctx context.Context, songID string) error {
					_, err := store.Services.Separator.DowngradeStems(ctx, songID)
					return err
				})
			}},
			{"settings.dangerZone.deleteLyrics", "settings.dangerZone.deleteLyricsDescription", "settings.dangerZone.deleteLyricsButton", "settings.confirmDeleteLyrics.title", "settings.confirmDeleteLyrics.message", func(ctx context.Context) error {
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
			{"settings.dangerZone.deleteRuntime", "settings.dangerZone.deleteRuntimeDescription", "settings.dangerZone.deleteRuntimeButton", "settings.confirmDeleteRuntime.title", "settings.confirmDeleteRuntime.message", func(ctx context.Context) error {
				if err := store.Services.Separator.DeleteRuntime(ctx); err != nil {
					return err
				}
				if status, err := store.Services.Separator.RuntimeStatus(ctx); err == nil {
					status := status
					store.Post(func() { store.RuntimeStatus.Set(status) })
				}
				return nil
			}},
		}
		for _, item := range items {
			item := item
			row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Spacing.MD))
			row.Children(func() {
				text := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2))
				text.Children(func() {
					ui.Text(trd(store, item.title)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
					ui.Text(trd(store, item.description)).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
				})
				uikit.Button(theme, trd(store, item.button), uikit.ButtonOptions{Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, OnClick: func() {
					confirm(store, tr(store, item.confirmTitle), tr(store, item.confirmMessage), tr(store, item.button), true, func() {
						store.Run(tr(store, item.confirmTitle), item.action)
					})
				}})
			})
		}
	})
}

// checkForAppUpdates invokes the updater plugin when main registered it.
func checkForAppUpdates() {
	defer func() { _ = recover() }()
	updater.CheckForUpdates()
}
