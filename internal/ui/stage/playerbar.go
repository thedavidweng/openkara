package stage

import (
	"context"
	"fmt"
	"math"
	"slices"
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
	soundOpen := ui.NewSignal(false)
	unmutedStems := map[string]model.StemLevels{}
	ui.Watch(func() bool { return soundAdjustable(store) }, func(adjustable, _ bool) {
		if !adjustable {
			soundOpen.Set(false)
		}
	})
	root := ui.Box().Style(style.Width(style.Fill), style.Position(style.Relative), style.Background(theme.Sidebar), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.Padding(0, playbackOuterPadding), style.NoShrink(true), uikit.Bar).Role(ui.RoleRegion).Label(tr(store, "a11y.playbackBar"))
	barSize := root.Size()
	narrow := func() bool { return barSize.Get().Width > 0 && barSize.Get().Width < 700+microphoneButtonRoom(store) }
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
					NowPlayingInfo(store).Style(style.MinWidth(40), style.NoShrink(false))
					ui.Box().Style(style.Grow(1))
					SoundControls(store, soundOpen, func() float32 { return barSize.Get().Width })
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
				SoundControls(store, soundOpen, func() float32 { return barSize.Get().Width })
			})
		})
		ui.Show(soundOpen, func() { soundPanel(store, theme, unmutedStems) })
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
	name := func() string {
		if snapshotSongID(store.Playback.Get()) == "" {
			return tr(store, "player.showLyrics")
		}
		return currentSongText(store, true)() + ", " + currentSongText(store, false)()
	}
	root := ui.Button("").Label(name).Tooltip(tr(store, "player.showLyrics")).OnClick(func() {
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

func canPlay(store *appstate.Store) bool {
	if store == nil {
		return false
	}
	return snapshotSongID(store.Playback.Get()) != "" || len(store.Queue.Get()) > 0
}

// PlayControls contains previous, play/pause and next transport buttons.
func PlayControls(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.NoShrink(true)).Label(tr(store, "a11y.playbackControls"))
	row.Children(func() {
		transportButton(theme, tr(store, "player.previous"), uikit.IconPrevious, !canChangeTrack(store, true), func() { changeTrack(store, true) })
		playButton(store, theme)
		transportButton(theme, tr(store, "player.next"), uikit.IconNext, !canChangeTrack(store, false), func() { changeTrack(store, false) })
	})
	return row
}

func playButton(store *appstate.Store, theme uikit.Theme) {
	playing := func() bool { return store.Playback.Get().IsPlaying }
	loading := func() bool { return store.Playback.Get().State == model.PlaybackLoading }
	playDisabled := func() bool { return loading() || !canPlay(store) }
	playFg := func() style.Color { return pick(playDisabled(), theme.TextDimmer, theme.ControlPrimaryFg) }
	playLabel := func() string { return pick(playing(), tr(store, "player.pause"), tr(store, "player.play")) }
	play := uikit.ShortcutTooltip(stageIconButton(playLabel, 44, 44, theme.Radius.Circle,
		style.MinWidth(44), style.MinHeight(44),
		style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg),
		style.Hover(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.10))),
		style.Disabled(style.Background(theme.SurfaceMuted), style.TextColor(theme.TextDimmer), style.Opacity(0.5), style.Cursor(style.CursorDefault)),
		uikit.Tactilely(uikit.Pearl),
	), playLabel, 0, ui.KeySpace)
	play.Disabled(playDisabled).OnClick(func() { togglePlayback(store) }).Children(func() {
		ui.Show(loading, func() {
			uikit.Spinner(theme).Style(style.Width(16), style.Height(16), style.TextColor(playFg))
		}, func() {
			ui.Show(playing, func() { uikit.Icon(uikit.IconPause, 16).Style(style.TextColor(playFg)) }, func() {
				uikit.Icon(uikit.IconPlay, 16).Style(style.TextColor(playFg), style.Margin(0, 0, 0, 1))
			})
		})
	})
}

// VideoControls are a video player's: play, seek and volume.
func VideoControls(store *appstate.Store) {
	theme := themeFor(store)
	playButton(store, theme)
	SeekBar(store)
	volumeControls(store, theme, func() bool { return true })
}

func seekTimeLabel(theme uikit.Theme, text func() string) {
	ui.Text(text).Style(style.Width(32), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(11), style.TextColor(theme.TextDim), style.SingleLine(true), style.MinWidth(0))
}

