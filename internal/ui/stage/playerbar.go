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

const (
	playbackOuterPadding          float32 = 16
	playbackLeftWidth             float32 = 220
	playbackActionWidth           float32 = 44
	playbackSliderWidth           float32 = 64
	playbackKeySummaryMinBarWidth float32 = 992
)

// PlaybackBar is the bottom transport, seek and sound-control bar.
func PlaybackBar(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	stemOpen, keyOpen := ui.NewSignal(false), ui.NewSignal(false)
	root := ui.Box().Style(style.Width(style.Fill), style.Position(style.Relative), style.Background(theme.Sidebar), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.Padding(0, playbackOuterPadding), style.NoShrink(true)).Label(tr(store, "a11y.playbackBar"))
	barSize := root.Size()
	narrow := func() bool { return barSize.Get().Width > 0 && barSize.Get().Width < 700 }
	root.Style(style.Dynamic(func() style.Attr {
		if narrow() {
			return style.Of(style.Height(124), style.MinHeight(124))
		}
		return style.Of(style.Height(84), style.MinHeight(84))
	}))
	attachQueueContextMenu(root, func(m *ui.Menu) {
		song := store.CurrentSong.Peek()
		if song == nil || !song.IsSeparable() || store.Playback.Peek().HasStems {
			return
		}
		if status, ok := store.SeparationProgress.Peek()[song.Hash]; ok && status.State == model.SeparationRunning {
			return
		}
		m.Item(tr(store, "library.separateStems")).OnClick(func() { store.SeparateSongs([]string{song.Hash}) }).Disabled(store.ModelPreparing()).Shortcut(ui.Cmd, ui.KeyS)
	})
	root.Children(func() {
		ui.Show(narrow, func() {
			column := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Justify(style.Center), style.Gap(6))
			column.Children(func() {
				top := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12))
				top.Children(func() {
					NowPlayingInfo(store)
					ui.Box().Style(style.Grow(1))
					SoundControls(store, stemOpen, keyOpen, func() float32 { return barSize.Get().Width })
				})
				bottom := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10))
				bottom.Children(func() {
					PlayControls(store)
					SeekBar(store)
				})
			})
		}, func() {
			row := ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Gap(12))
			row.Children(func() {
				NowPlayingInfo(store)
				center := ui.Row().Style(style.Grow(1), style.MinWidth(0.01), style.Align(style.Center), style.Justify(style.Center), style.Gap(10))
				center.Children(func() {
					PlayControls(store)
					SeekBar(store)
				})
				SoundControls(store, stemOpen, keyOpen, func() float32 { return barSize.Get().Width })
			})
		})
		ui.Show(stemOpen, func() { stemMixerPopover(store, theme) })
		ui.Show(keyOpen, func() { keyTempoPopover(store, theme) })
	})
	loadWaveformForPlayback(store)
	return root
}

func loadWaveformForPlayback(store *appstate.Store) {
	ui.Watch(func() string { return snapshotSongID(store.Playback.Get()) }, func(songID, _ string) {
		store.Waveform.Set(nil)
		if songID == "" || store.Services == nil || store.Services.Audio == nil {
			return
		}
		if _, _, stream := model.ParseStreamingQueueID(songID); stream || model.IsYouTubeQueueID(songID) {
			// shortcut: stream previews and video sources have no waveform rail; compute one from decoded PCM if needed.
			return
		}
		store.RunValue("Load waveform", func(ctx context.Context) (any, error) {
			return store.Services.Audio.Waveform(ctx, songID, 180)
		}, func(value any) {
			if waveform, ok := value.(model.WaveformData); ok && len(waveform.Peaks) != 0 {
				store.Waveform.Set(&waveform)
			}
		})
	})
}

func currentSongText(store *appstate.Store, title bool) func() string {
	return func() string {
		fallback := pick(title, tr(store, "common.unknownTitle"), tr(store, "common.unknownArtist"))
		if song := store.CurrentSong.Get(); song != nil {
			return stringOr(pick(title, song.Title, song.Artist), fallback)
		}
		return fallback
	}
}

