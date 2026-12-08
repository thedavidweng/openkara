package shell

import (
	_ "embed"
	"runtime"
	"sync"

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
	ForceCustomBar bool
}

//go:embed openkara-app-icon.png
var openKaraAppIconPNG []byte

var openKaraAppIcon = sync.OnceValue(func() *ui.Bitmap {
	bitmap, _ := ui.DecodeBitmapScaled(openKaraAppIconPNG, 52)
	return bitmap
})

func chromeIconButton(theme uikit.Theme, icon uikit.IconName, svg *ui.SVG, label, tooltip string, active func() bool, desktop bool, onClick func()) ui.Element {
	size, radius, iconSize := float32(29), float32(9.75), float32(16)
	activeBG := theme.Hover.Alpha(0.86)
	if desktop {
		size, radius, iconSize = 24.75, 4.875, 15
		activeBG = theme.Hover
	}
	button := ui.Button("").Label(label)
	if tooltip != "" {
		button.Tooltip(tooltip)
	}
	if onClick != nil {
		button.OnClick(onClick)
	}
	isActive := func() bool { return active != nil && active() }
	button.Style(
		style.Width(size), style.MinWidth(size), style.Height(size), style.MinHeight(size),
		style.Padding(0), style.Gap(0), style.Radius(radius), style.BorderWidth(0),
		style.Background(style.Transparent), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Dynamic(func() style.Attr {
			if isActive() {
				return style.Of(
					style.Background(activeBG), style.TextColor(theme.Text),
					style.Shadow(style.BoxShadow{Y: 10, Blur: 24, Color: style.RGBA(0, 0, 0, 0.16)}),
				)
			}
			return style.Of(
				style.Background(style.Transparent), style.TextColor(theme.TextDim),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
				style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
			)
		}),
	)
	button.Children(func() {
		if svg != nil {
			uikit.SvgIcon(svg, iconSize)
		} else {
			uikit.Icon(icon, iconSize)
		}
	})
	return button
}

func importButton(theme uikit.Theme, desktop bool, onClick func()) ui.Element {
	button := ui.Button("").Label("Import").Tooltip("Import (" + primaryShortcutDisplay("O") + ")")
	if onClick != nil {
		button.OnClick(onClick)
	}
	hoverText := theme.Text
	if !desktop {
		hoverText = style.Hex("#ffffff")
	}
	iconSize := float32(14)
	if desktop {
		iconSize = 13
	}
	button.Style(
		style.Align(style.Center), style.Gap(4.875), style.Padding(3.25, 8.125),
		style.Radius(4.875), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.Background(theme.Hover), style.TextColor(theme.Text), style.FontSize(12), style.FontWeight(style.Medium),
		style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Hover(
			style.Background(theme.Active), style.BorderColor(theme.BorderLight.Mix(theme.Accent, 0.24)), style.TextColor(hoverText),
		),
		style.Pressed(style.Background(theme.Active)),
	)
	button.Children(func() {
		uikit.SvgIcon(uploadCloudSVG, iconSize)
		ui.Text("Import").Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoShrink(true))
	})
	return button
}

func chromeDivider(theme uikit.Theme) ui.Element {
	return ui.Box().Style(style.Width(1), style.Height(13), style.NoShrink(true), style.Background(theme.BorderLight))
}

