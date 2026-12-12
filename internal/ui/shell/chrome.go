package shell

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// ChromeSlots are optional pieces supplied by neighboring shell/player
// features. Button slots are builders because native elements belong to the
// element tree in which they are created.
type ChromeSlots struct {
	AirPlayButton          func()
	MonitorButton          func()
	Window                 *mygo.Window
	OnImport               func()
	ToggleFullscreenPlayer func()
	ForceCustomBar         bool
}

//go:embed openkara-app-icon.png
var openKaraAppIconPNG []byte

var openKaraAppIcon = sync.OnceValue(func() *ui.Bitmap {
	bitmap, _ := ui.DecodeBitmapScaled(openKaraAppIconPNG, 52)
	return bitmap
})

func chromeIconButton[V ui.StringValue](theme uikit.Theme, icon uikit.IconName, svg *ui.SVG, label, tooltip V, active func() bool, desktop bool, onClick func()) ui.Element {
	size, radius, iconSize := float32(29), float32(9.75), float32(16)
	activeBG := theme.Hover.Alpha(0.86)
	if desktop {
		size, radius, iconSize = 24.75, 4.875, 15
		activeBG = theme.Hover
	}
	button := ui.Button("").Label(label).Tooltip(tooltip).OnClick(onClick)
	return button.Style(s.Width(size), s.MinWidth(size), s.Height(size), s.MinHeight(size), s.Padding(0), s.Gap(0),
		s.Radius(radius), s.BorderWidth(0), s.Background(s.Transparent), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if active != nil && active() {
				return s.Of(s.Background(activeBG), s.TextColor(theme.Text))
			}
			return s.Of(s.Background(s.Transparent), s.TextColor(theme.TextDim), s.Hover(s.Background(theme.GhostHover), s.TextColor(theme.Text)),
				s.Pressed(s.Background(theme.GhostHover), s.TextColor(theme.Text)))
		}),
	).Children(func() {
		if svg != nil {
			uikit.SvgIcon(svg, iconSize)
		} else {
			uikit.Icon(icon, iconSize)
		}
	})
}

func importButton(store *appstate.Store, theme uikit.Theme, desktop bool, onClick func()) ui.Element {
	hoverText, iconSize := theme.Text, float32(14)
	if !desktop {
		hoverText = s.Hex("#ffffff")
	} else {
		iconSize = 13
	}
	label := store.TD("toolbar.import")
	tooltip := func() string {
		store.Locale.Get()
		return tr(store, "toolbar.import") + " (" + primaryShortcutDisplay("O") + ")"
	}
	return ui.Button("").Label(label).Tooltip(tooltip).OnClick(onClick).Style(
		s.Align(s.Center), s.Gap(4.875), s.Padding(3.25, 8.125), s.Radius(4.875), s.BorderWidth(1), s.BorderColor(theme.BorderLight),
		s.Background(theme.Hover), s.TextColor(theme.Text), s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Hover(s.Background(theme.Active), s.BorderColor(theme.BorderLight.Mix(theme.Accent, 0.24)), s.TextColor(hoverText)), s.Pressed(s.Background(theme.Active))).Children(func() {
		uikit.SvgIcon(uploadCloudSVG, iconSize)
		txt(label, 12, theme.Text, s.FontWeight(s.Medium), s.NoShrink(true))
	})
}

func chromeDivider(theme uikit.Theme) ui.Element {
	return ui.Box().Style(s.Width(1), s.Height(13), s.NoShrink(true), s.Background(theme.BorderLight))
}

func windowControl(theme uikit.Theme, svg *ui.SVG, iconSize float32, label string, danger bool, onClick func()) ui.Element {
	hoverBG, hoverFG := theme.GhostHover, theme.Text
	if danger {
		hoverBG, hoverFG = s.Hex("#c42b1c"), s.Hex("#ffffff")
	}
	return ui.Button("").Label(label).Tooltip(label).OnClick(onClick).Style(s.Width(29.25), s.MinWidth(29.25), s.Height(22.75), s.MinHeight(22.75), s.Padding(0), s.Gap(0), s.Radius(4.875),
		s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(theme.TextDim), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Hover(s.Background(hoverBG), s.TextColor(hoverFG)), s.Pressed(s.Background(hoverBG), s.TextColor(hoverFG))).Children(func() { uikit.SvgIcon(svg, iconSize) })
}

