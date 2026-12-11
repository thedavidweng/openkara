package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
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

// View is the content of the native Settings window. The window owns its title
// and close control; the content is a source list plus grouped settings rows.
func View(store *appstate.Store) ui.Element {
	setNativeTheme := func(dark bool) {
		if dark {
			ui.Current().SetTheme(ui.DarkTheme())
		} else {
			ui.Current().SetTheme(ui.LightTheme())
		}
	}
	setNativeTheme(store.DarkMode.Peek())
	ui.Watch(store.DarkMode.Get, func(dark, _ bool) { setNativeTheme(dark) })
	type appearanceKey struct {
		dark   bool
		locale string
	}
	outer := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Background))
	outer.Children(func() {
		ui.DynamicOn(func() appearanceKey {
			return appearanceKey{dark: store.DarkMode.Get(), locale: store.Locale.Get()}
		}, func(_ appearanceKey) {
			settingsContent(store)
		})
	})
	return outer
}

func settingsContent(store *appstate.Store) {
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

	root := ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Background))
	root.Children(func() {
		pendingRegistryDialog(store)
		side := ui.Column().Style(style.Width(178), style.Height(style.Fill), style.NoShrink(true), style.Background(theme.Sidebar), style.Padding(12, 8))
		side.Children(func() {
			ui.Sidebar(selected, func() {
				for _, page := range settingsPages {
					ui.SidebarItem(string(page.tab), nil, tr(store, page.labelKey))
				}
			}).Label(tr(store, "settings.pagesLabel")).Style(style.Width(style.Fill), style.Height(style.Fill))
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
							generalPage(store, theme)
						default:
							libraryPage(store, theme)
						}
					})
				})
			})
		})
	})
}
