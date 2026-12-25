package settings

import (
	"context"
	"fmt"
	"runtime"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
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
	section(store, "settings.microphone.label", func() { microphoneSettings(store, theme) })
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
			ui.Select(preset, names).Label(tr(store, "settings.eq.presetLabel")).Disabled(func() bool { return !enabled.Get() }).Style(style.Width(150), uikit.Tactilely(uikit.Raised))
			textButton(trd(store, "settings.eq.reset"), func() { applyEqGains(store, [5]float32{}) }).Disabled(func() bool { return !enabled.Get() })
		})
		watchChanges(preset.Get, func(name, _ string) {
			if gains, ok := byName[name]; ok {
				applyEqGains(store, gains)
			}
		})
		bandNames := []string{"settings.eq.bandNameBass", "settings.eq.bandNameLowMid", "settings.eq.bandNameMid", "settings.eq.bandNameHighMid", "settings.eq.bandNameTreble"}
		bandHz := []string{"settings.eq.band60", "settings.eq.band230", "settings.eq.band910", "settings.eq.band3600", "settings.eq.band14000"}
		for band := range 5 {
			eqBandEditor(store, theme, enabled, band, bandNames[band], bandHz[band])
		}
	})
}

func eqBandEditor(store *appstate.Store, theme uikit.Theme, enabled *ui.Signal[bool], band int, nameKey, frequencyKey string) {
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
		uikit.Slider(theme.Accent, gain, -12, 12, tr(store, nameKey), uikit.SliderOptions{Step: 0.5, Disabled: func() bool { return !enabled.Get() }}, style.Width(style.Fill), style.MinHeight(24))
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
		uikit.Slider(theme.Accent, duration, 500, 10000, tr(store, "settings.crossfade.duration"), uikit.SliderOptions{Step: 100, Disabled: func() bool { return !enabled.Get() }}, style.Width(style.Fill), style.MinHeight(24))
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
		ui.Select(selected, []string{defaultLabel}).Label(tr(store, "settings.outputDevice.label")).Style(style.Width(170), uikit.Tactilely(uikit.Raised))
	})
	watchChanges(selected.Get, func(string, string) {
		store.AudioOutputDevice.Set("")
		persistConfig(store, tr(store, "settings.outputDevice.label"), func(c *config.AppConfig) { c.OutputDeviceID = nil })
	})
}

func microphoneSettings(store *appstate.Store, theme uikit.Theme) {
	ui.Current().After(0, store.RefreshMicrophone)
	enabled := ui.NewSignal(store.Microphone.Peek().Enabled)
	syncingEnabled := false
	ui.Watch(func() bool { return store.Microphone.Get().Enabled }, func(value, _ bool) {
		if value != enabled.Peek() {
			syncingEnabled = true
			enabled.Set(value)
			syncingEnabled = false
		}
	})
	settingRow(store, "settings.microphone.enable", "settings.microphone.description", func() {
		switchControl(store, tr(store, "settings.microphone.enable"), enabled)
	})
	watchChanges(enabled.Get, func(value, _ bool) {
		if !syncingEnabled {
			store.SetMicrophoneEnabled(value)
		}
	})

	ui.Dynamic(func() {
		state := store.Microphone.Get()
		if !state.Supported {
			ui.Text(trd(store, "settings.microphone.unsupported")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.Padding(2, 0, 6, 0))
			return
		}
		if state.Permission == model.MicrophonePermissionDenied {
			ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.Padding(3, 0, 7, 0)).Children(func() {
				ui.Text(trd(store, "settings.microphone.permissionDenied")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(style.Palette.Danger), style.LineHeight(1.25))
				ui.Row().Children(func() {
					textButton(trd(store, "settings.microphone.openSystemSettings"), store.OpenMicrophoneSystemSettings)
				})
			})
			return
		}
		if state.Permission == model.MicrophonePermissionNotDetermined || state.Permission == model.MicrophonePermissionUnknown {
			ui.Text(trd(store, "settings.microphone.permissionHint")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25), style.Padding(2, 0, 6, 0))
		}
		if state.Error != "" {
			key := "settings.microphone.openFailed"
			if state.Error == model.ErrMicrophonePermissionDenied {
				key = "settings.microphone.permissionDenied"
			}
			ui.Text(trd(store, key)).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(style.Palette.Danger), style.Padding(2, 0, 4, 0))
		}
		if !state.Enabled {
			return
		}
		microphoneDeviceControls(store, theme, state)
		microphoneLevelSlider(store, theme, "settings.microphone.volume", float64(state.Gain), 4, store.SetMicrophoneGain)
		microphoneLevelSlider(store, theme, "settings.microphone.reverb", float64(state.Reverb), 1, store.SetMicrophoneReverb)
		ui.Column().Style(style.Width(style.Fill), style.Gap(2), style.Padding(3, 0, 4, 0)).Children(func() {
			ui.Row().Style(style.Width(style.Fill)).Children(func() {
				ui.Text(trd(store, "settings.microphone.inputLevel")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
			})
			ui.ProgressBar(func() float64 { return float64(store.MicrophoneLevel.Get()) }).Label(trd(store, "settings.microphone.inputLevel")).Style(style.Width(style.Fill))
		})
		popFilter := ui.NewSignal(state.PopFilter)
		settingRow(store, "settings.microphone.popFilter", "settings.microphone.popFilterHint", func() {
			switchControl(store, tr(store, "settings.microphone.popFilter"), popFilter)
		})
		watchChanges(popFilter.Get, func(enabled, _ bool) { store.SetMicrophonePopFilter(enabled) })
		if runtime.GOOS == "windows" {
			exclusive := ui.NewSignal(state.Exclusive)
			settingRow(store, "settings.microphone.exclusive", "settings.microphone.exclusiveHint", func() {
				switchControl(store, tr(store, "settings.microphone.exclusive"), exclusive)
			})
			watchChanges(exclusive.Get, func(enabled, _ bool) { store.SetMicrophoneExclusive(enabled) })
			if state.Exclusive && state.ExclusiveFallback {
				ui.Text(trd(store, "settings.microphone.exclusiveFallback")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25), style.Padding(2, 0, 6, 0))
			}
		}
	})
}

