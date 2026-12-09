package windows

import (
	"context"
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// MonitorManager enumerates desktop displays and owns the fullscreen audience
// window. The audience window shares AppStore in process; no IPC mirroring is
// needed.
type MonitorManager struct {
	store *uistate.AppStore

	mu             sync.Mutex
	AudienceWindow *mygo.Window
	mainWindow     *mygo.Window
	displays       func() []mygo.Display
	newWindow      func(mygo.WindowOptions) *mygo.Window
}

func (m *MonitorManager) SetMainWindow(win *mygo.Window) {
	m.mu.Lock()
	m.mainWindow = win
	m.mu.Unlock()
}

func NewMonitorManager(store *uistate.AppStore) *MonitorManager {
	return &MonitorManager{
		store:     store,
		displays:  func() []mygo.Display { return mygo.Screen.Displays() },
		newWindow: func(o mygo.WindowOptions) *mygo.Window { return mygo.NewWindow(o) },
	}
}

// SetDisplayProvider is primarily useful in tests and in composition roots
// that wrap platform display enumeration.
func (m *MonitorManager) SetDisplayProvider(provider func() []mygo.Display) {
	m.mu.Lock()
	m.displays = provider
	m.mu.Unlock()
}

// StartDisplayWatch refreshes monitors now and whenever MyGo reports a display
// change. The returned function stops the watch.
func (m *MonitorManager) StartDisplayWatch() func() {
	m.Refresh()
	return mygo.Screen.OnDisplaysChanged(m.Refresh)
}

func (m *MonitorManager) Refresh() {
	m.mu.Lock()
	provider := m.displays
	m.mu.Unlock()
	if provider == nil {
		return
	}
	monitors := monitorInfos(provider())
	m.store.Monitors.Set(monitors)
	if m.store.ActiveMonitorID.Peek() == "" {
		m.store.ActiveMonitorID.Set(defaultMonitorID(monitors))
	}
}

func monitorInfos(displays []mygo.Display) []model.MonitorInfo {
	out := make([]model.MonitorInfo, 0, len(displays))
	for i, d := range displays {
		label := strings.TrimSpace(d.Label)
		if label == "" {
			label = fmt.Sprintf("Unnamed monitor %d", i+1)
		}
		scale := d.ScaleFactor
		if scale <= 0 {
			scale = 1
		}
		out = append(out, model.MonitorInfo{
			ID:          fmt.Sprintf("%d", d.ID),
			Label:       label,
			Index:       i,
			Width:       int(math.Round(float64(d.Bounds.Width) * scale)),
			Height:      int(math.Round(float64(d.Bounds.Height) * scale)),
			ScaleFactor: d.ScaleFactor,
			Primary:     d.Primary,
			Internal:    d.Internal,
		})
	}
	return out
}

// defaultMonitorID prefers the second display when it is external (the common
// projector/TV arrangement), then any external display, then the first display.
func defaultMonitorID(monitors []model.MonitorInfo) string {
	if len(monitors) == 0 {
		return ""
	}
	if len(monitors) > 1 && !monitors[1].Internal {
		return monitors[1].ID
	}
	for _, monitor := range monitors {
		if !monitor.Internal && !monitor.Primary {
			return monitor.ID
		}
	}
	for _, monitor := range monitors {
		if !monitor.Internal {
			return monitor.ID
		}
	}
	return monitors[0].ID
}

func (m *MonitorManager) monitor(id string) (mygo.Display, bool) {
	m.mu.Lock()
	provider := m.displays
	m.mu.Unlock()
	if provider == nil {
		return mygo.Display{}, false
	}
	displays := provider()
	if id == "" {
		id = defaultMonitorID(monitorInfos(displays))
	}
	for _, d := range displays {
		if fmt.Sprintf("%d", d.ID) == id {
			return d, true
		}
	}
	if len(displays) > 0 {
		return displays[0], true
	}
	return mygo.Display{}, false
}

// OpenAudience opens the audience stage fullscreen on the requested monitor,
// replacing an audience window that is already open.
func (m *MonitorManager) OpenAudience(monitorID string) error {
	display, ok := m.monitor(monitorID)
	if !ok {
		return fmt.Errorf("no connected monitor")
	}
	m.CloseAudience()

	var win *mygo.Window
	content := ui.View(func() {
		AudienceView(m.store)
		ui.Effect(func() {
			if !m.store.AudienceOpen.Get() && win != nil {
				win.Close()
			}
		})
	})
	m.mu.Lock()
	newWindow := m.newWindow
	m.mu.Unlock()
	if newWindow == nil {
		return fmt.Errorf("no window factory")
	}
	win = newWindow(mygo.WindowOptions{
		Title:           "OpenKara Audience",
		X:               display.Bounds.X,
		Y:               display.Bounds.Y,
		Width:           max(1, display.Bounds.Width),
		Height:          max(1, display.Bounds.Height),
		FullScreen:      true,
		Frameless:       true,
		BackgroundColor: "#000000",
		Content:         content,
	})
	if err := AttachYoutubeWindow(m.store, win); err != nil {
		m.store.ReportError("Attach audience YouTube player", err)
	}
	win.OnClosed(func() {
		m.mu.Lock()
		current := m.AudienceWindow == win
		if current {
			m.AudienceWindow = nil
		}
		m.mu.Unlock()
		if current {
			m.store.AudienceOpen.Set(false)
			m.mu.Lock()
			main := m.mainWindow
			m.mu.Unlock()
			if main != nil && !main.IsDestroyed() {
				if err := AttachYoutubeWindow(m.store, main); err != nil {
					m.store.ReportError("Attach YouTube player", err)
				}
			}
		}
	})
	m.mu.Lock()
	m.AudienceWindow = win
	m.mu.Unlock()
	actualMonitorID := fmt.Sprintf("%d", display.ID)
	m.store.ActiveMonitorID.Set(actualMonitorID)
	m.store.AudienceOpen.Set(true)
	win.SetFullScreen(true)
	win.Show()
	return nil
}

func (m *MonitorManager) CloseAudience() {
	m.mu.Lock()
	win := m.AudienceWindow
	m.AudienceWindow = nil
	m.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
	m.store.AudienceOpen.Set(false)
}

func (m *MonitorManager) ToggleAudience(monitorID string) error {
	m.mu.Lock()
	open := m.AudienceWindow != nil
	m.mu.Unlock()
	if open {
		m.CloseAudience()
		return nil
	}
	return m.OpenAudience(monitorID)
}

// MonitorPickerButton is the toolbar control that chooses the audience display.
func MonitorPickerButton(store *uistate.AppStore, mgr *MonitorManager) ui.Element {
	theme := uikit.DarkTheme()
	open := ui.NewSignal(false)
	button := ui.ButtonBase().Label("Choose audience display").Tooltip("Choose audience display").Style(
		style.Width(28), style.MinWidth(28), style.Height(28), style.MinHeight(28),
		style.Padding(0), style.Gap(0), style.Radius(9.75), style.BorderWidth(0), style.Background(style.Transparent),
		style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Cursor(style.CursorPointer),
		style.Dynamic(func() style.Attr {
			if open.Get() {
				return style.Of(
					style.Background(theme.Hover.Alpha(0.86)), style.TextColor(theme.Text),
					style.Shadow(style.BoxShadow{Y: 10, Blur: 24, Color: style.RGBA(0, 0, 0, 0.16)}),
				)
			}
			return style.Of(
				style.Background(style.Transparent), style.TextColor(theme.TextDim),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
				style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
			)
		}),
	).OnClick(func() {
		mgr.Refresh()
		open.Set(!open.Peek())
	})
	button.Children(func() { uikit.SvgIcon(monitorToolbarSVG, 16) })
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(
			style.MinWidth(200), style.Padding(3.25), style.Gap(0), style.Background(theme.Sidebar.Alpha(0.94)), style.BorderColor(theme.Border), style.Radius(6.5),
			style.Shadow(style.BoxShadow{Y: 20, Blur: 40, Color: style.RGBA(0, 0, 0, 0.32)}),
		)
		for _, heading := range []string{"Select Monitor", "Local Display Output"} {
			ui.Text(heading).Style(style.Padding(3.25, 6.5), style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim))
		}
		ui.Show(func() bool { return len(store.Monitors.Get()) == 0 }, func() {
			ui.Text("No displays found yet.").Style(style.Padding(6.5, 6.5), style.FontSize(11), style.TextColor(theme.TextDim))
		})
		options := ui.Box().Style(style.Width(style.Fill)).Role(ui.RoleListBox).Label("Local Display Output")
		options.Children(func() {
			selectionBlue := style.Hex("#3B82F6")
			ui.For(store.Monitors, func(m model.MonitorInfo) string { return m.ID }, func(monitor model.MonitorInfo) {
				row := ui.ButtonBase().Label(monitor.Label).Role(ui.RoleOption).Style(
					style.Width(style.Fill), style.Padding(4.875, 6.5), style.Gap(6.5), style.Radius(4.875), style.BorderWidth(1),
					style.FontSize(12), style.Justify(style.Start), style.Cursor(style.CursorPointer),
					style.Dynamic(func() style.Attr {
						if store.ActiveMonitorID.Get() == monitor.ID {
							return style.Of(
								style.Background(selectionBlue.Alpha(0.14)), style.BorderColor(selectionBlue), style.TextColor(theme.Text),
							)
						}
						return style.Of(
							style.Background(style.Transparent), style.BorderColor(style.Transparent), style.TextColor(theme.Text),
							style.Hover(style.Background(theme.Hover), style.TextColor(theme.Text)),
						)
					}),
				).OnClick(func() {
					open.Set(false)
					if err := mgr.OpenAudience(monitor.ID); err != nil {
						store.ReportError("Open audience display", err)
					}
				})
				row.Children(func() {
					uikit.SvgIcon(monitorToolbarSVG, 14).Style(style.TextColor(theme.TextDim))
					name := ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Start))
					name.Children(func() {
						ui.Text(monitor.Label).Style(style.FontSize(12), style.TextColor(theme.Text), style.Ellipsis("…"))
						ui.Text(fmt.Sprintf("Monitor %d", monitor.Index+1)).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.Ellipsis("…"))
					})
					ui.Text(fmt.Sprintf("%dx%d", monitor.Width, monitor.Height)).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.NoShrink(true))
				})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 8, EdgeMargin: 12})
	return button
}

