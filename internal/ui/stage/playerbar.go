package stage

import (
	"context"
	"fmt"
	"math"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

type audioPrev interface {
	Prev(context.Context) error
}

type audioNext interface {
	Next(context.Context) error
}

// PlaybackBar is the bottom transport, waveform, metering and sound-control bar.
func PlaybackBar(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	stemOpen := ui.NewSignal(false)
	keyOpen := ui.NewSignal(false)
	root := ui.Box().Style(
		style.Width(style.Fill), style.Position(style.Relative), style.Background(theme.Glass),
		style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.NoShrink(true),
	).Label("Playback bar")
	root.Children(func() {
		row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(14), style.Padding(8, 12))
		row.Children(func() {
			NowPlayingInfo(store)
			center := ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Gap(3), style.MinWidth(260))
			center.Children(func() {
				PlayControls(store)
				SeekBar(store)
			})
			SoundControls(store, stemOpen, keyOpen)
		})
		ui.Show(stemOpen, func() { stemMixerPopover(store, theme, stemOpen) })
		ui.Show(keyOpen, func() { keyTempoPopover(store, theme, keyOpen) })
	})
	loadWaveformForPlayback(store)
	return root
}

func loadWaveformForPlayback(store *uistate.AppStore) {
	loadingSong := ""
	ui.Watch(func() string {
		snapshot := store.Playback.Get()
		if snapshot.SongID == nil {
			return ""
		}
		return *snapshot.SongID
	}, func(songID, _ string) {
		if songID == "" {
			loadingSong = ""
			store.Waveform.Set(nil)
			return
		}
		if songID == loadingSong || store.Services == nil || store.Services.Audio == nil {
			return
		}
		loadingSong = songID
		store.RunValue("Load waveform", func(ctx context.Context) (any, error) {
			return store.Services.Audio.Waveform(ctx, songID, 180)
		}, func(value any) {
			if waveform, ok := value.(model.WaveformData); ok {
				copy := waveform
				store.Waveform.Set(&copy)
			}
		})
	})
}

// NowPlayingInfo shows the loaded song, its media/source state, and quick stem separation.
func NowPlayingInfo(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	root := ui.Row().Style(style.Width(292), style.NoShrink(true), style.Align(style.Center), style.Gap(10)).Label("Now playing")
	root.Children(func() {
		ui.DynamicOn(func() string {
			if song := store.CurrentSong.Get(); song != nil {
				return song.Hash
			}
			return ""
		}, func(string) {
			if bitmap := coverBitmap(store.CurrentSong.Peek()); bitmap != nil {
				ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(48), style.Height(48), style.Radius(theme.Radius.MD), style.NoShrink(true)).Label("Cover art")
			} else {
				box := ui.Box().Style(style.Width(48), style.Height(48), style.Radius(theme.Radius.MD), style.Background(theme.Secondary), style.Justify(style.Center), style.Align(style.Center), style.NoShrink(true))
				box.Children(func() { uikit.Icon(uikit.IconMusic, 22).Style(style.TextColor(theme.TextSubtle)) })
			}
		})
		column := ui.Column().Style(style.Grow(1), style.Gap(2), style.MinWidth(0))
		column.Children(func() {
			ui.Text(func() string {
				if song := store.CurrentSong.Get(); song != nil {
					return stringOr(song.Title, "Unknown title")
				}
				if snapshot := store.Playback.Get(); snapshot.SongID != nil {
					return *snapshot.SongID
				}
				return "Nothing playing"
			}).Style(style.FontSize(theme.Type.Body), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.MaxLines(1))
			ui.Text(func() string {
				if song := store.CurrentSong.Get(); song != nil {
					return stringOr(song.Artist, "Unknown artist")
				}
				return "Select a song"
			}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted), style.MaxLines(1))
			badges := ui.Row().Style(style.Gap(5), style.Align(style.Center), style.MarginTop(2))
			badges.Children(func() {
				ui.DynamicOn(func() string { return playbackBadgeLabel(store) }, func(label string) {
					variant := uikit.BadgeNeutral
					if label == "4 stems" || label == "2 stems" {
						variant = uikit.BadgeSuccess
					} else if label == "YouTube" || label == "CD+G" {
						variant = uikit.BadgeAccent
					}
					uikit.Badge(theme, label, variant)
				})
				ui.Show(func() bool { return showRemoteReconnect(store) }, func() {
					uikit.Badge(theme, "Remote reconnecting", uikit.BadgeWarning)
				})
			})
		})
		ui.Show(func() bool {
			song := store.CurrentSong.Get()
			return song != nil && song.IsSeparable() && !store.Playback.Get().HasStems && store.Services != nil && store.Services.Separator != nil
		}, func() {
			uikit.Button(theme, "Separate", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconSparkles, Tooltip: "Separate stems", OnClick: func() {
				if song := store.CurrentSong.Peek(); song != nil {
					songID := song.Hash
					store.Run("Separate stems", func(ctx context.Context) error {
						_, err := store.Services.Separator.Separate(ctx, songID)
						return err
					})
				}
			}})
		})
	})
	return root
}