// NowPlayingInfo shows the loaded song in the compact playback-bar form.
func NowPlayingInfo(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	root := ui.Button("").Label(tr(store, "player.showLyrics")).Tooltip(tr(store, "player.showLyrics")).OnClick(func() {
		store.SettingsOpen.Set(false)
		store.ActiveView.Set(appstate.ViewLibrary)
	}).Style(style.Width(playbackLeftWidth), style.MinWidth(150), style.MaxWidth(playbackLeftWidth), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Start), style.Gap(10), style.Overflow(style.ClipX), style.BorderWidth(0), style.Background(style.Transparent), style.TextAlign(style.Start), style.Cursor(style.CursorPointer), style.Padding(0), style.Hover(style.Background(theme.GhostHover)))
	root.Children(func() {
		ui.DynamicOn(func() string {
			version := appstate.CoverArtVersion.Get()
			if song := store.CurrentSong.Get(); song != nil {
				return song.Hash + fmt.Sprint(version)
			}
			return snapshotSongID(store.Playback.Get())
		}, func(songID string) {
			if songID == "" {
				ui.Text("OpenKara").Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextDim), style.MaxLines(1))
				return
			}
			ui.Box().Style(style.Width(40), style.Height(40), style.NoShrink(true), style.Radius(8), style.Background(theme.SurfaceMuted), style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip)).Children(func() {
				if bitmap := store.CoverBitmap(store.CurrentSong.Peek(), model.CoverArtThumb); bitmap != nil {
					ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(40), style.Height(40)).Label(tr(store, "a11y.coverArt"))
				} else {
					uikit.Icon(uikit.IconMusic, 16).Style(style.TextColor(theme.TextDimmer.Alpha(0.6)))
				}
			})
			column := ui.Column().Style(style.Grow(1), style.Gap(1), style.MinWidth(0))
			column.Children(func() {
				ui.Text(currentSongText(store, true)).Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.SingleLine(true), style.MinWidth(0))
				ui.Text(currentSongText(store, false)).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.SingleLine(true), style.MinWidth(0))
			})
		})
	})
	return root
}

func transportButton(theme uikit.Theme, label string, icon uikit.IconName, disabled bool, onClick func()) ui.Element {
	return uikit.IconBtn(theme, icon, label, onClick).Style(style.Width(44), style.Height(44), style.MinWidth(44), style.Radius(theme.Radius.Circle)).Tooltip(label).Disabled(disabled)
}

// PlayControls contains previous, play/pause and next transport buttons.
func PlayControls(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.NoShrink(true)).Label(tr(store, "a11y.playbackControls"))
	row.Children(func() {
		transportButton(theme, tr(store, "player.previous"), uikit.IconPrevious, !canChangeTrack(store, true), func() { changeTrack(store, true) })
		playing := func() bool { return store.Playback.Get().IsPlaying }
		loading := func() bool { return store.Playback.Get().State == model.PlaybackLoading }
		playLabel := func() string { return pick(playing(), tr(store, "player.pause"), tr(store, "player.play")) }
		play := uikit.ShortcutTooltip(stageIconButton(playLabel, 44, 44, theme.Radius.Circle, style.MinWidth(44), style.MinHeight(44), style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg), style.Hover(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.10)))), playLabel, 0, ui.KeySpace)
		play.Disabled(loading).OnClick(func() { togglePlayback(store) }).Children(func() {
			ui.Show(loading, func() {
				uikit.Spinner(theme).Style(style.Width(16), style.Height(16), style.TextColor(theme.ControlPrimaryFg))
			}, func() {
				ui.Show(playing, func() { uikit.Icon(uikit.IconPause, 16).Style(style.TextColor(theme.ControlPrimaryFg)) }, func() {
					uikit.Icon(uikit.IconPlay, 16).Style(style.TextColor(theme.ControlPrimaryFg), style.Margin(0, 0, 0, 1))
				})
			})
		})
		transportButton(theme, tr(store, "player.next"), uikit.IconNext, !canChangeTrack(store, false), func() { changeTrack(store, false) })
	})
	return row
}

func seekTimeLabel(theme uikit.Theme, text func() string) {
	ui.Text(text).Style(style.Width(32), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(11), style.TextColor(theme.TextDim), style.SingleLine(true), style.MinWidth(0))
}

