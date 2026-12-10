package windows

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	stageui "github.com/thedavidweng/openkara/internal/ui/stage"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// MonitorManager enumerates displays and owns the fullscreen audience window.
type MonitorManager struct {
	store          *appstate.Store
	mu             sync.Mutex
	AudienceWindow *mygo.Window
	mainWindow     *mygo.Window
	displays       func() []mygo.Display
	newWindow      func(mygo.WindowOptions) *mygo.Window
}

func NewMonitorManager(store *appstate.Store) *MonitorManager {
	return &MonitorManager{store: store, displays: mygo.Screen.Displays, newWindow: func(o mygo.WindowOptions) *mygo.Window { return mygo.NewWindow(o) }}
}

func (m *MonitorManager) locked(fn func()) { m.mu.Lock(); defer m.mu.Unlock(); fn() }
func (m *MonitorManager) displayProvider() func() []mygo.Display {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.displays
}
func (m *MonitorManager) windowFactory() func(mygo.WindowOptions) *mygo.Window {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.newWindow
}
func (m *MonitorManager) SetMainWindow(win *mygo.Window) { m.locked(func() { m.mainWindow = win }) }
func (m *MonitorManager) SetDisplayProvider(provider func() []mygo.Display) {
	m.locked(func() { m.displays = provider })
}

func (m *MonitorManager) StartDisplayWatch() func() {
	m.Refresh()
	return mygo.Screen.OnDisplaysChanged(m.Refresh)
}

func (m *MonitorManager) Refresh() {
	if provider := m.displayProvider(); provider != nil {
		monitors := monitorInfos(m.store, provider())
		m.store.Monitors.Set(monitors)
		if m.store.ActiveMonitorID.Peek() == "" {
			m.store.ActiveMonitorID.Set(defaultMonitorID(monitors))
		}
	}
}

func monitorInfos(store *appstate.Store, displays []mygo.Display) []model.MonitorInfo {
	out := make([]model.MonitorInfo, 0, len(displays))
	for i, d := range displays {
		scale := max(1.0, d.ScaleFactor)
		label := strings.TrimSpace(d.Label)
		if label == "" {
			label = tr(store, "player.unnamedMonitor", map[string]any{"index": i + 1})
		}
		out = append(out, model.MonitorInfo{ID: fmt.Sprint(d.ID), Label: label, Index: i, Width: int(math.Round(float64(d.Bounds.Width) * scale)), Height: int(math.Round(float64(d.Bounds.Height) * scale)), ScaleFactor: d.ScaleFactor, Primary: d.Primary, Internal: d.Internal})
	}
	return out
}

// defaultMonitorID prefers a second external display (the usual projector),
// then any external display, then the first display.
func defaultMonitorID(monitors []model.MonitorInfo) string {
	if len(monitors) == 0 {
		return ""
	}
	if len(monitors) > 1 && !monitors[1].Internal {
		return monitors[1].ID
	}
	if i := slices.IndexFunc(monitors, func(m model.MonitorInfo) bool { return !m.Internal && !m.Primary }); i >= 0 {
		return monitors[i].ID
	}
	if i := slices.IndexFunc(monitors, func(m model.MonitorInfo) bool { return !m.Internal }); i >= 0 {
		return monitors[i].ID
	}
	return monitors[0].ID
}

