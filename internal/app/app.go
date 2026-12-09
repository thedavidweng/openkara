package app

import (
	"context"
	"errors"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/ui/settings"
	"github.com/thedavidweng/openkara/internal/ui/shell"
	"github.com/thedavidweng/openkara/internal/ui/stage"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
	"github.com/thedavidweng/openkara/internal/ui/windows"
)

// App owns the composed native UI and the desktop integration objects tied to
// the main window.
type App struct {
	Runtime *Runtime
	Store   *uistate.AppStore
	Monitor *windows.MonitorManager
	SignIn  *windows.SignInManager
	Window  *mygo.Window

	ctx            context.Context
	cancel         context.CancelFunc
	closeOnce      sync.Once
	backgroundOnce sync.Once

	unbindDrop       func()
	stopDisplayWatch func()
}

func NewApp(runtime *Runtime, postMain func(func())) *App {
	if postMain == nil {
		postMain = func(fn func()) { fn() }
	}
	ctx, cancel := context.WithCancel(context.Background())
	store := uistate.NewAppStore(runtime.Services, postMain, mygo.Theme.IsDark)
	app := &App{
		Runtime: runtime,
		Store:   store,
		Monitor: windows.NewMonitorManager(store),
		SignIn:  windows.NewSignInManager(store),
		ctx:     ctx,
		cancel:  cancel,
	}
	store.SubscribeEvents(ctx)
	return app
}

func (a *App) StartBackground() {
	a.backgroundOnce.Do(func() {
		TraceStartup("background startup start")
		if a.Runtime != nil {
			a.Runtime.StartDeferredServices()
		}
		a.Store.RefreshLibrary()
		a.Store.RefreshStreaming()
		TraceStartup("background startup scheduled")
	})
}

// AttachWindow connects the composition to the real native window. It is kept
// separate from NewApp so ui.Tester can exercise the complete view tree
// without creating platform windows or webviews.
func (a *App) AttachWindow(win *mygo.Window) {
	if win == nil {
		return
	}
	a.Window = win
	if a.Monitor != nil {
		a.Monitor.SetMainWindow(win)
	}
	TraceStartup("attach monitor configured")
	menu := shell.BuildAppMenu(a.Store, win)
	TraceStartup("app menu built")
	if runtime.GOOS == "darwin" {
		mygo.App.SetMenu(menu)
	} else {
		win.SetMenu(menu)
	}
	TraceStartup("app menu installed")
	a.unbindDrop = shell.BindFileDrop(win, a.Store)
	TraceStartup("file drop bound")
	a.stopDisplayWatch = a.Monitor.StartDisplayWatch()
	TraceStartup("display watch started")
	a.Store.RefreshMonitors()
	TraceStartup("monitor refresh scheduled")
	win.OnShow(func() {
		a.StartBackground()
		TraceStartup("youtube window attach start")
		if err := windows.AttachYoutubeWindow(a.Store, win); err != nil {
			a.Store.ReportError("Attach YouTube player", err)
		}
		TraceStartup("youtube window attach done")
	})
	TraceStartup("youtube window attach deferred")
}

// RootView composes the application shell, center workspace, playback chrome,
// overlays and global dialog/modal hosts.
func (a *App) RootView() ui.Element {
	store := a.Store
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	if runtime.GOOS == "darwin" {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
	}
	ui.Watch(func() bool { return store.DarkMode.Get() }, func(dark, _ bool) {
		if dark {
			ui.Current().SetTheme(ui.DarkTheme())
		} else {
			ui.Current().SetTheme(ui.LightTheme())
		}
	})
	uikit.ToastHost(theme)

	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Position(style.Relative), style.Background(theme.Background))
	root.Label("OpenKara root")
	root.Children(func() {
		main := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
		main.Children(func() {
			settings.BannerHost(store)
			shell.WindowChrome(store, shell.ChromeSlots{
				Window:        a.Window,
				AirPlayButton: func() { windows.AirPlayButton(store) },
				MonitorButton: func() { windows.MonitorPickerButton(store, a.Monitor) },
			})
			ui.Dynamic(func() {
				switch store.ActiveView.Get() {
				case uistate.ViewOnboarding:
					settings.LibrarySetupView(store)
				case uistate.ViewMissingLibrary:
					settings.MissingLibraryRecoveryView(store)
				default:
					a.workspace()
				}
			})
		})

		settings.DialogHost(store)
		windows.YoutubeLinkModal(store)
	})
	return root
}