// SeekBar renders the waveform rail with elapsed and duration labels inline.
func SeekBar(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	var bounds ui.Rect
	dragging := false
	dragFraction := float64(0)
	root := ui.Row().Style(style.Grow(1), style.MinWidth(110), style.Align(style.Center), style.Gap(5), style.FontSize(11), style.TextColor(theme.TextDim), style.Overflow(style.ClipX)).Label(tr(store, "a11y.seekBar"))
	root.Children(func() {
		seekTimeLabel(theme, func() string { return formatMS(store.PlaybackPositionMS.Get()) })
		rail := ui.Box().Style(style.Grow(1), style.MinWidth(20), style.Height(5), style.Radius(theme.Radius.Pill), style.Background(theme.Border), style.Overflow(style.Clip), style.Position(style.Relative), style.Cursor(style.CursorPointer)).Label(tr(store, "a11y.seekWaveform")).Group().Focusable().Role(ui.RoleSlider)
		rail.Draw(func(p *ui.Painter, r ui.Rect) { bounds = r; drawSeekRail(p, r, store, theme, dragging, dragFraction) })
		rail.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods != 0 || store.Playback.Peek().DurationMS == nil {
				return false
			}
			duration, position := int64(*store.Playback.Peek().DurationMS), int64(store.PlaybackPositionMS.Peek())
			switch k.Key {
			case ui.KeyLeft:
				position -= 5000
			case ui.KeyRight:
				position += 5000
			case ui.KeyPageDown:
				position -= 30000
			case ui.KeyPageUp:
				position += 30000
			case ui.KeyHome:
				position = 0
			case ui.KeyEnd:
				position = duration
			default:
				return false
			}
			seekTo(store, uint64(max(0, min(position, duration))))
			return true
		})
		rail.OnPointer(func(ev ui.PointerEvent) {
			fraction := clamp01(float64(ev.X / max(bounds.W, 1)))
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 0 {
					dragging, dragFraction = true, fraction
					rail.Repaint()
				}
			case ui.PointerMove:
				if dragging {
					dragFraction = fraction
					rail.Repaint()
				}
			case ui.PointerRelease, ui.PointerCancel:
				if dragging {
					dragFraction, dragging = fraction, false
					if ev.Kind == ui.PointerRelease {
						if duration := store.Playback.Peek().DurationMS; duration != nil && *duration != 0 && bounds.W > 0 {
							seekTo(store, uint64(dragFraction*float64(*duration)))
						}
					}
					rail.Repaint()
				}
			}
		})
		ui.Effect(func() { store.PlaybackPositionMS.Get(); store.Playback.Get(); store.Waveform.Get(); rail.Repaint() })
		seekTimeLabel(theme, func() string { return formatMS(valueOr(store.Playback.Get().DurationMS, 0)) })
	})
	return root
}

func drawSeekRail(p *ui.Painter, r ui.Rect, store *appstate.Store, theme uikit.Theme, dragging bool, dragFraction float64) {
	p.Clip(r, r.H/2, func() {
		progress := float64(0)
		if duration := store.Playback.Peek().DurationMS; duration != nil && *duration > 0 {
			progress = clamp01(float64(store.PlaybackPositionMS.Peek()) / float64(*duration))
		}
		if dragging {
			progress = dragFraction
		}
		if waveform := store.Waveform.Peek(); waveform != nil && len(waveform.Peaks) > 0 {
			barWidth, midY := r.W/float32(len(waveform.Peaks)), r.Y+r.H/2
			for i, peak := range waveform.Peaks {
				h := max(1, float32(clamp01(float64(peak)))*r.H/2)
				x := r.X + float32(i)*barWidth
				if w := min(max(1, barWidth-0.5), r.X+r.W-x); w > 0 {
					p.Fill(ui.Rect{X: x, Y: midY - h, W: w, H: h * 2}, style.RGBA(255, 255, 255, 0.25), 0)
				}
			}
		}
		fillColor := pick(dragging || p.Hovered(), theme.ControlPrimary, theme.TextDim)
		if fillW := r.W * float32(progress); fillW > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, fillColor, r.H/2)
		}
		if dragging || p.Hovered() {
			x := r.X + r.W*float32(progress)
			p.Fill(ui.Rect{X: x - 5, Y: r.Y + r.H/2 - 5, W: 10, H: 10}, theme.ControlPrimary, 5)
		}
	})
}

