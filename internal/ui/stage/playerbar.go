package stage

import (
	"context"
	"fmt"
	"math"
	"strings"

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

const (
	playbackOuterPadding          float32 = 16
	playbackZoneGap               float32 = 10
	playbackLeftWidth             float32 = 152
	transportSmallWidth           float32 = 33
	transportPlayWidth            float32 = 36
	transportGap                  float32 = 8
	playbackCenterGap             float32 = 10
	playbackSeekMinWidth          float32 = 110
	playbackSeekTimeWidth         float32 = 32
	playbackSeekGap               float32 = 5
	playbackSeekRailMinWidth      float32 = 20
	playbackActionWidth           float32 = 44
	playbackSliderWidth           float32 = 64
	playbackSliderGap             float32 = 6
	playbackStemGroupGap          float32 = 8
	playbackRightZoneGap          float32 = 4
	playbackStemExpandWidth       float32 = 24
	playbackKeySummaryMinBarWidth float32 = 992
)

func playbackTransportWidth() float32 {
	return transportSmallWidth*2 + transportPlayWidth + transportGap*2
}

func playbackCenterMinWidth() float32 {
	return playbackTransportWidth() + playbackCenterGap + playbackSeekMinWidth
}

func playbackInlineControlWidth() float32 {
	return playbackActionWidth + playbackSliderGap + playbackSliderWidth
}

func playbackStemControlsWidth() float32 {
	return playbackInlineControlWidth()*2 + playbackStemGroupGap
}

func playbackSoundControlsWidth() float32 {
	return playbackActionWidth*2 + playbackStemControlsWidth() + playbackInlineControlWidth() + playbackRightZoneGap*3
}

func playbackBarFixedMinWidth() float32 {
	return playbackOuterPadding*2 + playbackLeftWidth + playbackZoneGap*2 + playbackCenterMinWidth() + playbackSoundControlsWidth()
}

// PlaybackBar is the bottom transport, seek and sound-control bar.
func PlaybackBar(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	stemOpen := ui.NewSignal(false)
	keyOpen := ui.NewSignal(false)
	root := ui.Box().Style(
		style.Width(style.Fill), style.Height(86), style.MinHeight(86), style.Position(style.Relative),
		style.Background(theme.Sidebar), style.Padding(0, playbackOuterPadding), style.NoShrink(true),
	).Label("Playback bar")
	barSize := root.Size()
	root.Children(func() {
		row := ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Gap(playbackZoneGap))
		row.Children(func() {
			NowPlayingInfo(store)
			center := ui.Row().Style(style.Grow(1), style.MinWidth(playbackCenterMinWidth()), style.Align(style.Center), style.Gap(playbackCenterGap))
			center.Children(func() {
				PlayControls(store)
				SeekBar(store)
			})
			SoundControls(store, stemOpen, keyOpen, func() float32 { return barSize.Get().Width })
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
		store.Waveform.Set(nil)
		store.RunValue("Load waveform", func(ctx context.Context) (any, error) {
			return store.Services.Audio.Waveform(ctx, songID, 180)
		}, func(value any) {
			if waveform, ok := value.(model.WaveformData); ok && len(waveform.Peaks) != 0 {
				copy := waveform
				store.Waveform.Set(&copy)
			}
		})
	})
}

// NowPlayingInfo shows the loaded song in the exact compact playback-bar form.
func NowPlayingInfo(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	root := ui.Row().Style(style.Width(playbackLeftWidth), style.MinWidth(playbackLeftWidth), style.MaxWidth(playbackLeftWidth), style.NoShrink(true), style.Align(style.Center), style.Gap(9.75), style.Overflow(style.ClipX)).Label("Now playing")
	root.Children(func() {
		ui.DynamicOn(func() string {
			version := coverCacheVersion.Get()
			if song := store.CurrentSong.Get(); song != nil {
				return song.Hash + fmt.Sprint(version)
			}
			if id := store.Playback.Get().SongID; id != nil {
				return *id
			}
			return ""
		}, func(songID string) {
			if songID == "" {
				ui.Text("OpenKara").Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextDim), style.MaxLines(1))
				return
			}
			if bitmap := coverBitmap(store, store.CurrentSong.Peek(), model.CoverArtThumb); bitmap != nil {
				frame := ui.Box().Style(
					style.Width(39), style.Height(39), style.NoShrink(true), style.Radius(10), style.Overflow(style.Clip),
					style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.82)), style.Background(theme.SurfaceMuted),
				)
				frame.Children(func() {
					ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(style.Fill), style.Height(style.Fill)).Label("Cover art")
				})
			}
			column := ui.Column().Style(style.Grow(1), style.Gap(1), style.MinWidth(0))
			column.Children(func() {
				ui.Text(func() string {
					if song := store.CurrentSong.Get(); song != nil {
						return stringOr(song.Title, "Unknown title")
					}
					return "Unknown title"
				}).Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.SingleLine(true), style.MinWidth(0))
				ui.Text(func() string {
					if song := store.CurrentSong.Get(); song != nil {
						return stringOr(song.Artist, "Unknown artist")
					}
					return "Unknown artist"
				}).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.SingleLine(true), style.MinWidth(0))
			})
		})
	})
	return root
}