// SeekBar renders the waveform rail with elapsed and duration labels inline.
func SeekBar(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	var bounds ui.Rect
	dragging := ui.NewSignal(false)
	dragFraction := ui.NewSignal(float64(0))
	seekProgress := func() float64 {
		duration := valueOr(store.Playback.Get().DurationMS, 0)
		if duration == 0 {
			return 0
		}
		if dragging.Get() {
			return clamp01(dragFraction.Get()) * 100
		}
		return clamp01(float64(store.PlaybackPositionMS.Get())/float64(duration)) * 100
	}
	seekValue := func() string {
		duration := valueOr(store.Playback.Get().DurationMS, 0)
		elapsed := store.PlaybackPositionMS.Get()
		if dragging.Get() && duration > 0 {
			elapsed = uint64(math.Round(clamp01(dragFraction.Get()) * float64(duration)))
		}
		return fmt.Sprintf("%s / %s", formatMS(elapsed), formatMS(duration))
	}
	parts := ui.NewMemoFunc(func() []singerPart {
		doc := store.Lyrics.Get()
		if doc == nil || doc.Timing == model.LyricsTimingPlain || doc.SongID != snapshotSongID(store.Playback.Get()) {
			return nil
		}
		return singerParts(doc.Lines)
	}, slices.Equal)
	root := ui.Row().Style(style.Grow(1), style.MinWidth(110), style.Align(style.Center), style.Gap(5), style.FontSize(11), style.TextColor(theme.TextDim), style.Overflow(style.ClipX)).Label(tr(store, "a11y.seekBar"))
	root.Children(func() {
		seekTimeLabel(theme, func() string { return formatMS(store.PlaybackPositionMS.Get()) })
		rail := ui.Box().Style(style.Grow(1), style.MinWidth(20), style.Height(5), style.Radius(theme.Radius.Pill), style.Background(theme.Border), style.Overflow(style.Clip), style.Position(style.Relative), style.Cursor(style.CursorPointer), uikit.Tactilely(style.Height(18), style.Background(style.Transparent))).Label(tr(store, "a11y.seekWaveform")).Group().Focusable().Role(ui.RoleSlider).Range(0, 100, seekProgress).Value(seekValue)
		rail.Draw(func(p *ui.Painter, r ui.Rect) {
			bounds = r
			drawSeekRail(p, r, store, theme, parts.Peek(), dragging.Peek(), dragFraction.Peek())
		})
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
					dragging.Set(true)
					dragFraction.Set(fraction)
					rail.Repaint()
				}
			case ui.PointerMove:
				if dragging.Peek() {
					dragFraction.Set(fraction)
					rail.Repaint()
				}
			case ui.PointerRelease, ui.PointerCancel:
				if dragging.Peek() {
					dragFraction.Set(fraction)
					dragging.Set(false)
					if ev.Kind == ui.PointerRelease {
						if duration := store.Playback.Peek().DurationMS; duration != nil && *duration != 0 && bounds.W > 0 {
							seekTo(store, uint64(fraction*float64(*duration)))
						}
					}
					rail.Repaint()
				}
			}
		})
		ui.Effect(func() {
			store.PlaybackPositionMS.Get()
			store.Playback.Get()
			store.Waveform.Get()
			store.LyricsOffsetMs.Get()
			parts.Get()
			dragging.Get()
			dragFraction.Get()
			uikit.Tactile.Get()
			rail.Repaint()
		})
		seekTimeLabel(theme, func() string { return formatMS(valueOr(store.Playback.Get().DurationMS, 0)) })
	})
	return root
}

// drawSingerParts marks on the track when each singer of a duet sings: the
// first along its top half, the second along its bottom half.
func drawSingerParts(p *ui.Painter, track ui.Rect, store *appstate.Store, theme uikit.Theme, parts []singerPart, progress float64) {
	duration := float64(valueOr(store.Playback.Peek().DurationMS, 0))
	if duration == 0 {
		return
	}
	offset, played := float64(store.LyricsOffsetMs.Peek()), track.X+track.W*float32(progress)
	x := func(ms int64) float32 {
		return track.X + track.W*float32(clamp01((float64(ms)-offset)/duration))
	}
	for _, part := range parts {
		lane, color := ui.Rect{Y: track.Y, H: track.H / 2}, theme.LyricsSinger1
		if part.slot == model.LyricAgentSinger2 {
			lane.Y, color = track.Y+track.H/2, theme.LyricsSinger2
		}
		start, end := x(part.start), x(part.end)
		if split := max(start, min(end, played)); split > start {
			lane.X, lane.W = start, split-start
			p.Fill(lane, color, 0)
			start = split
		}
		if end > start {
			lane.X, lane.W = start, end-start
			p.Fill(lane, color.Alpha(0.5), 0)
		}
	}
}

