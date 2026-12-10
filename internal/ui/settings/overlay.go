package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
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
	{appstate.SettingsTabGeneral, "settings.pages.general"},
}

// SettingsOverlay is the preferences view: five pages with roving-tab keyboard
// navigation and Escape to close. Below 624px the selector becomes horizontal.
func SettingsOverlay(store *appstate.Store) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
	root.Children(func() {
		ui.Show(store.SettingsOpen, func() {
			ui.Shortcut(0, ui.KeyEscape, func() { store.SettingsOpen.Set(false) })
			statuses, refreshStatuses := modelStatuses(store)
			verticalNav := ui.NewSignal(true)
			scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.SurfaceMuted))
			scroll.Draw(func(_ *ui.Painter, r ui.Rect) {
				if vertical := r.W >= 624; vertical != verticalNav.Peek() {
					verticalNav.Set(vertical)
				}
			})
			scroll.Children(func() {
				content := ui.Column().Style(style.Width(style.Fill), style.MaxWidth(832), style.Margin(0, style.AutoMargin), style.Gap(theme.Spacing.LG), style.Padding(func() float32 {
					if verticalNav.Get() {
						return 32
					}
					return 16
				}))
				content.Children(func() {
					header := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center))
					header.Children(func() {
						ui.Text(trd(store, "settings.title")).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.Grow(1))
						uikit.IconBtn(theme, uikit.IconClose, tr(store, "common.close"), func() { store.SettingsOpen.Set(false) })
					})
					ui.Dynamic(func() {
						vertical := verticalNav.Get()
						body := ui.Row().Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(theme.Spacing.LG))
						if !vertical {
							body = ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Spacing.LG))
						}
						body.Children(func() {
							settingsNav(store, theme, vertical)
							settingsContent(store, theme, statuses, refreshStatuses)
						})
					})
				})
			})
		})
	})
	return root
}

func settingsContent(store *appstate.Store, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	pages := ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Gap(theme.Spacing.LG))
	pages.Children(func() {
		for _, page := range settingsPages {
			page := page
			ui.Show(func() bool { return store.SettingsTab.Get() == page.tab }, func() {
				switch page.tab {
				case appstate.SettingsTabLibrary:
					libraryPage(store, theme)
				case appstate.SettingsTabOnlineSources:
					onlineSourcesPage(store, theme)
				case appstate.SettingsTabSeparation:
					separationPage(store, theme, statuses, refreshStatuses)
				case appstate.SettingsTabPlayback:
					playbackPage(store, theme)
				case appstate.SettingsTabGeneral:
					generalPage(store, theme)
				}
			})
		}
	})
}

func settingsNav(store *appstate.Store, theme uikit.Theme, vertical bool) {
	move := func(delta int) {
		index := 0
		for i, page := range settingsPages {
			if page.tab == store.SettingsTab.Peek() {
				index = i
			}
		}
		store.SettingsTab.Set(settingsPages[(index+delta+len(settingsPages))%len(settingsPages)].tab)
	}
	nav := ui.Column().Style(style.Gap(2), style.NoShrink(true))
	if vertical {
		nav.Style(style.Width(150))
	} else {
		nav.Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Wrap(true))
	}
	nav.Label(tr(store, "settings.pagesLabel"))
	nav.OnKey(func(key ui.KeyEvent) bool {
		switch key.Key {
		case ui.KeyDown, ui.KeyRight:
			move(1)
		case ui.KeyUp, ui.KeyLeft:
			move(-1)
		case ui.KeyHome:
			store.SettingsTab.Set(settingsPages[0].tab)
		case ui.KeyEnd:
			store.SettingsTab.Set(settingsPages[len(settingsPages)-1].tab)
		default:
			return false
		}
		return true
	})
	nav.Children(func() {
		for _, page := range settingsPages {
			page := page
			button := uikit.Button(theme, trd(store, page.labelKey), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { store.SettingsTab.Set(page.tab) }})
			button.Selected(func() bool { return store.SettingsTab.Get() == page.tab })
			button.Label(tr(store, page.labelKey))
			if vertical {
				button.Style(style.Width(style.Fill), style.Justify(style.Start))
			}
		}
	})
}