// AudienceView is the black fullscreen stage shown to the audience. It reads
// the shared store directly and reacts to lyrics, playback and CDG signals.
func AudienceView(store *uistate.AppStore) ui.Element {
	theme := uikit.DarkTheme()
	controls := ui.NewSignal(true)
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#000000")), style.Dynamic(func() style.Attr {
		if controls.Get() {
			return style.Of(style.Cursor(style.CursorDefault))
		}
		return style.Of(style.Cursor(style.CursorNone))
	}))
	root.Label("Audience karaoke stage")
	cdgBitmap := ui.NewSignalFunc[*ui.Bitmap](nil, nil)
	ui.Watch(func() uint64 {
		if frame := store.CdgFrame.Get(); validAudienceCdgFrame(frame) {
			return frame.FrameVersion
		}
		return 0
	}, func(version, _ uint64) {
		if version == 0 {
			cdgBitmap.Set(nil)
			return
		}
		cdgBitmap.Set(audienceCdgBitmap(store.CdgFrame.Peek()))
	})

	var cancelHide func()
	wake := func() {
		controls.Set(true)
		if cancelHide != nil {
			cancelHide()
		}
		cancelHide = ui.Current().After(3*time.Second, func() { controls.Set(false) })
	}
	ui.OnCleanup(func() {
		if cancelHide != nil {
			cancelHide()
		}
	})
	root.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerMove || ev.Kind == ui.PointerPress {
			wake()
		}
	})

	root.Children(func() {
		stage := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
		stage.Label("Audience visuals")
		stage.Draw(func(p *ui.Painter, r ui.Rect) {
			drawAudienceStage(p, r, store, cdgBitmap.Peek())
			p.AnimationFrameRate(30)
		})
		ui.Effect(func() {
			_ = store.Playback.Get()
			_ = store.CdgFrame.Get()
			_ = store.Lyrics.Get()
			_ = store.LyricsFontSize.Get()
			_ = store.LyricsOffsetMs.Get()
			_ = store.LyricsAlign.Get()
			_ = store.LyricsRomanization.Get()
			_ = store.PlainTextPage.Get()
			stage.Repaint()
		})
		ui.Show(func() bool { return store.ActiveYoutubeURL.Get() != "" }, func() {
			AudienceYoutubeStageView(store).Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0))
		})

		bar := ui.Box().Style(
			style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(0),
			style.Padding(52, 26, 19.5, 26),
			ui.GradientFill(ui.LinearGradient{From: style.RGBA(0, 0, 0, 0), To: style.RGBA(0, 0, 0, 0.8), Angle: 180}),
			ui.Animate(&ui.Transition{Opacity: true, Animation: ui.Animation{Duration: 300 * time.Millisecond, Ease: ui.EaseInOut}}),
			style.Dynamic(func() style.Attr {
				if controls.Get() {
					return style.Of(style.Opacity(1))
				}
				return style.Of(style.Opacity(0))
			}),
		)
		bar.Label("Fullscreen playback controls")
		bar.IgnoreInput(func() bool { return !controls.Get() })
		bar.Children(func() {
			row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(19.5))
			row.Children(func() {
				audiencePlayControls(store, theme)
				seekWrap := ui.Box().Style(style.Grow(1), style.MaxWidth(546), style.Justify(style.Center))
				seekWrap.Children(func() { audienceSeekBar(store, theme) })
				audiencePeakMeter(store)
				audienceRomanizeButton(store, theme)
				audienceAlignmentButton(store, theme)
			})
		})
	})

	ui.Shortcut(0, ui.KeyEscape, func() { store.AudienceOpen.Set(false) })
	ui.Shortcut(0, ui.KeySpace, store.TogglePlayback)
	ui.Shortcut(0, ui.KeyLeft, func() {
		pos := store.Playback.Peek().PositionMS
		store.Seek(pos - min(pos, 5000))
	})
	ui.Shortcut(0, ui.KeyRight, func() { store.Seek(store.Playback.Peek().PositionMS + 5000) })
	ui.Shortcut(0, ui.KeyUp, func() { store.SetVolume(min(float32(1), store.Playback.Peek().Volume+0.05)) })
	ui.Shortcut(0, ui.KeyDown, func() { store.SetVolume(max(float32(0), store.Playback.Peek().Volume-0.05)) })
	cancelHide = ui.Current().After(3*time.Second, func() { controls.Set(false) })
	return root
}

