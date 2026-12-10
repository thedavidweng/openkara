package settings

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var eqPresets = []struct {
	key   string
	gains [5]float32
}{
	{"settings.eq.presetFlat", [5]float32{}},
	{"settings.eq.presetVocalBoost", [5]float32{-1, -1, 2, 4, 1}},
	{"settings.eq.presetBassBoost", [5]float32{6, 3, 0, 0, 1}},
	{"settings.eq.presetTrebleBoost", [5]float32{0, 0, 0, 3, 6}},
	{"settings.eq.presetWarm", [5]float32{3, 2, 0, -1, -2}},
	{"settings.eq.presetBright", [5]float32{-2, -1, 0, 2, 4}},
	{"settings.eq.presetRock", [5]float32{4, 2, -1, 2, 4}},
	{"settings.eq.presetPop", [5]float32{2, 1, 2, 3, 2}},
}

func playbackPage(store *appstate.Store, theme uikit.Theme) {
	pageTitle(store, "settings.pages.playback")
	section(store, "settings.eq.label", func() { equalizerSettings(store, theme) })
	section(store, "settings.crossfade.label", func() { crossfadeSettings(store, theme) })
	section(store, "settings.outputDevice.label", func() { outputDeviceRow(store) })
}

func equalizerSettings(store *appstate.Store, theme uikit.Theme) {
	enabled := ui.NewSignal(store.EqSettings.Peek().Enabled)
	settingRow(store, "settings.eq.enable", "settings.eq.description", func() {
		switchControl(store, tr(store, "settings.eq.enable"), enabled)
	})
	watchChanges(enabled.Get, func(value, _ bool) {
		eq := store.EqSettings.Peek()
		eq.Enabled = value
		store.EqSettings.Set(eq)
		persistConfig(store, tr(store, "settings.eq.enable"), func(c *config.AppConfig) { c.EqEnabled = &value })
		if store.Services != nil && store.Services.Audio != nil {
			store.Run(tr(store, "settings.eq.enable"), func(ctx context.Context) error {
				_, err := store.Services.Audio.SetEqEnabled(ctx, value)
				return err
			})
		}
	})

	body := ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.Padding(4, 0, 0, 0), style.Opacity(func() float32 {
		if enabled.Get() {
			return 1
		}
		return 0.45
	}))
	body.Children(func() {
		preset := ui.NewSignal(tr(store, "settings.eq.presetFlat"))
		names := make([]string, len(eqPresets))
		byName := map[string][5]float32{}
		for i, item := range eqPresets {
			names[i] = tr(store, item.key)
			byName[names[i]] = item.gains
		}
		settingRow(store, "settings.eq.presetLabel", "", func() {
			ui.Select(preset, names).Label(tr(store, "settings.eq.presetLabel")).Style(style.Width(150))
			textButton(trd(store, "settings.eq.reset"), func() { applyEqGains(store, [5]float32{}) })
		})
		watchChanges(preset.Get, func(name, _ string) {
			if gains, ok := byName[name]; ok {
				applyEqGains(store, gains)
			}
		})
		bandNames := []string{"settings.eq.bandNameBass", "settings.eq.bandNameLowMid", "settings.eq.bandNameMid", "settings.eq.bandNameHighMid", "settings.eq.bandNameTreble"}
		bandHz := []string{"settings.eq.band60", "settings.eq.band230", "settings.eq.band910", "settings.eq.band3600", "settings.eq.band14000"}
		for band := range 5 {
			eqBandEditor(store, theme, band, bandNames[band], bandHz[band])
		}
	})
}

