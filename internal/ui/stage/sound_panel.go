package stage

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// SoundControls contains queue, sound panel and master-volume controls.
func SoundControls(store *appstate.Store, soundOpen *ui.Signal[bool], width func() float32) ui.Element {
	theme := themeFor(store)
	root := ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(4)).Label(tr(store, "a11y.soundControls"))
	root.Children(func() {
		ui.DynamicOn(store.LetterShortcuts.Get, func(bool) { queuePlaybackButton(store, theme) })
		ui.Show(func() bool { return store.Microphone.Get().Enabled }, func() { microphoneButton(store, theme) })
		soundPanelTrigger(store, theme, soundOpen, width)
		volumeControls(store, theme, func() bool { return width() >= 760+microphoneButtonRoom(store) })
	})
	return root
}

// volumeControls are the mute button and, while slider reports true, the
// volume slider.
func volumeControls(store *appstate.Store, theme uikit.Theme, slider func() bool) {
	volume := ui.NewSignal(float64(store.Playback.Peek().Volume))
	bindSliderToValue(volume, func() float32 { return store.Playback.Get().Volume }, func(v float32) { setMasterVolume(store, v) })
	controls := ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(4))
	controls.OnScroll(func(ev ui.ScrollEvent) bool {
		volume.Set(clamp01(volume.Peek() + volumeScroll(ev)))
		return true
	})
	controls.Children(func() {
		ui.DynamicOn(store.LetterShortcuts.Get, func(bool) {
			masterMuteButton(store, theme, store.ToggleMute)
		})
		ui.Show(slider, func() {
			audioLevelSlider(theme, theme.Accent, volume, tr(store, "player.volume"), playbackSliderWidth)
		})
	})
}

// volumeScroll is how much a scroll over the volume control raises it. A
// wheel notch counts once, however many lines the system scrolls for it.
func volumeScroll(ev ui.ScrollEvent) float64 {
	switch {
	case ev.Precise:
		return -float64(ev.DY) / 400
	case ev.DY < 0:
		return 0.05
	case ev.DY > 0:
		return -0.05
	}
	return 0
}

// microphoneButtonRoom is how much wider the bar must be to fit the
// microphone button, with the gap beside it, while it shows.
func microphoneButtonRoom(store *appstate.Store) float32 {
	return pick(store.Microphone.Get().Enabled, playbackActionWidth+4, 0)
}

// microphoneButton shows while a microphone is on, the host's or a phone's,
// and opens its levels.
func microphoneButton(store *appstate.Store, theme uikit.Theme) {
	label, open := tr(store, "settings.microphone.label"), ui.NewSignal(false)
	button := uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Icon: uikit.IconMic, AriaLabel: label, Tooltip: label, OnClick: func() { open.Set(!open.Peek()) }})
	button.Style(style.Width(playbackActionWidth), style.Height(playbackActionWidth), style.Padding(0), style.Radius(14), style.Checked(style.Background(theme.SelectedBg), style.TextColor(theme.Text)), uikit.Tactilely(style.Checked(uikit.Selected))).Checked(open.Get)
	ui.PopoverBase(button, open, func(panel ui.Element) {
		panel.Style(stepperPanel(theme), style.Width(300)).Label(label)
		microphoneLevelRow(theme, tr(store, "settings.microphone.volume"), audio.MaxMicGain, func() float32 { return store.Microphone.Get().Gain }, store.SetMicrophoneGain)
		microphoneLevelRow(theme, tr(store, "settings.microphone.reverb"), 1, func() float32 { return store.Microphone.Get().Reverb }, store.SetMicrophoneReverb)
		ui.Row().Style(panelRow()).Children(func() {
			panelRowName(theme, tr(store, "settings.microphone.inputLevel"))
			ui.ProgressBar(func() float64 { return float64(store.MicrophoneLevel.Get()) }).Label(tr(store, "settings.microphone.inputLevel")).Style(style.Grow(1))
			ui.Box().Style(style.Width(36), style.NoShrink(true))
		})
		phones := func() []model.MicrophonePhone { return store.Microphone.Get().Phones }
		ui.Show(func() bool { return len(phones()) > 0 }, func() { panelDivider(theme) })
		ui.For(phones, func(phone model.MicrophonePhone) string { return fmt.Sprintf("%d %s", phone.Slot, phone.Name) }, func(phone model.MicrophonePhone) {
			name := phone.Name
			if name == "" {
				name = tr(store, "settings.microphone.phoneName", map[string]any{"number": phone.Slot + 1})
			}
			microphoneLevelRow(theme, name, audio.MaxPhoneLevel, func() float32 {
				for _, current := range phones() {
					if current.Slot == phone.Slot {
						return current.Level
					}
				}
				return phone.Level
			}, func(level float32) { store.SetPhoneMicrophoneLevel(phone.Slot, level) })
		})
	})
}