// PeakMeter renders stereo peak levels and approximate RMS zones on a canvas.
func PeakMeter(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	canvas := ui.NewCanvas(112, 36)
	box := ui.Box().Style(style.Width(112), style.Height(36), style.NoShrink(true)).Label(tr(store, "a11y.stereoMeter"))
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		canvas.Draw(p, func(cp *ui.Painter) { drawPeakMeter(cp, store, theme, 112, 36) })
		p.Image(canvas.Bitmap(), r, ui.FillBox)
	})
	ui.Effect(func() { store.Peaks.Get(); box.Repaint() })
	return box
}

// shortcut: RMS is estimated from recent peak-ring entries because uistate
// mirrors peaks but not audio.Metering.RMS; upgrade when uistate exposes RMS.
func latestPeaks(levels model.PeakLevels) ([2]float32, [2]float32) {
	var peak [2]float32
	if len(levels.Peaks) == 0 {
		return peak, [2]float32{}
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
	return peak, [2]float32{float32(math.Sqrt(sums[0] / float64(count))), float32(math.Sqrt(sums[1] / float64(count)))}
}

func drawPeakMeter(p *ui.Painter, store *appstate.Store, theme uikit.Theme, width, height int) {
	w := float32(width)
	p.Fill(ui.Rect{X: 0, Y: 0, W: w, H: float32(height)}, theme.SurfaceSunken, 6)
	peak, rms := latestPeaks(store.Peaks.Peek())
	for ch := 0; ch < 2; ch++ {
		y := float32(7 + ch*15)
		p.Text(p.ShapeText(pick(ch == 0, "L", "R"), style.FontSize(8), 0), 6, y-1, theme.TextSubtle)
		bar := ui.Rect{X: 20, Y: y, W: w - 27, H: 9}
		p.Fill(bar, theme.Border, 4)
		level := float32(clamp01(float64(peak[ch])))
		color := pick(level >= 0.9, theme.Danger, pick(level >= 0.7, theme.Warning, theme.Success))
		p.Fill(ui.Rect{X: bar.X, Y: bar.Y, W: bar.W * level, H: bar.H}, color, 4)
		p.Fill(ui.Rect{X: bar.X + bar.W*float32(clamp01(float64(rms[ch]))) - 1, Y: bar.Y - 2, W: 2, H: bar.H + 4}, theme.Karaoke.Active, 1)
	}
}

func queuePlaybackButton(store *appstate.Store, theme uikit.Theme) ui.Element {
	button := uikit.ShortcutTooltip(uikit.IconBtn(theme, uikit.IconQueue, tr(store, "queue.title"), func() { store.QueueOpen.Set(!store.QueueOpen.Peek()) }), tr(store, "queue.title"), 0, ui.KeyQ)
	button.Style(style.MinWidth(playbackActionWidth), style.Height(playbackActionWidth), style.Radius(12), style.Background(style.Transparent), style.TextColor(theme.TextDim), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)), style.Dynamic(func() style.Attr {
		if store.QueueOpen.Get() {
			return style.Of(style.Background(theme.Hover), style.TextColor(theme.Text))
		}
		return style.Of()
	}))
	button.Children(func() {
		ui.Show(func() bool { return len(store.Queue.Get()) > 0 }, func() {
			ui.Text(func() string { return pick(len(store.Queue.Get()) > 99, "99+", fmt.Sprint(len(store.Queue.Get()))) }).Style(style.FontSize(9), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
		})
	})
	return button
}

// SoundControls contains queue, key/tempo, stem and master-volume controls.
func SoundControls(store *appstate.Store, stemOpen, keyOpen *ui.Signal[bool], width func() float32) ui.Element {
	theme := themeFor(store)
	root := ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(4)).Label(tr(store, "a11y.soundControls"))
	lastAudible := float32(1)
	root.Children(func() {
		queuePlaybackButton(store, theme)
		keyTempoTrigger(store, theme, stemOpen, keyOpen, width)
		stemVolumeControls(store, theme, stemOpen)
		masterMuteButton(store, theme, func() { setMasterVolume(store, toggledMuteValue(store.Playback.Peek().Volume, &lastAudible)) })
		ui.Show(func() bool { return width() >= 760 }, func() {
			volume := ui.NewSignal(float64(store.Playback.Peek().Volume))
			bindSliderToValue(volume, func() float32 { return store.Playback.Get().Volume }, func(v float32) { setMasterVolume(store, v) })
			audioLevelSlider(theme, volume, tr(store, "player.volume"), playbackSliderWidth, nil)
		})
	})
	return root
}