func ghostTransportButton(theme uikit.Theme, label string, icon uikit.IconName, disabled bool, onClick func()) ui.Element {
	button := ui.Button("").Label(label).Tooltip(label).Style(
		style.Width(33), style.MinWidth(33), style.Height(33), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
		style.Radius(theme.Radius.Circle), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.ControlPrimary), style.Opacity(0.8),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text), style.Opacity(1)),
	)
	if disabled {
		button.Disabled(true)
	}
	button.OnClick(onClick)
	button.Children(func() {
		uikit.Icon(icon, 20).Style(style.TextColor(theme.ControlPrimary))
	})
	return button
}

// PlayControls contains previous, play/pause and next transport buttons.
func PlayControls(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(transportGap), style.NoShrink(true)).Label("Playback controls")
	row.Children(func() {
		prevOK := false
		nextOK := false
		if store.Services != nil && store.Services.Audio != nil {
			_, prevOK = store.Services.Audio.(audioPrev)
			_, nextOK = store.Services.Audio.(audioNext)
		}
		ghostTransportButton(theme, "Previous track", uikit.IconPrevious, !prevOK, func() { changeTrack(store, true) })

		play := ui.Button("").Tooltip(func() string {
			if store.Playback.Get().IsPlaying {
				return "Pause"
			}
			return "Play"
		}).Style(
			style.Width(36), style.MinWidth(36), style.Height(36), style.MinHeight(36), style.Padding(0),
			style.Justify(style.Center), style.Align(style.Center), style.Radius(theme.Radius.Circle),
			style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg),
			style.Shadow(style.BoxShadow{Y: 10, Blur: 24, Color: style.RGBA(0, 0, 0, 0.22)}),
			style.Hover(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.10)), style.Shadow(style.BoxShadow{Y: 14, Blur: 28, Color: style.RGBA(0, 0, 0, 0.28)})),
		)
		play.Label(func() string {
			if store.Playback.Get().IsPlaying {
				return "Pause"
			}
			return "Play"
		})
		play.Disabled(func() bool { return store.Playback.Get().State == model.PlaybackLoading })
		play.OnClick(store.TogglePlayback)
		play.Children(func() {
			ui.Show(func() bool { return store.Playback.Get().State == model.PlaybackLoading }, func() {
				uikit.Spinner(theme).Style(style.Width(16), style.Height(16), style.TextColor(theme.ControlPrimaryFg))
			}, func() {
				ui.Show(func() bool { return store.Playback.Get().IsPlaying }, func() {
					uikit.Icon(uikit.IconPause, 16).Style(style.TextColor(theme.ControlPrimaryFg))
				}, func() {
					uikit.Icon(uikit.IconPlay, 16).Style(style.TextColor(theme.ControlPrimaryFg), style.Margin(0, 0, 0, 1))
				})
			})
		})

		ghostTransportButton(theme, "Next track", uikit.IconNext, !nextOK, func() { changeTrack(store, false) })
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

