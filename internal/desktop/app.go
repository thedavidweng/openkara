package desktop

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
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/settings"
	"github.com/thedavidweng/openkara/internal/ui/shell"
	"github.com/thedavidweng/openkara/internal/ui/stage"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/windows"
)

// App owns the composed native UI and the desktop integration objects tied to
// the main window.
type App struct {
	Runtime *app.Runtime
	Store   *appstate.Store
	Monitor *windows.MonitorManager
	SignIn  *windows.SignInManager
	Window  *mygo.Window

	airplayRenderer *airplayRenderer

	ctx            context.Context
	cancel         context.CancelFunc
	closeOnce      sync.Once
	backgroundOnce sync.Once

	unbindDrop       func()
	stopDisplayWatch func()
	stopLocaleSync   func()
	nowPlayingOff    func()
	settingsWin      *mygo.Window
}

func NewApp(runtime *app.Runtime, postMain func(func())) *App {
	if postMain == nil {
		postMain = func(fn func()) { fn() }
	}
	ctx, cancel := context.WithCancel(context.Background())
	store := appstate.NewStore(runtime.Services, postMain, mygo.Theme.IsDark)
	app := &App{
		Runtime: runtime,
		Store:   store,
		Monitor: windows.NewMonitorManager(store),
		SignIn:  windows.NewSignInManager(store),
		ctx:     ctx,
		cancel:  cancel,
	}
	if runtime != nil && runtime.Services != nil {
		app.airplayRenderer = newAirPlayRenderer(store, runtime.Services.AirPlay)
	}
	wireEvents(store)
	app.nowPlayingOff = wireNowPlaying(store)
	return app
}

func (a *App) StartBackground() {
	a.backgroundOnce.Do(func() {
		app.TraceStartup("background startup start")
		if a.Runtime != nil {
			a.Runtime.StartDeferredServices()
		}
		a.Store.RefreshLibrary()
		a.Store.RefreshStreaming()
		app.TraceStartup("background startup scheduled")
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
	app.TraceStartup("attach monitor configured")
	applyThemeSource := func(preference config.ThemePreference) {
		switch preference {
		case config.ThemeLight:
			mygo.Theme.SetSource(mygo.ThemeLight)
		case config.ThemeDark:
			mygo.Theme.SetSource(mygo.ThemeDark)
		default:
			mygo.Theme.SetSource(mygo.ThemeSystem)
		}
	}
	applyThemeSource(a.Store.ThemePreference.Peek())
	ui.Watch(a.Store.ThemePreference.Get, func(preference, _ config.ThemePreference) { applyThemeSource(preference) })
	installMenu := func() {
		menu := shell.BuildAppMenu(a.Store, win)
		if runtime.GOOS == "darwin" {
			mygo.App.SetMenu(menu)
		} else {
			win.SetMenu(menu)
		}
	}
	installMenu()
	app.TraceStartup("app menu installed")
	if a.stopLocaleSync != nil {
		a.stopLocaleSync()
	}
	a.stopLocaleSync = mygo.App.OnLocaleChanged(func(string) {
		installMenu()
		a.relocalizeWindows()
	})
	a.unbindDrop = shell.BindFileDrop(win, a.Store)
	app.TraceStartup("file drop bound")
	a.stopDisplayWatch = a.Monitor.StartDisplayWatch()
	app.TraceStartup("display watch started")
	a.Store.RefreshMonitors()
	app.TraceStartup("monitor refresh scheduled")
	win.OnShow(func() {
		a.StartBackground()
		app.TraceStartup("youtube window attach start")
		// Browsers cannot host the YouTube web view, and the website preview
		// should not surface that as an error.
		if runtime.GOOS != "js" {
			if err := windows.AttachYoutubeWindow(a.Store, win, false); err != nil {
				a.Store.ReportError("Attach YouTube player", err)
			}
		}
		app.TraceStartup("youtube window attach done")
	})
	app.TraceStartup("youtube window attach deferred")
}

// RootView composes the application shell, center workspace, playback chrome,
// overlays and global dialog/modal hosts.
func (a *App) RootView() ui.Element {
	store := a.Store
	theme := uikit.AdaptiveTheme()
	if runtime.GOOS == "darwin" {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
	}
	appstate.InstallNativeTheme(store)
	ui.Watch(store.SettingsOpen.Get, func(open, _ bool) {
		if a.Window == nil {
			return
		}
		if open {
			a.showSettingsWindow()
		} else if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
			a.settingsWin.Close()
		}
	})
	ui.Watch(store.InterfaceZoom.Get, func(zoom, _ float32) {
		if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
			a.settingsWin.SetMaximumSize(int(720*zoom), 0)
			a.settingsWin.SetSize(int(720*zoom), int(560*zoom))
		}
	})
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Position(style.Relative), style.Background(theme.Background))
	root.Children(func() {
		ui.Errored(func(err error, reset func()) {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(12), style.Padding(24)).Children(func() {
				ui.Text(store.T("errors.somethingWentWrong")).Style(style.FontSize(20), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
				message := err.Error()
				if message == "" {
					message = store.T("errors.somethingWentWrong")
				}
				ui.Text(message).Style(style.FontSize(13), style.TextColor(theme.TextDim), style.LineHeight(1.35), style.TextAlign(style.Center), style.MaxWidth(520))
				ui.PrimaryButton(store.T("common.tryAgain")).OnClick(reset)
			})
		}, func() {
			main := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
			main.Children(func() {
				shell.WindowChrome(store, shell.ChromeSlots{
					Window:                 a.Window,
					AirPlayButton:          func() { windows.AirPlayButton(store, a.Window) },
					MonitorButton:          func() { windows.MonitorPickerButton(store, a.Monitor) },
					ToggleFullscreenPlayer: a.toggleFullscreenPlayer,
				})
				ui.Show(func() bool {
					view := store.ActiveView.Get()
					return view != appstate.ViewOnboarding && view != appstate.ViewMissingLibrary
				}, func() { settings.BannerHost(store) })
				ui.DynamicOn(func() appstate.ViewID {
					if view := store.ActiveView.Get(); view == appstate.ViewOnboarding || view == appstate.ViewMissingLibrary {
						return view
					}
					return ""
				}, func(setup appstate.ViewID) {
					switch setup {
					case appstate.ViewOnboarding:
						settings.LibrarySetupView(store)
					case appstate.ViewMissingLibrary:
						settings.MissingLibraryRecoveryView(store)
					default:
						a.workspace()
					}
				})
			})

			windows.YoutubeLinkModal(store)
			shell.ToastHost(store)
		})
	})
	return root
}