func audiencePlayControls(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	row := ui.Row().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(13)).Label("Playback controls")
	prevOK, nextOK := false, false
	if store.Services != nil && store.Services.Audio != nil {
		_, prevOK = store.Services.Audio.(audioPrev)
		_, nextOK = store.Services.Audio.(audioNext)
	}
	row.Children(func() {
		audienceTransportButton(theme, "Previous track", uikit.IconPrevious, !prevOK, func() { changeAudienceTrack(store, true) })
		playing := func() bool { return store.Playback.Get().IsPlaying }
		play := ui.ButtonBase().Label(func() string {
			if playing() {
				return "Pause"
			}
			return "Play"
		}).Style(
			style.Width(40), style.MinWidth(40), style.Height(40), style.MinHeight(40), style.Padding(0), style.Radius(9999),
			style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg), style.BorderWidth(0),
			style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
			style.Shadow(style.BoxShadow{Y: 10, Blur: 24, Color: style.RGBA(0, 0, 0, 0.22)}),
			style.Hover(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.10)), style.Shadow(style.BoxShadow{Y: 14, Blur: 28, Color: style.RGBA(0, 0, 0, 0.28)})),
		).OnClick(store.TogglePlayback)
		play.Children(func() {
			ui.Show(playing, func() { uikit.Icon(uikit.IconPause, 16) }, func() { uikit.Icon(uikit.IconPlay, 16) })
		})
		audienceTransportButton(theme, "Next track", uikit.IconNext, !nextOK, func() { changeAudienceTrack(store, false) })
	})
	return row
}