func openYouTubeLinkDialog(store *appstate.Store) {
	if youtubeEnabled(store) {
		store.YoutubeLinkOpen.Set(true)
	}
}

func importDialogDefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	music := filepath.Join(home, "Music")
	if info, err := os.Stat(music); err == nil && info.IsDir() {
		return music
	}
	return home
}

var importDialogExtensions = []string{"mp3", "flac", "wav", "ogg", "m4a", "aac", "wma", "opus", "aiff", "aif", "cdg", "zip", "lrc"}

func promptImport(store *appstate.Store) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       tr(store, "library.importMusic"),
		DefaultPath: importDialogDefaultPath(),
		Multiple:    true,
		Filters:     []mygo.FileFilter{{Name: tr(store, "library.importPrompt.audioLyricsFilter"), Extensions: importDialogExtensions}},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	expanded, err := store.Services.Library.ExpandImportPaths(context.Background(), paths)
	if err != nil {
		store.ReportError(tr(store, "library.importMusic"), err)
		return
	}
	if expanded.SongCount <= 0 {
		return
	}
	confirmed, messageErr := mygo.Dialog.Message(mygo.MessageOptions{
		Type:          mygo.MessageWarning,
		Title:         tr(store, "library.importPrompt.confirmTitle"),
		Message:       tr(store, "library.importPrompt.confirmMessage", map[string]any{"songCount": expanded.SongCount}),
		Buttons:       []string{tr(store, "library.importPrompt.confirmOk"), tr(store, "common.cancel")},
		DefaultButton: 0,
		CancelButton:  1,
	})
	if messageErr == nil && confirmed.Button == 0 {
		ImportPaths(store, paths)
	}
}

func importAction(store *appstate.Store, slots ChromeSlots) func() {
	return func() {
		if slots.OnImport != nil {
			slots.OnImport()
			return
		}
		promptImport(store)
	}
}

func macLeadingControlsSpace(bar ui.Reader[ui.TitleBar]) float32 {
	left := bar.Get().Left
	if left <= 0 {
		return 78
	}
	return max(float32(78), left+14)
}

func toggleSidebarButton(theme uikit.Theme, store *appstate.Store, desktop bool) ui.Element {
	label := store.TD("toolbar.toggleSidebar")
	tooltip := func() string {
		store.Locale.Get()
		return tr(store, "toolbar.toggleSidebar") + " (" + primaryShortcutDisplay("B") + ")"
	}
	return chromeIconButton(theme, "", panelLeftSVG, label, tooltip, store.SidebarOpen.Get, desktop, func() {
		store.SidebarOpen.Set(!store.SidebarOpen.Peek())
	})
}

func settingsButton(theme uikit.Theme, store *appstate.Store, desktop bool) ui.Element {
	label := store.TD("toolbar.settings")
	tooltip := func() string {
		store.Locale.Get()
		return tr(store, "toolbar.settings") + " (" + primaryShortcutDisplay(",") + ")"
	}
	return chromeIconButton(theme, uikit.IconSettings, nil, label, tooltip, store.SettingsOpen.Get, desktop, func() {
		store.SettingsOpen.Set(!store.SettingsOpen.Peek())
	})
}

func chromeActionsVisible(store *appstate.Store) bool {
	view := store.ActiveView.Get()
	return view != appstate.ViewOnboarding && view != appstate.ViewMissingLibrary
}

func dragRegion(attrs ...s.Attr) ui.Element {
	return ui.Box().Style(attrs...).DragWindow()
}

func renderMacChrome(store *appstate.Store, slots ChromeSlots, theme uikit.Theme, root ui.Element) {
	titleBar := ui.Current().TitleBar()
	root.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(9.75), s.NoShrink(true), s.Dynamic(func() s.Attr { return s.Padding(0, 0, 0, macLeadingControlsSpace(titleBar)) })).Children(func() {
			ui.Show(func() bool { return chromeActionsVisible(store) }, func() {
				toggleSidebarButton(theme, store, false)
				chromeDivider(theme)
				importButton(store, theme, false, importAction(store, slots))
			})
		})
		dragRegion(s.Grow(1), s.MinWidth(0.01), s.Height(s.Percent(100)), s.Padding(0, 13))
		ui.Row().Style(s.Align(s.Center), s.Gap(3.25), s.NoShrink(true)).Children(func() {
			ui.Show(func() bool { return chromeActionsVisible(store) }, func() {
				settingsButton(theme, store, false)
				if slots.AirPlayButton != nil {
					slots.AirPlayButton()
				}
				if slots.MonitorButton != nil {
					slots.MonitorButton()
				}
			})
		})
	})
}