func panelRow() style.Attr {
	return style.Of(style.Width(style.Fill), style.Height(32), style.Align(style.Center), style.Gap(8), style.Padding(0, 8))
}

func panelRowName(theme uikit.Theme, name string) {
	ui.Text(name).Style(style.Width(96), style.NoShrink(true), style.FontSize(12), style.TextColor(theme.TextDim), style.SingleLine(true), style.Ellipsis("…")).Tooltip(name)
}

func microphoneLevelRow(theme uikit.Theme, label string, maximum float32, read func() float32, write func(float32)) {
	// The slider runs over 0 to 1; read and write are over 0 to maximum.
	value := ui.NewSignal(float64(ui.Untrack(read) / maximum))
	bindSliderToValue(value, func() float32 { return read() / maximum }, func(v float32) { write(v * maximum) })
	percent := func() string { return fmt.Sprintf("%d%%", int(math.Round(value.Get()*float64(maximum)*100))) }
	ui.Row().Style(panelRow()).Children(func() {
		panelRowName(theme, label)
		uikit.Slider(theme.Accent, value, 0, 1, label, uikit.SliderOptions{Value: percent, Tooltip: func() string { return label + " " + percent() }}, style.Grow(1), style.Height(20), style.TextColor(theme.Accent))
		ui.Text(percent).Style(style.Width(36), style.NoShrink(true), style.TextAlign(style.End), style.FontSize(11), style.FontFeatures("tnum"), style.TextColor(theme.TextDim))
	})
}

func masterMuteButton(store *appstate.Store, theme uikit.Theme, toggleMute func()) {
	muted := func() bool { return store.Playback.Get().Volume <= 0.001 }
	label := func() string { return pick(muted(), tr(store, "player.unmute"), tr(store, "player.mute")) }
	fg := func() style.Color { return pick(muted(), theme.TextDimmer, theme.ControlPrimary) }
	button := stageIconButton(label, playbackActionWidth, playbackActionWidth, 14, style.MinWidth(playbackActionWidth), style.TextColor(fg), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)))
	letterShortcut(store, button, label, ui.KeyM)
	button.OnClick(toggleMute).Children(func() {
		ui.Show(muted, func() { uikit.Icon(uikit.IconMute, 18).Style(style.TextColor(fg)) }, func() { uikit.Icon(uikit.IconVolume, 18).Style(style.TextColor(fg)) })
	})
}

func soundPanelTrigger(store *appstate.Store, theme uikit.Theme, open *ui.Signal[bool], width func() float32) {
	button := uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Icon: uikit.IconSliders, AriaLabel: tr(store, "player.soundPanel"), Tooltip: tr(store, "player.soundPanel"), Disabled: func() bool { return !soundAdjustable(store) }, OnClick: func() { open.Set(!open.Peek()) }})
	button.Style(style.MinWidth(playbackActionWidth), style.Height(playbackActionWidth), style.Radius(14), style.Checked(style.Background(theme.SelectedBg), style.TextColor(theme.Text)), uikit.Tactilely(style.Checked(uikit.Selected))).Checked(open.Get)
	summary := ui.NewMemo(func() string {
		if width() < playbackKeySummaryMinBarWidth {
			return ""
		}
		parts := []string(nil)
		if pitch := store.PitchSemitones.Get(); pitch != 0 {
			parts = append(parts, keyValue(store.Playback.Get().Key, pitch))
		}
		if tempo := store.TempoRatio.Get(); math.Abs(float64(tempo-1)) > 0.004 {
			parts = append(parts, fmt.Sprintf("%.2f×", tempo))
		}
		return strings.Join(parts, " · ")
	})
	// An empty summary must not be laid out: the button's gap after the
	// icon would push the icon off the centre of its highlight.
	button.Children(func() {
		ui.Show(func() bool { return summary.Get() != "" }, func() {
			ui.Text(summary).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.SingleLine(true), style.MinWidth(0))
		})
	})
}