func (a *App) toggleFullscreenPlayer() {
	if a.Monitor == nil || a.Store == nil {
		return
	}
	if a.Store.AudienceOpen.Peek() {
		a.Monitor.CloseAudience()
		return
	}
	if err := a.Monitor.OpenAudience(""); err != nil {
		a.Store.ReportError("Open audience display", err)
	}
}

// HandleDeepLink handles OpenKara URL-scheme actions. It returns true when
// the URL was recognized.
func (a *App) HandleDeepLink(raw string) bool {
	target, invalid := registryDeepLink(raw)
	if target == "" || a.Store == nil {
		if invalid == "" || !isOpenkaraLink(raw) {
			return false
		}
		a.Store.PendingInvalidRegistryLink.Set(invalid)
		a.Store.SettingsTab.Set(appstate.SettingsTabOnlineSources)
		a.Store.SettingsOpen.Set(true)
		return true
	}
	a.Store.PendingRegistryURL.Set(target)
	a.Store.PendingInvalidRegistryLink.Set("")
	a.Store.SettingsTab.Set(appstate.SettingsTabOnlineSources)
	a.Store.SettingsOpen.Set(true)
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

const (
	maxRegistryLinkChars        = 4096
	maxInvalidRegistryLinkRunes = 256
)

func isOpenkaraLink(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "openkara"
}

func invalidRegistryLinkDisplay(raw string) string {
	runes := []rune(raw)
	if len(runes) > maxInvalidRegistryLinkRunes {
		runes = runes[:maxInvalidRegistryLinkRunes]
	}
	return string(runes)
}

// registryDeepLink validates an openkara://add-registry link using the same
// trust-boundary rules as the Rust app: exactly one HTTPS registry URL, no
// credentials on either URL, no extra query values, and no fragments on the
// deep link itself.
func registryDeepLink(raw string) (target, invalid string) {
	invalid = invalidRegistryLinkDisplay(raw)
	if len([]rune(raw)) > maxRegistryLinkChars {
		return "", invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "openkara" || !strings.EqualFold(u.Host, "add-registry") || (u.Path != "" && u.Path != "/") || u.Port() != "" || u.Fragment != "" {
		return "", invalid
	}
	if u.User != nil {
		if _, hasPassword := u.User.Password(); u.User.Username() != "" || hasPassword {
			return "", invalid
		}
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 || len(query["url"]) != 1 {
		return "", invalid
	}
	registry, err := url.Parse(query["url"][0])
	if err != nil || registry.Scheme != "https" || registry.Host == "" {
		return "", invalid
	}
	if registry.User != nil {
		if _, hasPassword := registry.User.Password(); registry.User.Username() != "" || hasPassword {
			return "", invalid
		}
	}
	registry.Host = strings.ToLower(registry.Host)
	return registry.String(), ""
}

func (a *App) relocalizeWindows() {
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		a.settingsWin.SetTitle(a.Store.T("settings.title"))
	}
	if a.Monitor != nil {
		a.Monitor.Relocalize()
	}
	if a.SignIn != nil {
		a.SignIn.Relocalize()
	}
}

// showSettingsWindow opens or focuses the separate Settings window (⌘,).
func (a *App) showSettingsWindow() {
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		a.settingsWin.Show()
		a.settingsWin.Focus()
		return
	}
	title := "Settings"
	if a.Store.Services != nil && a.Store.Services.I18n != nil {
		title = a.Store.Services.I18n.T("settings.title")
	}
	zoom := a.Store.InterfaceZoom.Peek()
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     title,
		Width:     int(720 * zoom),
		Height:    int(560 * zoom),
		MinWidth:  720,
		MinHeight: 480,
		MaxWidth:  int(720 * zoom),
		// Browser windows are page layers without chrome to close them.
		Content: ui.View(func() { settings.View(a.Store, runtime.GOOS == "js") }),
	})
	a.settingsWin = win
	win.OnClosed(func() {
		a.settingsWin = nil
		if a.Store.SettingsOpen.Peek() {
			a.Store.SettingsOpen.Set(false)
		}
	})
}