func renderDesktopChrome(store *appstate.Store, slots ChromeSlots, theme uikit.Theme, root ui.Element) {
	windowSize := ui.Current().Size()
	root.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(9.75), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6.5), s.NoShrink(true)).Children(func() {
				if bitmap := openKaraAppIcon(); bitmap != nil {
					ui.Image(bitmap).Fit(ui.Cover).Style(s.Width(13), s.Height(13), s.NoShrink(true))
				} else {
					uikit.Icon(uikit.IconMusic, 13).Style(s.TextColor(theme.Accent))
				}
				txt("OpenKara", 12, theme.Text, s.FontWeight(s.Semibold), s.LetterSpacing(0.24), s.NoShrink(true))
			})
			ui.Show(func() bool { return chromeActionsVisible(store) }, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(3.25), s.NoShrink(true)).Children(func() {
					toggleSidebarButton(theme, store, true)
					importButton(store, theme, true, importAction(store, slots))
				})
				chromeDivider(theme)
			})
		})
		dragRegion(s.Grow(1), s.MinWidth(0.01), s.Height(s.Percent(100)))
		ui.Row().Style(s.Align(s.Center), s.Gap(3.25), s.NoShrink(true)).Children(func() {
			ui.Show(func() bool { return chromeActionsVisible(store) }, func() {
				settingsButton(theme, store, true)
				if slots.AirPlayButton != nil && runtime.GOOS == "darwin" {
					slots.AirPlayButton()
				}
				chromeDivider(theme)
				if slots.MonitorButton != nil {
					slots.MonitorButton()
				}
				chromeDivider(theme)
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(1.625), s.NoShrink(true)).Children(func() {
				windowControl(theme, minusSVG, 14, "Minimize", false, func() {
					if slots.Window != nil {
						slots.Window.Minimize()
					}
				})
				ui.Dynamic(func() {
					_ = windowSize.Get()
					icon, iconSize, label := squareSVG, float32(12), "Maximize"
					if slots.Window != nil && slots.Window.IsMaximized() {
						icon, iconSize, label = copySVG, 13, "Restore"
					}
					windowControl(theme, icon, iconSize, label, false, func() {
						if slots.Window != nil {
							slots.Window.ToggleMaximize()
						}
					}).MaximizeButton()
				})
				windowControl(theme, closeSVG, 14, "Close", true, func() {
					if slots.Window != nil {
						slots.Window.Close()
					}
				})
			})
		})
	})
}

// WindowChrome renders the desktop chrome and toolbar. The root itself is a
// window drag region; interactive children remain clickable above it.
func WindowChrome(store *appstate.Store, slots ChromeSlots) ui.Element {
	BindShortcuts(store, slots.ToggleFullscreenPlayer)
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	macChrome := runtime.GOOS == "darwin" && !slots.ForceCustomBar
	height, background, paddingX := float32(48), theme.Toolbar, float32(13)
	if !macChrome {
		height, background, paddingX = 35.75, background.Alpha(0.96), 9.75
	}
	bar := s.Of(s.Background(background), s.BorderWidth(0, 0, 1, 0))
	// Setup screens have nothing to put in the toolbar, so the bar blends into the page.
	bare := s.Of(s.Background(theme.Background), s.BorderWidth(0))
	root := ui.Row().Label(store.TD("a11y.windowChrome")).DragWindow().Style(
		s.Width(s.Percent(100)), s.Height(height), s.MinHeight(height), s.NoShrink(true), s.Align(s.Center), s.Padding(0, paddingX), s.BorderColor(theme.Border),
		s.Dynamic(func() s.Attr {
			if chromeActionsVisible(store) {
				return bar
			}
			return bare
		}))
	root.OnWindowDoubleClick(func() {
		if slots.Window != nil {
			slots.Window.ToggleMaximize()
		}
	})
	if macChrome {
		renderMacChrome(store, slots, theme, root)
	} else {
		renderDesktopChrome(store, slots, theme, root)
	}
	return root
}