func soundAdjustable(store *appstate.Store) bool {
	songID := snapshotSongID(store.Playback.Get())
	return songID != "" && !isYouTubeSongID(songID)
}

func accompanimentValue(levels model.StemLevels, mode model.StemMode) float32 {
	return pick(mode == model.StemModeTwo, levels.Accompaniment, float32(math.Max(float64(levels.Drums), math.Max(float64(levels.Bass), float64(levels.Other)))))
}

func setAccompanimentValue(levels *model.StemLevels, mode model.StemMode, value float32) {
	if mode == model.StemModeTwo {
		levels.Accompaniment = value
		return
	}
	base := accompanimentValue(*levels, mode)
	if base <= 0.001 {
		levels.Drums, levels.Bass, levels.Other = value, value, value
		return
	}
	factor := value / base
	levels.Drums = float32(clamp01(float64(levels.Drums * factor)))
	levels.Bass = float32(clamp01(float64(levels.Bass * factor)))
	levels.Other = float32(clamp01(float64(levels.Other * factor)))
}

func currentStemMode(store *appstate.Store) model.StemMode {
	return valueOr(store.Playback.Peek().StemMode, model.StemModeTwo)
}

func audioLevelSlider(theme uikit.Theme, fill style.Color, value *ui.Signal[float64], label string, width float32) {
	percent := func() string { return fmt.Sprintf("%d%%", int(math.Round(value.Get()*100))) }
	uikit.Slider(fill, value, 0, 1, label, uikit.SliderOptions{Value: percent, Tooltip: func() string { return label + " " + percent() }},
		style.Width(width), style.Height(20), style.NoShrink(true), style.TextColor(theme.Accent))
}

func bindSliderToValue(signal *ui.Signal[float64], read func() float32, apply func(float32)) {
	ui.Watch(func() float32 { return read() }, func(v, _ float32) {
		if math.Abs(float64(v)-signal.Peek()) > 0.004 {
			signal.Set(float64(v))
		}
	})
	ui.Watch(func() float64 { return signal.Get() }, func(v, _ float64) {
		// The ends apply exactly: a level just above 0 does not read as muted.
		if math.Abs(v-float64(read())) > 0.004 || (v == 0 || v == 1) && float32(v) != read() {
			apply(float32(clamp01(v)))
		}
	})
}

// stemChannel is one row of the stem mixer: how it reads and writes its
// level, and how unmuting puts back what muting took away.
type stemChannel struct {
	labelKey   string
	icon       *ui.SVG
	modeScoped bool
	read       func(model.StemLevels) float32
	write      func(*model.StemLevels, float32)
	restore    func(dst *model.StemLevels, src model.StemLevels)
}

func (ch stemChannel) muteKey(store *appstate.Store) string {
	if ch.modeScoped {
		return ch.labelKey + ":" + string(currentStemMode(store))
	}
	return ch.labelKey
}

func singleStem(labelKey string, icon *ui.SVG, field func(*model.StemLevels) *float32) stemChannel {
	read := func(l model.StemLevels) float32 { return *field(&l) }
	return stemChannel{labelKey: labelKey, icon: icon, read: read,
		write:   func(l *model.StemLevels, v float32) { *field(l) = v },
		restore: func(dst *model.StemLevels, src model.StemLevels) { *field(dst) = read(src) }}
}

