package settings

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

type settingsPage struct {
	tab      uistate.SettingsTab
	labelKey string
}

var settingsPages = []settingsPage{
	{uistate.SettingsTabLibrary, "settings.pages.library"},
	{uistate.SettingsTabOnlineSources, "settings.pages.onlineSources"},
	{uistate.SettingsTabSeparation, "settings.pages.separation"},
	{uistate.SettingsTabPlayback, "settings.pages.playback"},
	{uistate.SettingsTabGeneral, "settings.pages.general"},
}

// SettingsOverlay is the full preferences view: left tab navigation with
// keyboard roving, five pages, Escape closes.
func SettingsOverlay(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
	root.Children(func() {
		ui.Show(store.SettingsOpen, func() {
			ui.Shortcut(0, ui.KeyEscape, func() { store.SettingsOpen.Set(false) })
			frame := ui.Column().Style(
				style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Background),
			)
			frame.Children(func() {
				header := ui.Row().Style(
					style.Align(style.Center), style.Gap(theme.Spacing.MD),
					style.Padding(theme.Spacing.MD, theme.Spacing.LG), style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border),
				)
				header.Children(func() {
					ui.Text(trd(store, "settings.title")).Style(
						style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
					ui.Spacer()
					uikit.Button(theme, "", uikit.ButtonOptions{
						Variant: uikit.ButtonIcon, Icon: uikit.IconClose, AriaLabel: tr(store, "common.close"),
						OnClick: func() { store.SettingsOpen.Set(false) },
					})
				})
				body := ui.Row().Style(style.Width(style.Fill), style.Grow(1))
				body.Children(func() {
					settingsNav(store, theme)
					content := ui.ScrollView().Style(style.Grow(1), style.Height(style.Fill))
					content.Children(func() {
						column := ui.Column().Style(style.Gap(theme.Spacing.XL), style.Padding(theme.Spacing.XL), style.Width(style.Fill), style.MaxWidth(860))
						column.Children(func() {
							for _, page := range settingsPages {
								ui.Show(func() bool { return store.SettingsTab.Get() == page.tab }, func() {
									switch page.tab {
									case uistate.SettingsTabLibrary:
										libraryPage(store, theme)
									case uistate.SettingsTabOnlineSources:
										onlineSourcesPage(store, theme)
									case uistate.SettingsTabSeparation:
										separationPage(store, theme)
									case uistate.SettingsTabPlayback:
										playbackPage(store, theme)
									case uistate.SettingsTabGeneral:
										generalPage(store, theme)
									}
								})
							}
						})
					})
				})
			})
		})
	})
	return root
}

func settingsNav(store *uistate.AppStore, theme uikit.Theme) {
	move := func(delta int) {
		current := store.SettingsTab.Peek()
		index := 0
		for i, page := range settingsPages {
			if page.tab == current {
				index = i
			}
		}
		index = (index + delta + len(settingsPages)) % len(settingsPages)
		store.SettingsTab.Set(settingsPages[index].tab)
	}
	nav := ui.Column().Style(
		style.Width(200), style.Height(style.Fill), style.Gap(2), style.Padding(theme.Spacing.MD),
		style.BorderWidth(0, 0, 0, 1), style.BorderColor(theme.Border),
	)
	nav.Label(tr(store, "settings.pagesLabel"))
	nav.OnKey(func(k ui.KeyEvent) bool {
		switch k.Key {
		case ui.KeyDown, ui.KeyRight:
			move(1)
		case ui.KeyUp, ui.KeyLeft:
			move(-1)
		default:
			return false
		}
		return true
	})
	nav.Children(func() {
		for _, page := range settingsPages {
			btn := uikit.Button(theme, func() string {
				label := tr(store, page.labelKey)
				if store.SettingsTab.Get() == page.tab {
					return "● " + label
				}
				return label
			}, uikit.ButtonOptions{
				Variant: uikit.ButtonGhost,
				OnClick: func() { store.SettingsTab.Set(page.tab) },
			})
			btn.Style(style.Width(style.Fill), style.Justify(style.Start))
			btn.Label(tr(store, page.labelKey))
		}
	})
}

func sectionTitle(theme uikit.Theme, store *uistate.AppStore, key string) {
	ui.Text(trd(store, key)).Style(
		style.FontSize(theme.Type.BodyLarge), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
}

func sectionDesc(theme uikit.Theme, store *uistate.AppStore, key string) {
	ui.Text(trd(store, key)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
}

func section(theme uikit.Theme, store *uistate.AppStore, titleKey, descKey string, body func()) {
	card := uikit.Card(theme).Style(style.Width(style.Fill), style.Gap(theme.Spacing.MD))
	card.Children(func() {
		sectionTitle(theme, store, titleKey)
		if descKey != "" {
			sectionDesc(theme, store, descKey)
		}
		body()
	})
}

// ---------- Library page ----------

func activeLibrary(store *uistate.AppStore) *model.RegisteredLibrary {
	registry := store.LibraryStatus.Peek().Registry
	if registry.ActiveLibraryID == nil {
		return nil
	}
	for _, lib := range registry.Libraries {
		if lib.ID == *registry.ActiveLibraryID {
			return &lib
		}
	}
	return nil
}

func libraryPage(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.library.label", "", func() {
		ui.Text(func() string {
			registry := store.LibraryStatus.Get().Registry
			if registry.ActiveLibraryID == nil {
				return tr(store, "settings.library.noLibrary")
			}
			for _, lib := range registry.Libraries {
				if lib.ID == *registry.ActiveLibraryID {
					path := lib.RootPath
					if path == "" {
						path = lib.RemotePathDisplay
					}
					if path == "" {
						return lib.DisplayName
					}
					return lib.DisplayName + " — " + path
				}
			}
			return tr(store, "settings.library.noLibrary")
		}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))

		row := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Wrap(true))
		row.Children(func() {
			uikit.Button(theme, trd(store, "settings.library.newLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconPlus,
				OnClick: func() {
					pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				},
			})
			uikit.Button(theme, trd(store, "settings.library.openLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconFolder,
				OnClick: func() {
					pickFolder(store, tr(store, "setup.dialogTitleOpen"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				},
			})
			uikit.Button(theme, trd(store, "settings.library.addRemoteLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconCloud,
				OnClick: func() {
					store.ShowDialog(uistate.ActiveDialogState{
						Kind:         uistate.DialogRemoteWizard,
						RemoteWizard: &uistate.RemoteWizardDialog{},
					})
				},
			})
			uikit.Button(theme, trd(store, "settings.integrity.checkButton"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconCheck,
				OnClick: func() {
					if store.Services == nil || store.Services.Library == nil {
						return
					}
					store.RunValue(tr(store, "settings.integrity.checkButton"), func(ctx context.Context) (any, error) {
						report, err := store.Services.Library.CheckLibraryIntegrity(ctx)
						return &report, err
					}, func(v any) {
						report, _ := v.(*model.IntegrityReport)
						store.IntegrityReport.Set(report)
						store.ShowDialog(uistate.ActiveDialogState{
							Kind:            uistate.DialogIntegrityReport,
							IntegrityReport: &uistate.IntegrityReportDialog{Report: report},
						})
					})
				},
			})
			uikit.Button(theme, trd(store, "library.revealSongFile"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall,
				OnClick: func() {
					if lib := activeLibrary(store); lib != nil && lib.RootPath != "" {
						go mygo.Shell.ShowItemInFolder(lib.RootPath)
					}
				},
			})
		})

		libraryList(store, theme)
	})

	remoteLibrarySection(store, theme)
	remoteCacheSection(store, theme)
	remoteDiagnosticsSection(store, theme)
}

