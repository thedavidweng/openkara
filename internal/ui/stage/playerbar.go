package stage

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
			if song := store.CurrentSong.Get(); song != nil {
				return song.Hash
			}
			return snapshotSongID(store.Playback.Get())
		}, func(songID string) {
			if songID == "" {
				ui.Text("OpenKara").Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextDim), style.MaxLines(1))
				return
			}
			ui.Box().Style(style.Width(40), style.Height(40), style.NoShrink(true), style.Radius(8), style.Background(theme.SurfaceMuted), style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip)).Children(func() {
				ui.DynamicOn(func() *ui.Bitmap {
					return store.CoverBitmap(store.CurrentSong.Get(), model.CoverArtThumb)
				}, func(bitmap *ui.Bitmap) {
					if bitmap != nil {
						ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(40), style.Height(40)).Label(tr(store, "a11y.coverArt"))
					} else {
						uikit.Icon(uikit.IconMusic, 16).Style(style.TextColor(theme.TextDimmer.Alpha(0.6)))
					}
				})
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