func playbackBadgeLabel(store *uistate.AppStore) string {
	snapshot := store.Playback.Get()
	if snapshot.SongID != nil && isYouTubeSongID(*snapshot.SongID) {
		return "YouTube"
	}
	if song := store.CurrentSong.Get(); song != nil && song.IsMediaG() {
		return "CD+G"
	}
	if snapshot.HasStems {
		if snapshot.StemMode != nil && *snapshot.StemMode == model.StemModeFour {
			return "4 stems"
		}
		return "2 stems"
	}
	if song := store.CurrentSong.Get(); song != nil && song.IsRemote() {
		return "Remote"
	}
	return "Original"
}

// shortcut: reconnect state is inferred from buffering remote playback because
// uistate does not yet mirror remote-playback-reconnect events; upgrade when it does.
func showRemoteReconnect(store *uistate.AppStore) bool {
	song := store.CurrentSong.Get()
	state := store.Playback.Get().State
	return song != nil && song.IsRemote() && (state == model.PlaybackBuffering || state == model.PlaybackLoading)
}

// PlayControls contains previous, play/pause, next and stop transport buttons.
func PlayControls(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(7)).Label("Playback controls")
	row.Children(func() {
		prevOK := false
		nextOK := false
		if store.Services != nil && store.Services.Audio != nil {
			_, prevOK = store.Services.Audio.(audioPrev)
			_, nextOK = store.Services.Audio.(audioNext)
		}
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPrevious, AriaLabel: "Previous track", Disabled: !prevOK, OnClick: func() {
			changeTrack(store, true)
		}})
		ui.Show(func() bool { return store.Playback.Get().IsPlaying }, func() {
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonLarge, Icon: uikit.IconPause, AriaLabel: "Pause", OnClick: store.TogglePlayback})
		}, func() {
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonLarge, Icon: uikit.IconPlay, AriaLabel: "Play", OnClick: store.TogglePlayback})
		})
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconNext, AriaLabel: "Next track", Disabled: !nextOK, OnClick: func() {
			changeTrack(store, false)
		}})
		uikit.Button(theme, "Stop", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			if store.Services != nil && store.Services.Audio != nil {
				updatePlayback(store, "Stop playback", store.Services.Audio.Stop)
			}
		}})
	})
	return row
}

func changeTrack(store *uistate.AppStore, previous bool) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	audio := store.Services.Audio
	action := "Next track"
	if previous {
		action = "Previous track"
	}
	store.RunValue(action, func(ctx context.Context) (any, error) {
		var err error
		if previous {
			service, ok := audio.(audioPrev)
			if !ok {
				return nil, fmt.Errorf("previous track is unavailable")
			}
			err = service.Prev(ctx)
		} else {
			service, ok := audio.(audioNext)
			if !ok {
				return nil, fmt.Errorf("next track is unavailable")
			}
			err = service.Next(ctx)
		}
		if err != nil {
			return nil, err
		}
		return audio.Snapshot(ctx)
	}, func(value any) {
		if snapshot, ok := value.(model.PlaybackSnapshot); ok {
			applyPlaybackSnapshot(store, snapshot)
		}
	})
}