func clearSupersededMuteSnapshots(store *appstate.Store, ch stemChannel, unmutedStems map[string]model.StemLevels, before, after model.StemLevels) {
	delete(unmutedStems, ch.muteKey(store))
	if currentStemMode(store) != model.StemModeFour {
		return
	}
	if ch.labelKey == "stems.accompaniment" {
		if before.Drums != after.Drums {
			delete(unmutedStems, "stems.drums")
		}
		if before.Bass != after.Bass {
			delete(unmutedStems, "stems.bass")
		}
		if before.Other != after.Other {
			delete(unmutedStems, "stems.other")
		}
		return
	}
	if ch.labelKey == "stems.drums" || ch.labelKey == "stems.bass" || ch.labelKey == "stems.other" {
		delete(unmutedStems, "stems.accompaniment:"+string(model.StemModeFour))
	}
}

func accompanimentStem(store *appstate.Store) stemChannel {
	return stemChannel{labelKey: "stems.accompaniment", icon: lucideMusic, modeScoped: true,
		read:  func(l model.StemLevels) float32 { return accompanimentValue(l, currentStemMode(store)) },
		write: func(l *model.StemLevels, v float32) { setAccompanimentValue(l, currentStemMode(store), v) },
		restore: func(dst *model.StemLevels, src model.StemLevels) {
			if currentStemMode(store) == model.StemModeTwo {
				dst.Accompaniment = src.Accompaniment
			} else {
				dst.Drums, dst.Bass, dst.Other = src.Drums, src.Bass, src.Other
			}
		}}
}

// stemTint is the color a stem's level fills with in the tactile look, so
// each row of the mixer reads as its own instrument.
func stemTint(theme uikit.Theme, labelKey string) style.Color {
	switch labelKey {
	case "stems.vocals":
		return theme.Stem.Vocals
	case "stems.drums":
		return theme.Stem.Drums
	case "stems.bass":
		return theme.Stem.Bass
	}
	return theme.Stem.Instruments
}

// stemChannelRow is the mixer row of a separated stem. The engine has no mute
// for these, so muting writes 0 and unmutedStems keeps what to put back.
func stemChannelRow(store *appstate.Store, theme uikit.Theme, ch stemChannel, unmutedStems map[string]model.StemLevels) {
	label := tr(store, ch.labelKey)
	mixerRow(store, theme, label, label, ch.icon, stemTint(theme, ch.labelKey), func() float32 { return ch.read(store.StemLevels.Get()) }, func() {
		levels := store.StemLevels.Peek()
		key := ch.muteKey(store)
		if ch.read(levels) > 0.001 {
			unmutedStems[key] = levels
			ch.write(&levels, 0)
		} else {
			ch.restore(&levels, unmutedStems[key])
			delete(unmutedStems, key)
			if ch.read(levels) <= 0.001 {
				ch.write(&levels, 1)
			}
		}
		setStemLevels(store, levels)
	}, func(v float32) {
		levels := store.StemLevels.Peek()
		before := levels
		ch.write(&levels, v)
		clearSupersededMuteSnapshots(store, ch, unmutedStems, before, levels)
		setStemLevels(store, levels)
	})
}