func masterMuteButton(store *appstate.Store, theme uikit.Theme, toggleMute func()) {
	muted := func() bool { return store.Playback.Get().Volume <= 0.001 }
	label := func() string { return pick(muted(), tr(store, "player.unmute"), tr(store, "player.mute")) }
	fg := func() style.Color { return pick(muted(), theme.TextDimmer, theme.ControlPrimary) }
	button := uikit.ShortcutTooltip(stageIconButton(label, playbackActionWidth, playbackActionWidth, 14, style.MinWidth(playbackActionWidth), style.TextColor(fg), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text))), label, 0, ui.KeyM)
	button.OnClick(toggleMute).Children(func() {
		ui.Show(muted, func() { uikit.Icon(uikit.IconMute, 18).Style(style.TextColor(fg)) }, func() { uikit.Icon(uikit.IconVolume, 18).Style(style.TextColor(fg)) })
	})
}

func keyTempoTrigger(store *appstate.Store, theme uikit.Theme, stemOpen, keyOpen *ui.Signal[bool], width func() float32) {
	button := uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Icon: uikit.IconSliders, AriaLabel: tr(store, "player.keyTempo"), Tooltip: tr(store, "player.keyTempo"), Disabled: func() bool {
		snapshot := store.Playback.Get()
		return snapshot.SongID == nil || isYouTubeSongID(snapshotSongID(snapshot))
	}, OnClick: func() {
		next := !keyOpen.Peek()
		keyOpen.Set(next)
		if next {
			stemOpen.Set(false)
		}
	}})
	button.Style(style.MinWidth(playbackActionWidth), style.Height(playbackActionWidth), style.Radius(14), style.Checked(style.Background(theme.SelectedBg), style.TextColor(theme.Text))).Checked(keyOpen.Get)
	summary := ui.NewMemo(func() string {
		if width() < playbackKeySummaryMinBarWidth {
			return ""
		}
		parts := []string(nil)
		if pitch := store.PitchSemitones.Get(); pitch != 0 {
			parts = append(parts, fmt.Sprintf("%+d", pitch))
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

func stemAvailable(store *appstate.Store) bool {
	snapshot := store.Playback.Get()
	return snapshot.HasStems && (snapshot.SongID == nil || !isYouTubeSongID(snapshotSongID(snapshot)))
}

func stemMuteButton(store *appstate.Store, theme uikit.Theme, label string, icon *ui.SVG, audible func() bool, disabled func() bool, onClick func()) {
	if disabled == nil {
		disabled = func() bool { return false }
	}
	fg := func() style.Color { return pick(disabled() || !audible(), theme.TextDimmer, theme.ControlPrimary) }
	stemLabel := func(key string) string { return tr(store, key, map[string]any{"stem": label}) }
	ariaLabel := func() string { return pick(audible(), stemLabel("stems.mute"), stemLabel("stems.unmute")) }
	button := stageIconButton(ariaLabel, playbackActionWidth, playbackActionWidth, 14, style.MinWidth(playbackActionWidth), style.TextColor(fg), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text))).Tooltip(ariaLabel)
	button.Disabled(disabled).OnClick(onClick).Children(func() { uikit.SvgIcon(icon, 18).Style(style.TextColor(fg)) })
}

func stemVolumeControls(store *appstate.Store, theme uikit.Theme, stemOpen *ui.Signal[bool]) {
	disabled := func() bool { return !stemAvailable(store) }
	label := tr(store, "stems.mixer")
	button := stageIconButton(label, playbackActionWidth, playbackActionWidth, 12, style.MinWidth(playbackActionWidth), style.TextColor(func() style.Color {
		return pick(disabled(), theme.TextDimmer, pick(stemOpen.Get(), theme.Text, theme.TextDim))
	}), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text))).Tooltip(label).Description(func() string {
		return pick(disabled(), tr(store, "stems.separateToAdjust"), "")
	})
	button.Disabled(disabled).OnClick(func() { stemOpen.Set(!stemOpen.Peek()) }).Children(func() {
		uikit.SvgIcon(lucideAudioWaveform, 18).Style(style.TextColor(func() style.Color { return pick(disabled(), theme.TextDimmer, theme.TextDim) }))
	})
}