func (m *MonitorManager) monitor(id string) (mygo.Display, bool) {
	provider := m.displayProvider()
	if provider == nil {
		return mygo.Display{}, false
	}
	displays := provider()
	if id == "" {
		id = defaultMonitorID(monitorInfos(m.store, displays))
	}
	if i := slices.IndexFunc(displays, func(d mygo.Display) bool { return fmt.Sprint(d.ID) == id }); i >= 0 {
		return displays[i], true
	}
	if len(displays) != 0 {
		return displays[0], true
	}
	return mygo.Display{}, false
}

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
	factory := m.windowFactory()
	if factory == nil {
		return fmt.Errorf("no window factory")
	}
	win = factory(mygo.WindowOptions{Title: "OpenKara Audience", X: display.Bounds.X, Y: display.Bounds.Y, Width: max(1, display.Bounds.Width), Height: max(1, display.Bounds.Height), FullScreen: true, Frameless: true, BackgroundColor: "#000000", Content: content})
	if err := AttachYoutubeWindow(m.store, win); err != nil {
		m.store.ReportError("Attach audience YouTube player", err)
	}
	win.OnClosed(func() {
		current := false
		m.locked(func() {
			current = m.AudienceWindow == win
			if current {
				m.AudienceWindow = nil
			}
		})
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
	m.locked(func() { m.AudienceWindow = win })
	m.store.ActiveMonitorID.Set(fmt.Sprint(display.ID))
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

// MonitorPickerButton chooses and opens the audience display.
func MonitorPickerButton(store *appstate.Store, mgr *MonitorManager) ui.Element {
	theme := uikit.DarkTheme()
	open := ui.NewSignal(false)
	button := uikit.IconBtn(theme, uikit.IconMonitor, tr(store, "a11y.chooseDisplay"), func() {
		mgr.Refresh()
		open.Set(!open.Peek())
	}).Tooltip(tr(store, "a11y.chooseDisplay"))
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(220), style.Padding(6), style.Gap(3), style.Background(theme.Sidebar), style.BorderColor(theme.Border), style.Radius(theme.Radius.MD), style.Shadow(theme.ShadowSM))
		ui.Text(tr(store, "player.localDisplayOutput")).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim), style.Padding(3, 6))
		monitors := store.Monitors.Peek()
		if len(monitors) <= 1 {
			ui.Text(tr(store, "player.noDisplaysFound")).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Padding(12, 8), style.Wrap(true))
			return
		}
		for _, monitor := range monitors {
			monitor := monitor
			row := ui.Button("").Label(monitor.Label).Style(style.Width(style.Fill), style.MinHeight(28), style.Justify(style.Start), style.Gap(7), style.Padding(4, 7), style.Background(style.Transparent), style.BorderWidth(0), style.TextColor(theme.Text), style.Hover(style.Background(theme.Hover))).OnClick(func() {
				open.Set(false)
				if err := mgr.OpenAudience(monitor.ID); err != nil {
					store.ReportError("Open audience display", err)
				}
			})
			row.Children(func() {
				uikit.Icon(uikit.IconMonitor, 14).Style(style.TextColor(theme.TextDim))
				ui.Text(monitor.Label).Style(style.FontSize(12), style.TextColor(theme.Text), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0.01), style.TextAlign(style.Start))
				ui.Text(fmt.Sprintf("%dx%d", monitor.Width, monitor.Height)).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.NoShrink(true))
				ui.Show(func() bool { return store.ActiveMonitorID.Get() == monitor.ID }, func() {
					uikit.Icon(uikit.IconCheck, 13).Style(style.TextColor(theme.Accent), style.NoShrink(true))
				})
			})
		}
	}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 8, EdgeMargin: 12})
	return button
}

type audienceLyricsAdapter struct{ store *appstate.Store }

func (a audienceLyricsAdapter) toggleRomanization() {
	next := !a.store.LyricsRomanization.Peek()
	a.store.LyricsRomanization.Set(next)
	a.save(func(cfg *config.AppConfig) { cfg.LyricsRomanizationEnabled = &next })
}
func (a audienceLyricsAdapter) toggleAlignment() {
	next := config.LyricsAlignmentCenter
	if a.store.LyricsAlign.Peek() == config.LyricsAlignmentCenter {
		next = config.LyricsAlignmentLeft
	}
	a.store.LyricsAlign.Set(next)
	a.save(func(cfg *config.AppConfig) { cfg.LyricsAlignment = &next })
}
func (a audienceLyricsAdapter) save(mutate func(*config.AppConfig)) {
	if a.store.Services == nil || a.store.Services.Config == nil {
		return
	}
	manager := a.store.Services.Config
	a.store.Run("Save settings", func(context.Context) error { return manager.Update(mutate) })
}

