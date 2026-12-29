package settings

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func pendingRegistryDialog(store *appstate.Store) {
	ui.Dynamic(func() {
		raw := strings.TrimSpace(store.PendingRegistryURL.Get())
		if raw == "" {
			return
		}
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(value, _ bool) {
			if !value {
				store.PendingRegistryURL.Set("")
			}
		})
		ui.AlertDialog(open, tr(store, "settings.streaming.registries.addTitle"), tr(store, "settings.streaming.registries.addBody", map[string]any{"url": raw}),
			ui.AlertButton{Label: tr(store, "common.cancel"), OnClick: func() { store.PendingRegistryURL.Set("") }},
			ui.AlertButton{Label: tr(store, "settings.streaming.registries.addConfirm"), OnClick: func() {
				store.PendingRegistryURL.Set("")
				runSourceTask(store, func(ctx context.Context) error {
					_, err := store.Services.SourceHost.AddRegistry(ctx, raw)
					return err
				})
			}},
		)
	})
}

func onlineSourcesPage(store *appstate.Store, theme uikit.Theme) {
	pageTitle(store, "settings.pages.onlineSources")
	inputting := ui.NewSignal[*inputRequest](nil)
	confirming := ui.NewSignal[*confirmRequest](nil)
	registries := ui.NewSignalFunc[[]model.SourceRegistry](nil, nil)
	market := ui.NewSignalFunc[[]model.SourceMarketEntry](nil, nil)
	community := ui.NewSignalFunc[[]model.CommunityRepository](nil, nil)
	refresh := func() {
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		runList(store, tr(store, "settings.streaming.refresh"), store.Services.SourceHost.ListRegistries, registries.Set)
		runList(store, tr(store, "settings.streaming.refresh"), store.Services.SourceHost.MarketEntries, market.Set)
	}
	// Every change to the sources or registries ends in RefreshStreaming.
	ui.WatchFunc(store.StreamingSources.Get, func(_, _ []model.StreamingSource) { refresh() }, nil)
	checkUpdates := func() {
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		store.Run(tr(store, "settings.streaming.refresh"), func(ctx context.Context) error {
			_, err := store.Services.SourceHost.RefreshRegistries(ctx)
			store.RefreshStreaming()
			return err
		})
	}

	section(store, "settings.onlineSources.label", func() {
		youTube := cfgSig(store, false, func(c *config.AppConfig) bool { return c.EffectiveYoutubeSourceEnabled() })
		settingRow(store, "settings.onlineSources.youtube", "settings.onlineSources.youtubeDescription", func() {
			switchControl(store, tr(store, "settings.onlineSources.youtube"), youTube)
		})
		watchChanges(youTube.Get, func(value, _ bool) {
			persistConfig(store, tr(store, "settings.onlineSources.youtube"), func(c *config.AppConfig) { c.YoutubeSourceEnabled = &value })
			if store.Services != nil && store.Services.Catalog != nil {
				store.Run(tr(store, "settings.onlineSources.youtube"), func(ctx context.Context) error { return store.Services.Catalog.SetYouTubeEnabled(ctx, value) })
			}
		})

		iTunes := cfgSig(store, false, func(c *config.AppConfig) bool { return c.EffectiveITunesSourceEnabled() })
		settingRow(store, "settings.onlineSources.itunes", "settings.onlineSources.itunesDescription", func() {
			switchControl(store, tr(store, "settings.onlineSources.itunes"), iTunes)
		})
		watchChanges(iTunes.Get, func(value, _ bool) {
			persistConfig(store, tr(store, "settings.onlineSources.itunes"), func(c *config.AppConfig) { c.ITunesSourceEnabled = &value })
			if store.Services != nil && store.Services.SourceHost != nil {
				store.SetSourceEnabled("itunes", value)
			}
		})

		reportActivity := cfgSig(store, true, func(c *config.AppConfig) bool { return c.EffectiveReportPlaybackActivity() })
		settingRow(store, "settings.onlineSources.reportPlaybackActivity", "settings.onlineSources.reportPlaybackActivityDescription", func() {
			switchControl(store, tr(store, "settings.onlineSources.reportPlaybackActivity"), reportActivity)
		})
		watchChanges(reportActivity.Get, func(value, _ bool) {
			persistConfig(store, tr(store, "settings.onlineSources.reportPlaybackActivity"), func(c *config.AppConfig) { c.ReportPlaybackActivity = &value })
		})
	})

	appleAccounts(store, theme)

	initialTab := 0
	if store.PendingRegistryURL.Peek() != "" || store.PendingInvalidRegistryLink.Peek() != "" {
		initialTab = 1
	}
	tab := ui.NewSignal(initialTab)
	watchChanges(store.PendingRegistryURL.Get, func(value, _ string) {
		if value != "" {
			tab.Set(1)
		}
	})
	watchChanges(store.PendingInvalidRegistryLink.Get, func(value, _ string) {
		if value != "" {
			tab.Set(1)
		}
	})
	discoverLoaded := false
	ui.Watch(tab.Get, func(index, _ int) {
		if index != 1 || discoverLoaded {
			return
		}
		discoverLoaded = true
		checkUpdates()
		if store.Services != nil && store.Services.SourceHost != nil {
			runList(store, tr(store, "settings.streaming.community.title"), store.Services.SourceHost.CommunityRepositories, community.Set)
		}
	})
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Padding(2, 0, 8, 0)).Children(func() {
		uikit.Segmented(themeOf(store), tab, tr(store, "settings.streaming.tabsLabel"), tr(store, "settings.streaming.tabs.installedPlain"), tr(store, "settings.streaming.tabs.discover"))
	})
	ui.Dynamic(func() {
		if tab.Get() == 0 {
			installedSources(store, theme, checkUpdates, confirming)
		} else {
			discoverSources(store, theme, checkUpdates, registries, market, community, inputting, confirming)
		}
	})
	localInputDialog(store, inputting)
	localConfirmDialog(store, confirming)
}