// SeekBar renders the slim waveform rail with elapsed and duration labels inline.
func SeekBar(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	var bounds ui.Rect
	dragging := false
	dragFraction := float64(0)
	root := ui.Row().Style(style.Grow(1), style.MinWidth(playbackSeekMinWidth), style.Align(style.Center), style.Gap(playbackSeekGap), style.FontSize(11), style.TextColor(theme.TextDim), style.Overflow(style.ClipX)).Label("Seek bar")
	root.Children(func() {
		ui.Text(func() string { return formatMS(store.Playback.Get().PositionMS) }).Style(style.Width(playbackSeekTimeWidth), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(11), style.TextColor(theme.TextDim), style.SingleLine(true), style.MinWidth(0))
		rail := ui.Box().Style(
			style.Grow(1), style.MinWidth(playbackSeekRailMinWidth), style.Height(4.875), style.Radius(theme.Radius.Pill), style.Background(theme.Border), style.Overflow(style.Clip),
			style.Position(style.Relative), style.Cursor(style.CursorPointer),
		).Label("Seek waveform").Group().Focusable().Role(ui.RoleSlider)
		rail.Draw(func(p *ui.Painter, r ui.Rect) {
			bounds = r
			drawSeekRail(p, r, store, theme, dragging, dragFraction)
		})
		rail.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods != 0 {
				return false
			}
			snapshot := store.Playback.Peek()
			if snapshot.DurationMS == nil {
				return false
			}
			duration := int64(*snapshot.DurationMS)
			position := int64(snapshot.PositionMS)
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
			position = max(0, min(position, duration))
			store.Seek(uint64(position))
			return true
		})
		rail.OnPointer(func(ev ui.PointerEvent) {
			fraction := clamp01(float64(ev.X / mathMax(bounds.W, 1)))
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				dragging = true
				dragFraction = fraction
				rail.Repaint()
			case ui.PointerMove:
				if dragging {
					dragFraction = fraction
					rail.Repaint()
				}
			case ui.PointerRelease, ui.PointerCancel:
				if dragging {
					dragFraction = fraction
					dragging = false
					if ev.Kind == ui.PointerRelease {
						seekToFraction(store, float32(dragFraction)*bounds.W, bounds.W)
					}
					rail.Repaint()
				}
			}
		})
		ui.Effect(func() {
			store.Playback.Get()
			store.Waveform.Get()
			rail.Repaint()
		})
		ui.Text(func() string {
			if duration := store.Playback.Get().DurationMS; duration != nil {
				return formatMS(*duration)
			}
			return "0:00"
		}).Style(style.Width(playbackSeekTimeWidth), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(11), style.TextColor(theme.TextDim), style.SingleLine(true), style.MinWidth(0))
	})
	return root
}

func drawSeekRail(p *ui.Painter, r ui.Rect, store *uistate.AppStore, theme uikit.Theme, dragging bool, dragFraction float64) {
	p.Clip(r, r.H/2, func() {
		snapshot := store.Playback.Peek()
		progress := float64(0)
		if snapshot.DurationMS != nil && *snapshot.DurationMS > 0 {
			progress = clamp01(float64(snapshot.PositionMS) / float64(*snapshot.DurationMS))
		}
		if dragging {
			progress = dragFraction
		}
		if waveform := store.Waveform.Peek(); waveform != nil && len(waveform.Peaks) > 0 {
			peaks := waveform.Peaks
			barWidth := r.W / float32(len(peaks))
			midY := r.Y + r.H/2
			maxBarHeight := r.H / 2
			for i, peak := range peaks {
				barHeight := mathMax(1, float32(clamp01(float64(peak)))*maxBarHeight)
				x := r.X + float32(i)*barWidth
				w := mathMin(mathMax(1, barWidth-0.5), r.X+r.W-x)
				if w <= 0 {
					continue
				}
				p.Fill(ui.Rect{X: x, Y: midY - barHeight, W: w, H: barHeight * 2}, style.RGBA(255, 255, 255, 0.25), 0)
			}
		}
		fillColor := theme.TextDim
		if dragging || p.Hovered() {
			fillColor = theme.ControlPrimary
		}
		fillW := r.W * float32(progress)
		if fillW > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, fillColor, r.H/2)
		}
		if dragging || p.Hovered() {
			x := r.X + fillW
			p.Fill(ui.Rect{X: x - 4.875, Y: r.Y + r.H/2 - 4.875, W: 9.75, H: 9.75}, theme.ControlPrimary, 4.875)
		}
	})
}

