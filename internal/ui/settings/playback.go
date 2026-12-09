package settings

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

var eqPresets = []struct {
	key   string
	gains [5]float32
}{
	{"settings.eq.presetFlat", [5]float32{0, 0, 0, 0, 0}},
	{"settings.eq.presetVocalBoost", [5]float32{-1, -1, 2, 4, 1}},
	{"settings.eq.presetBassBoost", [5]float32{6, 3, 0, 0, 1}},
	{"settings.eq.presetTrebleBoost", [5]float32{0, 0, 0, 3, 6}},
	{"settings.eq.presetWarm", [5]float32{3, 2, 0, -1, -2}},
	{"settings.eq.presetBright", [5]float32{-2, -1, 0, 2, 4}},
	{"settings.eq.presetRock", [5]float32{4, 2, -1, 2, 4}},
	{"settings.eq.presetPop", [5]float32{2, 1, 2, 3, 2}},
}

func playbackPage(store *uistate.AppStore, theme uikit.Theme) {
	settingsSection(store, theme, "settings.eq.label", "", func() { equalizerSettings(store, theme) })
	settingsSection(store, theme, "settings.crossfade.label", "", func() { crossfadeSettings(store, theme) })
}

func equalizerSettings(store *uistate.AppStore, theme uikit.Theme) {
	enabled := settingToggle(store, theme, store.EqSettings.Peek().Enabled, "settings.eq.enable", "settings.eq.description", func(value bool) {
		eq := store.EqSettings.Peek()
		eq.Enabled = value
		store.EqSettings.Set(eq)
		persistConfig(store, "Save equalizer", func(c *config.AppConfig) { c.EqEnabled = &value })
		if store.Services != nil && store.Services.Audio != nil {
			store.Run(tr(store, "settings.eq.enable"), func(ctx context.Context) error {
				_, err := store.Services.Audio.SetEqEnabled(ctx, value)
				return err
			})
		}
	})
	body := ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Spacing.MD), style.Opacity(func() float32 {
		if enabled.Get() {
			return 1
		}
		return 0.5
	}))
	body.Children(func() {
		activePreset := func() string {
			gains := [5]float32{}
			for i, band := range store.EqSettings.Get().Bands {
				gains[i] = band.GainDB
			}
			for _, preset := range eqPresets {
				match := true
				for i, gain := range preset.gains {
					if diff := gain - gains[i]; diff >= 0.25 || diff <= -0.25 {
						match = false
						break
					}
				}
				if match {
					return preset.key
				}
			}
			return ""
		}
		header := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center))
		header.Children(func() {
			uikit.CompactFieldLabel(theme, trd(store, "settings.eq.presetLabel")).Style(style.Grow(1))
			ui.Show(func() bool { return activePreset() == "" }, func() {
				ui.Text(trd(store, "settings.eq.presetCustom")).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
			})
		})
		presets := ui.Row().Style(style.Gap(theme.Spacing.XS), style.Wrap(true))
		presets.Label(tr(store, "settings.eq.presetLabel"))
		presets.Children(func() {
			for _, preset := range eqPresets {
				preset := preset
				uikit.CompactPillButton(theme, trd(store, preset.key), func() bool { return activePreset() == preset.key }, func() { applyEqGains(store, preset.gains) })
			}
		})
		bandLabels := []string{"settings.eq.band60", "settings.eq.band230", "settings.eq.band910", "settings.eq.band3600", "settings.eq.band14000"}
		bandNames := []string{"settings.eq.bandNameBass", "settings.eq.bandNameLowMid", "settings.eq.bandNameMid", "settings.eq.bandNameHighMid", "settings.eq.bandNameTreble"}
		for band := range 5 {
			eqBandEditor(store, theme, band, bandNames[band], bandLabels[band])
		}
		scale := ui.Row().Style(style.Width(style.Fill))
		scale.Children(func() {
			ui.Text(trd(store, "settings.eq.minimumGain")).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim), style.Grow(1))
			ui.Text(trd(store, "settings.eq.neutralGain")).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim), style.Grow(1), style.TextAlign(style.Center))
			ui.Text(trd(store, "settings.eq.maximumGain")).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim), style.Grow(1), style.TextAlign(style.End))
		})
		uikit.Button(theme, trd(store, "settings.eq.reset"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { applyEqGains(store, [5]float32{}) }}).Style(style.AlignSelf(style.Start))
	})
}