func installedSources(store *appstate.Store, theme uikit.Theme, checkUpdates func(), confirming *ui.Signal[*confirmRequest]) {
	details := ui.NewSignal[*model.StreamingSource](nil)
	pluginSources := func() []model.StreamingSource {
		all := store.StreamingSources.Get()
		out := make([]model.StreamingSource, 0, len(all))
		for _, source := range all {
			if !source.BuiltIn {
				out = append(out, source)
			}
		}
		return out
	}
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
		ui.Text(trd(store, "settings.streaming.autoUpdateNotice")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.Grow(1))
		textButton(trd(store, "settings.streaming.refresh"), checkUpdates)
	})
	ui.Show(func() bool { return len(pluginSources()) == 0 }, func() {
		ui.Text(trd(store, "settings.streaming.empty")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim), style.Padding(8, 0))
	})
	ui.For(pluginSources, func(source model.StreamingSource) string { return source.SourceID }, func(source model.StreamingSource) {
		sourceRow(store, theme, source, details, confirming)
	})
	sourceDetailsDialog(store, details)
}

func sourceByID(store *appstate.Store, sourceID string, fallback model.StreamingSource) model.StreamingSource {
	for _, item := range store.StreamingSources.Get() {
		if item.SourceID == sourceID {
			return item
		}
	}
	return fallback
}