// SeekBar renders normalized waveform peaks on a canvas and seeks on click or drag.
func SeekBar(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	canvas := ui.NewCanvas(720, 44)
	var bounds ui.Rect
	dragging := false
	root := ui.Column().Style(style.Width(style.Fill), style.Gap(0), style.Align(style.Center)).Label("Seek bar")
	root.Children(func() {
		bar := ui.Box().Style(style.Width(style.Fill), style.Height(38), style.MaxWidth(980), style.Radius(theme.Radius.SM)).Label("Seek waveform")
		bar.Draw(func(p *ui.Painter, r ui.Rect) {
			bounds = r
			canvas.Draw(p, func(cp *ui.Painter) {
				drawWaveform(cp, store, theme, 720, 44)
			})
			p.Image(canvas.Bitmap(), r, ui.FillBox)
		})
		bar.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 {
				dragging = true
			}
			if ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
				dragging = false
			}
			if !dragging && ev.Kind != ui.PointerPress {
				return
			}
			seekToFraction(store, ev.X, bounds.W)
		})
		ui.Effect(func() {
			store.Playback.Get()
			store.Waveform.Get()
			bar.Repaint()
		})
		times := ui.Row().Style(style.Width(style.Fill), style.MaxWidth(980), style.Align(style.Center))
		times.Children(func() {
			ui.Text(func() string { return formatMS(store.Playback.Get().PositionMS) }).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
			ui.Spacer()
			ui.Text(func() string {
				snapshot := store.Playback.Get()
				if snapshot.DurationMS == nil {
					return "--:--"
				}
				duration := *snapshot.DurationMS
				remaining := uint64(0)
				if duration > snapshot.PositionMS {
					remaining = duration - snapshot.PositionMS
				}
				return fmt.Sprintf("-%s / %s", formatMS(remaining), formatMS(duration))
			}).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
		})
	})
	return root
}

func seekToFraction(store *uistate.AppStore, x, width float32) {
	snapshot := store.Playback.Peek()
	if snapshot.DurationMS == nil || *snapshot.DurationMS == 0 || width <= 0 {
		return
	}
	fraction := math.Max(0, math.Min(1, float64(x/width)))
	store.Seek(uint64(fraction * float64(*snapshot.DurationMS)))
}

func drawWaveform(p *ui.Painter, store *uistate.AppStore, theme uikit.Theme, width, height int) {
	w, h := float32(width), float32(height)
	p.Fill(ui.Rect{X: 0, Y: 0, W: w, H: h}, theme.SurfaceSunken.Alpha(0.62), 7)
	snapshot := store.Playback.Peek()
	progress := float64(0)
	if snapshot.DurationMS != nil && *snapshot.DurationMS > 0 {
		progress = clamp01(float64(snapshot.PositionMS) / float64(*snapshot.DurationMS))
	}
	peaks := []float32(nil)
	if waveform := store.Waveform.Peek(); waveform != nil {
		peaks = waveform.Peaks
	}
	if len(peaks) == 0 {
		y := h/2 - 1
		p.Fill(ui.Rect{X: 8, Y: y, W: w - 16, H: 2}, theme.Border, 1)
	} else {
		innerW := w - 16
		barW := innerW / float32(len(peaks))
		for i, peak := range peaks {
			amp := math.Max(0.04, math.Min(1, float64(peak)))
			barH := float32(amp) * (h - 12)
			x := 8 + float32(i)*barW
			y := (h - barH) / 2
			color := theme.BorderStrong
			if float64(i+1)/float64(len(peaks)) <= progress {
				color = theme.Accent
			}
			p.Fill(ui.Rect{X: x, Y: y, W: mathMax(1, barW*0.72), H: barH}, color, mathMax(1, barW*0.25))
		}
	}
	if progress > 0 {
		x := 8 + (w-16)*float32(progress)
		p.Fill(ui.Rect{X: x - 1, Y: 5, W: 2, H: h - 10}, theme.Karaoke.Active, 1)
	}
}

func mathMax(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// PeakMeter renders stereo peak levels and approximate RMS zones on a canvas.
func PeakMeter(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	canvas := ui.NewCanvas(112, 36)
	box := ui.Box().Style(style.Width(112), style.Height(36), style.NoShrink(true)).Label("Stereo level meter")
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		canvas.Draw(p, func(cp *ui.Painter) {
			drawPeakMeter(cp, store, theme, 112, 36)
		})
		p.Image(canvas.Bitmap(), r, ui.FillBox)
	})
	ui.Effect(func() {
		store.Peaks.Get()
		box.Repaint()
	})
	return box
}