func libraryList(store *uistate.AppStore, theme uikit.Theme) {
	ui.For(func() []model.RegisteredLibrary {
		return store.LibraryStatus.Get().Registry.Libraries
	}, func(lib model.RegisteredLibrary) string { return lib.ID }, func(lib model.RegisteredLibrary) {
		row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM), style.PaddingTop(theme.Spacing.XS))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
				ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center)).Children(func() {
					ui.Text(lib.DisplayName).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.FontWeight(style.Medium))
					active := store.LibraryStatus.Get().Registry.ActiveLibraryID
					if active != nil && *active == lib.ID {
						uikit.Badge(theme, "✓", uikit.BadgeSuccess)
					}
					if lib.Kind == model.LibraryKindRemote {
						uikit.Badge(theme, string(model.LibraryKindRemote), uikit.BadgeAccent)
					}
				})
				path := lib.RootPath
				if path == "" {
					path = lib.RemotePathDisplay
				}
				if path != "" {
					ui.Text(path).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextSubtle))
				}
			})
			uikit.Button(theme, trd(store, "settings.library.renameLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconEdit,
				OnClick: func() {
					store.ShowDialog(uistate.ActiveDialogState{
						Kind: uistate.DialogInput,
						Input: &uistate.InputDialog{
							Title:       tr(store, "settings.library.renameLibrary"),
							Value:       lib.DisplayName,
							SubmitLabel: tr(store, "common.save"),
							OnSubmit: func(name string) {
								if store.Services == nil || store.Services.Library == nil || strings.TrimSpace(name) == "" {
									return
								}
								store.Run(tr(store, "settings.library.renameLibrary"), func(ctx context.Context) error {
									_, err := store.Services.Library.RenameLibrary(ctx, lib.ID, strings.TrimSpace(name))
									if err == nil {
										store.RefreshLibrary()
									}
									return err
								})
							},
						},
					})
				},
			})
			uikit.Button(theme, trd(store, "settings.library.removeLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
				OnClick: func() {
					confirm(store, tr(store, "settings.library.removeLibrary"),
						tr(store, "settings.library.confirmDisconnectLocal", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara"}),
						tr(store, "common.confirm"), true, func() {
							if store.Services == nil || store.Services.Library == nil {
								return
							}
							store.Run(tr(store, "settings.library.removeLibrary"), func(ctx context.Context) error {
								_, err := store.Services.Library.DeleteLibrary(ctx, lib.ID, false)
								if err == nil {
									store.RefreshLibrary()
								}
								return err
							})
						})
				},
			})
		})
	})
}

func remoteLibrarySection(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.library.openRemoteLibrary", "settings.library.addRemoteLibraryDescription", func() {
		ui.Text(func() string {
			remote := store.RemoteLibraries.Get()
			if len(remote) == 0 {
				return "—"
			}
			names := make([]string, 0, len(remote))
			for _, lib := range remote {
				names = append(names, lib.DisplayName)
			}
			return strings.Join(names, ", ")
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
		row := ui.Row().Style(style.Gap(theme.Spacing.SM))
		row.Children(func() {
			uikit.Button(theme, trd(store, "settings.library.refreshRemoteRepository"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
				OnClick: func() {
					if store.Services == nil || store.Services.Remote == nil {
						return
					}
					store.Run(tr(store, "settings.library.refreshRemoteRepository"), func(ctx context.Context) error {
						err := store.Services.Remote.Sync(ctx)
						if err == nil {
							store.RefreshRemote()
						}
						return err
					})
				},
			})
		})
	})
}

func remoteCacheSection(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.remoteCache.label", "settings.remoteCache.description", func() {
		ui.Text(func() string {
			stats := store.RemoteCacheStats.Get()
			return fmt.Sprintf("%s %s / %s · %s %d · %d %s",
				tr(store, "settings.remoteCache.used"), fmtBytes(stats.UsedBytes), fmtBytes(stats.LimitBytes),
				tr(store, "settings.remoteCache.entries"), stats.EntryCount, stats.PinnedCount, tr(store, "settings.remoteCache.pinned"))
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))

		limitOptions := []string{"512 MB", "1 GB", "2 GB", "5 GB", "10 GB"}
		limitValues := map[string]uint64{
			"512 MB": 512 << 20, "1 GB": 1 << 30, "2 GB": 2 << 30, "5 GB": 5 << 30, "10 GB": 10 << 30,
		}
		current := ui.NewSignal("2 GB")
		for label, bytes := range limitValues {
			if v, ok := cfgValue(store, func(c *config.AppConfig) uint64 { return c.EffectiveRemoteCacheBytesLimit() }); ok && v == bytes {
				current.Set(label)
			}
		}
		row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
		row.Children(func() {
			uikit.Select(theme, current, limitOptions)
			uikit.Button(theme, trd(store, "settings.remoteCache.clearButton"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
				OnClick: func() {
					if store.Services == nil || store.Services.Remote == nil {
						return
					}
					store.Run(tr(store, "settings.remoteCache.clearButton"), func(ctx context.Context) error {
						err := store.Services.Remote.ClearCache(ctx)
						if err == nil {
							store.RefreshRemote()
						}
						return err
					})
				},
			})
		})
		ui.Watch(func() string { return current.Get() }, func(v, _ string) {
			bytes, ok := limitValues[v]
			if !ok {
				return
			}
			persistConfig(store, "Save cache limit", func(c *config.AppConfig) { c.RemoteCacheBytesLimit = &bytes })
			if store.Services != nil && store.Services.Remote != nil {
				store.Run(tr(store, "settings.remoteCache.label"), func(ctx context.Context) error {
					return store.Services.Remote.SetCacheLimit(ctx, bytes)
				})
			}
		})
	})
}