func audienceTransportButton(theme uikit.Theme, label string, icon uikit.IconName, disabled bool, onClick func()) ui.Element {
	button := ui.ButtonBase().Label(label).Disabled(disabled).Style(
		style.Width(33), style.MinWidth(33), style.Height(33), style.MinHeight(33), style.Padding(6.5), style.Radius(9999),
		style.Background(style.Transparent), style.TextColor(theme.ControlPrimary), style.BorderWidth(0), style.Opacity(0.8),
		style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text), style.Opacity(1)),
	).OnClick(onClick)
	button.Children(func() { uikit.Icon(icon, 20) })
	return button
}

func audienceSeekBar(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	root := ui.Row().Style(style.Width(style.Fill), style.MinWidth(180), style.Align(style.Center), style.Gap(12)).Label("Seek bar")
	var bounds ui.Rect
	dragging := false
	root.Children(func() {
		ui.Text(func() string { return formatMS(store.Playback.Get().PositionMS) }).Style(
			style.Width(42.25), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(11), style.TextColor(theme.TextDim),
		)
		rail := ui.Box().Style(style.Grow(1), style.MinWidth(120), style.Height(4.875), style.Radius(9999), style.Background(theme.Border), style.Cursor(style.CursorPointer)).Label("Seek")
		rail.Draw(func(p *ui.Painter, r ui.Rect) {
			bounds = r
			drawAudienceSeekRail(p, r, store, theme, dragging)
		})
		rail.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 {
				dragging = true
			}
			if ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
				dragging = false
			}
			if !dragging && ev.Kind != ui.PointerPress {
				return
			}
			seekAudienceFraction(store, ev.X, bounds.W)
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
		}).Style(
			style.Width(42.25), style.NoShrink(true), style.TextAlign(style.Center), style.FontSize(11), style.TextColor(theme.TextDim),
		)
	})
	return root
}

