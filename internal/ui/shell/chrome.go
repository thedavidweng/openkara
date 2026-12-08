package shell

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// ChromeSlots are optional pieces supplied by neighboring shell/player
// features. Button slots are builders because native elements belong to the
// element tree in which they are created.
type ChromeSlots struct {
	AirPlayButton  func()
	MonitorButton  func()
	Window         *mygo.Window
	OnImport       func()
	OnYouTube      func()
	ForceCustomBar bool
}

func toolbarButton(theme uikit.Theme, icon uikit.IconName, label, tooltip string, onClick func()) ui.Element {
	return uikit.Button(theme, "", uikit.ButtonOptions{
		Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: icon,
		AriaLabel: label, Tooltip: tooltip, OnClick: onClick,
	}).Style(style.Width(30), style.MinWidth(30), style.Height(28), style.Padding(0))
}

func openYouTubeLinkDialog(store *uistate.AppStore) {
	if !youtubeEnabled(store) {
		return
	}
	store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogYoutubeLink, YoutubeLink: &uistate.YoutubeLinkDialog{URL: store.ActiveYoutubeURL.Peek()}})
}

func promptImport(store *uistate.AppStore) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "Import karaoke files", Multiple: true})
	if err == nil && len(paths) > 0 {
		ImportPaths(store, paths)
	}
}

func importAction(store *uistate.AppStore, slots ChromeSlots) func() {
	return func() {
		if slots.OnImport != nil {
			slots.OnImport()
			return
		}
		promptImport(store)
	}
}

func youtubeAction(store *uistate.AppStore, slots ChromeSlots) func() {
	return func() {
		if slots.OnYouTube != nil {
			slots.OnYouTube()
			return
		}
		openYouTubeLinkDialog(store)
	}
}

func windowControl(theme uikit.Theme, label, tooltip string, danger bool, onClick func()) ui.Element {
	variant := uikit.ButtonGhost
	if danger {
		variant = uikit.ButtonDanger
	}
	return uikit.Button(theme, label, uikit.ButtonOptions{Variant: variant, Size: uikit.ButtonSmall, AriaLabel: tooltip, Tooltip: tooltip, OnClick: onClick}).
		Style(style.Width(34), style.MinWidth(34), style.Height(28), style.Padding(0), style.FontSize(13), style.Radius(0))
}

// WindowChrome renders the desktop chrome and toolbar. The root itself is a
// window drag region; interactive children remain clickable above it.
func WindowChrome(store *uistate.AppStore, slots ChromeSlots) ui.Element {
	BindShortcuts(store, slots.Window)
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	customControls := slots.ForceCustomBar || runtime.GOOS != "darwin"
	root := ui.Row().Label("Window chrome")
	root.DragWindow()
	root.Style(
		style.Width(style.Percent(100)), style.Height(48), style.MinHeight(48), style.NoShrink(true),
		style.Align(style.Center), style.Gap(4), style.Background(theme.Surface),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border),
		style.Dynamic(func() style.Attr {
			left := float32(10)
			if runtime.GOOS == "darwin" && !slots.ForceCustomBar {
				left = max(float32(10), ui.Current().TitleBar().Get().Left+8)
			}
			return style.Padding(0, 10, 0, left)
		}),
	)
	root.OnWindowDoubleClick(func() {
		if slots.Window != nil {
			slots.Window.ToggleMaximize()
		}
	})

	root.Children(func() {
		toolbarButton(theme, uikit.IconChevronRight, "Toggle sidebar", "Toggle sidebar (Ctrl+B)", func() {
			store.SidebarOpen.Set(!store.SidebarOpen.Peek())
		}).Style(style.Dynamic(func() style.Attr {
			if store.SidebarOpen.Get() {
				return style.TextColor(theme.Accent)
			}
			return style.TextColor(theme.TextMuted)
		}))

		toolbarButton(theme, uikit.IconSearch, "Global search", "Search (Ctrl+F)", func() {
			store.SidebarOpen.Set(true)
			requestSearchFocus()
		})

		toolbarButton(theme, uikit.IconPlus, "Import files", "Import (Ctrl+O)", importAction(store, slots))

		ui.Show(func() bool { return youtubeEnabled(store) }, func() {
			toolbarButton(theme, uikit.IconYouTube, "Open YouTube link", "YouTube link (Ctrl+L)", youtubeAction(store, slots))
		})

		if slots.AirPlayButton != nil {
			slots.AirPlayButton()
		}
		if slots.MonitorButton != nil {
			slots.MonitorButton()
		}

		ui.Spacer()
		ui.Text(func() string {
			if song := store.CurrentSong.Get(); song != nil {
				return displayTitle(*song) + " — " + displayArtist(*song)
			}
			return "OpenKara"
		}).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextMuted), style.NoShrink(true))
		ui.Spacer()

		toolbarButton(theme, uikit.IconQueue, "Toggle queue", "Queue (Ctrl+Q)", func() {
			store.QueueOpen.Set(!store.QueueOpen.Peek())
		}).Style(style.Dynamic(func() style.Attr {
			if store.QueueOpen.Get() {
				return style.TextColor(theme.Accent)
			}
			return style.TextColor(theme.TextMuted)
		}))

		toolbarButton(theme, uikit.IconSettings, "Settings", "Settings (Ctrl+,)", func() {
			store.SettingsOpen.Set(!store.SettingsOpen.Peek())
		}).Style(style.Dynamic(func() style.Attr {
			if store.SettingsOpen.Get() {
				return style.TextColor(theme.Accent)
			}
			return style.TextColor(theme.TextMuted)
		}))

		if customControls {
			ui.Box().Style(style.Width(1), style.Height(20), style.Background(theme.Border), style.Margin(0, 4, 0, 4))
			windowControl(theme, "–", "Minimize", false, func() {
				if slots.Window != nil {
					slots.Window.Minimize()
				}
			})
			max := windowControl(theme, "□", "Maximize", false, func() {
				if slots.Window != nil {
					slots.Window.ToggleMaximize()
				}
			})
			max.MaximizeButton()
			windowControl(theme, "×", "Close", true, func() {
				if slots.Window != nil {
					slots.Window.Close()
				}
			})
		}
	})
	return root
}