func audiencePlayback(store *appstate.Store, fn func(context.Context) (model.PlaybackSnapshot, error)) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	runValue(store, "Audience playback", fn, store.Playback.Set)
}

// AudienceView is a black, content-only projection surface using the same stage as the main window.
func AudienceView(store *appstate.Store) ui.Element {
	theme := uikit.DarkTheme()
	controls := ui.NewSignal(true)
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#000000")), style.Dynamic(func() style.Attr {
		if controls.Get() {
			return style.Cursor(style.CursorDefault)
		}
		return style.Cursor(style.CursorNone)
	})).Label(tr(store, "a11y.audienceStage"))
	var cancelHide func()
	wake := func() {
		controls.Set(true)
		if cancelHide != nil {
			cancelHide()
		}
		cancelHide = ui.Current().After(2500*time.Millisecond, func() { controls.Set(false) })
	}
	ui.OnCleanup(func() {
		if cancelHide != nil {
			cancelHide()
		}
	})
	root.OnPointerMove(func(float32, float32) { wake() })
	root.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			wake()
		}
	})
	root.Children(func() {
		stageui.PlaybackStage(store, func() ui.Element { return AudienceYoutubeStageView(store) }).Style(style.Width(style.Fill), style.Height(style.Fill))
		bar := ui.Row().Style(style.Position(style.Absolute), style.Left(24), style.Right(24), style.Bottom(20), style.Align(style.Center), style.Justify(style.Center), style.Gap(14), style.Padding(12, 16), style.Radius(16), style.Background(style.RGBA(0, 0, 0, 0.58))).Label(tr(store, "a11y.fullscreenControls"))
		bar.Hidden(func() bool { return !controls.Get() })
		bar.IgnoreInput(func() bool { return !controls.Get() })
		lyrics := audienceLyricsAdapter{store: store}
		bar.Children(func() {
			stageui.PlayControls(store)
			stageui.SeekBar(store).Style(style.MaxWidth(620))
			stageui.PeakMeter(store)
			audienceToggle(store, theme, tr(store, "lyrics.romanizeTooltip"), "Aa", store.LyricsRomanization.Get, lyrics.toggleRomanization)
			audienceToggle(store, theme, tr(store, "lyrics.switchToCentered"), "≡", func() bool { return store.LyricsAlign.Get() == config.LyricsAlignmentLeft }, lyrics.toggleAlignment)
		})
	})
	ui.Shortcut(0, ui.KeyEscape, func() { store.AudienceOpen.Set(false) })
	ui.Shortcut(0, ui.KeySpace, func() {
		if store.Services != nil && store.Services.Audio != nil {
			if store.Playback.Peek().IsPlaying {
				audiencePlayback(store, store.Services.Audio.Pause)
			} else {
				audiencePlayback(store, store.Services.Audio.Play)
			}
		}
	})
	ui.Shortcut(0, ui.KeyLeft, func() {
		pos := store.PlaybackPositionMS.Peek()
		audiencePlayback(store, func(ctx context.Context) (model.PlaybackSnapshot, error) {
			return store.Services.Audio.Seek(ctx, pos-min(pos, 5000))
		})
	})
	ui.Shortcut(0, ui.KeyRight, func() {
		audiencePlayback(store, func(ctx context.Context) (model.PlaybackSnapshot, error) {
			return store.Services.Audio.Seek(ctx, store.PlaybackPositionMS.Peek()+5000)
		})
	})
	wake()
	return root
}

func audienceToggle(store *appstate.Store, theme uikit.Theme, label, text string, active func() bool, onClick func()) ui.Element {
	return uikit.Btn(theme, text, uikit.ButtonGhost, onClick).Label(label).Tooltip(label).Selected(active)
}