// shortcut: RMS is estimated from recent peak-ring entries because uistate
// mirrors peaks but not audio.Metering.RMS; upgrade when uistate exposes RMS.
func latestPeaks(levels model.PeakLevels) ([2]float32, [2]float32) {
	var peak, rms [2]float32
	if len(levels.Peaks) == 0 {
		return peak, rms
	}
	latest := (levels.WriteIndex - 1 + len(levels.Peaks)) % len(levels.Peaks)
	peak = levels.Peaks[latest]
	count := min(16, len(levels.Peaks))
	var sums [2]float64
	for i := 0; i < count; i++ {
		index := (levels.WriteIndex - 1 - i + len(levels.Peaks)*2) % len(levels.Peaks)
		for ch := 0; ch < 2; ch++ {
			v := float64(levels.Peaks[index][ch])
			sums[ch] += v * v
		}
	}
	for ch := 0; ch < 2; ch++ {
		rms[ch] = float32(math.Sqrt(sums[ch] / float64(count)))
	}
	return peak, rms
}

func drawPeakMeter(p *ui.Painter, store *uistate.AppStore, theme uikit.Theme, width, height int) {
	w := float32(width)
	p.Fill(ui.Rect{X: 0, Y: 0, W: w, H: float32(height)}, theme.SurfaceSunken, 6)
	peak, rms := latestPeaks(store.Peaks.Peek())
	for ch := 0; ch < 2; ch++ {
		y := float32(7 + ch*15)
		label := "L"
		if ch == 1 {
			label = "R"
		}
		p.Text(p.ShapeText(label, style.FontSize(8), 0), 6, y-1, theme.TextSubtle)
		bar := ui.Rect{X: 20, Y: y, W: w - 27, H: 9}
		p.Fill(bar, theme.Border, 4)
		p.Fill(ui.Rect{X: bar.X, Y: bar.Y, W: bar.W * 0.7, H: bar.H}, theme.Success.Alpha(0.18), 4)
		p.Fill(ui.Rect{X: bar.X + bar.W*0.7, Y: bar.Y, W: bar.W * 0.2, H: bar.H}, theme.Warning.Alpha(0.22), 0)
		p.Fill(ui.Rect{X: bar.X + bar.W*0.9, Y: bar.Y, W: bar.W * 0.1, H: bar.H}, theme.Danger.Alpha(0.25), 0)
		level := float32(clamp01(float64(peak[ch])))
		color := theme.Success
		if level >= 0.9 {
			color = theme.Danger
		} else if level >= 0.7 {
			color = theme.Warning
		}
		p.Fill(ui.Rect{X: bar.X, Y: bar.Y, W: bar.W * level, H: bar.H}, color, 4)
		rmsLevel := float32(clamp01(float64(rms[ch])))
		p.Fill(ui.Rect{X: bar.X + bar.W*rmsLevel - 1, Y: bar.Y - 2, W: 2, H: bar.H + 4}, theme.Karaoke.Active, 1)
	}
}

// SoundControls contains volume, stems, key/tempo and queue controls.
func SoundControls(store *uistate.AppStore, stemOpen, keyOpen *ui.Signal[bool]) ui.Element {
	theme := themeFor(store)
	root := ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(7)).Label("Sound controls")
	lastAudible := float32(1)
	root.Children(func() {
		PeakMeter(store)
		toggleMute := func() {
			volume := store.Playback.Peek().Volume
			if volume > 0.001 {
				lastAudible = volume
				store.SetVolume(0)
			} else {
				if lastAudible <= 0 {
					lastAudible = 1
				}
				store.SetVolume(lastAudible)
			}
		}
		ui.Show(func() bool { return store.Playback.Get().Volume > 0.001 }, func() {
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconVolume, AriaLabel: "Mute", OnClick: toggleMute})
		}, func() {
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconMute, AriaLabel: "Unmute", OnClick: toggleMute})
		})
		volume := ui.NewSignal(float64(store.Playback.Peek().Volume))
		bindSliderToValue(volume, func() float32 { return store.Playback.Get().Volume }, func(v float32) { store.SetVolume(v) })
		uikit.Slider(theme, volume, 0, 1, uikit.SliderOptions{Width: 86, Label: "Master volume"})
		uikit.Button(theme, "Stems", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconSliders, OnClick: func() {
			next := !stemOpen.Peek()
			stemOpen.Set(next)
			if next {
				keyOpen.Set(false)
			}
		}})
		uikit.Button(theme, func() string {
			return fmt.Sprintf("%+d ♪  %.2fx", store.PitchSemitones.Get(), store.TempoRatio.Get())
		}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Key and tempo controls", Disabled: func() bool {
			snapshot := store.Playback.Get()
			return snapshot.SongID != nil && isYouTubeSongID(*snapshot.SongID)
		}, OnClick: func() {
			next := !keyOpen.Peek()
			keyOpen.Set(next)
			if next {
				stemOpen.Set(false)
			}
		}})
		uikit.Button(theme, func() string {
			if count := len(store.Queue.Get()); count > 0 {
				return fmt.Sprintf("Queue %d", count)
			}
			return "Queue"
		}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconQueue, AriaLabel: "Toggle queue", OnClick: func() {
			store.QueueOpen.Set(!store.QueueOpen.Peek())
		}})
	})
	return root
}