func seekToFraction(store *uistate.AppStore, x, width float32) {
	snapshot := store.Playback.Peek()
	if snapshot.DurationMS == nil || *snapshot.DurationMS == 0 || width <= 0 {
		return
	}
	fraction := math.Max(0, math.Min(1, float64(x/width)))
	store.Seek(uint64(fraction * float64(*snapshot.DurationMS)))
}

func mathMax(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

func mathMin(a, b float32) float32 {
	if a < b {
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

type playbackIcon struct {
	svg   *ui.SVG
	uikit uikit.IconName
}

func playbackActionButton(theme uikit.Theme, label string, icon playbackIcon, onClick func(), active func() bool, disabled func() bool, summary func() string) ui.Element {
	if active == nil {
		active = func() bool { return false }
	}
	if disabled == nil {
		disabled = func() bool { return false }
	}
	if summary == nil {
		summary = func() string { return "" }
	}
	fg := func() style.Color {
		if disabled() {
			return theme.TextDimmer
		}
		if summary() != "" {
			return theme.Accent
		}
		if active() {
			if label == "Queue" {
				return theme.Accent
			}
			return theme.ControlPrimary
		}
		return theme.TextDim
	}
	button := ui.Button("").Label(label).Tooltip(label).Style(
		style.Width(func() style.Length {
			if summary() != "" {
				return style.Auto
			}
			return 44
		}),
		style.MinWidth(44), style.Height(44), style.MinHeight(44), style.Padding(0, 10), style.Gap(6),
		style.Justify(style.Center), style.Align(style.Center), style.Radius(14), style.BorderWidth(0),
		style.Background(func() style.Color {
			if summary() != "" {
				return theme.Accent.Alpha(0.12)
			}
			if active() {
				return theme.SelectedBg
			}
			return style.Transparent
		}),
		style.TextColor(fg),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
	)
	button.Disabled(disabled)
	button.OnClick(onClick)
	button.Children(func() {
		if icon.svg != nil {
			uikit.SvgIcon(icon.svg, 18).Style(style.TextColor(fg))
		} else {
			uikit.Icon(icon.uikit, 18).Style(style.TextColor(fg))
		}
		ui.Text(summary).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.TextColor(fg), style.SingleLine(true), style.MinWidth(0))
	})
	return button
}

func queuePlaybackButton(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	button := playbackActionButton(theme, "Queue", playbackIcon{svg: lucideSVG(`<path d="M16 5H3"/><path d="M11 12H3"/><path d="M11 19H3"/><path d="M21 16V5"/><circle cx="18" cy="16" r="3"/>`)}, func() {
		store.QueueOpen.Set(!store.QueueOpen.Peek())
	}, store.QueueOpen.Get, nil, nil)
	button.Style(style.Position(style.Relative))
	button.Children(func() {
		ui.Show(func() bool { return len(store.Queue.Get()) > 0 }, func() {
			badge := ui.Row().Style(
				style.Position(style.Absolute), style.Left(25), style.Top(8), style.Height(14), style.MinWidth(14),
				style.Padding(0, 3), style.Justify(style.Center), style.Align(style.Center), style.Radius(theme.Radius.Pill),
				style.Background(theme.BorderLight),
			)
			badge.Children(func() {
				ui.Text(func() string {
					count := len(store.Queue.Get())
					if count > 99 {
						return "99+"
					}
					return fmt.Sprintf("%d", count)
				}).Style(style.FontSize(9), style.FontWeight(style.Semibold), style.LineHeight(1), style.TextColor(theme.Text))
			})
		})
	})
	return button
}

// SoundControls contains queue, key/tempo, stem and master-volume controls.
func SoundControls(store *uistate.AppStore, stemOpen, keyOpen *ui.Signal[bool], width func() float32) ui.Element {
	theme := themeFor(store)
	root := ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(playbackRightZoneGap)).Label("Sound controls")
	lastAudible := float32(1)
	root.Children(func() {
		queuePlaybackButton(store, theme)
		keyTempoTrigger(store, theme, stemOpen, keyOpen, width)
		stemVolumeControls(store, theme, stemOpen)

		master := ui.Row().Style(style.Align(style.Center), style.Gap(playbackSliderGap), style.NoShrink(true))
		master.Children(func() {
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
			masterMuteButton(store, theme, toggleMute)
			volume := ui.NewSignal(float64(store.Playback.Peek().Volume))
			bindSliderToValue(volume, func() float32 { return store.Playback.Get().Volume }, func(v float32) { store.SetVolume(v) })
			audioLevelSlider(theme, volume, "Master volume", playbackSliderWidth, nil)
		})
	})
	return root
}

func masterMuteButton(store *uistate.AppStore, theme uikit.Theme, toggleMute func()) {
	muted := func() bool { return store.Playback.Get().Volume <= 0.001 }
	fg := func() style.Color {
		if muted() {
			return theme.TextDimmer
		}
		return theme.ControlPrimary
	}
	button := ui.Button("").Label(func() string {
		if muted() {
			return "Unmute"
		}
		return "Mute"
	}).Tooltip(func() string {
		if muted() {
			return "Unmute"
		}
		return "Mute"
	}).Style(
		style.Width(44), style.MinWidth(44), style.Height(44), style.MinHeight(44), style.Padding(0),
		style.Justify(style.Center), style.Align(style.Center), style.Radius(14), style.BorderWidth(0),
		style.Background(style.Transparent), style.TextColor(fg),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
	)
	button.OnClick(toggleMute)
	button.Children(func() {
		ui.Show(muted, func() {
			uikit.Icon(uikit.IconMute, 18).Style(style.TextColor(fg))
		}, func() {
			uikit.Icon(uikit.IconVolume, 18).Style(style.TextColor(fg))
		})
	})
}

func keyTempoTrigger(store *uistate.AppStore, theme uikit.Theme, stemOpen, keyOpen *ui.Signal[bool], width func() float32) {
	playbackActionButton(theme, "Key and tempo", playbackIcon{svg: lucideKeyboardMusic}, func() {
		next := !keyOpen.Peek()
		keyOpen.Set(next)
		if next {
			stemOpen.Set(false)
		}
	}, keyOpen.Get, func() bool {
		snapshot := store.Playback.Get()
		return snapshot.SongID == nil || isYouTubeSongID(*snapshot.SongID)
	}, func() string {
		if width != nil && width() < playbackKeySummaryMinBarWidth {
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
}

func stemAvailable(store *uistate.AppStore) bool {
	snapshot := store.Playback.Get()
	return snapshot.HasStems && (snapshot.SongID == nil || !isYouTubeSongID(*snapshot.SongID))
}

func stemMuteButton(theme uikit.Theme, label string, icon *ui.SVG, audible func() bool, disabled func() bool, onClick func()) {
	if disabled == nil {
		disabled = func() bool { return false }
	}
	fg := func() style.Color {
		if disabled() || !audible() {
			return theme.TextDimmer
		}
		return theme.ControlPrimary
	}
	button := ui.Button("").Label(func() string {
		if audible() {
			return label + " mute"
		}
		return label + " unmute"
	}).Tooltip(func() string {
		if audible() {
			return "Mute " + label
		}
		return "Unmute " + label
	}).Style(
		style.Width(44), style.MinWidth(44), style.Height(44), style.MinHeight(44), style.Padding(0),
		style.Justify(style.Center), style.Align(style.Center), style.Radius(14), style.BorderWidth(0),
		style.Background(style.Transparent), style.TextColor(fg),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
	)
	button.Disabled(disabled)
	button.OnClick(onClick)
	button.Children(func() {
		uikit.SvgIcon(icon, 18).Style(style.TextColor(fg))
	})
}

func stemVolumeControls(store *uistate.AppStore, theme uikit.Theme, stemOpen *ui.Signal[bool]) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(playbackStemGroupGap), style.NoShrink(true)).Label("Stem volume controls")
	row.Children(func() {
		stemSlider(store, theme, "Vocals", lucideMicVocal, func(l model.StemLevels) float32 { return l.Vocals }, func(l *model.StemLevels, v float32) { l.Vocals = v })
		accompanimentStemSlider(store, theme)
		ui.Show(func() bool {
			mode := store.Playback.Get().StemMode
			return stemAvailable(store) && mode != nil && *mode == model.StemModeFour
		}, func() {
			button := ui.Button("").Label("Expand stems").Tooltip("Expand stems").Style(
				style.Width(playbackStemExpandWidth), style.Height(24), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
				style.Radius(theme.Radius.Circle), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDimmer),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.ControlPrimary)),
			)
			button.OnClick(func() { stemOpen.Set(!stemOpen.Peek()) })
			button.Children(func() {
				uikit.Icon(uikit.IconChevronDown, 12).Style(style.TextColor(theme.TextDimmer), style.Rotate(func() float32 {
					if stemOpen.Get() {
						return 180
					}
					return 0
				}))
			})
		})
	})
}