func (a *App) workspace() ui.Element {
	store := a.Store
	theme := uikit.AdaptiveTheme()
	sourceBrowsers := windows.SourceBrowsers{}
	row := ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0.01), style.Background(theme.Background))
	row.Children(func() {
		shell.Sidebar(store)
		main := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.MinHeight(0.01), style.Height(style.Fill), style.Background(theme.Background))
		main.Role(ui.RoleMain).Label(store.T("a11y.mainContent"))
		main.Children(func() {
			content := ui.Row().Style(style.Grow(1), style.MinHeight(0.01), style.Width(style.Fill), style.Position(style.Relative), style.Background(theme.Background))
			content.Children(func() {
				center := ui.Box().Style(style.Grow(1), style.MinWidth(0.01), style.MinHeight(0.01), style.Height(style.Fill))
				center.Children(func() {
					ui.Dynamic(func() {
						switch store.ActiveView.Get() {
						case appstate.ViewStreaming:
							windows.StreamingBrowser(store, a.SignIn, sourceBrowsers)
						case appstate.ViewGlobalSearch:
							windows.GlobalSearchView(store)
						default:
							stage.PlaybackStage(store, func() ui.Element { return windows.YoutubeStageView(store) })
						}
					})
				})
				// With no room beside the lyrics, as with a large interface, Up Next covers them.
				stage.QueuePanel(store).Style(style.MaxWidth(style.Fill), style.When(func() bool { return content.Size().Get().Width < 560 },
					style.Position(style.Absolute), style.Right(0), style.Top(0), style.Background(theme.Surface)))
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
		if a.stopLocaleSync != nil {
			a.stopLocaleSync()
		}
		if a.nowPlayingOff != nil {
			a.nowPlayingOff()
			mygo.NowPlaying.Clear()
		}
		if a.Monitor != nil {
			a.Monitor.CloseAudience()
		}
		if a.airplayRenderer != nil {
			a.airplayRenderer.Close()
		}
		if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
			a.settingsWin.Close()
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
