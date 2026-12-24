package settings

import (
	"runtime"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func phoneRemotePage(store *appstate.Store, theme uikit.Theme) {
	pageTitle(store, "settings.pages.phoneRemote")
	phoneRemoteSettings(store, theme)
}

func phoneRemoteSettings(store *appstate.Store, theme uikit.Theme) {
	ui.Current().After(0, store.RefreshPhoneRemote)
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

	troubleOpen := ui.NewSignal(false)
	ui.Dynamic(func() {
		status := store.PhoneRemote.Get()
		if !status.Enabled {
			return
		}
		url := ""
		if len(status.URLs) > 0 {
			url = status.URLs[0]
		}
		caption := style.Of(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.35))
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(16)).Children(func() {
				if bitmap, err := uikit.QRBitmap(url); err == nil && bitmap != nil {
					ui.Image(bitmap).Fit(ui.Contain).Style(style.Width(168), style.Height(168), style.NoShrink(true)).Label(tr(store, "settings.microphone.phoneScan"))
				}
				ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Align(style.Start), style.Gap(8)).Children(func() {
					ui.Text(trd(store, "settings.microphone.phoneScan")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.LineHeight(1.3))
					ui.Text(trd(store, "settings.microphone.phoneCertShort")).Style(caption)
					ui.Text(func() string {
						store.Locale.Get()
						if status.Clients == 0 {
							return tr(store, "settings.phoneRemote.statusWaiting")
						}
						return trCount(store, "settings.phoneRemote.statusConnected", status.Clients)
					}).Style(caption)
					textButton(trd(store, "settings.phoneRemote.newQR"), store.RenewPhoneQR).Tooltip(tr(store, "settings.phoneRemote.newQRHint"))
				})
			})
			ui.Collapsible(tr(store, "settings.phoneRemote.trouble"), troubleOpen, func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Text(url).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Text), style.Grow(1), style.Wrap(true))
					textButton(trd(store, "windowChrome.copy"), func() {
						go mygo.Clipboard.WriteText(url)
						store.Notify(appstate.ToastSuccess, tr(store, "windowChrome.copy"), tr(store, "settings.about.copied"))
					})
				})
				ui.Text(trd(store, "settings.microphone.phoneCertHint")).Style(caption)
				ui.Text(trd(store, "settings.microphone.phoneNetworkHint")).Style(caption)
			}).Style(style.Width(style.Fill))
		})
	})

	// Guest requests come last so that the pairing QR above always fits.
	if runtime.GOOS != "js" {
		section(store, "", func() {
			settingRowDetail(store, "settings.phoneRemote.guestRequests", func() string {
				status := store.PhoneRemote.Get()
				if status.GuestUnavailable {
					return tr(store, "settings.phoneRemote.guestStartFailed")
				}
				if status.GuestActive && !status.GuestVisible {
					return tr(store, "settings.phoneRemote.guestHidden")
				}
				return tr(store, "settings.phoneRemote.guestDescription")
			}, func() {
				ui.DynamicOn(func() string {
					status := store.PhoneRemote.Get()
					if !status.GuestActive {
						if status.GuestVisible {
							return "starting"
						}
						return "inactive"
					}
					if status.GuestVisible {
						return "visible"
					}
					return "hidden"
				}, func(mode string) {
					if mode == "inactive" {
						textButton(trd(store, "settings.phoneRemote.showGuestQR"), store.ShowGuestQR)
						return
					}
					// A failed start keeps retrying in the background. The
					// host can still hide it or revoke the pending link.
					if mode == "visible" || mode == "starting" {
						textButton(trd(store, "settings.phoneRemote.hideGuestQR"), store.HideGuestQR)
					} else {
						textButton(trd(store, "settings.phoneRemote.showGuestQR"), store.ShowGuestQR)
					}
					uikit.PlainButton(trd(store, "settings.phoneRemote.endGuestSession")).OnClick(store.EndGuestSession).Style(style.MinHeight(24), uikit.Destructive)
				})
			})
			guestPermissionRow(store, theme)
			guestMicrophoneRow(store, theme)
		})
		guestSourcesSection(store)
	}
	separateRequestsSection(store)
}

func separateRequestsSection(store *appstate.Store) {
	const key = "settings.phoneRemote.separateRequests"
	on := ui.NewSignal(store.PhoneRemote.Peek().SeparateRequests)
	ui.Watch(func() bool { return store.PhoneRemote.Get().SeparateRequests }, func(value, _ bool) { on.Set(value) })
	section(store, "", func() {
		settingRow(store, key, "settings.phoneRemote.separateRequestsDescription", func() {
			switchControl(store, tr(store, key), on)
		})
	})
	watchChanges(on.Get, func(value, _ bool) {
		if store.PhoneRemote.Peek().SeparateRequests != value {
			store.SetPhoneSeparateRequests(value)
		}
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

func guestMicrophoneRow(store *appstate.Store, theme uikit.Theme) {
	const key = "settings.phoneRemote.guestMic"
	modes := []model.GuestMicrophone{model.GuestMicrophoneOff, model.GuestMicrophoneAsk, model.GuestMicrophoneAllow}
	index := func() int { return max(0, slices.Index(modes, store.PhoneRemote.Get().GuestMicrophone)) }
	selected := ui.NewSignal(ui.Untrack(index))
	ui.Watch(index, func(value, _ int) { selected.Set(value) })
	settingRow(store, key, "settings.phoneRemote.guestMicDescription", func() {
		uikit.Segmented(theme, selected, tr(store, key), tr(store, "settings.phoneRemote.guestMicOff"), tr(store, "settings.phoneRemote.guestMicAsk"), tr(store, "settings.phoneRemote.guestMicAllow"))
	})
	watchChanges(selected.Get, func(value, _ int) {
		if store.PhoneRemote.Peek().GuestMicrophone != modes[value] {
			store.SetGuestMicrophone(modes[value])
		}
	})
}

// guestSourcesSection lists every place guests could request songs from now.
func guestSourcesSection(store *appstate.Store) {
	youTube := cfgSig(store, false, func(c *config.AppConfig) bool { return c.EffectiveYoutubeSourceEnabled() })
	section(store, "", func() {
		settingRow(store, "settings.phoneRemote.guestSources", "settings.phoneRemote.guestSourcesDescription", nil)
		guestSourceRow(store, model.GuestSourceLibrary, tr(store, "settings.phoneRemote.guestLibrary"))
		if youTube.Peek() {
			guestSourceRow(store, model.GuestSourceYouTube, tr(store, "settings.phoneRemote.guestYouTube"))
		}
		ui.Dynamic(func() {
			for _, source := range store.StreamingSources.Get() {
				if source.Ready() && source.Declares("search") {
					guestSourceRow(store, source.SourceID, source.Name)
				}
			}
		})
	})
}

func guestSourceRow(store *appstate.Store, id, name string) {
	theme := themeOf(store)
	allowed := func() bool { return slices.Contains(store.PhoneRemote.Get().GuestSources, id) }
	on := ui.NewSignal(ui.Untrack(allowed))
	ui.Watch(allowed, func(value, _ bool) { on.Set(value) })
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(16), style.Padding(5, 0), style.MinHeight(28)).Children(func() {
		ui.Text(name).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.Grow(1), style.MinWidth(0.01), style.SingleLine(true), style.Ellipsis("…"))
		switchControl(store, name, on)
	})
	watchChanges(on.Get, func(value, _ bool) {
		if slices.Contains(store.PhoneRemote.Peek().GuestSources, id) != value {
			store.SetGuestSource(id, value)
		}
	})
}