// HandleDeepLink handles OpenKara URL-scheme actions. It returns true when
// the URL was recognized.
func (a *App) HandleDeepLink(raw string) bool {
	target := registryDeepLinkTarget(raw)
	if target == "" || a.Runtime == nil || a.Runtime.Services == nil || a.Runtime.Services.Events == nil {
		return false
	}
	events.Publish(a.Runtime.Services.Events, events.SourceRegistryLink, events.SourceRegistryLinkEvent{DeepLinkURL: target})
	return true
}

// HandleLaunchArgs processes deep links and existing file/folder paths from
// either this process's command line or a second instance's forwarded one.
func (a *App) HandleLaunchArgs(args []string) {
	var paths []string
	for _, arg := range args {
		if a.HandleDeepLink(arg) {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if info, err := os.Stat(arg); err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			paths = append(paths, arg)
		}
	}
	if len(paths) != 0 {
		shell.ImportPaths(a.Store, paths)
	}
}

func registryDeepLinkTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "openkara" {
		return ""
	}
	action := u.Host
	if action == "" {
		action = strings.TrimPrefix(u.Path, "/")
	}
	if action != "add-registry" {
		return ""
	}
	target := u.Query().Get("url")
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return target
}

func (a *App) workspace() ui.Element {
	store := a.Store
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	row := ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0.01), style.Background(theme.Sidebar))
	row.Children(func() {
		shell.Sidebar(store)
		main := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.MinHeight(0.01), style.Height(style.Fill), style.Background(theme.Sidebar))
		main.Label("Main content")
		main.Children(func() {
			pocket := ui.Row().Style(
				style.Grow(1), style.MinHeight(0.01), style.Width(style.Fill), style.Position(style.Relative),
				style.Radius(12), style.Overflow(style.Clip), style.Background(theme.Surface),
			)
			pocket.Label("Content pocket")
			pocket.Children(func() {
				center := ui.Box().Style(style.Grow(1), style.MinWidth(0.01), style.MinHeight(0.01), style.Height(style.Fill))
				center.Children(func() {
					ui.Dynamic(func() {
						switch store.ActiveView.Get() {
						case uistate.ViewStreaming:
							windows.StreamingBrowser(store, a.SignIn)
						case uistate.ViewGlobalSearch:
							windows.GlobalSearchView(store)
						default:
							stage.PlaybackStage(store, func() ui.Element { return windows.YoutubeStageView(store) })
						}
					})
				})
				stage.QueuePanel(store)
				settings.SettingsOverlay(store).Style(
					style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				)
			})
			stage.PlaybackBar(store)
		})
	})
	return row
}

func (a *App) Close() error {
	var result error
	a.closeOnce.Do(func() {
		if a.cancel != nil {
			a.cancel()
		}
		if a.unbindDrop != nil {
			a.unbindDrop()
		}
		if a.stopDisplayWatch != nil {
			a.stopDisplayWatch()
		}
		if a.Monitor != nil {
			a.Monitor.CloseAudience()
		}
		if a.Window != nil {
			windows.DetachYoutubeWindow(a.Window)
		}
		if a.SignIn != nil {
			a.SignIn.CancelActive()
		}
		if a.Runtime != nil {
			result = errors.Join(result, a.Runtime.Close())
		}
	})
	return result
}