func bindSliderToValue(signal *ui.Signal[float64], read func() float32, apply func(float32)) {
	ui.Watch(func() float32 { return read() }, func(v, _ float32) {
		if math.Abs(float64(v)-signal.Peek()) > 0.004 {
			signal.Set(float64(v))
		}
	})
	ui.Watch(func() float64 { return signal.Get() }, func(v, _ float64) {
		if math.Abs(v-float64(read())) > 0.004 {
			apply(float32(clamp01(v)))
		}
	})
}

func stemMixerPopover(store *uistate.AppStore, theme uikit.Theme, open *ui.Signal[bool]) {
	panel := ui.Column().Style(
		style.Position(style.Absolute), style.Right(10), style.Bottom(62), style.Width(286),
		style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.LG), style.Padding(14), style.Gap(10), style.Shadow(theme.Shadow),
	).Label("Stem mixer")
	panel.Children(func() {
		header := ui.Row().Style(style.Align(style.Center))
		header.Children(func() {
			ui.Text("Stem mixer").Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			ui.Spacer()
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconClose, AriaLabel: "Close stem mixer", OnClick: func() { open.Set(false) }})
		})
		ui.DynamicOn(func() model.StemMode {
			if mode := store.Playback.Get().StemMode; mode != nil {
				return *mode
			}
			return model.StemModeTwo
		}, func(mode model.StemMode) {
			if mode == model.StemModeFour {
				stemLevelRow(store, theme, "Vocals", theme.Stem.Vocals, func(l model.StemLevels) float32 { return l.Vocals }, func(l *model.StemLevels, v float32) { l.Vocals = v })
				stemLevelRow(store, theme, "Drums", theme.Stem.Drums, func(l model.StemLevels) float32 { return l.Drums }, func(l *model.StemLevels, v float32) { l.Drums = v })
				stemLevelRow(store, theme, "Bass", theme.Stem.Bass, func(l model.StemLevels) float32 { return l.Bass }, func(l *model.StemLevels, v float32) { l.Bass = v })
				stemLevelRow(store, theme, "Other", theme.Stem.Instruments, func(l model.StemLevels) float32 { return l.Other }, func(l *model.StemLevels, v float32) { l.Other = v })
			} else {
				stemLevelRow(store, theme, "Vocals", theme.Stem.Vocals, func(l model.StemLevels) float32 { return l.Vocals }, func(l *model.StemLevels, v float32) { l.Vocals = v })
				stemLevelRow(store, theme, "Accompaniment", theme.Stem.Instruments, func(l model.StemLevels) float32 { return l.Accompaniment }, func(l *model.StemLevels, v float32) { l.Accompaniment = v })
			}
		})
		presets := ui.Row().Style(style.Gap(8), style.Justify(style.Center))
		presets.Children(func() {
			uikit.Button(theme, "Vocal only", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
				applyStemPreset(store, true)
			}})
			uikit.Button(theme, "Karaoke", uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonSmall, OnClick: func() {
				applyStemPreset(store, false)
			}})
		})
	})
}

func stemLevelRow(store *uistate.AppStore, theme uikit.Theme, label string, accent style.Color, read func(model.StemLevels) float32, write func(*model.StemLevels, float32)) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(8))
	row.Children(func() {
		ui.Text(label).Style(style.Width(92), style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
		value := ui.NewSignal(float64(read(store.StemLevels.Peek())))
		bindSliderToValue(value, func() float32 { return read(store.StemLevels.Get()) }, func(v float32) {
			levels := store.StemLevels.Peek()
			write(&levels, v)
			setStemLevels(store, levels)
		})
		uikit.Slider(theme, value, 0, 1, uikit.SliderOptions{Width: 142, Accent: accent, Label: label})
		ui.Text(func() string { return fmt.Sprintf("%.0f%%", value.Get()*100) }).Style(style.Width(34), style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
	})
}

func setStemLevels(store *uistate.AppStore, levels model.StemLevels) {
	if store.Services == nil || store.Services.Audio == nil {
		store.StemLevels.Set(levels)
		return
	}
	updatePlayback(store, "Set stem levels", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetStemLevels(ctx, levels)
	})
}