// mixerRow lays a channel out as the Rust mixer did: a mute button, the name,
// the slider and the level, in fixed columns so rows line up. name is the text
// that fits the row; label says the whole thing.
func mixerRow(store *appstate.Store, theme uikit.Theme, name, label string, icon *ui.SVG, tint style.Color, read func() float32, toggleMute func(), write func(float32)) {
	audible := func() bool { return read() > 0.001 }
	ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Align(style.Center), style.Gap(8), style.Padding(0, 8, 0, 2)).Children(func() {
		muteLabel := func() string {
			return tr(store, pick(audible(), "stems.mute", "stems.unmute"), map[string]any{"stem": label})
		}
		fg := func() style.Color { return pick(audible(), theme.Text, theme.TextDimmer) }
		ui.Button("").Label(muteLabel).Tooltip(muteLabel).OnClick(toggleMute).Style(style.Width(28), style.Height(28), style.Padding(0), style.Radius(7), style.Justify(style.Center), style.Align(style.Center), style.NoShrink(true),
			style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(fg), style.Cursor(style.CursorPointer), style.Hover(style.Background(theme.GhostHover))).Children(func() {
			uikit.SvgIcon(icon, 16)
		})
		ui.Text(name).Style(style.Width(96), style.NoShrink(true), style.FontSize(12), style.TextColor(theme.TextDim), style.SingleLine(true), style.Ellipsis("…")).Tooltip(label)
		// Untracked: a level change must not rebuild the row under a drag.
		value := ui.NewSignal(float64(ui.Untrack(read)))
		bindSliderToValue(value, read, write)
		audioLevelSlider(theme, tint, value, label, 112)
		ui.Text(func() string { return fmt.Sprintf("%d%%", int(math.Round(value.Get()*100))) }).Style(
			style.Width(36), style.NoShrink(true), style.TextAlign(style.End), style.FontSize(11), style.FontFeatures("tnum"), style.TextColor(theme.TextDim))
	})
}

func previewStemLabel(store *appstate.Store, stem model.PreviewStemChannel) string {
	switch {
	case stem.Role == model.PreviewStemRoleAccompaniment:
		return tr(store, "stems.accompaniment")
	case stem.Role == model.PreviewStemRoleBackingVocal:
		return tr(store, "stems.backingVocal")
	case stem.Label != nil:
		return tr(store, "stems.namedLeadVocal", map[string]any{"name": *stem.Label})
	}
	return tr(store, "stems.leadVocal")
}

func previewStemLevel(snapshot model.PlaybackSnapshot, id string) float32 {
	for _, stem := range snapshot.PreviewStems {
		if stem.ID == id && !stem.Muted {
			return stem.Volume
		}
	}
	return 0
}

func previewStemRow(store *appstate.Store, theme uikit.Theme, stem model.PreviewStemChannel) {
	icon, tint := lucideMicVocal, theme.Stem.Vocals
	if stem.Role == model.PreviewStemRoleAccompaniment {
		icon, tint = lucideMusic, theme.Stem.Instruments
	}
	set := func(volume *float32, muted bool) {
		updatePlayback(store, "Set preview stem level", func(ctx context.Context) (model.PlaybackSnapshot, error) {
			return store.Services.Audio.SetPreviewStemState(ctx, stem.ID, volume, &muted)
		})
	}
	label := previewStemLabel(store, stem)
	name := label
	if stem.Role == model.PreviewStemRoleLeadVocal && stem.Label != nil {
		// Duet singers must be told apart where the full label would be cut.
		name = *stem.Label
	}
	mixerRow(store, theme, name, label, icon, tint, func() float32 { return previewStemLevel(store.Playback.Get(), stem.ID) }, func() {
		if previewStemLevel(store.Playback.Peek(), stem.ID) > 0.001 {
			set(nil, true)
			return
		}
		var volume *float32
		for _, current := range store.Playback.Peek().PreviewStems {
			if current.ID == stem.ID && current.Volume <= 0.001 {
				full := float32(1)
				volume = &full
			}
		}
		set(volume, false)
	}, func(v float32) { set(&v, false) })
}