func seekAudienceFraction(store *uistate.AppStore, x, width float32) {
	snapshot := store.Playback.Peek()
	if snapshot.DurationMS == nil || *snapshot.DurationMS == 0 || width <= 0 {
		return
	}
	fraction := math.Max(0, math.Min(1, float64(x/width)))
	store.Seek(uint64(fraction * float64(*snapshot.DurationMS)))
}

func drawAudienceSeekRail(p *ui.Painter, r ui.Rect, store *uistate.AppStore, theme uikit.Theme, dragging bool) {
	p.Fill(r, theme.Border, r.H/2)
	if waveform := store.Waveform.Peek(); waveform != nil && len(waveform.Peaks) > 0 {
		barW := r.W / float32(len(waveform.Peaks))
		midY := r.Y + r.H/2
		maxH := r.H / 2
		for i, peak := range waveform.Peaks {
			amp := max(float32(0.08), min(float32(1), peak))
			h := max(float32(0.5), amp*maxH)
			x := r.X + float32(i)*barW
			p.Fill(ui.Rect{X: x, Y: midY - h, W: max(float32(1), barW-0.5), H: h * 2}, style.RGBA(255, 255, 255, 0.25), 0)
		}
	}
	snapshot := store.Playback.Peek()
	progress := float32(0)
	if snapshot.DurationMS != nil && *snapshot.DurationMS > 0 {
		progress = min(float32(1), float32(snapshot.PositionMS)/float32(*snapshot.DurationMS))
	}
	fill := theme.TextDim
	if dragging {
		fill = theme.ControlPrimary
	}
	if progress > 0 {
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * progress, H: r.H}, fill, r.H/2)
		x := r.X + r.W*progress
		p.Fill(ui.Rect{X: x - 4.875, Y: r.Y + r.H/2 - 4.875, W: 9.75, H: 9.75}, theme.ControlPrimary, 4.875)
	}
}

func audiencePeakMeter(store *uistate.AppStore) ui.Element {
	box := ui.Box().Style(style.Width(240), style.Height(40), style.NoShrink(true)).Label("Stereo level meter")
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		levels := store.Peaks.Peek()
		if len(levels.Peaks) == 0 {
			midY := r.Y + r.H/2
			p.Fill(ui.Rect{X: r.X, Y: midY - 0.5, W: r.W, H: 1}, style.RGBA(255, 255, 255, 0.15), 0)
			return
		}
		barWidth, barGap := float32(3), float32(2)
		maxBars := int((r.W + barGap) / (barWidth + barGap))
		start := max(0, len(levels.Peaks)-maxBars)
		visible := levels.Peaks[start:]
		totalW := float32(len(visible))*barWidth + float32(max(0, len(visible)-1))*barGap
		x0 := r.X + r.W - totalW
		midY := r.Y + r.H/2
		maxH := (r.H - 2) / 2
		for i, peak := range visible {
			x := x0 + float32(i)*(barWidth+barGap)
			leftH := max(float32(1), peak[0]*maxH)
			rightH := max(float32(1), peak[1]*maxH)
			p.Fill(ui.Rect{X: x, Y: midY - leftH, W: barWidth, H: leftH}, style.RGBA(255, 255, 255, 0.7), 0)
			p.Fill(ui.Rect{X: x, Y: midY, W: barWidth, H: rightH}, style.RGBA(255, 255, 255, 0.45), 0)
		}
	})
	ui.Effect(func() {
		store.Peaks.Get()
		box.Repaint()
	})
	return box
}

func audienceRomanizeButton(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	active := func() bool { return store.LyricsRomanization.Get() }
	button := circularAudienceButton(theme, "Romanize lyrics", active, func() {
		next := !store.LyricsRomanization.Peek()
		store.LyricsRomanization.Set(next)
		saveAudienceLyricsConfig(store, func(cfg *config.AppConfig) { cfg.LyricsRomanizationEnabled = &next })
	})
	button.Children(func() {
		audienceLucideIcon(`<path d="m5 8 6 6"/><path d="m4 14 6-6 2-3"/><path d="M2 5h12"/><path d="M7 2h1"/><path d="m22 22-5-10-5 10"/><path d="M14 18h6"/>`, 14)
	})
	return button
}