func remoteDiagnosticsSection(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.remoteDiagnostics.label", "settings.remoteDiagnostics.description", func() {
		ui.Text(func() string {
			diag := store.RemoteDiagnostics.Get()
			if !diag.HasActiveRemote {
				return "—"
			}
			parts := []string{
				tr(store, "settings.remoteDiagnostics.state") + ": " + diag.LocalState,
				tr(store, "settings.remoteDiagnostics.generation") + ": " + fmt.Sprint(diag.CommittedGeneration),
			}
			if diag.RepositoryID != nil {
				parts = append(parts, tr(store, "settings.remoteDiagnostics.repositoryId")+": "+*diag.RepositoryID)
			}
			if diag.LastErrorCode != nil {
				parts = append(parts, tr(store, "settings.remoteDiagnostics.lastError")+": "+*diag.LastErrorCode)
			}
			return strings.Join(parts, "\n")
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))

		uikit.Button(theme, trd(store, "settings.remoteDiagnostics.refresh"), uikit.ButtonOptions{
			Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
			OnClick: func() { store.RefreshRemote() },
		})

		ui.Show(func() bool { return store.RemoteDiagnostics.Get().Conflict != nil }, func() {
			conflictBox := ui.Column().Style(
				style.Gap(theme.Spacing.SM), style.Padding(theme.Spacing.MD),
				style.Background(theme.WarningSoft), style.Radius(theme.Radius.MD),
			)
			conflictBox.Children(func() {
				ui.Text(trd(store, "settings.remoteDiagnostics.conflictTitle")).Style(
					style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
				ui.Text(trd(store, "settings.remoteDiagnostics.conflictBody")).Style(
					style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
				ui.Text(func() string {
					conflict := store.RemoteDiagnostics.Get().Conflict
					if conflict == nil || len(conflict.Songs) == 0 {
						return ""
					}
					names := make([]string, 0, len(conflict.Songs))
					for _, song := range conflict.Songs {
						names = append(names, strv(song.Title, song.SongID))
					}
					return tr(store, "settings.remoteDiagnostics.conflictSongs") + " " + strings.Join(names, ", ")
				}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
				row := ui.Row().Style(style.Gap(theme.Spacing.SM))
				row.Children(func() {
					resolve := func(resolution model.RemoteConflictResolution) func() {
						return func() {
							if store.Services == nil || store.Services.Remote == nil {
								return
							}
							conflict := store.RemoteDiagnostics.Peek().Conflict
							if conflict == nil {
								return
							}
							songIDs := make([]string, 0, len(conflict.Songs))
							for _, song := range conflict.Songs {
								songIDs = append(songIDs, song.SongID)
							}
							store.Run(tr(store, "settings.remoteDiagnostics.label"), func(ctx context.Context) error {
								err := store.Services.Remote.ResolveConflict(ctx, conflict.OperationID, resolution, songIDs)
								if err == nil {
									store.RefreshRemote()
								}
								return err
							})
						}
					}
					uikit.Button(theme, trd(store, "settings.remoteDiagnostics.conflictKeepLocal"), uikit.ButtonOptions{
						Size: uikit.ButtonSmall, OnClick: resolve(model.RemoteConflictKeepLocal),
					})
					uikit.Button(theme, trd(store, "settings.remoteDiagnostics.conflictUseRemote"), uikit.ButtonOptions{
						Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, OnClick: resolve(model.RemoteConflictUseRemote),
					})
				})
			})
		})
	})
}

// ---------- Online sources page ----------

func onlineSourcesPage(store *uistate.AppStore, theme uikit.Theme) {
	registries := ui.NewSignalFunc[[]model.SourceRegistry](nil, nil)
	market := ui.NewSignalFunc[[]model.SourceMarketEntry](nil, nil)

	refresh := func() {
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		store.RunValue(tr(store, "settings.streaming.refresh"), func(ctx context.Context) (any, error) {
			return store.Services.SourceHost.ListRegistries(ctx)
		}, func(v any) {
			if items, ok := v.([]model.SourceRegistry); ok {
				registries.Set(items)
			}
		})
		store.RunValue(tr(store, "settings.streaming.refresh"), func(ctx context.Context) (any, error) {
			return store.Services.SourceHost.MarketEntries(ctx)
		}, func(v any) {
			if items, ok := v.([]model.SourceMarketEntry); ok {
				market.Set(items)
			}
		})
	}
	refresh()

	section(theme, store, "settings.onlineSources.label", "settings.onlineSources.description", func() {
		enabled := ui.NewSignal(false)
		if v, ok := cfgValue(store, func(c *config.AppConfig) bool { return c.EffectiveYoutubeSourceEnabled() }); ok {
			enabled.Set(v)
		}
		row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.MD))
		row.Children(func() {
			uikit.Icon(uikit.IconYouTube, 20).Style(style.TextColor(theme.Text))
			ui.Column().Style(style.Grow(1)).Children(func() {
				bodyText(theme, trd(store, "settings.onlineSources.youtube"))
				mutedText(theme, trd(store, "settings.onlineSources.youtubeDescription"))
			})
			uikit.Toggle(theme, enabled, tr(store, "settings.onlineSources.youtube"))
		})
		ui.Watch(func() bool { return enabled.Get() }, func(v, _ bool) {
			persistConfig(store, "Save YouTube source", func(c *config.AppConfig) { c.YoutubeSourceEnabled = &v })
			if store.Services != nil && store.Services.Catalog != nil {
				store.Run(tr(store, "settings.onlineSources.youtube"), func(ctx context.Context) error {
					return store.Services.Catalog.SetYouTubeEnabled(ctx, v)
				})
			}
		})
	})

	section(theme, store, "settings.streaming.title", "settings.streaming.trustNotice", func() {
		ui.Show(func() bool { return len(store.StreamingSources.Get()) == 0 }, func() {
			mutedText(theme, trd(store, "settings.streaming.empty"))
		})
		ui.For(store.StreamingSources, func(s model.StreamingSource) string { return s.SourceID }, func(source model.StreamingSource) {
			sourceStreamingRow(store, theme, source)
		})
	})

	section(theme, store, "settings.streaming.registries.title", "settings.streaming.registries.description", func() {
		ui.For(registries, func(r model.SourceRegistry) string { return r.RegistryID }, func(registry model.SourceRegistry) {
			row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
			row.Children(func() {
				ui.Column().Style(style.Grow(1)).Children(func() {
					ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center)).Children(func() {
						bodyText(theme, registry.DisplayName)
						if registry.Official {
							uikit.Badge(theme, trd(store, "settings.streaming.official"), uikit.BadgeAccent)
						}
					})
					mutedText(theme, registry.URL)
				})
				if !registry.Official {
					uikit.Button(theme, trd(store, "settings.streaming.registries.remove"), uikit.ButtonOptions{
						Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
						OnClick: func() {
							if store.Services == nil || store.Services.SourceHost == nil {
								return
							}
							store.RunValue(tr(store, "settings.streaming.registries.remove"), func(ctx context.Context) (any, error) {
								return store.Services.SourceHost.RemoveRegistry(ctx, registry.RegistryID)
							}, func(v any) {
								if items, ok := v.([]model.SourceRegistry); ok {
									registries.Set(items)
								}
							})
						},
					})
				}
			})
		})
		row := ui.Row().Style(style.Gap(theme.Spacing.SM))
		row.Children(func() {
			uikit.Button(theme, trd(store, "settings.streaming.registries.add"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconPlus,
				OnClick: func() {
					store.ShowDialog(uistate.ActiveDialogState{
						Kind: uistate.DialogInput,
						Input: &uistate.InputDialog{
							Title:       tr(store, "settings.streaming.registries.addTitle"),
							Message:     tr(store, "settings.streaming.registries.urlLabel"),
							Placeholder: tr(store, "settings.streaming.registries.urlPlaceholder"),
							SubmitLabel: tr(store, "settings.streaming.registries.addConfirm"),
							OnSubmit: func(url string) {
								if store.Services == nil || store.Services.SourceHost == nil || strings.TrimSpace(url) == "" {
									return
								}
								store.RunValue(tr(store, "settings.streaming.registries.add"), func(ctx context.Context) (any, error) {
									return store.Services.SourceHost.AddRegistry(ctx, strings.TrimSpace(url))
								}, func(v any) {
									if items, ok := v.([]model.SourceRegistry); ok {
										registries.Set(items)
									}
								})
							},
						},
					})
				},
			})
			uikit.Button(theme, trd(store, "settings.streaming.refresh"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
				OnClick: func() {
					if store.Services != nil && store.Services.SourceHost != nil {
						store.Run(tr(store, "settings.streaming.refresh"), func(ctx context.Context) error {
							_, err := store.Services.SourceHost.RefreshRegistries(ctx)
							return err
						})
					}
					refresh()
				},
			})
		})
	})

	section(theme, store, "settings.streaming.tabs.discover", "", func() {
		ui.Show(func() bool { return len(market.Get()) == 0 }, func() {
			mutedText(theme, trd(store, "settings.streaming.market.empty"))
		})
		ui.For(market, func(e model.SourceMarketEntry) string { return e.RegistryID + "/" + e.PackageID }, func(entry model.SourceMarketEntry) {
			row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
			row.Children(func() {
				ui.Column().Style(style.Grow(1)).Children(func() {
					bodyText(theme, entry.Name)
					mutedText(theme, entry.Description)
				})
				if entry.Installed != nil {
					uikit.Badge(theme, trd(store, "settings.streaming.market.installed"), uikit.BadgeSuccess)
				} else {
					uikit.Button(theme, trd(store, "settings.streaming.market.install"), uikit.ButtonOptions{
						Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconDownload,
						OnClick: func() {
							store.ShowDialog(uistate.ActiveDialogState{
								Kind:         uistate.DialogSourceMarket,
								SourceMarket: &uistate.SourceMarketDialog{Entry: &entry},
							})
						},
					})
				}
			})
		})
	})
}