func eqBandEditor(store *appstate.Store, theme uikit.Theme, band int, nameKey, frequencyKey string) {
	gain := ui.NewSignal(float64(store.EqSettings.Peek().Bands[band].GainDB))
	ui.Watch(func() float32 { return store.EqSettings.Get().Bands[band].GainDB }, func(value, _ float32) {
		if float64(value) != gain.Peek() {
			gain.Set(float64(value))
		}
	})
	watchChanges(gain.Get, func(value, _ float64) {
		eq := store.EqSettings.Peek()
		if eq.Bands[band].GainDB == float32(value) {
			return
		}
		eq.Bands[band].GainDB = float32(value)
		store.EqSettings.Set(eq)
		gains := [5]float32{}
		for i, item := range eq.Bands {
			gains[i] = item.GainDB
		}
		saveEqGains(store, gains)
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.End), style.Gap(8)).Children(func() {
			ui.Text(trd(store, nameKey)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
			ui.Text(trd(store, frequencyKey)).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
			ui.Text(func() string {
				value := gain.Get()
				sign := ""
				if value > 0 {
					sign = "+"
				}
				return fmt.Sprintf("%s%.1f dB", sign, value)
			}).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim), style.Width(58), style.TextAlign(style.End))
		})
		ui.Slider(gain, -12, 12).Label(tr(store, nameKey)).Style(style.Width(style.Fill), style.MinHeight(24))
	})
}

func saveEqGains(store *appstate.Store, gains [5]float32) {
	persistConfig(store, tr(store, "settings.eq.label"), func(c *config.AppConfig) { c.EqGainsDB = &gains })
	if store.Services != nil && store.Services.Audio != nil {
		store.Run(tr(store, "settings.eq.label"), func(ctx context.Context) error {
			_, err := store.Services.Audio.SetEqGains(ctx, gains)
			return err
		})
	}
}

func applyEqGains(store *appstate.Store, gains [5]float32) {
	eq := store.EqSettings.Peek()
	for i, value := range gains {
		eq.Bands[i].GainDB = value
	}
	store.EqSettings.Set(eq)
	saveEqGains(store, gains)
}

func crossfadeSettings(store *appstate.Store, theme uikit.Theme) {
	enabled := ui.NewSignal(store.CrossfadeSettings.Peek().Enabled)
	duration := ui.NewSignal(float64(store.CrossfadeSettings.Peek().DurationMS))
	settingRow(store, "settings.crossfade.enable", "settings.crossfade.description", func() {
		switchControl(store, tr(store, "settings.crossfade.enable"), enabled)
	})
	watchChanges(enabled.Get, func(value, _ bool) { saveCrossfade(store, value, uint32(duration.Peek())) })
	ui.Column().Style(style.Width(style.Fill), style.Gap(2), style.Padding(4, 0, 0, 0), style.Opacity(func() float32 {
		if enabled.Get() {
			return 1
		}
		return 0.45
	})).Children(func() {
		ui.Row().Style(style.Width(style.Fill)).Children(func() {
			ui.Text(trd(store, "settings.crossfade.duration")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
			ui.Text(func() string { return fmt.Sprintf("%.1f s", duration.Get()/1000) }).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
		})
		ui.Slider(duration, 500, 10000).Label(tr(store, "settings.crossfade.duration")).Style(style.Width(style.Fill), style.MinHeight(24))
	})
	watchChanges(duration.Get, func(value, _ float64) { saveCrossfade(store, enabled.Peek(), uint32(value)) })
}

func saveCrossfade(store *appstate.Store, enabled bool, durationMS uint32) {
	settings := store.CrossfadeSettings.Peek()
	if settings.Enabled == enabled && settings.DurationMS == durationMS {
		return
	}
	settings.Enabled, settings.DurationMS = enabled, durationMS
	store.CrossfadeSettings.Set(settings)
	persistConfig(store, tr(store, "settings.crossfade.label"), func(c *config.AppConfig) {
		c.CrossfadeEnabled = &enabled
		c.CrossfadeDurationMS = &durationMS
	})
	if store.Services != nil && store.Services.Audio != nil {
		store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error { return store.Services.Audio.SetCrossfade(ctx, settings) })
	}
}

func outputDeviceRow(store *appstate.Store) {
	defaultLabel := tr(store, "settings.outputDevice.systemDefault")
	selected := ui.NewSignal(defaultLabel)
	settingRow(store, "settings.outputDevice.output", "settings.outputDevice.description", func() {
		ui.Select(selected, []string{defaultLabel}).Label(tr(store, "settings.outputDevice.label")).Style(style.Width(170))
	})
	watchChanges(selected.Get, func(string, string) {
		store.AudioOutputDevice.Set("")
		persistConfig(store, tr(store, "settings.outputDevice.label"), func(c *config.AppConfig) { c.OutputDeviceID = nil })
	})
}