func sourceRow(store *appstate.Store, theme uikit.Theme, initial model.StreamingSource, details *ui.Signal[*model.StreamingSource], confirming *ui.Signal[*confirmRequest]) {
	sourceID := initial.SourceID
	current := func() model.StreamingSource { return sourceByID(store, sourceID, initial) }
	enabled := ui.NewSignal(initial.Enabled)
	ui.Watch(func() bool { return current().Enabled }, func(value, _ bool) { enabled.Set(value) })
	container := ui.Column().Style(style.Width(style.Fill), style.Gap(2))
	container.Children(func() {
		row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.Padding(7, 0), style.MinHeight(32))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
				ui.Text(func() string { return current().Name }).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.MaxLines(1))
				ui.Text(func() string {
					store.Locale.Get()
					source := current()
					parts := []string{tr(store, "settings.streaming.states."+string(source.State))}
					if source.InstalledVersion != nil {
						parts = append(parts, tr(store, "settings.streaming.installed")+" "+*source.InstalledVersion)
					}
					if source.AvailableVersion != nil && (source.InstalledVersion == nil || *source.AvailableVersion != *source.InstalledVersion) {
						parts = append(parts, tr(store, "settings.streaming.available")+" "+*source.AvailableVersion)
					}
					if source.LastError != nil {
						parts = append(parts, tr(store, "settings.streaming.lastError"))
					}
					return strings.Join(parts, " · ")
				}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			})
			ui.Show(func() bool {
				source := current()
				return source.PinnedVersion == nil && source.Progress == nil && source.AvailableVersion != nil && source.InstalledVersion != nil && *source.AvailableVersion != *source.InstalledVersion
			}, func() {
				textButton(trd(store, "settings.streaming.update"), func() { updateSource(store, sourceID, confirming) })
			})
			uikit.Switch(theme, enabled, tr(store, "settings.streaming.enable"), func() { store.SetSourceEnabled(sourceID, enabled.Peek()) })
			moreButton(store, tr(store, "settings.streaming.moreActionsFor", map[string]any{"name": initial.Name}), func(m *ui.Menu) {
				source := current()
				m.Item(tr(store, "settings.streaming.details")).OnClick(func() {
					copy := source
					details.Set(&copy)
				})
				m.Separator()
				m.Item(tr(store, "settings.streaming.uninstall")).Danger().OnClick(func() {
					askConfirm(confirming, tr(store, "settings.streaming.confirmUninstall"), tr(store, "settings.streaming.libraryRetained"), tr(store, "settings.streaming.uninstall"), true, func() {
						runSourceTask(store, func(ctx context.Context) error { return store.Services.SourceHost.RemoveSource(ctx, source.SourceID) })
					})
				})
			})
		})
		ui.Dynamic(func() {
			progress := current().Progress
			if progress == nil {
				return
			}
			fraction := 0.0
			label := progress.Phase
			if progress.Total != nil && *progress.Total > 0 {
				fraction = float64(progress.Completed) / float64(*progress.Total)
				if fraction > 1 {
					fraction = 1
				}
				label = fmt.Sprintf("%s · %.0f%%", progress.Phase, fraction*100)
			}
			ui.Text(label).Role(ui.RoleStatus).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.Padding(0, 0, 4, 0))
			ui.ProgressBar(fraction).Label(progress.Phase).Style(style.Width(style.Fill), style.Padding(0, 0, 4, 0))
		})
	})
}

func updateSource(store *appstate.Store, sourceID string, confirming *ui.Signal[*confirmRequest]) {
	runList(store, tr(store, "settings.streaming.update"), store.Services.SourceHost.MarketEntries, func(entries []model.SourceMarketEntry) {
		index := slices.IndexFunc(entries, func(entry model.SourceMarketEntry) bool {
			return entry.SourceID == sourceID && entry.Update != nil
		})
		if index < 0 {
			return
		}
		update := entries[index].Update
		install := func() {
			runSourceTask(store, func(ctx context.Context) error {
				return store.Services.SourceHost.UpdateSource(ctx, sourceID, update.Version, update.RequiresConsent)
			})
		}
		if !update.RequiresConsent {
			install()
			return
		}
		lines := []string{tr(store, "settings.streaming.market.consentBody", map[string]any{"version": update.Version, "name": entries[index].Name})}
		if len(update.AddedOrigins) > 0 {
			lines = append(lines, "", tr(store, "settings.streaming.market.addedOrigins"))
			lines = append(lines, update.AddedOrigins...)
		}
		if len(update.AddedCapabilities) > 0 {
			lines = append(lines, "", tr(store, "settings.streaming.market.addedCapabilities"), strings.Join(update.AddedCapabilities, ", "))
		}
		askConfirm(confirming, tr(store, "settings.streaming.market.consentTitle"), strings.Join(lines, "\n"), tr(store, "settings.streaming.market.consentConfirm"), false, install)
	})
}