func audienceAlignmentButton(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	active := func() bool { return store.LyricsAlign.Get() == config.LyricsAlignmentLeft }
	button := circularAudienceButton(theme, func() string {
		if active() {
			return "Switch to centered lyrics"
		}
		return "Switch to left-aligned lyrics"
	}(), active, func() {
		next := config.LyricsAlignmentCenter
		if store.LyricsAlign.Peek() == config.LyricsAlignmentCenter {
			next = config.LyricsAlignmentLeft
		}
		store.LyricsAlign.Set(next)
		saveAudienceLyricsConfig(store, func(cfg *config.AppConfig) { cfg.LyricsAlignment = &next })
	})
	button.Children(func() {
		ui.Show(active, func() {
			audienceLucideIcon(`<path d="M15 12H3"/><path d="M17 18H3"/><path d="M21 6H3"/>`, 14)
		}, func() {
			audienceLucideIcon(`<path d="M17 12H7"/><path d="M19 18H5"/><path d="M21 6H3"/>`, 14)
		})
	})
	return button
}

func circularAudienceButton(theme uikit.Theme, label string, active func() bool, onClick func()) ui.Element {
	button := ui.ButtonBase().Label(label).Style(
		style.Padding(6.5), style.Radius(9999), style.BorderWidth(1),
		style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
		style.Dynamic(func() style.Attr {
			if active() {
				return style.Of(
					style.BorderColor(theme.Accent.Alpha(0.40).Mix(theme.BorderLight, 0.60)),
					style.Background(theme.Accent.Alpha(0.18).Mix(theme.Surface, 0.82)),
					style.TextColor(theme.ControlPrimary),
				)
			}
			return style.Of(style.BorderColor(theme.BorderLight), style.Background(theme.Surface), style.TextColor(theme.TextDim))
		}),
		style.Hover(style.Background(theme.Hover), style.TextColor(theme.ControlPrimary)),
	).OnClick(onClick)
	return button
}

func audienceLucideIcon(body string, size float32) ui.Element {
	return uikit.SvgIcon(ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">`+body+`</svg>`)), size)
}

func saveAudienceLyricsConfig(store *uistate.AppStore, mutate func(*config.AppConfig)) {
	if store == nil || store.Services == nil || store.Services.Config == nil || mutate == nil {
		return
	}
	manager := store.Services.Config
	store.Run("Save settings", func(ctx context.Context) error { return manager.Update(mutate) })
}

type audioPrev interface {
	Prev(context.Context) error
}

type audioNext interface {
	Next(context.Context) error
}

func changeAudienceTrack(store *uistate.AppStore, previous bool) {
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
			store.Playback.Set(snapshot)
		}
	})
}

func playbackTimeLabel(p model.PlaybackSnapshot) string {
	duration := uint64(0)
	if p.DurationMS != nil {
		duration = *p.DurationMS
	}
	return formatMS(p.PositionMS) + " / " + formatMS(duration)
}

func formatMS(ms uint64) string {
	total := ms / 1000
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func validAudienceCdgFrame(frame *model.CdgFrame) bool {
	return frame != nil && frame.Width > 0 && frame.Height > 0 && len(frame.RGBA) >= frame.Width*frame.Height*4
}

func audienceCdgBitmap(frame *model.CdgFrame) *ui.Bitmap {
	if !validAudienceCdgFrame(frame) {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, frame.Width, frame.Height))
	copy(img.Pix, frame.RGBA[:frame.Width*frame.Height*4])
	return ui.NewBitmap(img)
}

func drawAudienceStage(p *ui.Painter, r ui.Rect, store *uistate.AppStore, bitmap *ui.Bitmap) {
	p.Fill(r, style.Hex("#000000"), 0)
	if bitmap != nil {
		p.Image(bitmap, r, ui.Contain)
		return
	}
	doc := store.Lyrics.Peek()
	if doc == nil || len(doc.Lines) == 0 {
		drawCenteredAudienceText(p, r, "Select a song to start", 18, style.RGB(142, 142, 147))
		return
	}
	position := int64(store.Playback.Peek().PositionMS) + store.LyricsOffsetMs.Peek() + doc.OffsetMS
	if position < 0 {
		position = 0
	}
	if doc.Timing == model.LyricsTimingPlain {
		drawPlainLyrics(p, r, doc, store.PlainTextPage.Peek(), position, store.LyricsFontSize.Peek(), store.LyricsAlign.Peek())
		return
	}
	drawTimedLyrics(p, r, doc, uint64(position), store.Playback.Peek(), store.LyricsFontSize.Peek(), store.LyricsRomanization.Peek(), store.LyricsAlign.Peek(), store.LyricsBlur.Peek())
}