func sourceStreamingRow(store *uistate.AppStore, theme uikit.Theme, source model.StreamingSource) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM), style.PaddingTop(theme.Spacing.XS))
	row.Children(func() {
		ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center)).Children(func() {
				ui.Text(source.Name).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.FontWeight(style.Medium))
				stateKey := "settings.streaming.states." + string(source.State)
				variant := uikit.BadgeNeutral
				if source.State == model.SourceReady {
					variant = uikit.BadgeSuccess
				}
				uikit.Badge(theme, trd(store, stateKey), variant)
			})
			details := []string{}
			if source.InstalledVersion != nil {
				details = append(details, tr(store, "settings.streaming.installed")+" "+*source.InstalledVersion)
			}
			if source.AvailableVersion != nil {
				details = append(details, tr(store, "settings.streaming.available")+" "+*source.AvailableVersion)
			}
			if len(details) > 0 {
				ui.Text(strings.Join(details, " · ")).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextSubtle))
			}
		})
		if store.Services != nil && store.Services.SourceHost != nil {
			toggleLabel := tr(store, "settings.streaming.enable")
			if source.Enabled {
				toggleLabel = tr(store, "settings.streaming.disable")
			}
			uikit.Button(theme, toggleLabel, uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall,
				OnClick: func() {
					store.Run(tr(store, "settings.streaming.title"), func(ctx context.Context) error {
						err := store.Services.SourceHost.SetSourceEnabled(ctx, source.SourceID, !source.Enabled)
						if err == nil {
							store.RefreshStreaming()
						}
						return err
					})
				},
			})
			if source.AvailableVersion != nil {
				uikit.Button(theme, trd(store, "settings.runtime.updateButton"), uikit.ButtonOptions{
					Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconDownload,
					OnClick: func() {
						store.Run(tr(store, "settings.streaming.title"), func(ctx context.Context) error {
							err := store.Services.SourceHost.UpdateSource(ctx, source.SourceID)
							if err == nil {
								store.RefreshStreaming()
							}
							return err
						})
					},
				})
			}
			uikit.Button(theme, trd(store, "settings.streaming.uninstall"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
				OnClick: func() {
					store.ShowDialog(uistate.ActiveDialogState{
						Kind: uistate.DialogSourceAction,
						SourceAction: &uistate.SourceActionDialog{
							SourceID:     source.SourceID,
							Action:       "uninstall",
							Title:        tr(store, "settings.streaming.confirmUninstall"),
							Message:      source.Name + "\n" + tr(store, "settings.streaming.libraryRetained"),
							ConfirmLabel: tr(store, "settings.streaming.uninstall"),
							Danger:       true,
						},
					})
				},
			})
		}
	})
}