func eqBandEditor(store *uistate.AppStore, theme uikit.Theme, band int, nameKey, frequencyKey string) {
	gain := ui.NewSignal(float64(store.EqSettings.Peek().Bands[band].GainDB))
	ui.Watch(func() float32 { return store.EqSettings.Get().Bands[band].GainDB }, func(value, _ float32) {
		if float64(value) != gain.Peek() {
			gain.Set(float64(value))
		}
	})
	ui.Watch(gain.Get, func(value, _ float64) {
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
	head := ui.Row().Style(style.Width(style.Fill), style.Align(style.End), style.Gap(theme.Spacing.SM))
	head.Children(func() {
		ui.Text(trd(store, nameKey)).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Grow(1))
		ui.Text(trd(store, frequencyKey)).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
		ui.Text(func() string {
			value := gain.Get()
			sign := ""
			if value > 0 {
				sign = "+"
			}
			return tr(store, "settings.eq.gainValue", map[string]any{"value": fmt.Sprintf("%s%.1f", sign, value)})
		}).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
	})
	uikit.CompactSlider(gain, -12, 12, 0.5, theme).Style(style.Width(style.Fill)).Label(tr(store, nameKey) + " " + tr(store, frequencyKey))
}

func saveEqGains(store *uistate.AppStore, gains [5]float32) {
	persistConfig(store, "Save equalizer", func(c *config.AppConfig) { c.EqGainsDB = &gains })
	if store.Services != nil && store.Services.Audio != nil {
		store.Run(tr(store, "settings.eq.label"), func(ctx context.Context) error {
			_, err := store.Services.Audio.SetEqGains(ctx, gains)
			return err
		})
	}
}

func applyEqGains(store *uistate.AppStore, gains [5]float32) {
	eq := store.EqSettings.Peek()
	for i, gain := range gains {
		eq.Bands[i].GainDB = gain
	}
	store.EqSettings.Set(eq)
	saveEqGains(store, gains)
}

func crossfadeSettings(store *uistate.AppStore, theme uikit.Theme) {
	enabled := settingToggle(store, theme, store.CrossfadeSettings.Peek().Enabled, "settings.crossfade.enable", "settings.crossfade.description", func(value bool) {
		settings := store.CrossfadeSettings.Peek()
		settings.Enabled = value
		store.CrossfadeSettings.Set(settings)
		persistConfig(store, "Save crossfade", func(c *config.AppConfig) { c.CrossfadeEnabled = &value })
		if store.Services != nil && store.Services.Audio != nil {
			store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error { return store.Services.Audio.SetCrossfade(ctx, settings) })
		}
	})
	duration := ui.NewSignal(float64(store.CrossfadeSettings.Peek().DurationMS))
	body := ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Spacing.SM), style.Opacity(func() float32 {
		if enabled.Get() {
			return 1
		}
		return 0.5
	}))
	body.Children(func() {
		head := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center))
		head.Children(func() {
			uikit.CompactFieldLabel(theme, trd(store, "settings.crossfade.duration")).Style(style.Grow(1))
			ui.Text(func() string { return fmt.Sprintf("%.1f s", duration.Get()/1000) }).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
		})
		uikit.CompactSlider(duration, 500, 10000, 100, theme).Style(style.Width(style.Fill)).Label(tr(store, "settings.crossfade.duration"))
	})
	ui.Watch(duration.Get, func(value, _ float64) {
		settings := store.CrossfadeSettings.Peek()
		ms := uint32(value)
		if settings.DurationMS == ms {
			return
		}
		settings.DurationMS = ms
		store.CrossfadeSettings.Set(settings)
		persistConfig(store, "Save crossfade", func(c *config.AppConfig) { c.CrossfadeDurationMS = &ms })
		if store.Services != nil && store.Services.Audio != nil {
			store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error { return store.Services.Audio.SetCrossfade(ctx, settings) })
		}
	})
}
