package settings

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func phoneRemotePage(store *appstate.Store, theme uikit.Theme) {
	pageTitle(store, "settings.pages.phoneRemote")
	phoneRemoteSettings(store, theme)
}

func phoneRemoteSettings(store *appstate.Store, theme uikit.Theme) {
	ui.Current().After(0, store.RefreshPhoneRemote)
	if runtime.GOOS != "js" {
		section(store, "", func() {
			settingRowDetail(store, "settings.phoneRemote.guestRequests", func() string {
				if store.PhoneRemote.Get().GuestUnavailable {
					return tr(store, "settings.phoneRemote.guestStartFailed")
				}
				return tr(store, "settings.phoneRemote.guestDescription")
			}, func() {
				ui.DynamicOn(func() bool { return store.PhoneRemote.Get().GuestURL != "" }, func(visible bool) {
					if visible {
						ui.Text(trd(store, "settings.phoneRemote.guestVisible")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
					} else {
						textButton(trd(store, "settings.phoneRemote.showGuestQR"), store.ShowGuestQR)
					}
				})
			})
			guestPermissionRow(store, theme)
		})
	}
	enabled := ui.NewSignal(store.PhoneRemote.Peek().Enabled)
	syncing := false
	ui.Watch(func() bool { return store.PhoneRemote.Get().Enabled }, func(value, _ bool) {
		if value != enabled.Peek() {
			syncing = true
			enabled.Set(value)
			syncing = false
		}
	})
	section(store, "", func() {
		settingRow(store, "settings.phoneRemote.enable", "settings.phoneRemote.description", func() {
			switchControl(store, tr(store, "settings.phoneRemote.enable"), enabled)
		})
	})
	watchChanges(enabled.Get, func(value, _ bool) {
		if !syncing {
			store.SetPhoneRemoteEnabled(value)
		}
	})

	ui.Dynamic(func() {
		status := store.PhoneRemote.Get()
		if !status.Enabled {
			return
		}
		url := ""
		if len(status.URLs) > 0 {
			url = status.URLs[0]
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.Padding(8, 0, 0, 0)).Children(func() {
			ui.Text(func() string {
				store.Locale.Get()
				if status.Clients == 0 {
					return tr(store, "settings.phoneRemote.statusWaiting")
				}
				return trCount(store, "settings.phoneRemote.statusConnected", status.Clients)
			}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim))
			if bitmap, err := uikit.QRBitmap(url); err == nil && bitmap != nil {
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center)).Children(func() {
					ui.Image(bitmap).Fit(ui.Contain).Style(style.Width(168), style.Height(168), style.NoShrink(true)).Label(tr(store, "settings.microphone.phoneScan"))
				})
			}
			ui.Text(trd(store, "settings.microphone.phoneScan")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3))
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Text(url).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Text), style.Grow(1), style.Wrap(true))
				textButton(trd(store, "windowChrome.copy"), func() {
					go mygo.Clipboard.WriteText(url)
					store.Notify(appstate.ToastSuccess, tr(store, "windowChrome.copy"), tr(store, "settings.about.copied"))
				})
			})
			ui.Text(trd(store, "settings.microphone.phoneCertHint")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.35))
			ui.Text(trd(store, "settings.microphone.phoneNetworkHint")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.35))
		})
	})
}

func guestPermissionRow(store *appstate.Store, theme uikit.Theme) {
	const key = "settings.phoneRemote.guestPermission"
	selected := ui.NewSignal(0)
	ui.Watch(func() bool { return store.PhoneRemote.Get().GuestFullControl }, func(full, _ bool) {
		if full {
			selected.Set(1)
		} else {
			selected.Set(0)
		}
	})
	settingRow(store, key, "settings.phoneRemote.guestControlDescription", func() {
		uikit.Segmented(theme, selected, tr(store, key), tr(store, "settings.phoneRemote.requestsOnly"), tr(store, "settings.phoneRemote.fullControl"))
	})
	watchChanges(selected.Get, func(index, _ int) {
		full := index == 1
		if store.PhoneRemote.Peek().GuestFullControl != full {
			store.SetGuestFullControl(full)
		}
	})
}