func drawCenteredAudienceText(p *ui.Painter, r ui.Rect, text string, size float32, color style.Color) {
	layout := p.ShapeText(text, style.Of(style.FontSize(size), style.FontWeight(style.Semibold)), r.W-128)
	p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+(r.H-layout.Height)/2, color)
}

func activeLyricLine(lines []model.LyricLine, position uint64) int {
	active := -1
	for i, line := range lines {
		if line.TimeMS <= position {
			active = i
		} else {
			break
		}
	}
	return active
}

func lyricLineEnd(lines []model.LyricLine, index int, playback model.PlaybackSnapshot) uint64 {
	line := lines[index]
	end := line.TimeMS + 3000
	if len(line.Words) > 0 {
		end = max(end, line.Words[len(line.Words)-1].EndMS)
	}
	if index+1 < len(lines) && lines[index+1].TimeMS > line.TimeMS {
		end = max(end, lines[index+1].TimeMS)
	}
	if playback.DurationMS != nil && index == len(lines)-1 {
		end = max(end, *playback.DurationMS)
	}
	return end
}

// sweepProgress is the fraction of a word-timed line that should be swept.
// It is text-length weighted rather than glyph-width weighted; painting clips
// the already-shaped full line, which keeps shaping correct for all scripts.
func sweepProgress(line model.LyricLine, position uint64, lineEnd uint64) float32 {
	if position < line.TimeMS {
		return 0
	}
	if len(line.Words) == 0 {
		if lineEnd <= line.TimeMS {
			return 1
		}
		return min(1, float32(position-line.TimeMS)/float32(lineEnd-line.TimeMS))
	}
	total := 0
	for _, word := range line.Words {
		total += max(1, len([]rune(word.Text)))
	}
	done := 0
	for _, word := range line.Words {
		weight := max(1, len([]rune(word.Text)))
		if position < word.TimeMS {
			break
		}
		if position >= word.EndMS {
			done += weight
			continue
		}
		if word.EndMS > word.TimeMS {
			part := float32(position-word.TimeMS) / float32(word.EndMS-word.TimeMS)
			return min(1, (float32(done)+part*float32(weight))/float32(total))
		}
		done += weight
	}
	return min(1, float32(done)/float32(total))
}

func romanization(line model.LyricLine) string {
	if line.Roman != nil && *line.Roman != "" {
		return *line.Roman
	}
	parts := make([]string, 0, len(line.Words))
	for _, word := range line.Words {
		if word.Roman != nil && *word.Roman != "" {
			parts = append(parts, *word.Roman)
		}
	}
	return strings.Join(parts, " ")
}

func audienceFontSize(setting float32) float32 {
	if setting <= 0 {
		setting = 32
	}
	step := int(math.Round(float64((setting - 32) / 4)))
	step = max(-2, min(2, step))
	switch step {
	case -2:
		return 48
	case -1:
		return 60
	case 1, 2:
		return 96
	default:
		return 72
	}
}