// ---------- Separation page ----------

func separationPage(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.stemMode.label", "settings.stemMode.description", func() {
		stemMode := ui.NewSignal(string(model.StemModeFour))
		if v, ok := cfgValue(store, func(c *config.AppConfig) model.StemMode { return c.EffectiveStemMode() }); ok {
			stemMode.Set(string(v))
		}
		uikit.Select(theme, stemMode, []string{string(model.StemModeFour), string(model.StemModeTwo)})
		ui.Watch(func() string { return stemMode.Get() }, func(v, _ string) {
			mode := model.StemMode(v)
			persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &mode })
		})
		ui.Text(func() string {
			if stemMode.Get() == string(model.StemModeTwo) {
				return tr(store, "settings.stemMode.twoStem") + " — " + tr(store, "settings.stemMode.twoStemDescription")
			}
			return tr(store, "settings.stemMode.fourStem") + " — " + tr(store, "settings.stemMode.fourStemDescription")
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
	})

	section(theme, store, "settings.modelVariant.label", "settings.modelVariant.description", func() {
		variant := ui.NewSignal(string(model.ModelVariantHtdemucs))
		if v, ok := cfgValue(store, func(c *config.AppConfig) model.ModelVariant { return c.EffectiveModelVariant() }); ok {
			variant.Set(string(v))
		}
		uikit.Select(theme, variant, []string{string(model.ModelVariantHtdemucs), string(model.ModelVariantHtdemucsFT)})
		ui.Watch(func() string { return variant.Get() }, func(v, _ string) {
			mv := model.ModelVariant(v)
			apply := func() {
				persistConfig(store, "Save model variant", func(c *config.AppConfig) { c.ModelVariant = &mv })
			}
			if mv == model.ModelVariantHtdemucsFT {
				confirm(store, tr(store, "settings.modelVariant.ftWarningTitle"),
					tr(store, "settings.modelVariant.ftWarningMessage"),
					tr(store, "settings.modelVariant.ftWarningConfirm"), true, apply)
				return
			}
			apply()
		})

		modelStatusSection(store, theme)
	})

	section(theme, store, "settings.runtime.label", "settings.runtime.description", func() {
		ui.Text(func() string {
			status := store.RuntimeStatus.Get()
			text := string(status.State)
			switch status.State {
			case model.RuntimeReady:
				text = tr(store, "settings.runtime.statusReady")
				if status.Version != "" {
					text += " " + tr(store, "settings.runtime.version", map[string]any{"version": status.Version})
				}
			case model.RuntimeMissing:
				text = tr(store, "settings.runtime.statusMissing")
			case model.RuntimeCorrupt:
				text = tr(store, "settings.runtime.corrupt")
			case model.RuntimeActivationFailedPreviousRestored:
				text = tr(store, "settings.runtime.activationFailedPreviousRestored")
			case model.RuntimeCandidateReadyRestartRequired:
				text = tr(store, "settings.runtime.candidateReadyRestartRequired", map[string]any{"version": strv(status.CandidateVersion, "")})
			}
			if status.Error != nil {
				text += "\n" + status.Error.Message
			}
			return text
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))

		ui.Show(func() bool {
			status := store.RuntimeStatus.Get()
			return status.State == model.RuntimeDownloading || status.State == model.RuntimeDownloadingCandidate
		}, func() {
			uikit.ProgressBar(theme, func() float64 {
				status := store.RuntimeStatus.Get()
				if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
					return -1
				}
				return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
			})
		})

		row := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Wrap(true))
		row.Children(func() {
			if store.Services != nil && store.Services.Separator != nil {
				uikit.Button(theme, trd(store, "settings.runtime.installButton"), uikit.ButtonOptions{
					Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconDownload,
					OnClick: func() {
						store.Run(tr(store, "settings.runtime.installButton"), func(ctx context.Context) error {
							return store.Services.Separator.PrepareRuntime(ctx)
						})
					},
				})
				uikit.Button(theme, trd(store, "settings.runtime.checkButton"), uikit.ButtonOptions{
					Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
					OnClick: func() {
						store.RunValue(tr(store, "settings.runtime.checkButton"), func(ctx context.Context) (any, error) {
							return store.Services.Separator.RuntimeUpdateReport(ctx)
						}, func(v any) {
							report, ok := v.(model.RuntimeUpdateReport)
							if !ok {
								return
							}
							if report.State == model.ModelUpdateAvailable {
								store.Notify(uistate.ToastInfo, tr(store, "settings.runtime.label"),
									tr(store, "settings.runtime.updateAvailable", map[string]any{"version": report.AvailableVersion}))
							} else {
								store.Notify(uistate.ToastInfo, tr(store, "settings.runtime.label"), tr(store, "settings.runtime.upToDate"))
							}
						})
					},
				})
				uikit.Button(theme, trd(store, "settings.runtime.updateButton"), uikit.ButtonOptions{
					Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconDownload,
					OnClick: func() {
						store.Run(tr(store, "settings.runtime.updateButton"), func(ctx context.Context) error {
							return store.Services.Separator.InstallRuntimeUpdate(ctx)
						})
					},
				})
			}
		})
	})

	section(theme, store, "settings.executionProvider.label", "settings.executionProvider.description", func() {
		providers := config.AvailableExecutionProviders()
		options := make([]string, 0, len(providers))
		for _, p := range providers {
			options = append(options, string(p))
		}
		selected := ui.NewSignal(string(config.DefaultExecutionProvider()))
		if v, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
			selected.Set(string(v))
		}
		uikit.Select(theme, selected, options)
		mutedText(theme, trd(store, "settings.executionProvider.note"))
		ui.Watch(func() string { return selected.Get() }, func(v, _ string) {
			ep := model.ExecutionProvider(v)
			persistConfig(store, "Save execution provider", func(c *config.AppConfig) { c.ExecutionProvider = &ep })
		})
	})
}