func windowControl(theme uikit.Theme, svg *ui.SVG, iconSize float32, label, tooltip string, danger bool, onClick func()) ui.Element {
	button := ui.Button("").Label(label).Tooltip(tooltip)
	if onClick != nil {
		button.OnClick(onClick)
	}
	hoverBG := theme.GhostHover
	hoverFG := theme.Text
	if danger {
		hoverBG = style.Hex("#c42b1c")
		hoverFG = style.Hex("#ffffff")
	}
	button.Style(
		style.Width(29.25), style.MinWidth(29.25), style.Height(22.75), style.MinHeight(22.75),
		style.Padding(0), style.Gap(0), style.Radius(4.875), style.BorderWidth(0),
		style.Background(style.Transparent), style.TextColor(theme.TextDim), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Hover(style.Background(hoverBG), style.TextColor(hoverFG)),
		style.Pressed(style.Background(hoverBG), style.TextColor(hoverFG)),
	)
	button.Children(func() { uikit.SvgIcon(svg, iconSize) })
	return button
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

func macLeadingControlsSpace(bar ui.Reader[ui.TitleBar]) float32 {
	left := bar.Get().Left
	if left <= 0 {
		return 78
	}
	return max(float32(78), left+14)
}

func renderMacChrome(store *uistate.AppStore, slots ChromeSlots, theme uikit.Theme, root ui.Element) {
	titleBar := ui.Current().TitleBar()
	root.Children(func() {
		left := ui.Row().Style(style.Align(style.Center), style.Gap(9.75), style.NoShrink(true), style.Dynamic(func() style.Attr {
			return style.Padding(0, 0, 0, macLeadingControlsSpace(titleBar))
		}))
		left.Children(func() {
			chromeIconButton(theme, "", panelLeftSVG, "Toggle sidebar", "Toggle sidebar ("+primaryShortcutDisplay("B")+")", store.SidebarOpen.Get, false, func() {
				store.SidebarOpen.Set(!store.SidebarOpen.Peek())
			})
			chromeDivider(theme)
			importButton(theme, false, importAction(store, slots))
		})

		drag := ui.Box().Style(style.Grow(1), style.MinWidth(0.01), style.Height(style.Percent(100)), style.Padding(0, 13))
		drag.DragWindow()

		right := ui.Row().Style(style.Align(style.Center), style.Gap(13), style.NoShrink(true))
		right.Children(func() {
			chromeIconButton(theme, uikit.IconSettings, nil, "Settings", "Settings ("+primaryShortcutDisplay(",")+")", store.SettingsOpen.Get, false, func() {
				store.SettingsOpen.Set(!store.SettingsOpen.Peek())
			})
			if slots.AirPlayButton != nil {
				slots.AirPlayButton()
			}
			if slots.MonitorButton != nil {
				slots.MonitorButton()
			}
		})

	})
}

func renderDesktopChrome(store *uistate.AppStore, slots ChromeSlots, theme uikit.Theme, root ui.Element) {
	windowSize := ui.Current().Size()
	root.Children(func() {
		left := ui.Row().Style(style.Align(style.Center), style.Gap(9.75), style.NoShrink(true))
		left.Children(func() {
			identity := ui.Row().Style(style.Align(style.Center), style.Gap(6.5), style.NoShrink(true))
			identity.Children(func() {
				if bitmap := openKaraAppIcon(); bitmap != nil {
					ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(13), style.Height(13), style.NoShrink(true))
				} else {
					uikit.Icon(uikit.IconMusic, 13).Style(style.TextColor(theme.Accent))
				}
				ui.Text("OpenKara").Style(style.FontSize(12), style.FontWeight(style.Semibold), style.LetterSpacing(0.24), style.TextColor(theme.Text), style.NoShrink(true))
			})

			controls := ui.Row().Style(style.Align(style.Center), style.Gap(3.25), style.NoShrink(true))
			controls.Children(func() {
				chromeIconButton(theme, "", panelLeftSVG, "Toggle sidebar", "Toggle sidebar ("+primaryShortcutDisplay("B")+")", store.SidebarOpen.Get, true, func() {
					store.SidebarOpen.Set(!store.SidebarOpen.Peek())
				})
				importButton(theme, true, importAction(store, slots))
			})
			chromeDivider(theme)
		})

		drag := ui.Box().Style(style.Grow(1), style.MinWidth(0.01), style.Height(style.Percent(100)))
		drag.DragWindow()

		right := ui.Row().Style(style.Align(style.Center), style.Gap(3.25), style.NoShrink(true))
		right.Children(func() {
			chromeIconButton(theme, uikit.IconSettings, nil, "Settings", "Settings ("+primaryShortcutDisplay(",")+")", store.SettingsOpen.Get, true, func() {
				store.SettingsOpen.Set(!store.SettingsOpen.Peek())
			})
			if slots.AirPlayButton != nil && runtime.GOOS == "darwin" {
				slots.AirPlayButton()
			}
			chromeDivider(theme)
			if slots.MonitorButton != nil {
				slots.MonitorButton()
			}
			chromeDivider(theme)
			windowControls := ui.Row().Style(style.Align(style.Center), style.Gap(1.625), style.NoShrink(true))
			windowControls.Children(func() {
				windowControl(theme, minusSVG, 14, "Minimize", "Minimize", false, func() {
					if slots.Window != nil {
						slots.Window.Minimize()
					}
				})
				ui.Dynamic(func() {
					_ = windowSize.Get()
					maximizeIcon, maximizeIconSize, maximizeLabel := squareSVG, float32(12), "Maximize"
					if slots.Window != nil && slots.Window.IsMaximized() {
						maximizeIcon, maximizeIconSize, maximizeLabel = copySVG, 13, "Restore"
					}
					maximized := windowControl(theme, maximizeIcon, maximizeIconSize, maximizeLabel, maximizeLabel, false, func() {
						if slots.Window != nil {
							slots.Window.ToggleMaximize()
						}
					})
					maximized.MaximizeButton()
				})
				windowControl(theme, closeSVG, 14, "Close", "Close", true, func() {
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
func WindowChrome(store *uistate.AppStore, slots ChromeSlots) ui.Element {
	BindShortcuts(store, slots.Window)
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	macChrome := runtime.GOOS == "darwin" && !slots.ForceCustomBar
	height := float32(48)
	background := theme.Toolbar
	paddingX := float32(13)
	if !macChrome {
		height = 35.75
		background = background.Alpha(0.96)
		paddingX = 9.75
	}
	root := ui.Row().Label("Window chrome")
	root.DragWindow()
	root.Style(
		style.Width(style.Percent(100)), style.Height(height), style.MinHeight(height), style.NoShrink(true),
		style.Align(style.Center), style.Background(background), style.Padding(0, paddingX),
	)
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