// soundPanel is everything that changes how the current song sounds: the
// level of each part, then key and tempo.
func soundPanel(store *appstate.Store, theme uikit.Theme, unmutedStems map[string]model.StemLevels) {
	panel := ui.Column().Style(style.Position(style.Absolute), style.Right(130), style.Bottom(72), stepperPanel(theme), style.Width(320)).Label(tr(store, "a11y.soundPanel"))
	// Level changes must not rebuild the rows: that would end a slider drag.
	previewStems := ui.NewMemo(func() string {
		key := snapshotSongID(store.Playback.Get())
		for _, stem := range store.Playback.Get().PreviewStems {
			key += "\x00" + stem.ID
		}
		return key
	})
	panel.Children(func() {
		ui.Dynamic(func() {
			previewStems.Get()
			for _, stem := range store.Playback.Peek().PreviewStems {
				previewStemRow(store, theme, stem)
			}
		})
		ui.Show(func() bool { return store.Playback.Get().HasStems }, func() { separatedStemRows(store, theme, unmutedStems) })
		ui.Show(func() bool { return needsSeparation(store) }, func() {
			ui.Text(tr(store, "stems.separateToAdjust")).Style(style.Padding(6, 8), style.FontSize(12), style.TextColor(theme.TextDim), style.Wrap(true))
		})
		ui.Show(func() bool { return stemAvailable(store) || needsSeparation(store) }, func() { panelDivider(theme) })
		keyTempoRows(store, theme)
	})
}

func stemAvailable(store *appstate.Store) bool {
	snapshot := store.Playback.Get()
	return snapshot.HasStems || len(snapshot.PreviewStems) > 0
}

// needsSeparation reports a library song whose vocals could be adjusted once
// it is separated.
func needsSeparation(store *appstate.Store) bool {
	song := store.CurrentSong.Get()
	_, _, streamed := model.ParseStreamingQueueID(snapshotSongID(store.Playback.Get()))
	return !streamed && !stemAvailable(store) && song != nil && song.IsSeparable()
}

func panelDivider(theme uikit.Theme) {
	ui.Box().Style(style.Height(1), style.Margin(4, 8), style.Background(theme.Border))
}

func separatedStemRows(store *appstate.Store, theme uikit.Theme, unmutedStems map[string]model.StemLevels) {
	stemChannelRow(store, theme, singleStem("stems.vocals", lucideMicVocal, func(l *model.StemLevels) *float32 { return &l.Vocals }), unmutedStems)
	stemChannelRow(store, theme, accompanimentStem(store), unmutedStems)
	ui.Show(func() bool {
		mode := store.Playback.Get().StemMode
		return mode != nil && *mode == model.StemModeFour
	}, func() {
		panelDivider(theme)
		stemChannelRow(store, theme, singleStem("stems.drums", lucideDrum, func(l *model.StemLevels) *float32 { return &l.Drums }), unmutedStems)
		stemChannelRow(store, theme, singleStem("stems.bass", lucideGuitar, func(l *model.StemLevels) *float32 { return &l.Bass }), unmutedStems)
		stemChannelRow(store, theme, singleStem("stems.other", lucideAudioWaveform, func(l *model.StemLevels) *float32 { return &l.Other }), unmutedStems)
	})
}

func updatePlaybackSetting(store *appstate.Store, action string, local func(), remote func(context.Context) (model.PlaybackSnapshot, error)) {
	if store.Services == nil || store.Services.Audio == nil {
		local()
		return
	}
	updatePlayback(store, action, remote)
}

func setStemLevels(store *appstate.Store, levels model.StemLevels) {
	updatePlaybackSetting(store, "Set stem levels", func() { store.StemLevels.Set(levels) }, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetStemLevels(ctx, levels)
	})
}

func keyTempoRows(store *appstate.Store, theme uikit.Theme) {
	stepperRow(theme, stepper{label: tr(store, "player.key"), decrease: tr(store, "player.lowerKey"), increase: tr(store, "player.raiseKey"), reset: tr(store, "player.resetKey"),
		value:   func() string { return keyValue(store.Playback.Get().Key, store.PitchSemitones.Get()) },
		changed: func() bool { return store.PitchSemitones.Get() != 0 },
		atMin:   func() bool { return store.PitchSemitones.Get() <= audio.MinPitchSemitones },
		atMax:   func() bool { return store.PitchSemitones.Get() >= audio.MaxPitchSemitones },
		step:    func(d int) { setPitch(store, store.PitchSemitones.Peek()+int8(d)) },
		restore: func() { setPitch(store, 0) }})
	stepperRow(theme, stepper{label: tr(store, "player.tempo"), decrease: tr(store, "player.decreaseTempo"), increase: tr(store, "player.increaseTempo"), reset: tr(store, "player.resetTempo"),
		value:   func() string { return fmt.Sprintf("%.2f×", store.TempoRatio.Get()) },
		changed: func() bool { return math.Abs(float64(store.TempoRatio.Get()-1)) > 0.004 },
		atMin:   func() bool { return store.TempoRatio.Get() <= audio.MinTempoRate },
		atMax:   func() bool { return store.TempoRatio.Get() >= audio.MaxTempoRate },
		step:    func(d int) { setTempo(store, store.TempoRatio.Peek()+float32(d)*audio.TempoStep) },
		restore: func() { setTempo(store, 1) }})
}