func runSourceTask(store *appstate.Store, run func(context.Context) error) {
	if store.Services == nil || store.Services.SourceHost == nil {
		return
	}
	svcTask(store, "settings.streaming.title", run, store.RefreshStreaming)
}

func sourceDetailsDialog(store *appstate.Store, details *ui.Signal[*model.StreamingSource]) {
	ui.DialogFor(details, func(source *model.StreamingSource, panel ui.Element) {
		panel.Label(source.Name).Style(style.Width(440), style.MaxWidth(440), uikit.Dialog)
		ui.Text(source.Name).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
			if source.Description != "" {
				ui.Text(source.Description).Style(style.FontSize(12), style.LineHeight(1.3))
			}
			detailLine(tr(store, "settings.streaming.license"), source.License)
			if source.InstalledVersion != nil {
				detailLine(tr(store, "settings.streaming.installed"), *source.InstalledVersion)
			}
			if source.AvailableVersion != nil {
				detailLine(tr(store, "settings.streaming.available"), *source.AvailableVersion)
			}
			if source.Manifest != nil {
				origins := append(append([]string(nil), source.Manifest.ResourceOrigins...), source.Manifest.MediaOrigins...)
				if len(origins) == 0 {
					ui.Text(trd(store, "settings.streaming.market.noOrigins")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				} else {
					detailLine(tr(store, "settings.streaming.market.origins"), strings.Join(origins, "\n"))
				}
				if len(source.Manifest.Capabilities) > 0 {
					detailLine(tr(store, "settings.streaming.market.capabilities"), strings.Join(source.Manifest.Capabilities, ", "))
				}
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Padding(8, 0, 0, 0)).Children(func() {
			uikit.PlainButton(trd(store, "common.close")).OnClick(func() { details.Set(nil) })
		})
	})
}

func marketEntryDiscoverable(entry model.SourceMarketEntry) bool { return entry.Installed == nil }

func marketDialogVersion(entry *model.SourceMarketEntry) *model.MarketVersion {
	if entry.InstallableVersion != nil {
		for i := range entry.Versions {
			if entry.Versions[i].Version == *entry.InstallableVersion {
				return &entry.Versions[i]
			}
		}
	}
	if len(entry.Versions) == 0 {
		return nil
	}
	return &entry.Versions[0]
}

func discoverSources(store *appstate.Store, theme uikit.Theme, checkUpdates func(), registries *ui.Signal[[]model.SourceRegistry], market *ui.Signal[[]model.SourceMarketEntry], community *ui.Signal[[]model.CommunityRepository], inputting *ui.Signal[*inputRequest], confirming *ui.Signal[*confirmRequest]) {
	installing := ui.NewSignal[*model.SourceMarketEntry](nil)
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
		ui.Text(trd(store, "settings.streaming.trustNotice")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25), style.Grow(1))
		textButton(trd(store, "settings.streaming.refresh"), checkUpdates)
	})
	ui.Show(func() bool { return !slices.ContainsFunc(market.Get(), marketEntryDiscoverable) }, func() {
		ui.Text(func() string {
			if len(registries.Get()) == 0 {
				return tr(store, "settings.streaming.market.emptyNoRegistries")
			}
			return tr(store, "settings.streaming.market.empty")
		}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim), style.Padding(8, 0))
	})
	ui.For(market, func(entry model.SourceMarketEntry) string { return entry.RegistryID + "/" + entry.PackageID }, func(entry model.SourceMarketEntry) {
		marketRow(store, theme, entry, installing)
	})
	communitySources(store, theme, registries, community, confirming)
	open := ui.NewSignal(store.PendingRegistryURL.Peek() != "" || store.PendingInvalidRegistryLink.Peek() != "")
	watchChanges(store.PendingRegistryURL.Get, func(value, _ string) {
		if value != "" {
			open.Set(true)
		}
	})
	watchChanges(store.PendingInvalidRegistryLink.Get, func(value, _ string) {
		if value != "" {
			open.Set(true)
		}
	})
	ui.Watch(func() bool {
		return slices.ContainsFunc(registries.Get(), func(registry model.SourceRegistry) bool { return registry.LastError != nil })
	}, func(failing, _ bool) {
		if failing {
			open.Set(true)
		}
	})
	ui.Collapsible(tr(store, "settings.streaming.registries.title"), open, func() {
		registryEditor(store, theme, registries, inputting, confirming)
	}).Style(style.Width(style.Fill), style.Padding(10, 0, 0, 0))
	localSourceMarketDialog(store, installing)
}

