package settings

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func onlineSourcesPage(store *appstate.Store, theme uikit.Theme) {
	registries := ui.NewSignalFunc[[]model.SourceRegistry](nil, nil)
	market := ui.NewSignalFunc[[]model.SourceMarketEntry](nil, nil)
	refresh := func() {
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		runList(store, tr(store, "settings.streaming.refresh"), store.Services.SourceHost.ListRegistries, registries.Set)
		runList(store, tr(store, "settings.streaming.refresh"), store.Services.SourceHost.MarketEntries, market.Set)
	}
	refresh()
	checkUpdates := func() {
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		store.Run(tr(store, "settings.streaming.refresh"), func(ctx context.Context) error {
			_, err := store.Services.SourceHost.RefreshRegistries(ctx)
			if err == nil {
				store.RefreshStreaming()
				refresh()
			}
			return err
		})
	}

	settingsSection(store, theme, "settings.onlineSources.label", "", func() {
		uikit.CompactDescription(theme, trd(store, "settings.onlineSources.description"))
		enabled := cfgSig(store, false, func(c *config.AppConfig) bool { return c.EffectiveYoutubeSourceEnabled() })
		settingToggle(store, theme, enabled.Peek(), "settings.onlineSources.youtube", "settings.onlineSources.youtubeDescription", func(value bool) {
			enabled.Set(value)
			persistConfig(store, "Save YouTube source", func(c *config.AppConfig) { c.YoutubeSourceEnabled = &value })
			if store.Services != nil && store.Services.Catalog != nil {
				store.Run(tr(store, "settings.onlineSources.youtube"), func(ctx context.Context) error { return store.Services.Catalog.SetYouTubeEnabled(ctx, value) })
			}
		})
		streamingSettings(store, theme, checkUpdates, registries, market)
	})
}

func streamingSettings(store *appstate.Store, theme uikit.Theme, checkUpdates func(), registries *ui.Signal[[]model.SourceRegistry], market *ui.Signal[[]model.SourceMarketEntry]) {
	uikit.SectionHeader(theme, trd(store, "settings.streaming.title"))
	tab := ui.NewSignal("installed")
	installedLabel := func() string {
		store.Locale.Get()
		count := 0
		for _, source := range store.StreamingSources.Get() {
			if source.InstalledVersion != nil {
				count++
			}
		}
		return tr(store, "settings.streaming.tabs.installed", map[string]any{"count": count})
	}
	tabs := ui.Row().Style(style.Gap(theme.Spacing.SM))
	tabs.Children(func() {
		uikit.CompactPillButton(theme, installedLabel, func() bool { return tab.Get() == "installed" }, func() { tab.Set("installed") })
		uikit.CompactPillButton(theme, trd(store, "settings.streaming.tabs.discover"), func() bool { return tab.Get() == "discover" }, func() { tab.Set("discover") })
	})
	ui.Show(func() bool { return tab.Get() == "installed" }, func() {
		header := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Spacing.SM))
		header.Children(func() {
			ui.Text(trd(store, "settings.streaming.autoUpdateNotice")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.Grow(1))
			smallButton(theme, trd(store, "settings.streaming.refresh"), uikit.IconRefresh, checkUpdates)
		})
		ui.Show(func() bool { return len(store.StreamingSources.Get()) == 0 }, func() {
			ui.Text(trd(store, "settings.streaming.empty")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim))
		})
		ui.For(store.StreamingSources, func(source model.StreamingSource) string { return source.SourceID }, func(source model.StreamingSource) {
			streamingSourceRow(store, theme, source)
		})
	}, func() {
		discoverSources(store, theme, checkUpdates, registries, market)
	})
}

func insetPanel(theme uikit.Theme, body func()) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Spacing.XS), style.Padding(theme.Spacing.SM), uikit.CompactPanel(theme, theme.Radius.MD)).Children(body)
}