func toggledMuteValue(current float32, lastAudible *float32) float32 {
	if current > 0.001 {
		*lastAudible = current
		return 0
	}
	*lastAudible = pick(*lastAudible <= 0, float32(1), *lastAudible)
	return *lastAudible
}

func stemLevelRow(store *appstate.Store, theme uikit.Theme, label string, icon *ui.SVG, read func(model.StemLevels) float32, write func(*model.StemLevels, float32), gap, width float32, disabled func() bool) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(gap), style.NoShrink(true))
	row.Children(func() {
		lastAudible := float32(1)
		stemMuteButton(store, theme, label, icon, func() bool { return read(store.StemLevels.Get()) > 0.001 }, disabled, func() {
			levels := store.StemLevels.Peek()
			write(&levels, toggledMuteValue(read(levels), &lastAudible))
			setStemLevels(store, levels)
		})
		value := ui.NewSignal(float64(read(store.StemLevels.Peek())))
		bindSliderToValue(value, func() float32 { return read(store.StemLevels.Get()) }, func(v float32) {
			levels := store.StemLevels.Peek()
			write(&levels, v)
			setStemLevels(store, levels)
		})
		audioLevelSlider(theme, value, label, width, disabled)
	})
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

func accompanimentStemSlider(store *appstate.Store, theme uikit.Theme) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true))
	row.Children(func() {
		previous := [3]float32{1, 1, 1}
		disabled := func() bool { return !stemAvailable(store) }
		stemMuteButton(store, theme, tr(store, "stems.accompaniment"), lucideMusic, func() bool { return accompanimentValue(store.StemLevels.Get(), currentStemMode(store)) > 0.001 }, disabled, func() {
			levels := store.StemLevels.Peek()
			if accompanimentValue(levels, currentStemMode(store)) > 0.001 {
				previous = [3]float32{levels.Drums, levels.Bass, levels.Other}
				levels.Drums, levels.Bass, levels.Other = 0, 0, 0
			} else {
				levels.Drums, levels.Bass, levels.Other = previous[0], previous[1], previous[2]
			}
			setStemLevels(store, levels)
		})
		value := ui.NewSignal(float64(accompanimentValue(store.StemLevels.Peek(), currentStemMode(store))))
		bindSliderToValue(value, func() float32 { return accompanimentValue(store.StemLevels.Get(), currentStemMode(store)) }, func(v float32) {
			levels := store.StemLevels.Peek()
			setAccompanimentValue(&levels, currentStemMode(store), v)
			setStemLevels(store, levels)
		})
		audioLevelSlider(theme, value, tr(store, "stems.accompaniment"), playbackSliderWidth, disabled)
	})
}