func stemSlider(store *uistate.AppStore, theme uikit.Theme, label string, icon *ui.SVG, read func(model.StemLevels) float32, write func(*model.StemLevels, float32)) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(playbackSliderGap), style.NoShrink(true))
	row.Children(func() {
		lastAudible := float32(1)
		stemMuteButton(theme, label, icon, func() bool { return read(store.StemLevels.Get()) > 0.001 }, func() bool { return !stemAvailable(store) }, func() {
			levels := store.StemLevels.Peek()
			if read(levels) > 0.001 {
				lastAudible = read(levels)
				write(&levels, 0)
			} else {
				if lastAudible <= 0 {
					lastAudible = 1
				}
				write(&levels, lastAudible)
			}
			setStemLevels(store, levels)
		})
		value := ui.NewSignal(float64(read(store.StemLevels.Peek())))
		bindSliderToValue(value, func() float32 { return read(store.StemLevels.Get()) }, func(v float32) {
			levels := store.StemLevels.Peek()
			write(&levels, v)
			setStemLevels(store, levels)
		})
		audioLevelSlider(theme, value, label, playbackSliderWidth, func() bool { return !stemAvailable(store) })
	})
}

func accompanimentValue(levels model.StemLevels, mode model.StemMode) float32 {
	if mode == model.StemModeTwo {
		return levels.Accompaniment
	}
	return float32(math.Max(float64(levels.Drums), math.Max(float64(levels.Bass), float64(levels.Other))))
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

func currentStemMode(store *uistate.AppStore) model.StemMode {
	if mode := store.Playback.Peek().StemMode; mode != nil {
		return *mode
	}
	return model.StemModeTwo
}

func accompanimentStemSlider(store *uistate.AppStore, theme uikit.Theme) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(playbackSliderGap), style.NoShrink(true))
	row.Children(func() {
		previous := [3]float32{1, 1, 1}
		stemMuteButton(theme, "Accompaniment", lucideMusic, func() bool {
			return accompanimentValue(store.StemLevels.Get(), currentStemMode(store)) > 0.001
		}, func() bool { return !stemAvailable(store) }, func() {
			levels := store.StemLevels.Peek()
			mode := currentStemMode(store)
			current := accompanimentValue(levels, mode)
			if current > 0.001 {
				previous = [3]float32{levels.Drums, levels.Bass, levels.Other}
				levels.Drums, levels.Bass, levels.Other = 0, 0, 0
			} else {
				levels.Drums, levels.Bass, levels.Other = previous[0], previous[1], previous[2]
			}
			setStemLevels(store, levels)
		})
		value := ui.NewSignal(float64(accompanimentValue(store.StemLevels.Peek(), currentStemMode(store))))
		bindSliderToValue(value, func() float32 {
			return accompanimentValue(store.StemLevels.Get(), currentStemMode(store))
		}, func(v float32) {
			levels := store.StemLevels.Peek()
			setAccompanimentValue(&levels, currentStemMode(store), v)
			setStemLevels(store, levels)
		})
		audioLevelSlider(theme, value, "Accompaniment", playbackSliderWidth, func() bool { return !stemAvailable(store) })
	})
}