func marketRow(store *appstate.Store, theme uikit.Theme, entry model.SourceMarketEntry, installing *ui.Signal[*model.SourceMarketEntry]) {
	if !marketEntryDiscoverable(entry) {
		return
	}
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.Padding(7, 0), style.MinHeight(32))
	row.Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			ui.Text(entry.Name).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.MaxLines(1))
			ui.Text(func() string {
				store.Locale.Get()
				parts := []string{entry.Description}
				if entry.License != "" {
					parts = append(parts, tr(store, "settings.streaming.license")+" "+entry.License)
				}
				if entry.Installed != nil {
					parts = append(parts, tr(store, "settings.streaming.market.installed"))
				}
				return strings.Join(parts, " · ")
			}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25), style.MaxLines(2))
		})
		label := trd(store, "settings.streaming.install")
		if entry.Installed != nil {
			label = trd(store, "settings.streaming.market.replace")
		}
		textButton(label, func() {
			copy := entry
			installing.Set(&copy)
		})
	})
}

// communitySources offers the repositories whose registry is not added yet.
func communitySources(store *appstate.Store, theme uikit.Theme, registries *ui.Signal[[]model.SourceRegistry], community *ui.Signal[[]model.CommunityRepository], confirming *ui.Signal[*confirmRequest]) {
	ui.Dynamic(func() {
		added := registries.Get()
		offered := slices.DeleteFunc(slices.Clone(community.Get()), func(repository model.CommunityRepository) bool {
			return slices.ContainsFunc(added, func(registry model.SourceRegistry) bool {
				return strings.EqualFold(registry.URL, repository.RegistryURL)
			})
		})
		if len(offered) == 0 {
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(2), style.Padding(12, 0, 0, 0)).Children(func() {
			ui.Text(trd(store, "settings.streaming.community.title")).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim))
			ui.Text(trd(store, "settings.streaming.community.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			for _, repository := range offered {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.Padding(7, 0), style.MinHeight(32)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
						ui.Text(repository.Name).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.MaxLines(1))
						if repository.Description != "" {
							ui.Text(repository.Description).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25), style.MaxLines(2))
						}
					})
					textButton(trd(store, "settings.streaming.registries.add"), func() { confirmRegistryAdd(store, confirming, repository.Name) }).Label(func() string {
						store.Locale.Get()
						return tr(store, "settings.streaming.registries.add") + ": " + repository.Name
					})
				})
			}
		})
	})
}