func modelStatusSection(store *uistate.AppStore, theme uikit.Theme) {
	statuses := ui.NewSignalFunc(map[string]model.ModelStatus{}, nil)
	refresh := func() {
		if store.Services == nil || store.Services.Separator == nil {
			return
		}
		for _, variant := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
			variant := variant
			store.RunValue(tr(store, "settings.modelVariant.label"), func(ctx context.Context) (any, error) {
				v := variant
				status, err := store.Services.Separator.ModelStatus(ctx, &v)
				return status, err
			}, func(v any) {
				if status, ok := v.(model.ModelStatus); ok {
					next := statuses.Peek()
					copy := map[string]model.ModelStatus{}
					for k, val := range next {
						copy[k] = val
					}
					copy[status.Variant] = status
					statuses.Set(copy)
				}
			})
		}
	}
	refresh()

	for _, variant := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
		variant := variant
		row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM), style.PaddingTop(theme.Spacing.XS))
		row.Children(func() {
			ui.Column().Style(style.Grow(1)).Children(func() {
				nameKey := "settings.modelVariant.htdemucs"
				if variant == model.ModelVariantHtdemucsFT {
					nameKey = "settings.modelVariant.htdemucsFt"
				}
				bodyText(theme, trd(store, nameKey))
				ui.Text(func() string {
					status, ok := statuses.Get()[string(variant)]
					if !ok {
						return tr(store, "settings.modelVariant.statusUnavailable")
					}
					if status.Downloaded {
						text := tr(store, "settings.modelVariant.downloaded")
						if status.InstalledVersion != nil {
							text += " " + *status.InstalledVersion
						}
						if status.FileSizeBytes != nil {
							text += " · " + fmtBytes(*status.FileSizeBytes)
						}
						if status.LegacyInstallPresent {
							text += " · " + tr(store, "settings.modelVariant.legacyOnDisk")
						}
						return text
					}
					return tr(store, "settings.modelVariant.notDownloaded")
				}).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextSubtle))
			})
			if store.Services != nil && store.Services.Separator != nil {
				uikit.Button(theme, trd(store, "settings.modelVariant.download"), uikit.ButtonOptions{
					Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconDownload,
					OnClick: func() {
						store.Run(tr(store, "settings.modelVariant.download"), func(ctx context.Context) error {
							err := store.Services.Separator.EnsureModel(ctx, variant)
							refresh()
							return err
						})
					},
				})
				uikit.Button(theme, trd(store, "settings.modelUpdate.updateButton"), uikit.ButtonOptions{
					Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall,
					OnClick: func() {
						store.Run(tr(store, "settings.modelUpdate.updateButton"), func(ctx context.Context) error {
							err := store.Services.Separator.InstallModelUpdate(ctx, variant)
							refresh()
							return err
						})
					},
				})
				uikit.Button(theme, trd(store, "settings.modelVariant.delete"), uikit.ButtonOptions{
					Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
					OnClick: func() {
						confirm(store, tr(store, "settings.modelVariant.delete"),
							tr(store, "settings.dangerZone.confirmDeleteModel"),
							tr(store, "settings.dangerZone.deleteModelButton"), true, func() {
								store.Run(tr(store, "settings.modelVariant.delete"), func(ctx context.Context) error {
									err := store.Services.Separator.RemoveModel(ctx, variant)
									refresh()
									return err
								})
							})
					},
				})
			}
		})
	}

	ui.Show(func() bool { return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading }, func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM)).Children(func() {
			mutedText(theme, trd(store, "settings.modelVariant.downloading"))
			uikit.ProgressBar(theme, func() float64 {
				status := store.ModelBootstrap.Get()
				if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
					return -1
				}
				return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
			})
		})
	})
}

// ---------- Playback page ----------

var eqPresets = []struct {
	key   string
	gains [5]float32
}{
	{"settings.eq.presetFlat", [5]float32{0, 0, 0, 0, 0}},
	{"settings.eq.presetVocalBoost", [5]float32{-1, -1, 2, 4, 1}},
	{"settings.eq.presetBassBoost", [5]float32{6, 3, 0, 0, 1}},
	{"settings.eq.presetTrebleBoost", [5]float32{0, 0, 0, 3, 6}},
	{"settings.eq.presetWarm", [5]float32{3, 2, 0, -1, -2}},
	{"settings.eq.presetBright", [5]float32{-2, -1, 0, 2, 4}},
	{"settings.eq.presetRock", [5]float32{4, 2, -1, 2, 4}},
	{"settings.eq.presetPop", [5]float32{2, 1, 2, 3, 2}},
}