func audioLevelSlider(theme uikit.Theme, value *ui.Signal[float64], label string, width float32, disabled func() bool) ui.Element {
	el := ui.SliderBase(value, 0, 1).Style(style.Width(width), style.Height(20), style.NoShrink(true), style.Opacity(func() float32 {
		if disabled != nil && disabled() {
			return 0.5
		}
		return 1
	})).Label(label)
	if disabled != nil {
		el.Disabled(disabled)
	}
	el.Tooltip(func() string { return fmt.Sprintf("%s %d%%", label, int(math.Round(value.Get()*100))) })
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		fraction := float32(clamp01(value.Peek()))
		trackH := float32(4)
		x := r.X + 5
		y := r.Y + r.H/2 - trackH/2
		w := r.W - 10
		trackColor := theme.Border
		thumbColor := theme.ControlPrimary
		if p.Hovered() || p.Pressed() {
			trackColor = theme.ControlPrimary.Mix(theme.Border, 0.28)
			thumbColor = theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.12)
		}
		p.Fill(ui.Rect{X: x, Y: y, W: w, H: trackH}, trackColor, trackH/2)
		centerX := x + fraction*w
		if p.Hovered() || p.Pressed() {
			p.Fill(ui.Rect{X: centerX - 9, Y: r.Y + r.H/2 - 9, W: 18, H: 18}, style.RGBA(255, 255, 255, 0.08), 9)
		}
		p.Fill(ui.Rect{X: centerX - 5, Y: r.Y + r.H/2 - 5, W: 10, H: 10}, thumbColor, 5)
	})
	ui.Effect(func() {
		value.Get()
		el.Repaint()
	})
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