func microphoneDeviceControls(store *appstate.Store, theme uikit.Theme, state model.MicrophoneState) {
	defaultLabel := tr(store, "settings.microphone.systemDefault")
	labels := []string{defaultLabel}
	ids := map[string]string{defaultLabel: ""}
	selectedLabel := defaultLabel
	for _, device := range state.Devices {
		label := device.Name
		if device.Default {
			label = fmt.Sprintf("%s (%s)", device.Name, defaultLabel)
		}
		labels = append(labels, label)
		ids[label] = device.ID
		if device.ID == state.DeviceID {
			selectedLabel = label
		}
	}
	selected := ui.NewSignal(selectedLabel)
	syncing := false
	settingRow(store, "settings.microphone.device", "settings.microphone.deviceHint", func() {
		ui.Select(selected, labels).Label(tr(store, "settings.microphone.device")).Style(style.Width(190), uikit.Tactilely(uikit.Raised))
	})
	ui.Watch(func() string { return store.Microphone.Get().DeviceID }, func(id, _ string) {
		for label, candidate := range ids {
			if candidate == id && selected.Peek() != label {
				syncing = true
				selected.Set(label)
				syncing = false
			}
		}
	})
	watchChanges(selected.Get, func(label, _ string) {
		if !syncing {
			store.SetMicrophoneDevice(ids[label])
		}
	})
}

func microphoneLevelSlider(store *appstate.Store, theme uikit.Theme, labelKey string, initial, maximum float64, commit func(float32)) {
	value := ui.NewSignal(initial)
	syncing := false
	var watchStore func(float32, float32)
	watchStore = func(next, _ float32) {
		if float64(next) != value.Peek() {
			syncing = true
			value.Set(float64(next))
			syncing = false
		}
	}
	if labelKey == "settings.microphone.volume" {
		ui.Watch(func() float32 { return store.Microphone.Get().Gain }, watchStore)
	} else {
		ui.Watch(func() float32 { return store.Microphone.Get().Reverb }, watchStore)
	}
	watchChanges(value.Get, func(next, _ float64) {
		if !syncing {
			commit(float32(next))
		}
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(2), style.Padding(2, 0)).Children(func() {
		ui.Row().Style(style.Width(style.Fill)).Children(func() {
			ui.Text(trd(store, labelKey)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
			ui.Text(func() string { return fmt.Sprintf("%.0f%%", value.Get()*100) }).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim), style.Width(46), style.TextAlign(style.End))
		})
		uikit.Slider(theme.Accent, value, 0, maximum, tr(store, labelKey), uikit.SliderOptions{}, style.Width(style.Fill), style.MinHeight(24))
	})
}