func registryEditor(store *appstate.Store, theme uikit.Theme, registries *ui.Signal[[]model.SourceRegistry], inputting *ui.Signal[*inputRequest], confirming *ui.Signal[*confirmRequest]) {
	ui.Show(func() bool { return store.PendingInvalidRegistryLink.Get() != "" }, func() {
		ui.Row().Role(ui.RoleAlert).Style(style.Width(style.Fill), style.Padding(7, 9), style.Radius(7), style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(theme.Danger)).Children(func() {
			ui.Text(func() string {
				return tr(store, "settings.streaming.registries.linkInvalid", map[string]any{"link": store.PendingInvalidRegistryLink.Get()})
			}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Danger), style.LineHeight(1.3), style.Wrap(true))
		})
	})
	ui.Text(trd(store, "settings.streaming.registries.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3), style.Padding(4, 0))
	ui.For(registries, func(registry model.SourceRegistry) string { return registry.RegistryID }, func(registry model.SourceRegistry) {
		row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(5, 0))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01)).Children(func() {
				ui.Text(func() string {
					store.Locale.Get()
					name := registry.DisplayName
					if registry.Official {
						name += " · " + tr(store, "settings.streaming.official")
					}
					if registry.LastError != nil {
						name += " · " + tr(store, "settings.streaming.registries.failing")
					}
					return name
				}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
				ui.Text(registry.URL).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.MaxLines(1))
				if registry.LastError != nil {
					ui.Text(registry.LastError.Message).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Danger), style.LineHeight(1.3), style.Wrap(true))
				}
			})
			if !registry.Official {
				destructiveButton(trd(store, "settings.streaming.registries.remove"), func() {
					askConfirm(confirming, tr(store, "settings.streaming.registries.removeTitle"), tr(store, "settings.streaming.registries.removeBody", map[string]any{"name": registry.DisplayName}), tr(store, "settings.streaming.registries.remove"), true, func() {
						runSourceTask(store, func(ctx context.Context) error {
							_, err := store.Services.SourceHost.RemoveRegistry(ctx, registry.RegistryID)
							return err
						})
					})
				})
			}
		})
	})
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Padding(5, 0)).Children(func() {
		textButton(trd(store, "settings.streaming.registries.add"), func() {
			inputting.Set(&inputRequest{title: tr(store, "settings.streaming.registries.addTitle"), message: tr(store, "settings.streaming.registries.urlLabel"), placeholder: tr(store, "settings.streaming.registries.urlPlaceholder"), submitLabel: tr(store, "settings.streaming.registries.addConfirm"), onSubmit: func(raw string) {
				if raw = strings.TrimSpace(raw); raw != "" {
					confirmRegistryAdd(store, confirming, raw)
				}
			}})
		})
	})
}

func confirmRegistryAdd(store *appstate.Store, confirming *ui.Signal[*confirmRequest], raw string) {
	askConfirm(confirming, tr(store, "settings.streaming.registries.addTitle"), tr(store, "settings.streaming.registries.addBody", map[string]any{"url": raw}), tr(store, "settings.streaming.registries.addConfirm"), false, func() {
		runSourceTask(store, func(ctx context.Context) error {
			_, err := store.Services.SourceHost.AddRegistry(ctx, raw)
			return err
		})
	})
}

func localSourceMarketDialog(store *appstate.Store, installing *ui.Signal[*model.SourceMarketEntry]) {
	ui.DialogFor(installing, func(entry *model.SourceMarketEntry, panel ui.Element) {
		title := tr(store, "settings.streaming.market.installTitle", map[string]any{"name": entry.Name})
		panel.Label(title).Style(style.Width(470), style.MaxWidth(470), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Text(trd(store, "settings.streaming.market.installBody")).Style(style.FontSize(12), style.LineHeight(1.3))
		detailLine(tr(store, "settings.streaming.market.packageId"), entry.PackageID)
		detailLine(tr(store, "settings.streaming.market.registry"), entry.RegistryID)
		detailLine(tr(store, "settings.streaming.license"), entry.License)
		if version := marketDialogVersion(entry); version != nil {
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
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			uikit.PlainButton(trd(store, "common.cancel")).OnClick(func() { installing.Set(nil) })
			uikit.PrimaryButton(trd(store, "settings.streaming.market.installConfirm")).OnClick(func() {
				installing.Set(nil)
				if store.Services == nil || store.Services.SourceHost == nil {
					return
				}
				version := ""
				if selected := marketDialogVersion(entry); selected != nil {
					version = selected.Version
				}
				svcTask(store, "settings.streaming.market.install", func(ctx context.Context) error {
					if err := store.Services.SourceHost.InstallSource(ctx, entry.RegistryID, entry.PackageID, version, nil); err != nil {
						return err
					}
					return store.Services.SourceHost.SetSourceEnabled(ctx, entry.SourceID, true)
				}, store.RefreshStreaming)
			})
		})
	})
}