func streamingSourceRow(store *appstate.Store, theme uikit.Theme, source model.StreamingSource) {
	insetPanel(theme, func() {
		title := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center))
		title.Children(func() {
			ui.Text(source.Name).Style(style.FontWeight(style.Medium), style.TextColor(theme.Text))
			variant := uikit.BadgeNeutral
			if source.State == model.SourceReady {
				variant = uikit.BadgeSuccess
			}
			uikit.Badge(theme, trd(store, "settings.streaming.states."+string(source.State)), variant)
		})
		ui.Text(func() string {
			parts := []string{}
			if source.InstalledVersion != nil {
				parts = append(parts, tr(store, "settings.streaming.installed")+" "+*source.InstalledVersion)
			}
			if source.AvailableVersion != nil {
				parts = append(parts, tr(store, "settings.streaming.available")+" "+*source.AvailableVersion)
			}
			return strings.Join(parts, " · ")
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		run := func(action func(context.Context) error) func() {
			return func() { svcTask(store, "settings.streaming.title", action, store.RefreshStreaming) }
		}
		label := tr(store, "settings.streaming.enable")
		if source.Enabled {
			label = tr(store, "settings.streaming.disable")
		}
		actions := ui.Row().Style(style.Gap(theme.Spacing.XS), style.Wrap(true))
		actions.Children(func() {
			smallButton(theme, label, "", run(func(ctx context.Context) error {
				return store.Services.SourceHost.SetSourceEnabled(ctx, source.SourceID, !source.Enabled)
			}))
			if source.AvailableVersion != nil {
				smallButton(theme, trd(store, "settings.runtime.updateButton"), uikit.IconDownload, run(func(ctx context.Context) error { return store.Services.SourceHost.UpdateSource(ctx, source.SourceID) }))
			}
			smallButton(theme, trd(store, "settings.streaming.uninstall"), uikit.IconTrash, func() {
				store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogSourceAction, SourceAction: &appstate.SourceActionDialog{
					SourceID: source.SourceID, Action: "uninstall", Title: tr(store, "settings.streaming.confirmUninstall"),
					Message: source.Name + "\n" + tr(store, "settings.streaming.libraryRetained"), ConfirmLabel: tr(store, "settings.streaming.uninstall"), Danger: true,
				}})
			})
		})
	})
}

func discoverSources(store *appstate.Store, theme uikit.Theme, checkUpdates func(), registries *ui.Signal[[]model.SourceRegistry], market *ui.Signal[[]model.SourceMarketEntry]) {
	uikit.CompactDescription(theme, trd(store, "settings.streaming.trustNotice"))
	ui.For(registries, func(registry model.SourceRegistry) string { return registry.RegistryID }, func(registry model.SourceRegistry) {
		insetPanel(theme, func() {
			title := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center))
			title.Children(func() {
				ui.Text(registry.DisplayName).Style(style.FontWeight(style.Medium), style.TextColor(theme.Text))
				if registry.Official {
					uikit.Badge(theme, trd(store, "settings.streaming.official"), uikit.BadgeAccent)
				}
			})
			ui.Text(registry.URL).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.MaxLines(1))
			if !registry.Official {
				smallButton(theme, trd(store, "settings.streaming.registries.remove"), "", func() {
					if store.Services != nil && store.Services.SourceHost != nil {
						runList(store, tr(store, "settings.streaming.registries.remove"), func(ctx context.Context) ([]model.SourceRegistry, error) {
							return store.Services.SourceHost.RemoveRegistry(ctx, registry.RegistryID)
						}, registries.Set)
					}
				}).Style(style.AlignSelf(style.Start))
			}
		})
	})
	actions := ui.Row().Style(style.Gap(theme.Spacing.SM))
	actions.Children(func() {
		smallButton(theme, trd(store, "settings.streaming.registries.add"), uikit.IconPlus, func() {
			store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogInput, Input: &appstate.InputDialog{
				Title: tr(store, "settings.streaming.registries.addTitle"), Message: tr(store, "settings.streaming.registries.urlLabel"), Placeholder: tr(store, "settings.streaming.registries.urlPlaceholder"), SubmitLabel: tr(store, "settings.streaming.registries.addConfirm"),
				OnSubmit: func(url string) {
					url = strings.TrimSpace(url)
					if store.Services == nil || store.Services.SourceHost == nil || url == "" {
						return
					}
					runList(store, tr(store, "settings.streaming.registries.add"), func(ctx context.Context) ([]model.SourceRegistry, error) {
						return store.Services.SourceHost.AddRegistry(ctx, url)
					}, registries.Set)
				},
			}})
		})
		smallButton(theme, trd(store, "settings.streaming.refresh"), uikit.IconRefresh, checkUpdates)
	})
	ui.Show(func() bool { return len(market.Get()) == 0 }, func() {
		ui.Text(trd(store, "settings.streaming.market.empty")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim))
	})
	ui.For(market, func(entry model.SourceMarketEntry) string { return entry.RegistryID + "/" + entry.PackageID }, func(entry model.SourceMarketEntry) {
		insetPanel(theme, func() {
			ui.Text(entry.Name).Style(style.FontWeight(style.Medium), style.TextColor(theme.Text))
			if entry.Description != "" {
				ui.Text(entry.Description).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
			}
			if entry.Installed != nil {
				uikit.Badge(theme, trd(store, "settings.streaming.market.installed"), uikit.BadgeSuccess).Style(style.AlignSelf(style.Start))
			} else {
				smallButton(theme, trd(store, "settings.streaming.market.install"), "", func() {
					store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogSourceMarket, SourceMarket: &appstate.SourceMarketDialog{Entry: &entry}})
				}).Style(style.AlignSelf(style.Start))
			}
		})
	})
}