// stepperPanel is the look of the small panels of steppers: the sound panel,
// lyrics timing and size.
func stepperPanel(theme uikit.Theme) style.Attr {
	return style.Of(style.Width(224), style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(12), style.Padding(6), style.Shadow(theme.Shadow), uikit.Popover)
}

// stepper is one row of a stepper panel: a value stepped down and up, and
// reset. keys, when set, are the shortcuts its tooltips show for the three
// buttons; something else handles them.
type stepper struct {
	label, decrease, increase, reset string
	value                            func() string
	changed, atMin, atMax            func() bool
	step                             func(delta int)
	restore                          func()
	mods                             ui.Modifiers
	keys                             [3]ui.Key
}

func stepperRow(theme uikit.Theme, st stepper) {
	ui.Row().Role(ui.RoleGroup).Label(st.label).Style(style.Width(style.Fill), style.Height(32), style.Align(style.Center), style.Gap(2), style.Padding(0, 2, 0, 8)).Children(func() {
		ui.Text(st.label).Style(style.Grow(1), style.MinWidth(0.01), style.FontSize(12), style.TextColor(theme.TextDim), style.SingleLine(true), style.Ellipsis("…"))
		stepButton(theme, st.decrease, lucideMinus, st.atMin, func() { st.step(-1) }, st.mods, st.keys[0])
		// A status, so that a step is read out as the button takes it.
		ui.Text(st.value).Role(ui.RoleStatus).Style(style.Width(64), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(13), style.FontWeight(style.Medium), style.FontFeatures("tnum"), style.TextColor(func() style.Color { return pick(st.changed(), theme.Accent, theme.Text) }),
			uikit.Tactilely(uikit.Well, style.Padding(4, 0), style.Radius(7), style.Margin(0, 2)))
		stepButton(theme, st.increase, lucidePlus, st.atMax, func() { st.step(1) }, st.mods, st.keys[1])
		stepButton(theme, st.reset, lucideRotateCcw, func() bool { return !st.changed() }, st.restore, st.mods, st.keys[2])
	})
}

func stepButton(theme uikit.Theme, label string, icon *ui.SVG, disabled func() bool, onClick func(), mods ui.Modifiers, key ui.Key) ui.Element {
	button := stageIconButton(label, 28, 28, 7, style.NoShrink(true), style.TextColor(theme.Text), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(theme.GhostHover)), style.Disabled(style.TextColor(theme.TextDimmer), style.Background(style.Transparent), style.Cursor(style.CursorDefault)))
	if key == ui.KeyUnknown {
		button.Tooltip(label)
	} else {
		uikit.ShortcutHint(button, label, mods, key)
	}
	button.Disabled(disabled).OnClick(onClick).Children(func() { uikit.SvgIcon(icon, 15) })
	return button
}

func setPitch(store *appstate.Store, semitones int8) {
	semitones = audio.ClampSemitones(semitones)
	updatePlaybackSetting(store, "Set pitch", func() { store.PitchSemitones.Set(semitones) }, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetPitchSemitones(ctx, semitones)
	})
}

func setTempo(store *appstate.Store, rate float32) {
	rate = float32(math.Round(float64(audio.ClampTempo(rate))*100) / 100)
	updatePlaybackSetting(store, "Set tempo", func() { store.TempoRatio.Set(rate) }, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetTempoRate(ctx, rate)
	})
}