func audioLevelSlider(theme uikit.Theme, value *ui.Signal[float64], label string, width float32, disabled func() bool) ui.Element {
	el := ui.Slider(value, 0, 1).Label(label).Style(style.Width(width), style.Height(20), style.NoShrink(true), style.TextColor(theme.Accent))
	if disabled != nil {
		el.Disabled(disabled).Style(style.Opacity(func() float32 { return pick(disabled(), float32(0.5), float32(1)) }))
	}
	el.Tooltip(func() string { return fmt.Sprintf("%s %d%%", label, int(math.Round(value.Get()*100))) })
	return el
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

func stemMixerPopover(store *appstate.Store, theme uikit.Theme) {
	panel := ui.Column().Style(style.Position(style.Absolute), style.Right(150), style.Bottom(72), style.Width(260), style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(theme.Radius.LG), style.Padding(10), style.Gap(8), style.Shadow(theme.Shadow)).Label(tr(store, "a11y.stemMixer"))
	row := func(label string, render func()) {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text(label).Style(style.Width(92), style.FontSize(12), style.TextColor(theme.TextDim), style.SingleLine(true))
			render()
		})
	}
	panel.Children(func() {
		row(tr(store, "stems.vocals"), func() {
			stemLevelRow(store, theme, tr(store, "stems.vocals"), lucideMicVocal, func(l model.StemLevels) float32 { return l.Vocals }, func(l *model.StemLevels, v float32) { l.Vocals = v }, 4, 78, nil)
		})
		row(tr(store, "stems.accompaniment"), func() { accompanimentStemSlider(store, theme) })
		ui.Show(func() bool {
			mode := store.Playback.Get().StemMode
			return stemAvailable(store) && mode != nil && *mode == model.StemModeFour
		}, func() {
			row(tr(store, "stems.drums"), func() {
				stemLevelRow(store, theme, tr(store, "stems.drums"), lucideDrum, func(l model.StemLevels) float32 { return l.Drums }, func(l *model.StemLevels, v float32) { l.Drums = v }, 4, 78, nil)
			})
			row(tr(store, "stems.bass"), func() {
				stemLevelRow(store, theme, tr(store, "stems.bass"), lucideGuitar, func(l model.StemLevels) float32 { return l.Bass }, func(l *model.StemLevels, v float32) { l.Bass = v }, 4, 78, nil)
			})
			row(tr(store, "stems.other"), func() {
				stemLevelRow(store, theme, tr(store, "stems.other"), lucideAudioWaveform, func(l model.StemLevels) float32 { return l.Other }, func(l *model.StemLevels, v float32) { l.Other = v }, 4, 78, nil)
			})
		})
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

func keyTempoPopover(store *appstate.Store, theme uikit.Theme) {
	panel := ui.Column().Style(style.Position(style.Absolute), style.Right(150), style.Bottom(72), style.MinWidth(195), style.Width(style.Auto), style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(theme.Radius.XL), style.Padding(8), style.Gap(5), style.Shadow(theme.Shadow)).Label(tr(store, "a11y.keyTempoControls"))
	panel.Children(func() {
		keyStepperRow(store, theme, tr(store, "player.key"), tr(store, "player.lowerKey"), tr(store, "player.raiseKey"), tr(store, "player.resetKey"), func() string { return fmt.Sprintf("%+d st", store.PitchSemitones.Get()) }, func() bool { return store.PitchSemitones.Get() != 0 },
			func() bool { return store.PitchSemitones.Get() <= audio.MinPitchSemitones }, func() { setPitch(store, store.PitchSemitones.Peek()-1) },
			func() bool { return store.PitchSemitones.Get() >= audio.MaxPitchSemitones }, func() { setPitch(store, store.PitchSemitones.Peek()+1) },
			func() { setPitch(store, 0) })
		keyStepperRow(store, theme, tr(store, "player.tempo"), tr(store, "player.decreaseTempo"), tr(store, "player.increaseTempo"), tr(store, "player.resetTempo"), func() string { return fmt.Sprintf("%.2f×", store.TempoRatio.Get()) }, func() bool { return math.Abs(float64(store.TempoRatio.Get()-1)) > 0.004 },
			func() bool { return store.TempoRatio.Get() <= audio.MinTempoRate }, func() { setTempo(store, store.TempoRatio.Peek()-audio.TempoStep) },
			func() bool { return store.TempoRatio.Get() >= audio.MaxTempoRate }, func() { setTempo(store, store.TempoRatio.Peek()+audio.TempoStep) },
			func() { setTempo(store, 1) })
	})
}

func keyStepperRow(store *appstate.Store, theme uikit.Theme, label, decreaseLabel, increaseLabel, resetLabel string, value func() string, changed func() bool, decreaseDisabled func() bool, decrease func(), increaseDisabled func() bool, increase func(), reset func()) {
	row := ui.Row().Style(style.Height(26), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8))
	row.Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(theme.TextDim))
		controls := ui.Row().Style(style.Align(style.Center), style.Gap(2), style.NoShrink(true))
		controls.Children(func() {
			keyStepButton(theme, decreaseLabel, "−", decreaseDisabled, decrease)
			ui.Text(value).Style(style.MinWidth(52), style.TextAlign(style.Center), style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(func() style.Color { return pick(changed(), theme.Accent, theme.Text) }))
			keyStepButton(theme, increaseLabel, "+", increaseDisabled, increase)
			keyStepButton(theme, resetLabel, "↺", func() bool { return !changed() }, reset)
		})
	})
}

func keyStepButton(theme uikit.Theme, label, text string, disabled func() bool, onClick func()) ui.Element {
	return uikit.Button(theme, text, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: label, Tooltip: label, Disabled: disabled, OnClick: onClick})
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