func playbackPage(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.eq.label", "settings.eq.description", func() {
		enabled := ui.NewSignal(store.EqSettings.Peek().Enabled)
		uikit.Toggle(theme, enabled, tr(store, "settings.eq.enable"))
		ui.Watch(func() bool { return enabled.Get() }, func(v, _ bool) {
			eq := store.EqSettings.Peek()
			eq.Enabled = v
			store.EqSettings.Set(eq)
			persistConfig(store, "Save equalizer", func(c *config.AppConfig) { c.EqEnabled = &v })
			if store.Services != nil && store.Services.Audio != nil {
				store.Run(tr(store, "settings.eq.enable"), func(ctx context.Context) error {
					_, err := store.Services.Audio.SetEqEnabled(ctx, v)
					return err
				})
			}
		})

		presets := ui.Row().Style(style.Gap(theme.Spacing.XS), style.Wrap(true))
		presets.Label(tr(store, "settings.eq.presetLabel"))
		presets.Children(func() {
			for _, preset := range eqPresets {
				preset := preset
				uikit.Button(theme, trd(store, preset.key), uikit.ButtonOptions{
					Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall,
					OnClick: func() { applyEqGains(store, preset.gains) },
				})
			}
			uikit.Button(theme, trd(store, "settings.eq.reset"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall,
				OnClick: func() { applyEqGains(store, [5]float32{}) },
			})
		})

		bandLabels := []string{
			"settings.eq.band60", "settings.eq.band230", "settings.eq.band910", "settings.eq.band3600", "settings.eq.band14000",
		}
		sliders := ui.Row().Style(style.Gap(theme.Spacing.LG), style.Align(style.End))
		sliders.Children(func() {
			for band := 0; band < 5; band++ {
				band := band
				gain := ui.NewSignal(float64(store.EqSettings.Peek().Bands[band].GainDB))
				ui.Watch(func() float32 { return store.EqSettings.Get().Bands[band].GainDB }, func(v, _ float32) {
					if float64(v) != gain.Peek() {
						gain.Set(float64(v))
					}
				})
				ui.Watch(func() float64 { return gain.Get() }, func(v, _ float64) {
					eq := store.EqSettings.Peek()
					if eq.Bands[band].GainDB == float32(v) {
						return
					}
					eq.Bands[band].GainDB = float32(v)
					store.EqSettings.Set(eq)
					gains := [5]float32{}
					for i, b := range eq.Bands {
						gains[i] = b.GainDB
					}
					persistConfig(store, "Save equalizer", func(c *config.AppConfig) { c.EqGainsDB = &gains })
					if store.Services != nil && store.Services.Audio != nil {
						store.Run(tr(store, "settings.eq.label"), func(ctx context.Context) error {
							_, err := store.Services.Audio.SetEqGains(ctx, gains)
							return err
						})
					}
				})
				ui.Column().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
					uikit.Slider(theme, gain, -12, 12, uikit.SliderOptions{
						Orientation: ui.Vertical, Height: 110, Width: 24, Step: 0.5,
						Label: tr(store, bandLabels[band]),
					})
					ui.Text(trd(store, bandLabels[band])).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
					ui.Text(func() string {
						return fmt.Sprintf("%.1f dB", gain.Get())
					}).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextSubtle))
				})
			}
		})
	})

	section(theme, store, "settings.crossfade.label", "settings.crossfade.description", func() {
		enabled := ui.NewSignal(store.CrossfadeSettings.Peek().Enabled)
		uikit.Toggle(theme, enabled, tr(store, "settings.crossfade.enable"))
		ui.Watch(func() bool { return enabled.Get() }, func(v, _ bool) {
			settings := store.CrossfadeSettings.Peek()
			settings.Enabled = v
			store.CrossfadeSettings.Set(settings)
			persistConfig(store, "Save crossfade", func(c *config.AppConfig) { c.CrossfadeEnabled = &v })
			if store.Services != nil && store.Services.Audio != nil {
				store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error {
					return store.Services.Audio.SetCrossfade(ctx, settings)
				})
			}
		})
		duration := ui.NewSignal(float64(store.CrossfadeSettings.Peek().DurationMS))
		ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.MD)).Children(func() {
			mutedText(theme, trd(store, "settings.crossfade.duration"))
			uikit.Slider(theme, duration, 500, 10000, uikit.SliderOptions{Width: 220, Step: 100})
			ui.Text(func() string {
				return fmt.Sprintf("%.1f s", duration.Get()/1000)
			}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted), style.Width(48))
		})
		ui.Watch(func() float64 { return duration.Get() }, func(v, _ float64) {
			settings := store.CrossfadeSettings.Peek()
			ms := uint32(v)
			if settings.DurationMS == ms {
				return
			}
			settings.DurationMS = ms
			store.CrossfadeSettings.Set(settings)
			persistConfig(store, "Save crossfade", func(c *config.AppConfig) { c.CrossfadeDurationMS = &ms })
			if store.Services != nil && store.Services.Audio != nil {
				store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error {
					return store.Services.Audio.SetCrossfade(ctx, settings)
				})
			}
		})
	})
}

func applyEqGains(store *uistate.AppStore, gains [5]float32) {
	eq := store.EqSettings.Peek()
	for i, gain := range gains {
		eq.Bands[i].GainDB = gain
	}
	store.EqSettings.Set(eq)
	persistConfig(store, "Save equalizer", func(c *config.AppConfig) { c.EqGainsDB = &gains })
	if store.Services != nil && store.Services.Audio != nil {
		store.Run(tr(store, "settings.eq.label"), func(ctx context.Context) error {
			_, err := store.Services.Audio.SetEqGains(ctx, gains)
			return err
		})
	}
}

// ---------- General page ----------