func applyStemPreset(store *uistate.AppStore, vocalOnly bool) {
	levels := store.StemLevels.Peek()
	vocals := float32(0)
	others := float32(1)
	if vocalOnly {
		vocals, others = 1, 0
	}
	levels.Vocals = vocals
	levels.Accompaniment = others
	levels.Drums = others
	levels.Bass = others
	levels.Other = others
	setStemLevels(store, levels)
}

func keyTempoPopover(store *uistate.AppStore, theme uikit.Theme, open *ui.Signal[bool]) {
	panel := ui.Column().Style(
		style.Position(style.Absolute), style.Right(10), style.Bottom(62), style.Width(310),
		style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.LG), style.Padding(14), style.Gap(12), style.Shadow(theme.Shadow),
	).Label("Key and tempo controls")
	panel.Children(func() {
		header := ui.Row().Style(style.Align(style.Center))
		header.Children(func() {
			ui.Text("Key & tempo").Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			ui.Spacer()
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconClose, AriaLabel: "Close key and tempo controls", OnClick: func() { open.Set(false) }})
		})
		pitch := ui.NewSignal(float64(store.PitchSemitones.Peek()))
		ui.Watch(func() int8 { return store.PitchSemitones.Get() }, func(v, _ int8) {
			if float64(v) != pitch.Peek() {
				pitch.Set(float64(v))
			}
		})
		ui.Watch(func() float64 { return pitch.Get() }, func(v, _ float64) {
			semitones := int8(math.Round(v))
			if semitones != store.PitchSemitones.Peek() {
				setPitch(store, semitones)
			}
		})
		keyLabel := ui.Row().Style(style.Align(style.Center))
		keyLabel.Children(func() {
			ui.Text("Key").Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			ui.Spacer()
			ui.Text(func() string { return fmt.Sprintf("%+d semitones", store.PitchSemitones.Get()) }).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
		})
		uikit.Slider(theme, pitch, -12, 12, uikit.SliderOptions{Width: 270, Step: 1, Label: "Pitch in semitones"})
		tempo := ui.NewSignal(float64(store.TempoRatio.Peek()))
		ui.Watch(func() float32 { return store.TempoRatio.Get() }, func(v, _ float32) {
			if math.Abs(float64(v)-tempo.Peek()) > 0.004 {
				tempo.Set(float64(v))
			}
		})
		ui.Watch(func() float64 { return tempo.Get() }, func(v, _ float64) {
			rate := float32(math.Round(v*100) / 100)
			if math.Abs(float64(rate-store.TempoRatio.Peek())) > 0.004 {
				setTempo(store, rate)
			}
		})
		ui.Text("Tempo").Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
		uikit.Slider(theme, tempo, 0.5, 2, uikit.SliderOptions{Width: 270, Step: 0.05, Label: "Tempo ratio"})
		footer := ui.Row().Style(style.Align(style.Center), style.Justify(style.End), style.Gap(8))
		footer.Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("%+d semitones  %.2fx", store.PitchSemitones.Get(), store.TempoRatio.Get())
			}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			uikit.Button(theme, "Reset", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
				setPitch(store, 0)
				setTempo(store, 1)
			}})
		})
	})
}

func setPitch(store *uistate.AppStore, semitones int8) {
	if store.Services == nil || store.Services.Audio == nil {
		store.PitchSemitones.Set(semitones)
		return
	}
	updatePlayback(store, "Set pitch", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetPitchSemitones(ctx, semitones)
	})
}

func setTempo(store *uistate.AppStore, rate float32) {
	rate = float32(math.Max(0.5, math.Min(2, float64(rate))))
	if store.Services == nil || store.Services.Audio == nil {
		store.TempoRatio.Set(rate)
		return
	}
	updatePlayback(store, "Set tempo", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetTempoRate(ctx, rate)
	})
}
