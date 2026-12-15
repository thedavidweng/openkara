package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type settingsPage struct {
	tab      appstate.SettingsTab
	labelKey string
}

var settingsPages = []settingsPage{
	{appstate.SettingsTabLibrary, "settings.pages.library"},
	{appstate.SettingsTabOnlineSources, "settings.pages.onlineSources"},
	{appstate.SettingsTabSeparation, "settings.pages.separation"},
	{appstate.SettingsTabPlayback, "settings.pages.playback"},
	{appstate.SettingsTabPhoneRemote, "settings.pages.phoneRemote"},
	{appstate.SettingsTabGeneral, "settings.pages.general"},
}

// View is the content of the Settings window: a source list plus grouped
// settings rows. A native window owns its title and close control; closable
// adds one for hosts whose windows have no chrome, such as the browser.
func View(store *appstate.Store, closable bool) ui.Element {
	appstate.InstallNativeTheme(store)
	ui.Shortcut(0, ui.KeyEscape, func() { store.SettingsOpen.Set(false) })
	outer := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Background))
	outer.Children(func() {
		ui.DynamicOn(func() string { return store.Locale.Get() }, func(_ string) {
			settingsContent(store, closable)
		})
	})
	return outer
}

func settingsContent(store *appstate.Store, closable bool) {
	theme := themeOf(store)
	selected := ui.NewSignal(string(store.SettingsTab.Peek()))
	ui.Watch(selected.Get, func(value, _ string) {
		store.SettingsTab.Set(appstate.SettingsTab(value))
	})
	ui.Watch(func() string { return string(store.SettingsTab.Get()) }, func(value, _ string) {
		if value != selected.Peek() {
			selected.Set(value)
		}
	})
	statuses, refreshStatuses := modelStatuses(store)

	root := ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Position(style.Relative), style.Background(theme.Background))
	root.Children(func() {
		pendingRegistryDialog(store)
		side := ui.Column().Style(style.Width(178), style.Height(style.Fill), style.NoShrink(true), style.Background(theme.Sidebar), style.Padding(12, 8), style.BorderWidth(0, 1, 0, 0), style.BorderColor(theme.Border))
		side.Children(func() {
			ui.Sidebar(selected, func() {
				for _, page := range settingsPages {
					id := string(page.tab)
					ui.SidebarItem(id, nil, tr(store, page.labelKey)).Style(style.Dynamic(func() style.Attr {
						if uikit.Tactile.Get() && selected.Get() == id {
							return style.Of(uikit.Selected, style.TextColor(theme.Text), style.Hover(style.Background(style.Transparent)))
						}
						return style.Of()
					}))
				}
			}).Label(tr(store, "settings.pagesLabel")).Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Transparent))
		})

		scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Background))
		scroll.Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center)).Children(func() {
				content := ui.Column().Style(style.Width(style.Fill), style.MaxWidth(560), style.Gap(28), style.Padding(24, 28, 36, 28))
				content.Children(func() {
					ui.Dynamic(func() {
						switch store.SettingsTab.Get() {
						case appstate.SettingsTabOnlineSources:
							onlineSourcesPage(store, theme)
						case appstate.SettingsTabSeparation:
							separationPage(store, theme, statuses, refreshStatuses)
						case appstate.SettingsTabPlayback:
							playbackPage(store, theme)
						case appstate.SettingsTabPhoneRemote:
							phoneRemotePage(store, theme)
						case appstate.SettingsTabGeneral:
							generalPage(store, theme, statuses)
						default:
							libraryPage(store, theme)
						}
					})
				})
			})
		})
		if closable {
			uikit.IconBtn(theme, uikit.IconClose, tr(store, "common.close"), func() { store.SettingsOpen.Set(false) }).
				Style(style.Position(style.Absolute), style.Top(12), style.Right(12))
		}
	})
}