func generalPage(store *uistate.AppStore, theme uikit.Theme) {
	section(theme, store, "settings.outputDevice.label", "", func() {
		ui.Text(func() string {
			if id, ok := cfgValue(store, func(c *config.AppConfig) *string { return c.OutputDeviceID }); ok && id != nil && *id != "" {
				return *id
			}
			return tr(store, "settings.outputDevice.systemDefault")
		}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
	})

	section(theme, store, "settings.language.label", "", func() {
		locales := supportedLocales(store)
		names := make([]string, 0, len(locales))
		byName := map[string]string{}
		byCode := map[string]string{}
		for _, locale := range locales {
			names = append(names, locale.name)
			byName[locale.name] = locale.code
			byCode[locale.code] = locale.name
		}
		selected := ui.NewSignal(byCode[store.Locale.Peek()])
		if selected.Peek() == "" && len(names) > 0 {
			selected.Set(names[0])
		}
		uikit.Select(theme, selected, names)
		ui.Watch(func() string { return selected.Get() }, func(v, _ string) {
			if code, ok := byName[v]; ok && code != store.Locale.Peek() {
				setLocale(store, code)
			}
		})
	})

	section(theme, store, "settings.appearance.label", "settings.appearance.description", func() {
		dark := ui.NewSignal(store.DarkMode.Peek())
		uikit.Toggle(theme, dark, tr(store, "settings.appearance.dark"))
		ui.Watch(func() bool { return dark.Get() }, func(v, _ bool) {
			store.DarkMode.Set(v)
			pref := config.ThemeLight
			if v {
				pref = config.ThemeDark
			}
			persistConfig(store, "Save theme", func(c *config.AppConfig) { c.ThemePreference = &pref })
		})
	})

	section(theme, store, "settings.lyricsBlurInactive.enable", "settings.lyricsBlurInactive.description", func() {
		blur := ui.NewSignal(store.LyricsBlur.Peek())
		uikit.Toggle(theme, blur, tr(store, "settings.lyricsBlurInactive.enable"))
		ui.Watch(func() bool { return blur.Get() }, func(v, _ bool) {
			store.LyricsBlur.Set(v)
			persistConfig(store, "Save lyrics blur", func(c *config.AppConfig) { c.LyricsBlurInactive = &v })
		})
	})

	section(theme, store, "settings.runtime.updatePolicy.label", "settings.runtime.updatePolicy.description", func() {
		policies := []config.UpdatePolicy{config.UpdateManual, config.UpdateNotify, config.UpdateAutoDownload}
		options := make([]string, 0, len(policies))
		for _, p := range policies {
			options = append(options, string(p))
		}
		selected := ui.NewSignal(string(config.UpdateNotify))
		if v, ok := cfgValue(store, func(c *config.AppConfig) config.UpdatePolicy { return c.EffectiveUpdatePolicy() }); ok {
			selected.Set(string(v))
		}
		ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.MD)).Children(func() {
			uikit.Select(theme, selected, options)
			uikit.Button(theme, trd(store, "settings.runtime.checkButton"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
				OnClick: func() { checkForAppUpdates() },
			})
		})
		ui.Watch(func() string { return selected.Get() }, func(v, _ string) {
			policy := config.UpdatePolicy(v)
			persistConfig(store, "Save update policy", func(c *config.AppConfig) { c.UpdatePolicy = &policy })
		})
	})

	section(theme, store, "settings.about.label", "settings.about.description", func() {
		debugInfo := func() string {
			lines := []string{
				tr(store, "settings.about.version") + ": " + mygo.App.Version(),
				tr(store, "settings.about.system") + ": " + runtime.GOOS + "/" + runtime.GOARCH + " · " + runtime.Version(),
			}
			if ep, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
				lines = append(lines, tr(store, "settings.about.executionProvider")+": "+string(ep))
			}
			if status := store.RuntimeStatus.Peek(); status.Version != "" {
				lines = append(lines, tr(store, "settings.about.runtime")+": "+status.Version)
			}
			return strings.Join(lines, "\n")
		}
		ui.Text(func() string {
			store.RuntimeStatus.Get()
			return debugInfo()
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
		mutedText(theme, trd(store, "settings.about.reportHint"))
		uikit.Button(theme, trd(store, "settings.about.copyDebugInfo"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall,
			OnClick: func() {
				info := debugInfo()
				if store.Services != nil && store.Services.Library != nil {
					store.RunValue(tr(store, "settings.about.copyDebugInfo"), func(ctx context.Context) (any, error) {
						logs, err := store.Services.Library.CopyDebugLogs(ctx)
						if err != nil {
							return info, nil
						}
						return info + "\n" + tr(store, "settings.about.logFile") + ": " + logs, nil
					}, func(v any) {
						if text, ok := v.(string); ok {
							go mygo.Clipboard.WriteText(text)
							store.Notify(uistate.ToastSuccess, tr(store, "settings.about.copyDebugInfo"), tr(store, "settings.about.copied"))
						}
					})
					return
				}
				go mygo.Clipboard.WriteText(info)
				store.Notify(uistate.ToastSuccess, tr(store, "settings.about.copyDebugInfo"), tr(store, "settings.about.copied"))
			},
		})
	})

	dangerZoneSection(store, theme)
}

func dangerZoneSection(store *uistate.AppStore, theme uikit.Theme) {
	card := uikit.Card(theme).Style(style.Width(style.Fill), style.Gap(theme.Spacing.MD), style.BorderColor(theme.Danger))
	card.Children(func() {
		ui.Text(trd(store, "settings.dangerZone.label")).Style(
			style.FontSize(theme.Type.BodyLarge), style.FontWeight(style.Semibold), style.TextColor(theme.Danger))

		danger := func(titleKey, descKey, buttonKey, confirmTitleKey, confirmMsgKey string, action func(context.Context) error) {
			row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.MD))
			row.Children(func() {
				ui.Column().Style(style.Grow(1)).Children(func() {
					bodyText(theme, trd(store, titleKey))
					mutedText(theme, trd(store, descKey))
				})
				uikit.Button(theme, trd(store, buttonKey), uikit.ButtonOptions{
					Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall,
					OnClick: func() {
						confirm(store, tr(store, confirmTitleKey), tr(store, confirmMsgKey),
							tr(store, buttonKey), true, func() {
								if action != nil {
									store.Run(tr(store, confirmTitleKey), action)
								}
							})
					},
				})
			})
		}

		danger("settings.dangerZone.deleteStems", "settings.dangerZone.deleteStemsDescription",
			"settings.dangerZone.deleteStemsButton", "settings.confirmDeleteStems.title", "settings.confirmDeleteStems.message",
			func(ctx context.Context) error {
				if store.Services == nil || store.Services.Separator == nil {
					return nil
				}
				statuses := store.SeparationProgress.Peek()
				for songID, status := range statuses {
					if status.State == model.SeparationCompleted {
						if err := store.Services.Separator.DeleteStems(ctx, songID); err != nil {
							return err
						}
					}
				}
				return nil
			})

		danger("settings.dangerZone.downgradeStems", "settings.dangerZone.downgradeStemsDescription",
			"settings.dangerZone.downgradeStemsButton", "settings.confirmDowngradeStems.title", "settings.confirmDowngradeStems.message",
			func(ctx context.Context) error {
				if store.Services == nil || store.Services.Separator == nil {
					return nil
				}
				statuses := store.SeparationProgress.Peek()
				for songID, status := range statuses {
					if status.State == model.SeparationCompleted && status.StemPaths.Drums != nil {
						if _, err := store.Services.Separator.DowngradeStems(ctx, songID); err != nil {
							return err
						}
					}
				}
				return nil
			})

		danger("settings.dangerZone.deleteLyrics", "settings.dangerZone.deleteLyricsDescription",
			"settings.dangerZone.deleteLyricsButton", "settings.confirmDeleteLyrics.title", "settings.confirmDeleteLyrics.message",
			func(ctx context.Context) error {
				if store.Services == nil || store.Services.Lyrics == nil {
					return nil
				}
				for _, song := range store.Songs.Peek() {
					if err := store.Services.Lyrics.Delete(ctx, song.Hash); err != nil {
						return err
					}
				}
				return nil
			})

		danger("settings.dangerZone.deleteRuntime", "settings.dangerZone.deleteRuntimeDescription",
			"settings.dangerZone.deleteRuntimeButton", "settings.confirmDeleteRuntime.title", "settings.confirmDeleteRuntime.message",
			func(ctx context.Context) error {
				// shortcut: no runtime-remove contract exists yet; PrepareRuntime reinstalls,
				// so deletion is a no-op placeholder until SeparatorService grows RemoveRuntime.
				return nil
			})
	})
}

// checkForAppUpdates invokes the updater plugin when it is registered. The
// plugin wiring belongs to main; absent in tests and dev harnesses.
func checkForAppUpdates() {
	defer func() { _ = recover() }()
	updater.CheckForUpdates()
}
