package settings

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func sourceActionDialog(store *appstate.Store, d *appstate.SourceActionDialog) {
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(value, _ bool) {
		if !value {
			store.CloseDialog()
		}
	})
	ui.AlertDialog(open, d.Title, d.Message,
		ui.AlertButton{Label: tr(store, "common.cancel"), OnClick: store.CloseDialog},
		ui.AlertButton{Label: strv(&d.ConfirmLabel, tr(store, "common.confirm")), Destructive: d.Danger, OnClick: func() {
			store.CloseDialog()
			if store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			store.Run(d.Title, func(ctx context.Context) error {
				var err error
				switch d.Action {
				case "uninstall":
					err = store.Services.SourceHost.RemoveSource(ctx, d.SourceID)
				case "disable":
					err = store.Services.SourceHost.SetSourceEnabled(ctx, d.SourceID, false)
				}
				if err == nil {
					store.Post(store.RefreshStreaming)
				}
				return err
			})
		}},
	)
}

// sourceMarketDialog is the install confirmation sheet. It keeps trust facts in
// plain rows before the user installs executable source code.
func sourceMarketDialog(store *appstate.Store, d *appstate.SourceMarketDialog) {
	entry := d.Entry
	if entry == nil {
		return
	}
	modal(store, tr(store, "settings.streaming.market.installTitle", map[string]any{"name": entry.Name}), 470, func() {
		ui.Text(trd(store, "settings.streaming.market.installBody")).Style(style.FontSize(12), style.LineHeight(1.3))
		detailLine(tr(store, "settings.streaming.market.packageId"), entry.PackageID)
		detailLine(tr(store, "settings.streaming.market.registry"), entry.RegistryID)
		detailLine(tr(store, "settings.streaming.license"), entry.License)
		if len(entry.Versions) > 0 {
			version := entry.Versions[0]
			detailLine(tr(store, "settings.streaming.market.version"), version.Version+" · "+fmtBytes(version.Size))
			origins := append(append([]string(nil), version.ResourceOrigins...), version.MediaOrigins...)
			if len(origins) == 0 {
				ui.Text(trd(store, "settings.streaming.market.noOrigins")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			} else {
				detailLine(tr(store, "settings.streaming.market.origins"), strings.Join(origins, "\n"))
			}
			if len(version.Capabilities) > 0 {
				detailLine(tr(store, "settings.streaming.market.capabilities"), strings.Join(version.Capabilities, ", "))
			}
		}
		if entry.Description != "" {
			ui.Text(entry.Description).Style(style.FontSize(12), style.LineHeight(1.3))
		}
	}, func() {
		closeDialogButton(store, trd(store, "common.cancel"))
		ui.PrimaryButton(trd(store, "settings.streaming.market.installConfirm")).OnClick(func() {
			store.CloseDialog()
			if store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			version := ""
			if entry.InstallableVersion != nil {
				version = *entry.InstallableVersion
			} else if len(entry.Versions) > 0 {
				version = entry.Versions[0].Version
			}
			svcTask(store, "settings.streaming.market.install", func(ctx context.Context) error {
				return store.Services.SourceHost.InstallSource(ctx, entry.RegistryID, entry.PackageID, version, nil)
			}, store.RefreshStreaming)
		})
	})
}