func drawTimedLyrics(p *ui.Painter, r ui.Rect, doc *model.LyricsDocument, position uint64, playback model.PlaybackSnapshot, fontSetting float32, showRoman bool, alignment config.LyricsAlignment, blurInactive bool) {
	_ = blurInactive
	lines := doc.Lines
	active := activeLyricLine(lines, position)
	if active < 0 {
		active = 0
	}
	fontSize := audienceFontSize(fontSetting)
	lineAdvance := fontSize*1.08 + 40
	centerY := r.Y + r.H/2
	contentW := min(r.W*0.92, float32(1600))
	contentW = min(contentW, max(float32(1), r.W-128))
	pastColor := style.RGB(72, 72, 74)
	futureColor := style.RGB(58, 58, 60)
	activeColor := style.RGB(255, 255, 255)

	for slot := -1; slot <= 1; slot++ {
		index := active + slot
		if index < 0 || index >= len(lines) {
			continue
		}
		line := lines[index]
		size := fontSize
		color := futureColor
		if index < active {
			color = pastColor
		}
		if index == active {
			size *= 1.05
			color = activeColor
		}
		layout := p.ShapeText(line.Text, style.Of(style.FontSize(size), style.FontWeight(style.Medium), style.LetterSpacing(-0.02*size)), contentW)
		y := centerY + float32(slot)*lineAdvance - layout.Height/2
		x := r.X + (r.W-layout.Width)/2
		romanX := x
		if alignment == config.LyricsAlignmentLeft {
			x = r.X + 64
			romanX = x
		}
		if index == active {
			progress := sweepProgress(line, position, lyricLineEnd(lines, index, playback))
			if progress < 1 {
				p.Text(layout, x, y, color.Alpha(0.45))
			}
			if progress > 0 {
				spans := []ui.Span{{Text: line.Text, Style: ui.TextShadow(0, 0, 12, style.RGBA(255, 255, 255, 0.8))}}
				bright := ui.ShapeRichText(spans, style.Of(style.FontSize(size), style.FontWeight(style.Medium), style.LetterSpacing(-0.02*size)), contentW)
				paintBright := func() { p.TextSpans(bright, spans, x, y, color) }
				if progress >= 1 {
					paintBright()
				} else {
					p.Clip(ui.Rect{X: x, Y: y - 12, W: layout.Width * progress, H: layout.Height + 24}, 0, paintBright)
				}
			}
		} else {
			p.Text(layout, x, y, color)
		}
		if showRoman {
			if roman := romanization(line); roman != "" {
				romanScale := float32(0.55)
				romanAlpha := float32(0.45)
				if alignment == config.LyricsAlignmentLeft {
					romanScale = 0.7
					romanAlpha = 0.85
				}
				romanLayout := p.ShapeText(roman, style.Of(style.FontSize(size*romanScale), style.FontWeight(style.Medium), style.LetterSpacing(-0.02*size*romanScale)), contentW)
				if alignment != config.LyricsAlignmentLeft {
					romanX = r.X + (r.W-romanLayout.Width)/2
				}
				romanY := y + layout.Height + 4
				if index != active {
					p.Text(romanLayout, romanX, romanY, color.Alpha(romanAlpha))
				} else {
					progress := sweepProgress(line, position, lyricLineEnd(lines, index, playback))
					if progress < 1 {
						p.Text(romanLayout, romanX, romanY, color.Alpha(romanAlpha*0.45))
					}
					if progress > 0 {
						paintBrightRoman := func() { p.Text(romanLayout, romanX, romanY, color.Alpha(romanAlpha)) }
						if progress >= 1 {
							paintBrightRoman()
						} else {
							p.Clip(ui.Rect{X: romanX, Y: romanY, W: romanLayout.Width * progress, H: romanLayout.Height}, 0, paintBrightRoman)
						}
					}
				}
			}
		}
	}
}

func drawPlainLyrics(p *ui.Painter, r ui.Rect, doc *model.LyricsDocument, page model.PlainTextPageState, position int64, fontSetting float32, alignment config.LyricsAlignment) {
	lines := doc.Lines
	if len(lines) == 0 {
		return
	}
	visible := append([]int(nil), page.VisibleLines...)
	if len(visible) == 0 {
		active := activeLyricLine(lines, uint64(max(0, position)))
		if active < 0 {
			active = 0
		}
		for i := active - 1; i <= active+2 && len(visible) < 4; i++ {
			if i >= 0 && i < len(lines) {
				visible = append(visible, i)
			}
		}
	}
	fontSize := audienceFontSize(fontSetting)
	lineAdvance := fontSize*1.08 + 40
	contentW := min(r.W*0.92, float32(1600))
	contentW = min(contentW, max(float32(1), r.W-128))
	y := r.Y + (r.H-lineAdvance*float32(len(visible)-1)-fontSize*1.08)/2
	activeIndex := page.ActiveLineIndex
	if activeIndex < 0 {
		activeIndex = activeLyricLine(lines, uint64(max(0, position)))
	}
	_ = activeIndex
	for _, index := range visible {
		if index < 0 || index >= len(lines) {
			continue
		}
		layout := p.ShapeText(lines[index].Text, style.Of(style.FontSize(fontSize), style.FontWeight(style.Medium), style.LetterSpacing(-0.02*fontSize)), contentW)
		x := r.X + (r.W-layout.Width)/2
		if alignment == config.LyricsAlignmentLeft {
			x = r.X + 64
		}
		p.Text(layout, x, y, style.RGB(255, 255, 255))
		y += lineAdvance
	}
}