func drawSeekRail(p *ui.Painter, r ui.Rect, store *appstate.Store, theme uikit.Theme, parts []singerPart, dragging bool, dragFraction float64) {
	progress := float64(0)
	if duration := store.Playback.Peek().DurationMS; duration != nil && *duration > 0 {
		progress = clamp01(float64(store.PlaybackPositionMS.Peek()) / float64(*duration))
	}
	if dragging {
		progress = dragFraction
	}
	if uikit.Tactile.Peek() {
		drawTactileSeekRail(p, r, store, theme, parts, progress, dragging)
		return
	}
	p.Clip(r, r.H/2, func() {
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
		drawSingerParts(p, r, store, theme, parts, progress)
		if dragging || p.Hovered() {
			x := r.X + r.W*float32(progress)
			p.Fill(ui.Rect{X: x - 5, Y: r.Y + r.H/2 - 5, W: 10, H: 10}, theme.ControlPrimary, 5)
		}
	})
}

// drawTactileSeekRail lays the waveform behind a tactile track: its peaks
// rise above and below the track, those already played in the accent.
func drawTactileSeekRail(p *ui.Painter, r ui.Rect, store *appstate.Store, theme uikit.Theme, parts []singerPart, progress float64, dragging bool) {
	track := uikit.TrackRect(r)
	if waveform := store.Waveform.Peek(); waveform != nil && len(waveform.Peaks) > 0 && track.W > 0 {
		step := max(track.W/float32(len(waveform.Peaks)), 2.5)
		count := int(track.W / step)
		midY, playedX := track.Y+track.H/2, track.X+track.W*float32(progress)
		for i := range count {
			peak := waveform.Peaks[i*len(waveform.Peaks)/count]
			h := max(1, float32(clamp01(float64(peak)))*r.H/2)
			x := track.X + float32(i)*step
			p.Fill(ui.Rect{X: x, Y: midY - h, W: step - 1, H: h * 2}, pick(x < playedX, theme.Accent.Alpha(0.38), theme.Text.Alpha(0.12)), 0.75)
		}
	}
	duration := store.Playback.Peek().DurationMS
	uikit.DrawTrack(p, r, 0, float32(progress), theme.Accent, false, false)
	p.Clip(track, track.H/2, func() { drawSingerParts(p, track, store, theme, parts, progress) })
	if duration != nil && *duration > 0 {
		uikit.DrawKnob(p, r, float32(progress), dragging || p.Hovered())
	}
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
	button := uikit.IconBtn(theme, uikit.IconQueue, tr(store, "queue.title"), func() { store.QueueOpen.Set(!store.QueueOpen.Peek()) }).Expanded(store.QueueOpen)
	letterShortcut(store, button, tr(store, "queue.title"), ui.KeyQ)
	button.Style(style.MinWidth(playbackActionWidth), style.Height(playbackActionWidth), style.Radius(12), style.Background(style.Transparent), style.TextColor(theme.TextDim), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)), style.Dynamic(func() style.Attr {
		if store.QueueOpen.Get() {
			if uikit.Tactile.Get() {
				return style.Of(style.TextColor(theme.Text), uikit.Selected)
			}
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

// letterShortcut gives button a tooltip naming its single-letter shortcut
// while those are on.
func letterShortcut[V ui.StringValue](store *appstate.Store, button ui.Element, label V, key ui.Key) {
	if store.LetterShortcuts.Peek() {
		uikit.ShortcutTooltip(button, label, 0, key)
	} else {
		button.Tooltip(label)
	}
}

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
	lastAudible := float32(1)
	volume := ui.NewSignal(float64(store.Playback.Peek().Volume))
	bindSliderToValue(volume, func() float32 { return store.Playback.Get().Volume }, func(v float32) { setMasterVolume(store, v) })
	controls := ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(4))
	controls.OnScroll(func(ev ui.ScrollEvent) bool {
		volume.Set(clamp01(volume.Peek() + volumeScroll(ev)))
		return true
	})
	controls.Children(func() {
		ui.DynamicOn(store.LetterShortcuts.Get, func(bool) {
			masterMuteButton(store, theme, func() { setMasterVolume(store, toggledMuteValue(store.Playback.Peek().Volume, &lastAudible)) })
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

func toggledMuteValue(current float32, lastAudible *float32) float32 {
	if current > 0.001 {
		*lastAudible = current
		return 0
	}
	*lastAudible = pick(*lastAudible <= 0, float32(1), *lastAudible)
	return *lastAudible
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
