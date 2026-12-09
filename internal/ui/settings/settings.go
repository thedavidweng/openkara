package settings

import (
	"context"
	"fmt"
	"maps"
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

var settingsPages = []settingsPage{{uistate.SettingsTabLibrary, "settings.pages.library"},
	{uistate.SettingsTabOnlineSources, "settings.pages.onlineSources"}, {uistate.SettingsTabSeparation, "settings.pages.separation"},
	{uistate.SettingsTabPlayback, "settings.pages.playback"}, {uistate.SettingsTabGeneral, "settings.pages.general"}}

func settingsSVG(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	checkCircleSettingsSVG = settingsSVG(`<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>`)
	shieldCheckSettingsSVG = settingsSVG(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>`)
	unlinkSettingsSVG      = settingsSVG(`<path d="M9 17H7a5 5 0 0 1 0-10h2"/><path d="M15 7h2a5 5 0 0 1 0 10h-2"/><path d="M8 12h2"/><path d="M14 12h2"/>`)
)

// SettingsOverlay is the full preferences view: a full-pane in-place
// overlay with roving tab navigation, five pages, Escape closes.
func SettingsOverlay(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(fill, fillH)
	root.Children(func() {
		ui.Show(store.SettingsOpen, func() {
			ui.Shortcut(0, ui.KeyEscape, func() { store.SettingsOpen.Set(false) })
			statuses, refreshStatuses := modelStatuses(store)
			navVertical := ui.NewSignal(true)
			scroll := ui.ScrollView().Style(fill, fillH, style.Background(theme.SurfaceMuted))
			// The Tauri overlay flips its nav at the 48rem container breakpoint
			// (624px at the 13px root). Draw observes the actual overlay width on
			// resize; the signal only changes when the breakpoint is crossed.
			scroll.Draw(func(_ *ui.Painter, r ui.Rect) {
				vertical := r.W >= 624
				if vertical != navVertical.Peek() {
					navVertical.Set(vertical)
				}
			})
			scroll.Children(func() {
				container := ui.Column().Style(fill, style.MaxWidth(832), style.Margin(0, style.AutoMargin), style.Gap(settingsPageGap),
					style.Padding(func() float32 {
						if navVertical.Get() {
							return settingsPagePadXL
						}
						return settingsPagePad
					}))
				container.Children(func() {
					hr(fill, start, g13)(tx(trd(store, "settings.title"), style.FontSize(14.625), semibold, style.TextColor(theme.Text), grow1), func() {
						uikit.CompactIconButton(theme, uikit.IconClose, tr(store, "common.close"), func() { store.SettingsOpen.Set(false) })
					})()
					ui.Dynamic(func() {
						vertical := navVertical.Get()
						body := ui.Row().Style(fill, start, style.Gap(settingsPageGap))
						if !vertical {
							body = ui.Column().Style(fill, style.Gap(settingsPageGap))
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

func settingsContent(store *uistate.AppStore, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	content := ui.Column().Style(grow1, fill, style.Gap(settingsPageGap))
	content.Children(func() {
		for _, page := range settingsPages {
			ui.Show(func() bool { return store.SettingsTab.Get() == page.tab }, func() {
				switch page.tab {
				case uistate.SettingsTabLibrary:
					libraryPage(store, theme)
				case uistate.SettingsTabOnlineSources:
					onlineSourcesPage(store, theme)
				case uistate.SettingsTabSeparation:
					separationPage(store, theme, statuses, refreshStatuses)
				case uistate.SettingsTabPlayback:
					playbackPage(store, theme)
				case uistate.SettingsTabGeneral:
					generalPage(store, theme)
				}
			})
		}
	})
}

func settingsNav(store *uistate.AppStore, theme uikit.Theme, vertical bool) {
	move := func(delta int) {
		current := store.SettingsTab.Peek()
		index := 0
		for i, page := range settingsPages {
			if page.tab == current {
				index = i
			}
		}
		store.SettingsTab.Set(settingsPages[(index+delta+len(settingsPages))%len(settingsPages)].tab)
	}
	jump := func(index int) {
		index = max(0, min(index, len(settingsPages)-1))
		store.SettingsTab.Set(settingsPages[index].tab)
	}
	navStyle := []style.Attr{g325, noshr}
	if vertical {
		navStyle = append(navStyle, style.Width(settingsNavWidth))
	} else {
		navStyle = append(navStyle, fill, style.Direction(style.Horizontal))
	}
	nav := ui.Column().Style(navStyle...)
	nav.Label(tr(store, "settings.pagesLabel"))
	nav.OnKey(func(k ui.KeyEvent) bool {
		switch k.Key {
		case ui.KeyDown, ui.KeyRight:
			move(1)
		case ui.KeyUp, ui.KeyLeft:
			move(-1)
		case ui.KeyHome:
			jump(0)
		case ui.KeyEnd:
			jump(len(settingsPages) - 1)
		default:
			return false
		}
		return true
	})
	nav.Children(func() {
		for _, page := range settingsPages {
			page := page
			btn := ui.Button("").Style(style.MinHeight(29.25), style.Padding(0, 8.125), style.Justify(style.Start), ctr,
				style.Background(style.Transparent), style.BorderWidth(0), style.Radius(settingsControlRad), fs13, style.TextColor(theme.TextDim),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
				style.Checked(style.Background(theme.GhostHover), style.TextColor(theme.Text), semibold),
			).Label(tr(store, page.labelKey)).Selected(func() bool { return store.SettingsTab.Get() == page.tab })
			if vertical {
				btn.Style(fill)
			}
			btn.OnClick(func() { store.SettingsTab.Set(page.tab) })
			btn.Children(func() { ui.Text(trd(store, page.labelKey)) })
		}
	})
}

func section(theme uikit.Theme, store *uistate.AppStore, titleKey, descKey string, body func()) {
	card := ui.Column().Style(fill, uikit.CompactPanel(theme, settingsRadius), style.Padding(settingsCardPad), style.Gap(settingsCardGap))
	card.Children(func() {
		vc(g325)(tt(store, titleKey, fs13, semibold, style.TextColor(theme.Text)),
			cond(descKey != "", tt(store, descKey, fs12, style.TextColor(theme.TextDim), lh135)))()
		body()
	})
}

// ---------- Library page ----------

func libraryPage(store *uistate.AppStore, theme uikit.Theme) {
	t := newTh(theme)
	section(theme, store, "settings.library.label", "", all(cond(func() bool { return len(store.LibraryStatus.Get().Registry.Libraries) == 0 },
		tt(store, "settings.library.noLibrary", fs13, t.dim)), func() { libraryList(store, t) }, hr(g65, wrap)(func() {
		pickNewLibrary := func(titleKey string) func() {
			return func() {
				pickFolder(store, tr(store, titleKey), func(path string) {
					addLibraryAt(store, path, func() { store.RefreshLibrary() })
				})
			}
		}
		sbtn(theme, trd(store, "settings.library.newLibrary"), uikit.IconPlus, pickNewLibrary("setup.dialogTitleCreate"))
		sbtn(theme, trd(store, "settings.library.openLibrary"), uikit.IconFolder, pickNewLibrary("setup.dialogTitleOpen"))
		sbtn(theme, trd(store, "settings.library.addRemoteLibrary"), uikit.IconGlobe, func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogRemoteWizard, RemoteWizard: &uistate.RemoteWizardDialog{}})
		})
	})))

	remoteCacheSection(store, t)
	remoteDiagnosticsSection(store, t)
}

func libraryList(store *uistate.AppStore, t th) {
	vc(fill, g65)(func() {
		ui.For(func() []model.RegisteredLibrary {
			return store.LibraryStatus.Get().Registry.Libraries
		}, func(lib model.RegisteredLibrary) string { return lib.ID }, func(lib model.RegisteredLibrary) {
			isActive := func() bool {
				active := store.LibraryStatus.Get().Registry.ActiveLibraryID
				return active != nil && *active == lib.ID
			}
			row := ui.Row().Style(fill, ctr, g975, t.lrow).Selected(isActive)
			row.Children(all(func() {
				icon := uikit.IconMusic
				if lib.Kind == model.LibraryKindRemote {
					icon = uikit.IconGlobe
				}
				uikit.Icon(icon, 12).Style(t.dim)
			}, vc(grow1, minw0, g1)(tx(lib.DisplayName, fs13, t.txt, style.MaxLines(1)), tx(func() string {
				path := lib.RootPath
				if path == "" {
					path = lib.RemotePathDisplay
				}
				if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
					path = string(*lib.Provider) + " · " + path
				}
				return path
			}(), fs11, t.dim, style.MaxLines(1))), cond(isActive, svgico(checkCircleSettingsSVG, 14, t.acc)),
				hr(g325, noshr)(func() { libraryRowActions(store, t, lib, isActive) })))
		})
	})()
}

// libraryRowActions emits the per-library integrity/rename/remove/delete
// icon actions, each with its dialog or confirmation flow.
func libraryRowActions(store *uistate.AppStore, t th, lib model.RegisteredLibrary, isActive func() bool) {
	theme := t.Theme
	deleteLibrary := func(labelKey string, destroy bool) {
		if store.Services == nil || store.Services.Library == nil {
			return
		}
		store.Run(tr(store, labelKey), func(ctx context.Context) error {
			_, err := store.Services.Library.DeleteLibrary(ctx, lib.ID, destroy)
			if err == nil {
				store.RefreshLibrary()
			}
			return err
		})
	}
	if lib.Kind != model.LibraryKindRemote && isActive() {
		uikit.CompactSmallSVGIconAction(theme, shieldCheckSettingsSVG, tr(store, "settings.integrity.checkButton"), func() {
			if store.Services == nil || store.Services.Library == nil {
				return
			}
			store.RunValue(tr(store, "settings.integrity.checkButton"), func(ctx context.Context) (any, error) {
				report, err := store.Services.Library.CheckLibraryIntegrity(ctx)
				return &report, err
			}, func(v any) {
				report, _ := v.(*model.IntegrityReport)
				store.IntegrityReport.Set(report)
				store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogIntegrityReport, IntegrityReport: &uistate.IntegrityReportDialog{Report: report}})
			})
		})
	}
	uikit.CompactSmallIconAction(theme, uikit.IconEdit, tr(store, "settings.library.renameLibrary"), func() {
		showInput(store, tr(store, "settings.library.renameLibrary"), "", lib.DisplayName, "", tr(store, "common.save"), func(name string) {
			if store.Services == nil || store.Services.Library == nil || strings.TrimSpace(name) == "" {
				return
			}
			svcTask(store, "settings.library.renameLibrary", func(ctx context.Context) error {
				_, err := store.Services.Library.RenameLibrary(ctx, lib.ID, strings.TrimSpace(name))
				return err
			}, store.RefreshLibrary)
		})
	})
	uikit.CompactSmallSVGIconAction(theme, unlinkSettingsSVG, tr(store, "settings.library.removeLibrary"), func() {
		message := tr(store, "settings.library.confirmDisconnectLocal", map[string]any{"appName": "OpenKara"})
		if lib.Kind == model.LibraryKindRemote {
			provider := tr(store, "settings.library.thisLibrary")
			if lib.Provider != nil {
				providerKeys := map[model.RemoteProvider]string{
					model.RemoteProviderGoogleDrive: "setup.remoteProvider.googleDrive.title", model.RemoteProviderDropbox: "setup.remoteProvider.dropbox.title",
					model.RemoteProviderWebDAV: "setup.remoteProvider.webdav.title"}
				if key, ok := providerKeys[*lib.Provider]; ok {
					provider = tr(store, key)
				}
			}
			message = tr(store, "settings.library.confirmDisconnectRemote", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara", "provider": provider})
		}
		confirm(store, tr(store, "settings.library.removeLibrary"), message, tr(store, "common.confirm"), true, func() {
			deleteLibrary("settings.library.removeLibrary", false)
		})
	})
	if lib.Kind != model.LibraryKindRemote {
		uikit.CompactSmallIconAction(theme, uikit.IconTrash, tr(store, "settings.library.deleteLibrary"), func() {
			showInput(store, tr(store, "settings.library.typeToConfirmDelete", map[string]any{"displayName": lib.DisplayName}),
				tr(store, "settings.library.confirmDeleteLocal", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara"}),
				"", lib.DisplayName, tr(store, "common.confirm"), func(name string) {
					if name != lib.DisplayName {
						store.Notify(uistate.ToastError, tr(store, "settings.library.deleteLibrary"), tr(store, "settings.library.confirmNameMismatch", map[string]any{"displayName": lib.DisplayName}))
						return
					}
					deleteLibrary("settings.library.deleteLibrary", true)
				})
		}).Style(t.dngr, style.BorderColor(theme.Border),
			style.Hover(style.Background(theme.Danger), style.TextColor(theme.DestructiveFg), style.BorderColor(theme.Danger)))
	}
}

func remoteCacheSection(store *uistate.AppStore, t th) {
	theme := t.Theme
	type cacheOption struct {
		label string
		bytes uint64
	}
	cacheOptions := []cacheOption{
		{"512 MB", 512 << 20}, {"1 GB", 1 << 30}, {"2 GB", 2 << 30}, {"4 GB", 4 << 30}, {"8 GB", 8 << 30}}
	selectedLimit := ui.NewSignal("2 GB")
	if configured, ok := cfgValue(store, func(c *config.AppConfig) uint64 { return c.EffectiveRemoteCacheBytesLimit() }); ok {
		for _, option := range cacheOptions {
			if option.bytes == configured {
				selectedLimit.Set(option.label)
			}
		}
	}
	labels := make([]string, 0, len(cacheOptions))
	for _, option := range cacheOptions {
		labels = append(labels, option.label)
	}
	ui.Watch(selectedLimit.Get, func(label, _ string) {
		for _, option := range cacheOptions {
			if option.label != label {
				continue
			}
			if store.Services != nil && store.Services.Config != nil {
				bytes := option.bytes
				persistConfig(store, "Save remote cache limit", func(c *config.AppConfig) { c.RemoteCacheBytesLimit = &bytes })
			}
			store.SetRemoteCacheLimit(option.bytes)
		}
	})
	section(theme, store, "settings.remoteCache.label", "settings.remoteCache.description", all(statRows(t)(
		statK(store, t, "settings.remoteCache.used", func() string {
			stats := store.RemoteCacheStats.Get()
			return fmt.Sprintf("%s / %s", fmtBytes(stats.UsedBytes), fmtBytes(stats.LimitBytes))
		}, false), statK(store, t, "settings.remoteCache.entries", func() string {
			stats := store.RemoteCacheStats.Get()
			if stats.PinnedCount > 0 {
				return fmt.Sprintf("%d (%d %s)", stats.EntryCount, stats.PinnedCount, tr(store, "settings.remoteCache.pinned"))
			}
			return fmt.Sprint(stats.EntryCount)
		}, false)), hr(fill, ctr, g65)(tx("Cache size limit", fs12, t.dim, grow1), func() {
		selector := uikit.Select(theme, selectedLimit, labels).Style(uikit.CompactSelectStyle(theme), style.Width(112), fs12)
		selector.Label("Remote cache size limit")
	}), func() {
		uikit.CompactButton(theme, trd(store, "settings.remoteCache.clearButton"), settingsButtonDangerOutline, func() {
			if store.Services == nil || store.Services.Remote == nil {
				return
			}
			svcTask(store, "settings.remoteCache.clearButton", func(ctx context.Context) error { return store.Services.Remote.ClearCache(ctx) }, store.RefreshRemote)
		}).Style(style.AlignSelf(style.Start))
	}))
}

func remoteDiagnosticsSection(store *uistate.AppStore, t th) {
	theme := t.Theme
	cond(func() bool { return store.RemoteDiagnostics.Get().HasActiveRemote }, func() {
		section(theme, store, "settings.remoteDiagnostics.label", "settings.remoteDiagnostics.description", all(
			cond(func() bool { return store.RemoteDiagnostics.Get().Conflict != nil }, func() {
				conflictBox := ui.Column().Style(g65, style.Padding(9.75),
					style.Background(theme.Danger.Alpha(0.08)), style.BorderWidth(1), style.BorderColor(theme.Danger.Alpha(0.4)), style.Radius(settingsButtonRad))
				conflictBox.Children(all(tt(store, "settings.remoteDiagnostics.conflictTitle", fs12, t.txt),
					tt(store, "settings.remoteDiagnostics.conflictBody", fs11, t.dim), tx(func() string {
						conflict := store.RemoteDiagnostics.Get().Conflict
						if conflict == nil || len(conflict.Songs) == 0 {
							return ""
						}
						names := make([]string, 0, len(conflict.Songs))
						for _, song := range conflict.Songs {
							names = append(names, strv(song.Title, song.SongID))
						}
						return tr(store, "settings.remoteDiagnostics.conflictSongs") + " " + strings.Join(names, ", ")
					}, fs11, t.txt), hr(g65)(func() {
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
								svcTask(store, "settings.remoteDiagnostics.label", func(ctx context.Context) error {
									return store.Services.Remote.ResolveConflict(ctx, conflict.OperationID, resolution, songIDs)
								}, store.RefreshRemote)
							}
						}
						uikit.CompactButton(theme, trd(store, "settings.remoteDiagnostics.conflictKeepLocal"), settingsButtonSecondary, resolve(model.RemoteConflictKeepLocal))
						uikit.CompactButton(theme, trd(store, "settings.remoteDiagnostics.conflictUseRemote"), settingsButtonSecondary, resolve(model.RemoteConflictUseRemote))
					})))
			}), statRows(t)(stat(t, func() string { return tr(store, "settings.remoteDiagnostics.state") }, func() string { return store.RemoteDiagnostics.Get().LocalState }, false), stat(t, func() string { return tr(store, "settings.remoteDiagnostics.generation") }, func() string { return fmt.Sprint(store.RemoteDiagnostics.Get().CommittedGeneration) }, false), cond(func() bool { return store.RemoteDiagnostics.Get().RepositoryID != nil },
				stat(t, func() string { return tr(store, "settings.remoteDiagnostics.repositoryId") }, func() string {
					id := store.RemoteDiagnostics.Get().RepositoryID
					if id == nil {
						return ""
					}
					if len(*id) > 8 {
						return (*id)[:8]
					}
					return *id
				}, false)), cond(func() bool { return store.RemoteDiagnostics.Get().LastErrorCode != nil },
				stat(t, func() string { return tr(store, "settings.remoteDiagnostics.lastError") }, func() string { return strv(store.RemoteDiagnostics.Get().LastErrorCode, "") }, true))), cond(func() bool { return len(store.RemoteDiagnostics.Get().RecentOperations) > 0 }, vc(g325)(
				tt(store, "settings.remoteDiagnostics.recentOps", fs11, semibold, t.txt),
				each(func() []model.RemoteOperation { return store.RemoteDiagnostics.Get().RecentOperations },
					func(op model.RemoteOperation) string { return op.OperationID }, func(op model.RemoteOperation) kd {
						return hr(fill, g65)(tx(string(op.Kind), fs10, t.dim, grow1), tx(string(op.State), fs10, t.dim),
							cond(op.ErrorCode != nil, tx(strv(op.ErrorCode, ""), fs10, t.dngr)))
					}))), func() {
				uikit.CompactButton(theme, trd(store, "settings.remoteDiagnostics.refresh"), settingsButtonSecondary, func() { store.RefreshRemote() }).Style(style.AlignSelf(style.Start))
			}))
	})()
}

// ---------- Online sources page ----------

func onlineSourcesPage(store *uistate.AppStore, theme uikit.Theme) {
	t := newTh(theme)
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
	checkForSourceUpdates := func() {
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

	section(theme, store, "settings.onlineSources.label", "", all(tt(store, "settings.onlineSources.description", t.desc), vc(g65)(func() {
		enabled := cfgSig(store, false, func(c *config.AppConfig) bool { return c.EffectiveYoutubeSourceEnabled() })
		switchRow(store, t, enabled, "settings.onlineSources.youtube")()
		tt(store, "settings.onlineSources.youtubeDescription", t.desc)()
		ui.Watch(enabled.Get, func(v, _ bool) {
			persistConfig(store, "Save YouTube source", func(c *config.AppConfig) { c.YoutubeSourceEnabled = &v })
			if store.Services != nil && store.Services.Catalog != nil {
				store.Run(tr(store, "settings.onlineSources.youtube"), func(ctx context.Context) error { return store.Services.Catalog.SetYouTubeEnabled(ctx, v) })
			}
		})
	}), vc(g975, style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13))(
		tt(store, "settings.streaming.title", fs13, semibold, t.txt), streamingTabs(store, t, checkForSourceUpdates, registries, market))))
}

// streamingTabs is the installed/discover line-tab switcher of the online
// sources page, with the registry and market lists of the discover tab.
func streamingTabs(store *uistate.AppStore, t th, checkForSourceUpdates func(), registries *ui.Signal[[]model.SourceRegistry], market *ui.Signal[[]model.SourceMarketEntry]) kd {
	theme := t.Theme
	tab := ui.NewSignal("installed")
	lineTab := func(id, labelKey string) {
		label := func() string {
			store.Locale.Get()
			if id != "installed" {
				return tr(store, labelKey)
			}
			count := 0
			for _, source := range store.StreamingSources.Get() {
				if source.InstalledVersion != nil {
					count++
				}
			}
			return tr(store, labelKey, map[string]any{"count": count})
		}
		btn := ui.Button("").Style(style.Padding(3.25, 9.75), style.Radius(0), style.BorderWidth(0, 0, 2, 0), style.BorderColor(style.Transparent),
			style.Background(style.Transparent), fs13, medium, style.TextColor(theme.TextDim), style.Hover(style.TextColor(theme.Text)),
			style.Checked(style.Background(style.Transparent), style.TextColor(theme.Text), style.BorderColor(theme.Text)),
		).Label(label).Selected(func() bool { return tab.Get() == id })
		btn.OnClick(func() { tab.Set(id) })
		btn.Children(func() { ui.Text(label) })
	}
	return all(hr(g325)(func() {
		lineTab("installed", "settings.streaming.tabs.installed")
		lineTab("discover", "settings.streaming.tabs.discover")
	}), cond(func() bool { return tab.Get() == "installed" }, vc(fill, g975)(hr(fill, ctr, g975)(
		tt(store, "settings.streaming.autoUpdateNotice", fs12, t.dim, lh135, grow1, minw0),
		sbtnK(t, trd(store, "settings.streaming.refresh"), uikit.IconRefresh, checkForSourceUpdates)),
		cond(func() bool { return len(store.StreamingSources.Get()) == 0 }, tt(store, "settings.streaming.empty", t.desc)),
		each(store.StreamingSources, func(s model.StreamingSource) string { return s.SourceID },
			func(source model.StreamingSource) kd { return func() { sourceStreamingRow(store, t, source) } }))),
		cond(func() bool { return tab.Get() == "discover" }, vc(fill, g975)(tt(store, "settings.streaming.trustNotice", t.desc), vc(fill, g975)(
			each(registries, func(r model.SourceRegistry) string { return r.RegistryID }, func(registry model.SourceRegistry) kd {
				return vc(fill, g65, style.Padding(13), t.card)(hr(start, g975)(
					vc(grow1, minw0, g2)(hr(g65, ctr)(tx(registry.DisplayName, fs13, semibold, t.txt),
						cond(registry.Official, func() { uikit.Badge(theme, trd(store, "settings.streaming.official"), uikit.BadgeAccent) }),
					), tx(registry.URL, fs12, t.dim, style.MaxLines(1))),
					cond(!registry.Official, actK(store, t, "settings.streaming.registries.remove", settingsButtonSecondary, func() {
						if store.Services == nil || store.Services.SourceHost == nil {
							return
						}
						runList(store, tr(store, "settings.streaming.registries.remove"), func(ctx context.Context) ([]model.SourceRegistry, error) {
							return store.Services.SourceHost.RemoveRegistry(ctx, registry.RegistryID)
						}, registries.Set)
					}))))
			}), hr(g65)(sbtnK(t, trd(store, "settings.streaming.registries.add"), uikit.IconPlus, func() {
				showInput(store, tr(store, "settings.streaming.registries.addTitle"), tr(store, "settings.streaming.registries.urlLabel"),
					"", tr(store, "settings.streaming.registries.urlPlaceholder"), tr(store, "settings.streaming.registries.addConfirm"), func(url string) {
						if store.Services == nil || store.Services.SourceHost == nil || strings.TrimSpace(url) == "" {
							return
						}
						runList(store, tr(store, "settings.streaming.registries.add"), func(ctx context.Context) ([]model.SourceRegistry, error) {
							return store.Services.SourceHost.AddRegistry(ctx, strings.TrimSpace(url))
						}, registries.Set)
					})
			}), sbtnK(t, trd(store, "settings.streaming.refresh"), uikit.IconRefresh, checkForSourceUpdates))),
			cond(func() bool { return len(market.Get()) == 0 }, tt(store, "settings.streaming.market.empty", t.desc)),
			each(market, func(e model.SourceMarketEntry) string { return e.RegistryID + "/" + e.PackageID }, func(entry model.SourceMarketEntry) kd {
				return vc(fill, g65, style.Padding(13), t.card)(hr(start, g975)(
					vc(grow1, minw0, g2)(tx(entry.Name, fs13, semibold, t.txt), tx(entry.Description, fs12, t.dim, lh135)), condOr(entry.Installed != nil,
						func() { uikit.Badge(theme, trd(store, "settings.streaming.market.installed"), uikit.BadgeSuccess) },
						actK(store, t, "settings.streaming.market.install", settingsButtonPrimary, func() {
							store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSourceMarket, SourceMarket: &uistate.SourceMarketDialog{Entry: &entry}})
						}))))
			}))))
}

func sourceStreamingRow(store *uistate.AppStore, t th, source model.StreamingSource) {
	theme := t.Theme
	row := ui.Row().Style(fill, ctr, g975, style.Padding(13), uikit.CompactPanel(theme, 9.75))
	row.Children(all(vc(grow1, g2)(hr(style.Gap(theme.Spacing.SM), ctr)(tx(source.Name, style.FontSize(theme.Type.Body), t.txt, medium), func() {
		variant := uikit.BadgeNeutral
		if source.State == model.SourceReady {
			variant = uikit.BadgeSuccess
		}
		uikit.Badge(theme, trd(store, "settings.streaming.states."+string(source.State)), variant)
	}), tx(func() string {
		details := []string{}
		if source.InstalledVersion != nil {
			details = append(details, tr(store, "settings.streaming.installed")+" "+*source.InstalledVersion)
		}
		if source.AvailableVersion != nil {
			details = append(details, tr(store, "settings.streaming.available")+" "+*source.AvailableVersion)
		}
		return strings.Join(details, " · ")
	}, style.FontSize(theme.Type.Caption), t.sub)), func() {
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		runSource := func(action func(ctx context.Context) error) func() {
			return func() {
				svcTask(store, "settings.streaming.title", func(ctx context.Context) error { return action(ctx) }, store.RefreshStreaming)
			}
		}
		toggleLabel := tr(store, "settings.streaming.enable")
		if source.Enabled {
			toggleLabel = tr(store, "settings.streaming.disable")
		}
		sbtn(theme, toggleLabel, "", runSource(func(ctx context.Context) error {
			return store.Services.SourceHost.SetSourceEnabled(ctx, source.SourceID, !source.Enabled)
		}))
		if source.AvailableVersion != nil {
			sbtn(theme, trd(store, "settings.runtime.updateButton"), uikit.IconDownload, runSource(func(ctx context.Context) error { return store.Services.SourceHost.UpdateSource(ctx, source.SourceID) }))
		}
		sbtn(theme, trd(store, "settings.streaming.uninstall"), uikit.IconTrash, func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSourceAction,
				SourceAction: &uistate.SourceActionDialog{SourceID: source.SourceID, Action: "uninstall",
					Title:        tr(store, "settings.streaming.confirmUninstall"),
					Message:      source.Name + "\n" + tr(store, "settings.streaming.libraryRetained"),
					ConfirmLabel: tr(store, "settings.streaming.uninstall"), Danger: true}})
		})
	}))
}

// ---------- Separation page ----------

func separationPage(store *uistate.AppStore, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	t := newTh(theme)
	section(theme, store, "settings.stemMode.label", "settings.stemMode.description", all(func() {
		stemMode := cfgSig(store, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) })
		selectMode := func(mode model.StemMode) {
			stemMode.Set(string(mode))
			persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &mode })
		}
		choiceRow(t, choice{trd(store, "settings.stemMode.twoStem"), trd(store, "settings.stemMode.twoStemDescription"), nil,
			func() bool { return stemMode.Get() == string(model.StemModeTwo) }, func() { selectMode(model.StemModeTwo) }},
			choice{trd(store, "settings.stemMode.fourStem"), trd(store, "settings.stemMode.fourStemDescription"), nil,
				func() bool { return stemMode.Get() == string(model.StemModeFour) }, func() { selectMode(model.StemModeFour) }})()
	},
		flag(store, theme, store.HideUpgradeAll.Peek(), "settings.hideUpgradeAll.hide", "settings.hideUpgradeAll.description",
			"Hide upgrade all", store.HideUpgradeAll.Set, func(c *config.AppConfig, v bool) { c.HideUpgradeAll = &v })))

	section(theme, store, "settings.modelVariant.label", "settings.modelVariant.description", func() {
		variant := cfgSig(store, string(model.ModelVariantHtdemucs), func(c *config.AppConfig) string { return string(c.EffectiveModelVariant()) })
		applyVariant := func(mv model.ModelVariant) {
			save := func() {
				variant.Set(string(mv))
				persistConfig(store, "Save model variant", func(c *config.AppConfig) { c.ModelVariant = &mv })
			}
			if store.Services != nil && store.Services.Separator != nil {
				if status, ok := statuses.Peek()[string(mv)]; !ok || !status.Downloaded {
					store.RunValue(tr(store, "settings.modelVariant.download"), func(ctx context.Context) (any, error) { return nil, store.Services.Separator.EnsureModel(ctx, mv) }, func(any) {
						save()
						refreshStatuses()
					})
					return
				}
			}
			save()
		}
		selectVariant := func(mv model.ModelVariant) {
			if mv == model.ModelVariantHtdemucsFT {
				confirm(store, tr(store, "settings.modelVariant.ftWarningTitle"), tr(store, "settings.modelVariant.ftWarningMessage"),
					tr(store, "settings.modelVariant.ftWarningConfirm"), true, func() { applyVariant(mv) })
				return
			}
			applyVariant(mv)
		}
		statusLabel := func(v model.ModelVariant) func() string {
			return func() string {
				statuses.Get()
				if store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading {
					return tr(store, "settings.modelVariant.downloading")
				}
				status, ok := statuses.Get()[string(v)]
				if !ok {
					return tr(store, "settings.modelVariant.statusUnavailable")
				}
				if status.Downloaded {
					text := tr(store, "settings.modelVariant.downloaded")
					if status.FileSizeBytes != nil {
						text += " (" + fmtBytes(*status.FileSizeBytes) + ")"
					}
					if status.InstalledVersion != nil {
						text += " · " + *status.InstalledVersion
					}
					return text
				}
				if status.LegacyInstallPresent {
					return tr(store, "settings.modelVariant.legacyOnDisk")
				}
				return tr(store, "settings.modelVariant.notDownloaded")
			}
		}
		updateReport := ui.NewSignal[*model.ModelUpdateReport](nil)
		pickVariant := func(mv model.ModelVariant, titleKey, descKey string) choice {
			return choice{trd(store, titleKey), trd(store, descKey), statusLabel(mv),
				func() bool { return variant.Get() == string(mv) }, func() { selectVariant(mv) }}
		}
		choiceRow(t, pickVariant(model.ModelVariantHtdemucs, "settings.modelVariant.htdemucs", "settings.modelVariant.htdemucsDescription"),
			pickVariant(model.ModelVariantHtdemucsFT, "settings.modelVariant.htdemucsFt", "settings.modelVariant.htdemucsFtDescription"))()

		cond(func() bool { return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading }, func() {
			uikit.ProgressBar(theme, func() float64 {
				status := store.ModelBootstrap.Get()
				if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
					return -1
				}
				return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
			})
		})()

		if store.Services != nil && store.Services.Separator != nil {
			vc(g65, t.divL)(func() {
				checkModelUpdates := func() {
					store.RunValue(tr(store, "settings.modelUpdate.checkButton"), func(ctx context.Context) (any, error) { return store.Services.Separator.ModelUpdateReport(ctx) }, func(v any) {
						if report, ok := v.(model.ModelUpdateReport); ok {
							updateReport.Set(&report)
						}
					})
				}
				uikit.CompactButton(theme, trd(store, "settings.modelUpdate.checkButton"), settingsButtonSecondary, checkModelUpdates).Style(style.AlignSelf(style.Start))

				ui.Dynamic(func() {
					report := updateReport.Get()
					if report == nil {
						return
					}
					updates := []model.ModelUpdateCheck{}
					for _, check := range report.Models {
						if check.State == model.ModelUpdateAvailable {
							updates = append(updates, check)
						}
					}
					if len(updates) == 0 {
						ui.Text(trd(store, "settings.modelUpdate.upToDate")).Style(fs11, t.dim)
						return
					}
					for _, update := range updates {
						update := update
						variantName := tr(store, "settings.modelVariant.htdemucs")
						if update.Variant == string(model.ModelVariantHtdemucsFT) {
							variantName = tr(store, "settings.modelVariant.htdemucsFt")
						}
						row := ui.Row().Style(fill, ctr, g975, style.Padding(9.75), uikit.CompactPanel(theme, settingsButtonRad))
						row.Children(all(vc(grow1, minw0, g1)(
							tx(tr(store, "settings.modelUpdate.updateAvailable", map[string]any{"variant": variantName, "version": update.AvailableVersion}), fs12, t.txt),
							tx(func() string {
								version := update.AvailableVersion
								if update.InstalledVersion != nil {
									version = *update.InstalledVersion + " → " + update.AvailableVersion
								}
								return version + " · " + fmtBytes(update.AvailableBytes)
							}(), fs10, t.dim)), actK(store, t, "settings.modelUpdate.updateButton", settingsButtonPrimary, func() {
							store.RunValue(tr(store, "settings.modelUpdate.updateButton"), func(ctx context.Context) (any, error) {
								return nil, store.Services.Separator.InstallModelUpdate(ctx, model.ModelVariant(update.Variant))
							}, func(any) {
								refreshStatuses()
								checkModelUpdates()
							})
						})))
					}
				})
			})()
		}
	})

	section(theme, store, "settings.runtime.label", "settings.runtime.description", all(vc(g325)(tx(func() string {
		status := store.RuntimeStatus.Get()
		keys := map[model.RuntimeBootstrapState]string{
			model.RuntimeReady:                            "settings.runtime.statusReady",
			model.RuntimeMissing:                          "settings.runtime.statusMissing",
			model.RuntimeCorrupt:                          "settings.runtime.corrupt",
			model.RuntimeActivationFailedPreviousRestored: "settings.runtime.activationFailedPreviousRestored",
			model.RuntimeDownloading:                      "settings.runtime.downloading",
			model.RuntimeDownloadingCandidate:             "settings.runtime.downloadingCandidate"}
		if key, ok := keys[status.State]; ok {
			return tr(store, key)
		}
		if status.State == model.RuntimeCandidateReadyRestartRequired {
			return tr(store, "settings.runtime.candidateReadyRestartRequired", map[string]any{"version": strv(status.CandidateVersion, "")})
		}
		return string(status.State)
	}, fs12, t.txt), tx(func() string {
		status := store.RuntimeStatus.Get()
		if status.Version == "" {
			return ""
		}
		return tr(store, "settings.runtime.version", map[string]any{"version": status.Version})
	}, fs11, t.dim), cond(func() bool { return store.RuntimeStatus.Get().Error != nil }, tx(func() string {
		if err := store.RuntimeStatus.Get().Error; err != nil {
			return err.Message
		}
		return ""
	}, fs11, t.dngr))), cond(func() bool {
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
	}), func() {
		if store.Services == nil || store.Services.Separator == nil {
			return
		}
		cond(func() bool {
			state := store.RuntimeStatus.Get().State
			return state == model.RuntimeMissing || state == model.RuntimeCorrupt
		}, func() {
			uikit.CompactButton(theme, trd(store, "settings.runtime.installButton"), settingsButtonPrimary, func() {
				store.Run(tr(store, "settings.runtime.installButton"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
			}).Style(style.AlignSelf(style.Start))
		})()
		runtimeUpdateSection(store, t)()
	}))

	section(theme, store, "settings.executionProvider.label", "settings.executionProvider.description", all(func() {
		selected := cfgSig(store, string(config.DefaultExecutionProvider()), func(c *config.AppConfig) string { return string(c.EffectiveExecutionProvider()) })
		selectProvider := func(provider model.ExecutionProvider) {
			selected.Set(string(provider))
			persistConfig(store, "Save execution provider", func(c *config.AppConfig) { c.ExecutionProvider = &provider })
		}
		choices := []choice{}
		for _, provider := range config.AvailableExecutionProviders() {
			provider := provider
			titleKey, descKey := "settings.executionProvider.cpu", "settings.executionProvider.cpuDescription"
			if provider == model.ExecutionProviderXNNPACK {
				titleKey, descKey = "settings.executionProvider.xnnpack", "settings.executionProvider.xnnpackDescription"
			} else if provider == model.ExecutionProviderWebGPU {
				titleKey, descKey = "settings.executionProvider.webgpu", "settings.executionProvider.webgpuDescription"
			}
			title := trd(store, titleKey)
			if provider == model.ExecutionProviderWebGPU {
				title = func() string { return "WebGPU" }
			}
			choices = append(choices, choice{title, trd(store, descKey), nil,
				func() bool { return selected.Get() == string(provider) }, func() { selectProvider(provider) }})
		}
		choiceRow(t, choices...)()
	}, tt(store, "settings.executionProvider.note", t.desc)))
}

// runtimeUpdateSection is the runtime update check/install row plus the
// update policy radio group of the separation page.
func runtimeUpdateSection(store *uistate.AppStore, t th) kd {
	theme := t.Theme
	return vc(g65, t.divL)(hr(ctr, g65)(actK(store, t, "settings.runtime.checkButton", settingsButtonSecondary, func() {
		store.RunValue(tr(store, "settings.runtime.checkButton"), func(ctx context.Context) (any, error) { return store.Services.Separator.RuntimeUpdateReport(ctx) }, func(v any) {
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
	}), actK(store, t, "settings.runtime.updateButton", settingsButtonPrimary, func() {
		store.Run(tr(store, "settings.runtime.updateButton"), func(ctx context.Context) error { return store.Services.Separator.InstallRuntimeUpdate(ctx) })
	})), func() {
		policies := []config.UpdatePolicy{config.UpdateManual, config.UpdateNotify, config.UpdateAutoDownload}
		keys := map[config.UpdatePolicy][2]string{
			config.UpdateManual:       {"settings.runtime.updatePolicy.manual", "settings.runtime.updatePolicy.manualDescription"},
			config.UpdateNotify:       {"settings.runtime.updatePolicy.notify", "settings.runtime.updatePolicy.notifyDescription"},
			config.UpdateAutoDownload: {"settings.runtime.updatePolicy.autoDownload", "settings.runtime.updatePolicy.autoDownloadDescription"}}
		selected := cfgSig(store, string(config.UpdateNotify), func(c *config.AppConfig) string { return string(c.EffectiveUpdatePolicy()) })
		vc(g65, t.divL)(tt(store, "settings.runtime.updatePolicy.label", t.fld), tt(store, "settings.runtime.updatePolicy.description", t.desc), func() {
			for _, policy := range policies {
				policy := policy
				labelKeys := keys[policy]
				hr(start, g65)(func() {
					uikit.CompactRadio(theme, tr(store, labelKeys[0]), func() bool { return selected.Get() == string(policy) }, func() {
						selected.Set(string(policy))
						persistConfig(store, "Save update policy", func(c *config.AppConfig) { c.UpdatePolicy = &policy })
					})
				},
					vc(g1)(tt(store, labelKeys[0], fs13, t.txt), tt(store, labelKeys[1], fs11, t.dim)))()
			}
		})()
	})
}

func modelStatuses(store *uistate.AppStore) (*ui.Signal[map[string]model.ModelStatus], func()) {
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
					copy := maps.Clone(statuses.Peek())
					copy[status.Variant] = status
					statuses.Set(copy)
				}
			})
		}
	}
	refresh()
	return statuses, refresh
}

// ---------- Playback page ----------

var eqPresets = []struct {
	key   string
	gains [5]float32
}{{"settings.eq.presetFlat", [5]float32{0, 0, 0, 0, 0}},
	{"settings.eq.presetVocalBoost", [5]float32{-1, -1, 2, 4, 1}}, {"settings.eq.presetBassBoost", [5]float32{6, 3, 0, 0, 1}},
	{"settings.eq.presetTrebleBoost", [5]float32{0, 0, 0, 3, 6}},
	{"settings.eq.presetWarm", [5]float32{3, 2, 0, -1, -2}}, {"settings.eq.presetBright", [5]float32{-2, -1, 0, 2, 4}},
	{"settings.eq.presetRock", [5]float32{4, 2, -1, 2, 4}}, {"settings.eq.presetPop", [5]float32{2, 1, 2, 3, 2}}}

func playbackPage(store *uistate.AppStore, theme uikit.Theme) {
	t := newTh(theme)
	section(theme, store, "settings.eq.label", "", func() {
		enabled := checkboxSetting(store, theme, store.EqSettings.Peek().Enabled, "settings.eq.enable", "settings.eq.description", func(v bool) {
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

		vc(g975, style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13), style.Opacity(func() float32 {
			if enabled.Get() {
				return 1
			}
			return 0.5
		}))(func() {
			activePreset := func() string {
				gains := [5]float32{}
				for i, band := range store.EqSettings.Get().Bands {
					gains[i] = band.GainDB
				}
				for _, preset := range eqPresets {
					match := true
					for i, gain := range preset.gains {
						d := gain - gains[i]
						if d < 0 {
							d = -d
						}
						if d >= 0.25 {
							match = false
							break
						}
					}
					if match {
						return preset.key
					}
				}
				return ""
			}
			hr(fill, ctr)(func() { uikit.CompactFieldLabel(theme, trd(store, "settings.eq.presetLabel")).Style(grow1) },
				cond(func() bool { return activePreset() == "" }, tt(store, "settings.eq.presetCustom", fs11, t.dim)))()
			presets := ui.Row().Style(style.Gap(4.875), wrap)
			presets.Label(tr(store, "settings.eq.presetLabel"))
			presets.Children(func() {
				for _, preset := range eqPresets {
					preset := preset
					uikit.CompactPillButton(theme, trd(store, preset.key), func() bool { return activePreset() == preset.key }, func() { applyEqGains(store, preset.gains) })
				}
			})

			bandLabels := []string{
				"settings.eq.band60", "settings.eq.band230", "settings.eq.band910", "settings.eq.band3600", "settings.eq.band14000"}
			bandNames := []string{
				"settings.eq.bandNameBass", "settings.eq.bandNameLowMid", "settings.eq.bandNameMid", "settings.eq.bandNameHighMid", "settings.eq.bandNameTreble"}
			for band := 0; band < 5; band++ {
				band := band
				gain := ui.NewSignal(float64(store.EqSettings.Peek().Bands[band].GainDB))
				ui.Watch(func() float32 { return store.EqSettings.Get().Bands[band].GainDB }, func(v, _ float32) {
					if float64(v) != gain.Peek() {
						gain.Set(float64(v))
					}
				})
				ui.Watch(gain.Get, func(v, _ float64) {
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
				vc(fill, g325)(hr(fill, end)(hr(g65, end, grow1)(tt(store, bandNames[band], fs12, medium, t.txt),
					tt(store, bandLabels[band], fs10, t.dim)), tx(func() string {
					v := gain.Get()
					sign := ""
					if v > 0 {
						sign = "+"
					}
					return tr(store, "settings.eq.gainValue", map[string]any{"value": fmt.Sprintf("%s%.1f", sign, v)})
				}, fs11, t.dim)), func() {
					uikit.CompactSlider(gain, -12, 12, 0.5, theme).Style(fill).Label(tr(store, bandNames[band]) + " " + tr(store, bandLabels[band]))
				})()
			}

			hr(fill)(tt(store, "settings.eq.minimumGain", fs10, t.dim, grow1),
				tt(store, "settings.eq.neutralGain", fs10, t.dim, grow1, style.TextAlign(style.Center)),
				tt(store, "settings.eq.maximumGain", fs10, t.dim, grow1, style.TextAlign(style.End)))()
			uikit.CompactButton(theme, trd(store, "settings.eq.reset"), settingsButtonGhost, func() { applyEqGains(store, [5]float32{}) }).Style(
				style.MinHeight(0), style.Padding(0), style.BorderWidth(0), fs11, style.Underline(true), style.AlignSelf(style.Start))
		})()
	})

	section(theme, store, "settings.crossfade.label", "", func() {
		enabled := checkboxSetting(store, theme, store.CrossfadeSettings.Peek().Enabled, "settings.crossfade.enable", "settings.crossfade.description", func(v bool) {
			settings := store.CrossfadeSettings.Peek()
			settings.Enabled = v
			store.CrossfadeSettings.Set(settings)
			persistConfig(store, "Save crossfade", func(c *config.AppConfig) { c.CrossfadeEnabled = &v })
			if store.Services != nil && store.Services.Audio != nil {
				store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error { return store.Services.Audio.SetCrossfade(ctx, settings) })
			}
		})
		duration := ui.NewSignal(float64(store.CrossfadeSettings.Peek().DurationMS))
		vc(g65, style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13), style.Opacity(func() float32 {
			if enabled.Get() {
				return 1
			}
			return 0.5
		}))(hr(fill)(func() { uikit.CompactFieldLabel(theme, trd(store, "settings.crossfade.duration")).Style(grow1) },
			tx(func() string { return fmt.Sprintf("%.1f s", duration.Get()/1000) }, fs11, t.dim)), func() {
			uikit.CompactSlider(duration, 500, 10000, 100, theme).Style(fill).Label(tr(store, "settings.crossfade.duration"))
		})()
		ui.Watch(duration.Get, func(v, _ float64) {
			settings := store.CrossfadeSettings.Peek()
			ms := uint32(v)
			if settings.DurationMS == ms {
				return
			}
			settings.DurationMS = ms
			store.CrossfadeSettings.Set(settings)
			persistConfig(store, "Save crossfade", func(c *config.AppConfig) { c.CrossfadeDurationMS = &ms })
			if store.Services != nil && store.Services.Audio != nil {
				store.Run(tr(store, "settings.crossfade.label"), func(ctx context.Context) error { return store.Services.Audio.SetCrossfade(ctx, settings) })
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
	t := newTh(theme)
	prefs := []config.ThemePreference{config.ThemeSystem, config.ThemeLight, config.ThemeDark}
	section(theme, store, "settings.language.label", "", vc(fill, g13)(vc(g65)(
		tt(store, "settings.appearance.label", t.fld), tt(store, "settings.appearance.description", t.desc), hr(g13, ctr)(func() {
			for _, pref := range prefs {
				pref := pref
				key := "settings.appearance." + string(pref)
				uikit.CompactRadioRow(theme, trd(store, key), tr(store, key), func() bool { return store.ThemePreference.Get() == pref }, func() {
					store.ThemePreference.Set(pref)
					if pref == config.ThemeLight {
						store.DarkMode.Set(false)
					} else if pref == config.ThemeDark {
						store.DarkMode.Set(true)
					}
					persistConfig(store, "Save theme", func(c *config.AppConfig) { c.ThemePreference = &pref })
				})
			}
		})), divs(t)(flag(store, theme, store.HideBatchSeparate.Peek(), "settings.hideBatchSeparate.hide", "settings.hideBatchSeparate.description",
		"Save batch separation visibility", store.HideBatchSeparate.Set, func(c *config.AppConfig, v bool) { c.HideBatchSeparate = &v }),
		flag(store, theme, !store.CoverArtBackdrop.Peek(), "settings.coverArtBackdrop.hide", "settings.coverArtBackdrop.description",
			"Save cover art backdrop", func(v bool) { store.CoverArtBackdrop.Set(!v) }, func(c *config.AppConfig, v bool) { enabled := !v; c.CoverArtBackdrop = &enabled }),
		flag(store, theme, store.LyricsBlur.Peek(), "settings.lyricsBlurInactive.enable", "settings.lyricsBlurInactive.description",
			"Save lyrics blur", store.LyricsBlur.Set, func(c *config.AppConfig, v bool) { c.LyricsBlurInactive = &v }), all(
			tt(store, "settings.outputDevice.label", t.fld), func() {
				output := ui.NewSignal(tr(store, "settings.outputDevice.systemDefault"))
				uikit.Select(theme, output, []string{tr(store, "settings.outputDevice.systemDefault")}).Style(uikit.CompactSelectStyle(theme), fill, fs13)
			}), func() { localeSelect(store, theme) })))

	section(theme, store, "settings.about.label", "settings.about.description", all(aboutRows(store, t),
		tt(store, "settings.about.reportHint", t.desc), func() { copyDebugButton(store, theme) }))

	dangerZoneSection(store, theme)
}

// localeSelect is the language dropdown bound to the live locale signal.
func localeSelect(store *uistate.AppStore, theme uikit.Theme) {
	tt(store, "settings.language.label", newTh(theme).fld)()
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
	uikit.Select(theme, selected, names).Style(uikit.CompactSelectStyle(theme), fill, fs13)
	ui.Watch(selected.Get, func(v, _ string) {
		if code, ok := byName[v]; ok && code != store.Locale.Peek() {
			setLocale(store, code)
		}
	})
}

// aboutRows is the read-only version/system/model runtime list.
func aboutRows(store *uistate.AppStore, t th) kd {
	row := func(label string, value func() string) kd {
		return hr(fill, g13, start)(tx(label, fs12, t.dim, style.Width(112), noshr), tx(value, fs12, t.txt, grow1))
	}
	cfgStr := func(read func(*config.AppConfig) string) func() string {
		return func() string {
			if v, ok := cfgValue(store, read); ok {
				return v
			}
			return "—"
		}
	}
	return vc(fill, g325)(row(tr(store, "settings.about.version"), func() string { return mygo.App.Version() }),
		row(tr(store, "settings.about.system"), func() string { return runtime.GOOS + " · " + runtime.GOARCH }),
		row(tr(store, "settings.about.model"), cfgStr(func(c *config.AppConfig) string { return string(c.EffectiveModelVariant()) })),
		row(tr(store, "settings.about.runtime"), func() string {
			status := store.RuntimeStatus.Get()
			if status.Version == "" {
				return string(status.State)
			}
			return string(status.State) + " · " + status.Version
		}),
		row(tr(store, "settings.about.executionProvider"), cfgStr(func(c *config.AppConfig) string { return string(c.EffectiveExecutionProvider()) })))
}

// copyDebugButton copies the version/platform diagnostics to the clipboard,
// appending the log file path when the library service provides one.
func copyDebugButton(store *uistate.AppStore, theme uikit.Theme) {
	debugInfo := func() string {
		lines := []string{mygo.App.Version(), runtime.GOOS + " · " + runtime.GOARCH}
		if ep, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
			lines = append(lines, string(ep))
		}
		if status := store.RuntimeStatus.Peek(); status.Version != "" {
			lines = append(lines, status.Version)
		}
		return strings.Join(lines, "\n")
	}
	uikit.CompactButton(theme, trd(store, "settings.about.copyDebugInfo"), settingsButtonSecondary, func() {
		info := debugInfo()
		notify := func(text string) {
			go mygo.Clipboard.WriteText(text)
			store.Notify(uistate.ToastSuccess, tr(store, "settings.about.copyDebugInfo"), tr(store, "settings.about.copied"))
		}
		if store.Services == nil || store.Services.Library == nil {
			notify(info)
			return
		}
		store.RunValue(tr(store, "settings.about.copyDebugInfo"), func(ctx context.Context) (any, error) {
			logs, err := store.Services.Library.CopyDebugLogs(ctx)
			if err != nil {
				return info, nil
			}
			return info + "\n" + tr(store, "settings.about.logFile") + ": " + logs, nil
		}, func(v any) {
			if text, ok := v.(string); ok {
				notify(text)
			}
		})
	}).Style(style.AlignSelf(style.Start))
}

func dangerZoneSection(store *uistate.AppStore, theme uikit.Theme) {
	card := ui.Column().Style(fill, uikit.CompactPanel(theme, settingsRadius), style.Padding(settingsCardPad), g13)
	card.Children(func() {
		ui.Text(trd(store, "settings.dangerZone.label")).Style(fs13, semibold, style.TextColor(theme.Danger))

		danger := func(titleKey, descKey, buttonKey, confirmTitleKey, confirmMsgKey string, action func(context.Context) error) {
			hr(ctr, g13)(vc(grow1, g1)(tt(store, titleKey, fs13, style.TextColor(theme.Text)),
				tt(store, descKey, fs11, style.TextColor(theme.TextDim))), func() {
				uikit.CompactButton(theme, trd(store, buttonKey), settingsButtonDangerOutline, func() {
					confirm(store, tr(store, confirmTitleKey), tr(store, confirmMsgKey), tr(store, buttonKey), true, func() {
						if action != nil {
							store.Run(tr(store, confirmTitleKey), action)
						}
					})
				})
			})()
		}

		// forEachStem runs act for every completed separation, stopping at
		// the first error; drumsOnly restricts to four-stem separations.
		forEachStem := func(ctx context.Context, drumsOnly bool, act func(context.Context, string) error) error {
			if store.Services == nil || store.Services.Separator == nil {
				return nil
			}
			statuses, err := store.Services.Separator.AllStatuses(ctx)
			if err != nil {
				return err
			}
			for songID, status := range statuses {
				if status.State != model.SeparationCompleted || (drumsOnly && status.StemPaths.Drums == nil) {
					continue
				}
				if err := act(ctx, songID); err != nil {
					return err
				}
			}
			return nil
		}

		danger("settings.dangerZone.deleteStems", "settings.dangerZone.deleteStemsDescription",
			"settings.dangerZone.deleteStemsButton", "settings.confirmDeleteStems.title", "settings.confirmDeleteStems.message",
			func(ctx context.Context) error {
				return forEachStem(ctx, false, func(ctx context.Context, songID string) error {
					return store.Services.Separator.DeleteStems(ctx, songID)
				})
			})

		danger("settings.dangerZone.downgradeStems", "settings.dangerZone.downgradeStemsDescription",
			"settings.dangerZone.downgradeStemsButton", "settings.confirmDowngradeStems.title", "settings.confirmDowngradeStems.message",
			func(ctx context.Context) error {
				return forEachStem(ctx, true, func(ctx context.Context, songID string) error {
					_, err := store.Services.Separator.DowngradeStems(ctx, songID)
					return err
				})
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
			func(context.Context) error {
				store.DeleteRuntime()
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