func stemMixerPopover(store *uistate.AppStore, theme uikit.Theme, open *ui.Signal[bool]) {
	panel := ui.Column().Style(
		style.Position(style.Absolute), style.Right(150), style.Bottom(66), style.Width(style.Auto),
		style.Background(theme.Sidebar.Alpha(0.94)), style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.85)),
		style.Radius(theme.Radius.LG), style.Padding(13), style.Gap(6.5), style.Shadow(style.BoxShadow{Y: 20, Blur: 40, Color: style.RGBA(0, 0, 0, 0.32)}),
	).Label("Stem mixer")
	panel.Children(func() {
		popupStemRow(store, theme, "Drums", lucideDrum, func(l model.StemLevels) float32 { return l.Drums }, func(l *model.StemLevels, v float32) { l.Drums = v })
		popupStemRow(store, theme, "Bass", lucideGuitar, func(l model.StemLevels) float32 { return l.Bass }, func(l *model.StemLevels, v float32) { l.Bass = v })
		popupStemRow(store, theme, "Other", lucideAudioWaveform, func(l model.StemLevels) float32 { return l.Other }, func(l *model.StemLevels, v float32) { l.Other = v })
	})
}

func popupStemRow(store *uistate.AppStore, theme uikit.Theme, label string, icon *ui.SVG, read func(model.StemLevels) float32, write func(*model.StemLevels, float32)) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(6.5))
	row.Children(func() {
		lastAudible := float32(1)
		stemMuteButton(theme, label, icon, func() bool { return read(store.StemLevels.Get()) > 0.001 }, nil, func() {
			levels := store.StemLevels.Peek()
			if read(levels) > 0.001 {
				lastAudible = read(levels)
				write(&levels, 0)
			} else {
				if lastAudible <= 0 {
					lastAudible = 1
				}
				write(&levels, lastAudible)
			}
			setStemLevels(store, levels)
		})
		value := ui.NewSignal(float64(read(store.StemLevels.Peek())))
		bindSliderToValue(value, func() float32 { return read(store.StemLevels.Get()) }, func(v float32) {
			levels := store.StemLevels.Peek()
			write(&levels, v)
			setStemLevels(store, levels)
		})
		audioLevelSlider(theme, value, label, 104, nil)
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
		style.Position(style.Absolute), style.Right(170), style.Bottom(66), style.MinWidth(195), style.Width(style.Auto),
		style.Background(theme.Sidebar.Alpha(0.94)), style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.85)),
		style.Radius(theme.Radius.XL), style.Padding(9.75), style.Gap(4.875), style.Shadow(theme.Shadow),
	).Label("Key and tempo controls")
	panel.Children(func() {
		keyStepperRow(store, theme, "Key", func() string { return fmt.Sprintf("%+d st", store.PitchSemitones.Get()) }, func() bool { return store.PitchSemitones.Get() != 0 },
			func() bool { return store.PitchSemitones.Get() <= -6 }, func() { setPitch(store, store.PitchSemitones.Peek()-1) },
			func() bool { return store.PitchSemitones.Get() >= 6 }, func() { setPitch(store, store.PitchSemitones.Peek()+1) },
			func() bool { return store.PitchSemitones.Get() == 0 }, func() { setPitch(store, 0) })
		keyStepperRow(store, theme, "Tempo", func() string { return fmt.Sprintf("%.2f×", store.TempoRatio.Get()) }, func() bool { return math.Abs(float64(store.TempoRatio.Get()-1)) > 0.004 },
			func() bool { return store.TempoRatio.Get() <= 0.5 }, func() { setTempo(store, store.TempoRatio.Peek()-0.05) },
			func() bool { return store.TempoRatio.Get() >= 1.5 }, func() { setTempo(store, store.TempoRatio.Peek()+0.05) },
			func() bool { return math.Abs(float64(store.TempoRatio.Get()-1)) <= 0.004 }, func() { setTempo(store, 1) })
	})
}

func keyStepperRow(store *uistate.AppStore, theme uikit.Theme, label string, value func() string, changed func() bool, decreaseDisabled func() bool, decrease func(), increaseDisabled func() bool, increase func(), resetDisabled func() bool, reset func()) {
	row := ui.Row().Style(style.Height(26), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(13))
	row.Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(theme.TextDim))
		controls := ui.Row().Style(style.Align(style.Center), style.Gap(4.875), style.NoShrink(true))
		controls.Children(func() {
			stepper := ui.Row().Style(style.Align(style.Center), style.Padding(1.625), style.Radius(10), style.Background(theme.GhostHover))
			stepper.Children(func() {
				keyStepButton(theme, "Decrease "+label, lucideMinus, decreaseDisabled, decrease)
				ui.Text(value).Style(style.Width(55.25), style.TextAlign(style.Center), style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(func() style.Color {
					if changed() {
						return theme.Accent
					}
					return theme.Text
				}))
				keyStepButton(theme, "Increase "+label, lucidePlus, increaseDisabled, increase)
			})
			keyStepButton(theme, "Reset "+label, lucideRotateCcw, resetDisabled, reset)
		})
	})
}

func keyStepButton(theme uikit.Theme, label string, icon *ui.SVG, disabled func() bool, onClick func()) ui.Element {
	button := ui.Button("").Label(label).Tooltip(label).Style(
		style.Width(22.75), style.Height(22.75), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
		style.Radius(8), style.Background(style.Transparent), style.TextColor(theme.TextDim),
		style.Hover(style.Background(theme.Hover), style.TextColor(theme.Text)),
		style.Opacity(func() float32 {
			if disabled() {
				return 0.35
			}
			return 1
		}),
	)
	button.Disabled(disabled)
	button.OnClick(onClick)
	button.Children(func() { uikit.SvgIcon(icon, 14).Style(style.TextColor(theme.TextDim)) })
	return button
}

func setPitch(store *uistate.AppStore, semitones int8) {
	semitones = int8(math.Max(-6, math.Min(6, float64(semitones))))
	if store.Services == nil || store.Services.Audio == nil {
		store.PitchSemitones.Set(semitones)
		return
	}
	updatePlayback(store, "Set pitch", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetPitchSemitones(ctx, semitones)
	})
}

func setTempo(store *uistate.AppStore, rate float32) {
	rate = float32(math.Max(0.5, math.Min(1.5, float64(rate))))
	rate = float32(math.Round(float64(rate)*100) / 100)
	if store.Services == nil || store.Services.Audio == nil {
		store.TempoRatio.Set(rate)
		return
	}
	updatePlayback(store, "Set tempo", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return store.Services.Audio.SetTempoRate(ctx, rate)
	})
}
