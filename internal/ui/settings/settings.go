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
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
	root.Children(func() {
		ui.Show(store.SettingsOpen, func() {
			ui.Shortcut(0, ui.KeyEscape, func() { store.SettingsOpen.Set(false) })
			statuses, refreshStatuses := modelStatuses(store)
			navVertical := ui.NewSignal(true)
			scroll := ui.ScrollView().Style(
				style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.SurfaceMuted),
			)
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
				container := ui.Column().Style(
					style.Width(style.Fill), style.MaxWidth(832), style.Margin(0, style.AutoMargin),
					style.Gap(settingsPageGap), style.Padding(func() float32 {
						if navVertical.Get() {
							return settingsPagePadXL
						}
						return settingsPagePad
					}),
				)
				container.Children(func() {
					header := ui.Row().Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(13))
					header.Children(func() {
						ui.Text(trd(store, "settings.title")).Style(
							style.FontSize(14.625), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.Grow(1))
						settingsIconButton(theme, uikit.IconClose, tr(store, "common.close"), func() { store.SettingsOpen.Set(false) })
					})

					ui.Dynamic(func() {
						vertical := navVertical.Get()
						if vertical {
							body := ui.Row().Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(settingsPageGap))
							body.Children(func() {
								settingsNav(store, theme, true)
								settingsContent(store, theme, statuses, refreshStatuses)
							})
							return
						}
						body := ui.Column().Style(style.Width(style.Fill), style.Gap(settingsPageGap))
						body.Children(func() {
							settingsNav(store, theme, false)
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
	content := ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Gap(settingsPageGap))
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
		index = (index + delta + len(settingsPages)) % len(settingsPages)
		store.SettingsTab.Set(settingsPages[index].tab)
	}
	jump := func(index int) {
		if index < 0 {
			index = 0
		}
		if index >= len(settingsPages) {
			index = len(settingsPages) - 1
		}
		store.SettingsTab.Set(settingsPages[index].tab)
	}
	navStyle := []style.Attr{style.Gap(3.25), style.NoShrink(true)}
	if vertical {
		navStyle = append(navStyle, style.Width(settingsNavWidth))
	} else {
		navStyle = append(navStyle, style.Width(style.Fill))
	}
	nav := ui.Column().Style(navStyle...)
	if !vertical {
		nav.Style(style.Direction(style.Horizontal))
	}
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
			btn := ui.Button("").Style(
				style.MinHeight(29.25), style.Padding(0, 8.125),
				style.Justify(style.Start), style.Align(style.Center),
				style.Background(style.Transparent), style.BorderWidth(0), style.Radius(settingsControlRad),
				style.FontSize(13), style.TextColor(theme.TextDim),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
				style.Checked(style.Background(theme.GhostHover), style.TextColor(theme.Text), style.FontWeight(style.Semibold)),
			).Label(tr(store, page.labelKey)).Selected(func() bool { return store.SettingsTab.Get() == page.tab })
			if vertical {
				btn.Style(style.Width(style.Fill))
			}
			btn.OnClick(func() { store.SettingsTab.Set(page.tab) })
			btn.Children(func() {
				ui.Text(trd(store, page.labelKey))
			})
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
	card := ui.Column().Style(
		style.Width(style.Fill), settingsPanel(theme, settingsRadius),
		style.Padding(settingsCardPad), style.Gap(settingsCardGap),
	)
	card.Children(func() {
		header := ui.Column().Style(style.Gap(3.25))
		header.Children(func() {
			ui.Text(trd(store, titleKey)).Style(
				style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			if descKey != "" {
				ui.Text(trd(store, descKey)).Style(
					style.FontSize(12), style.TextColor(theme.TextDim), style.LineHeight(1.35))
			}
		})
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
		ui.Show(func() bool { return len(store.LibraryStatus.Get().Registry.Libraries) == 0 }, func() {
			ui.Text(trd(store, "settings.library.noLibrary")).Style(style.FontSize(13), style.TextColor(theme.TextDim))
		})
		libraryList(store, theme)

		row := ui.Row().Style(style.Gap(6.5), style.Wrap(true))
		row.Children(func() {
			settingsWrappedButton(theme, trd(store, "settings.library.newLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconPlus,
				OnClick: func() {
					pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				},
			})
			settingsWrappedButton(theme, trd(store, "settings.library.openLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconFolder,
				OnClick: func() {
					pickFolder(store, tr(store, "setup.dialogTitleOpen"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				},
			})
			settingsWrappedButton(theme, trd(store, "settings.library.addRemoteLibrary"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconGlobe,
				OnClick: func() {
					store.ShowDialog(uistate.ActiveDialogState{
						Kind:         uistate.DialogRemoteWizard,
						RemoteWizard: &uistate.RemoteWizardDialog{},
					})
				},
			})
		})
	})

	remoteCacheSection(store, theme)
	remoteDiagnosticsSection(store, theme)
}

func libraryList(store *uistate.AppStore, theme uikit.Theme) {
	list := ui.Column().Style(style.Width(style.Fill), style.Gap(6.5))
	list.Children(func() {
		ui.For(func() []model.RegisteredLibrary {
			return store.LibraryStatus.Get().Registry.Libraries
		}, func(lib model.RegisteredLibrary) string { return lib.ID }, func(lib model.RegisteredLibrary) {
			isActive := func() bool {
				active := store.LibraryStatus.Get().Registry.ActiveLibraryID
				return active != nil && *active == lib.ID
			}
			row := ui.Row().Style(
				style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75),
				style.Padding(6.5, 9.75), style.Radius(settingsButtonRad),
				style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
				style.Hover(style.Background(theme.Hover)),
				style.Checked(style.Background(theme.Accent.Alpha(0.15)), style.BorderColor(theme.Accent)),
			).Selected(isActive)
			row.Children(func() {
				icon := uikit.IconMusic
				if lib.Kind == model.LibraryKindRemote {
					icon = uikit.IconGlobe
				}
				uikit.Icon(icon, 12).Style(style.TextColor(theme.TextDim))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Text(lib.DisplayName).Style(style.FontSize(13), style.TextColor(theme.Text), style.MaxLines(1))
					path := lib.RootPath
					if path == "" {
						path = lib.RemotePathDisplay
					}
					if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
						path = string(*lib.Provider) + " · " + path
					}
					ui.Text(path).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.MaxLines(1))
				})
				ui.Show(isActive, func() {
					uikit.SvgIcon(checkCircleSettingsSVG, 14).Style(style.TextColor(theme.Accent))
				})
				ui.Row().Style(style.Gap(3.25), style.NoShrink(true)).Children(func() {
					if lib.Kind != model.LibraryKindRemote && isActive() {
						settingsSmallSVGIconAction(theme, shieldCheckSettingsSVG, tr(store, "settings.integrity.checkButton"), func() {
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
						})
					}
					settingsSmallIconAction(theme, uikit.IconEdit, tr(store, "settings.library.renameLibrary"), func() {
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
					})
					settingsSmallSVGIconAction(theme, unlinkSettingsSVG, tr(store, "settings.library.removeLibrary"), func() {
						message := tr(store, "settings.library.confirmDisconnectLocal", map[string]any{"appName": "OpenKara"})
						if lib.Kind == model.LibraryKindRemote {
							provider := tr(store, "settings.library.thisLibrary")
							if lib.Provider != nil {
								switch *lib.Provider {
								case model.RemoteProviderGoogleDrive:
									provider = tr(store, "setup.remoteProvider.googleDrive.title")
								case model.RemoteProviderDropbox:
									provider = tr(store, "setup.remoteProvider.dropbox.title")
								case model.RemoteProviderWebDAV:
									provider = tr(store, "setup.remoteProvider.webdav.title")
								}
							}
							message = tr(store, "settings.library.confirmDisconnectRemote", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara", "provider": provider})
						}
						confirm(store, tr(store, "settings.library.removeLibrary"), message, tr(store, "common.confirm"), true, func() {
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
					})
					if lib.Kind != model.LibraryKindRemote {
						settingsSmallIconAction(theme, uikit.IconTrash, tr(store, "settings.library.deleteLibrary"), func() {
							store.ShowDialog(uistate.ActiveDialogState{
								Kind: uistate.DialogInput,
								Input: &uistate.InputDialog{
									Title:       tr(store, "settings.library.typeToConfirmDelete", map[string]any{"displayName": lib.DisplayName}),
									Message:     tr(store, "settings.library.confirmDeleteLocal", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara"}),
									Placeholder: lib.DisplayName,
									SubmitLabel: tr(store, "common.confirm"),
									OnSubmit: func(name string) {
										if name != lib.DisplayName {
											store.Notify(uistate.ToastError, tr(store, "settings.library.deleteLibrary"), tr(store, "settings.library.confirmNameMismatch", map[string]any{"displayName": lib.DisplayName}))
											return
										}
										if store.Services == nil || store.Services.Library == nil {
											return
										}
										store.Run(tr(store, "settings.library.deleteLibrary"), func(ctx context.Context) error {
											_, err := store.Services.Library.DeleteLibrary(ctx, lib.ID, true)
											if err == nil {
												store.RefreshLibrary()
											}
											return err
										})
									},
								},
							})
						}).Style(style.TextColor(theme.Danger), style.BorderColor(theme.Border),
							style.Hover(style.Background(theme.Danger), style.TextColor(theme.DestructiveFg), style.BorderColor(theme.Danger)))
					}
				})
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
			settingsWrappedButton(theme, trd(store, "settings.library.refreshRemoteRepository"), uikit.ButtonOptions{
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
		ui.Column().Style(style.Gap(3.25)).Children(func() {
			ui.Row().Style(style.Width(style.Fill)).Children(func() {
				ui.Text(trd(store, "settings.remoteCache.used")).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Grow(1))
				ui.Text(func() string {
					stats := store.RemoteCacheStats.Get()
					return fmt.Sprintf("%s / %s", fmtBytes(stats.UsedBytes), fmtBytes(stats.LimitBytes))
				}).Style(style.FontSize(12), style.TextColor(theme.Text))
			})
			ui.Row().Style(style.Width(style.Fill)).Children(func() {
				ui.Text(trd(store, "settings.remoteCache.entries")).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Grow(1))
				ui.Text(func() string {
					stats := store.RemoteCacheStats.Get()
					if stats.PinnedCount > 0 {
						return fmt.Sprintf("%d (%d %s)", stats.EntryCount, stats.PinnedCount, tr(store, "settings.remoteCache.pinned"))
					}
					return fmt.Sprint(stats.EntryCount)
				}).Style(style.FontSize(12), style.TextColor(theme.Text))
			})
		})
		cacheOptions := []struct {
			label string
			bytes uint64
		}{
			{"512 MB", 512 << 20}, {"1 GB", 1 << 30}, {"2 GB", 2 << 30}, {"4 GB", 4 << 30}, {"8 GB", 8 << 30},
		}
		selectedLimit := ui.NewSignal("2 GB")
		if store.Services != nil && store.Services.Config != nil {
			cfg := store.Services.Config.Config()
			configured := (&cfg).EffectiveRemoteCacheBytesLimit()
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
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6.5)).Children(func() {
			ui.Text("Cache size limit").Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Grow(1))
			selector := uikit.Select(theme, selectedLimit, labels).Style(settingsSelectStyle(theme), style.Width(112), style.FontSize(12))
			selector.Label("Remote cache size limit")
		})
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
		settingsButton(theme, trd(store, "settings.remoteCache.clearButton"), settingsButtonDangerOutline, func() {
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
		}).Style(style.AlignSelf(style.Start))
	})
}

func remoteDiagnosticsSection(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool { return store.RemoteDiagnostics.Get().HasActiveRemote }, func() {
		section(theme, store, "settings.remoteDiagnostics.label", "settings.remoteDiagnostics.description", func() {
			ui.Show(func() bool { return store.RemoteDiagnostics.Get().Conflict != nil }, func() {
				conflictBox := ui.Column().Style(
					style.Gap(6.5), style.Padding(9.75),
					style.Background(theme.Danger.Alpha(0.08)), style.BorderWidth(1), style.BorderColor(theme.Danger.Alpha(0.4)), style.Radius(settingsButtonRad),
				)
				conflictBox.Children(func() {
					ui.Text(trd(store, "settings.remoteDiagnostics.conflictTitle")).Style(
						style.FontSize(12), style.TextColor(theme.Text))
					ui.Text(trd(store, "settings.remoteDiagnostics.conflictBody")).Style(
						style.FontSize(11), style.TextColor(theme.TextDim))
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
					}).Style(style.FontSize(11), style.TextColor(theme.Text))
					row := ui.Row().Style(style.Gap(6.5))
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
						settingsButton(theme, trd(store, "settings.remoteDiagnostics.conflictKeepLocal"), settingsButtonSecondary, resolve(model.RemoteConflictKeepLocal))
						settingsButton(theme, trd(store, "settings.remoteDiagnostics.conflictUseRemote"), settingsButtonSecondary, resolve(model.RemoteConflictUseRemote))
					})
				})
			})

			ui.Column().Style(style.Gap(3.25)).Children(func() {
				diagnosticRow := func(label string, value func() string, danger bool) {
					ui.Row().Style(style.Width(style.Fill)).Children(func() {
						ui.Text(label).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Grow(1))
						color := theme.Text
						if danger {
							color = theme.Danger
						}
						ui.Text(value).Style(style.FontSize(12), style.TextColor(color))
					})
				}
				diagnosticRow(tr(store, "settings.remoteDiagnostics.state"), func() string {
					return store.RemoteDiagnostics.Get().LocalState
				}, false)
				diagnosticRow(tr(store, "settings.remoteDiagnostics.generation"), func() string {
					return fmt.Sprint(store.RemoteDiagnostics.Get().CommittedGeneration)
				}, false)
				ui.Show(func() bool { return store.RemoteDiagnostics.Get().RepositoryID != nil }, func() {
					diagnosticRow(tr(store, "settings.remoteDiagnostics.repositoryId"), func() string {
						id := store.RemoteDiagnostics.Get().RepositoryID
						if id == nil {
							return ""
						}
						if len(*id) > 8 {
							return (*id)[:8]
						}
						return *id
					}, false)
				})
				ui.Show(func() bool { return store.RemoteDiagnostics.Get().LastErrorCode != nil }, func() {
					diagnosticRow(tr(store, "settings.remoteDiagnostics.lastError"), func() string {
						return strv(store.RemoteDiagnostics.Get().LastErrorCode, "")
					}, true)
				})
			})

			ui.Show(func() bool { return len(store.RemoteDiagnostics.Get().RecentOperations) > 0 }, func() {
				ui.Column().Style(style.Gap(3.25)).Children(func() {
					ui.Text(trd(store, "settings.remoteDiagnostics.recentOps")).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
					ui.For(func() []model.RemoteOperation { return store.RemoteDiagnostics.Get().RecentOperations }, func(op model.RemoteOperation) string { return op.OperationID }, func(op model.RemoteOperation) {
						ui.Row().Style(style.Width(style.Fill), style.Gap(6.5)).Children(func() {
							ui.Text(string(op.Kind)).Style(style.FontSize(10), style.TextColor(theme.TextDim), style.Grow(1))
							ui.Text(string(op.State)).Style(style.FontSize(10), style.TextColor(theme.TextDim))
							if op.ErrorCode != nil {
								ui.Text(*op.ErrorCode).Style(style.FontSize(10), style.TextColor(theme.Danger))
							}
						})
					})
				})
			})

			settingsButton(theme, trd(store, "settings.remoteDiagnostics.refresh"), settingsButtonSecondary, func() { store.RefreshRemote() }).Style(style.AlignSelf(style.Start))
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

	section(theme, store, "settings.onlineSources.label", "", func() {
		settingsDescription(theme, trd(store, "settings.onlineSources.description"))

		ui.Column().Style(style.Gap(6.5)).Children(func() {
			enabled := ui.NewSignal(false)
			if v, ok := cfgValue(store, func(c *config.AppConfig) bool { return c.EffectiveYoutubeSourceEnabled() }); ok {
				enabled.Set(v)
			}
			ui.Row().Style(style.Align(style.Center), style.Gap(9.75)).Children(func() {
				settingsSwitch(enabled, tr(store, "settings.onlineSources.youtube"), theme)
				ui.Text(trd(store, "settings.onlineSources.youtube")).Style(style.FontSize(13), style.TextColor(theme.Text))
			})
			settingsDescription(theme, trd(store, "settings.onlineSources.youtubeDescription"))
			ui.Watch(func() bool { return enabled.Get() }, func(v, _ bool) {
				persistConfig(store, "Save YouTube source", func(c *config.AppConfig) { c.YoutubeSourceEnabled = &v })
				if store.Services != nil && store.Services.Catalog != nil {
					store.Run(tr(store, "settings.onlineSources.youtube"), func(ctx context.Context) error {
						return store.Services.Catalog.SetYouTubeEnabled(ctx, v)
					})
				}
			})
		})

		ui.Column().Style(style.Gap(9.75), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)).Children(func() {
			ui.Text(trd(store, "settings.streaming.title")).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text))

			tab := ui.NewSignal("installed")
			lineTab := func(id, labelKey string) {
				label := func() string {
					store.Locale.Get()
					if id == "installed" {
						count := 0
						for _, source := range store.StreamingSources.Get() {
							if source.InstalledVersion != nil {
								count++
							}
						}
						return tr(store, labelKey, map[string]any{"count": count})
					}
					return tr(store, labelKey)
				}
				btn := ui.Button("").Style(
					style.Padding(3.25, 9.75), style.Radius(0), style.BorderWidth(0, 0, 2, 0), style.BorderColor(style.Transparent),
					style.Background(style.Transparent), style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.TextDim),
					style.Hover(style.TextColor(theme.Text)),
					style.Checked(style.Background(style.Transparent), style.TextColor(theme.Text), style.BorderColor(theme.Text)),
				).Label(label).Selected(func() bool { return tab.Get() == id })
				btn.OnClick(func() { tab.Set(id) })
				btn.Children(func() { ui.Text(label) })
			}
			ui.Row().Style(style.Gap(3.25)).Children(func() {
				lineTab("installed", "settings.streaming.tabs.installed")
				lineTab("discover", "settings.streaming.tabs.discover")
			})

			ui.Show(func() bool { return tab.Get() == "installed" }, func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75)).Children(func() {
						ui.Text(trd(store, "settings.streaming.autoUpdateNotice")).Style(
							style.FontSize(12), style.TextColor(theme.TextDim), style.LineHeight(1.35), style.Grow(1), style.MinWidth(0))
						settingsWrappedButton(theme, trd(store, "settings.streaming.refresh"), uikit.ButtonOptions{
							Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
							OnClick: checkForSourceUpdates,
						})
					})
					ui.Show(func() bool { return len(store.StreamingSources.Get()) == 0 }, func() {
						settingsDescription(theme, trd(store, "settings.streaming.empty"))
					})
					ui.For(store.StreamingSources, func(s model.StreamingSource) string { return s.SourceID }, func(source model.StreamingSource) {
						sourceStreamingRow(store, theme, source)
					})
				})
			})

			ui.Show(func() bool { return tab.Get() == "discover" }, func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
					settingsDescription(theme, trd(store, "settings.streaming.trustNotice"))

					ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
						ui.For(registries, func(r model.SourceRegistry) string { return r.RegistryID }, func(registry model.SourceRegistry) {
							card := ui.Column().Style(style.Width(style.Fill), style.Gap(6.5), style.Padding(13), settingsPanel(theme, 9.75))
							card.Children(func() {
								ui.Row().Style(style.Align(style.Start), style.Gap(9.75)).Children(func() {
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
										ui.Row().Style(style.Gap(6.5), style.Align(style.Center)).Children(func() {
											ui.Text(registry.DisplayName).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
											if registry.Official {
												uikit.Badge(theme, trd(store, "settings.streaming.official"), uikit.BadgeAccent)
											}
										})
										ui.Text(registry.URL).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.MaxLines(1))
									})
									if !registry.Official {
										settingsButton(theme, trd(store, "settings.streaming.registries.remove"), settingsButtonSecondary, func() {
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
										})
									}
								})
							})
						})
						ui.Row().Style(style.Gap(6.5)).Children(func() {
							settingsWrappedButton(theme, trd(store, "settings.streaming.registries.add"), uikit.ButtonOptions{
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
							settingsWrappedButton(theme, trd(store, "settings.streaming.refresh"), uikit.ButtonOptions{
								Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh,
								OnClick: checkForSourceUpdates,
							})
						})
					})

					ui.Show(func() bool { return len(market.Get()) == 0 }, func() {
						settingsDescription(theme, trd(store, "settings.streaming.market.empty"))
					})
					ui.For(market, func(e model.SourceMarketEntry) string { return e.RegistryID + "/" + e.PackageID }, func(entry model.SourceMarketEntry) {
						card := ui.Column().Style(style.Width(style.Fill), style.Gap(6.5), style.Padding(13), settingsPanel(theme, 9.75))
						card.Children(func() {
							ui.Row().Style(style.Align(style.Start), style.Gap(9.75)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Text(entry.Name).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
									ui.Text(entry.Description).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.LineHeight(1.35))
								})
								if entry.Installed != nil {
									uikit.Badge(theme, trd(store, "settings.streaming.market.installed"), uikit.BadgeSuccess)
								} else {
									settingsButton(theme, trd(store, "settings.streaming.market.install"), settingsButtonPrimary, func() {
										store.ShowDialog(uistate.ActiveDialogState{
											Kind:         uistate.DialogSourceMarket,
											SourceMarket: &uistate.SourceMarketDialog{Entry: &entry},
										})
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

func sourceStreamingRow(store *uistate.AppStore, theme uikit.Theme, source model.StreamingSource) {
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75), style.Padding(13), settingsPanel(theme, 9.75))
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
			settingsWrappedButton(theme, toggleLabel, uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall,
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
				settingsWrappedButton(theme, trd(store, "settings.runtime.updateButton"), uikit.ButtonOptions{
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
			settingsWrappedButton(theme, trd(store, "settings.streaming.uninstall"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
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

func separationPage(store *uistate.AppStore, theme uikit.Theme, statuses *ui.Signal[map[string]model.ModelStatus], refreshStatuses func()) {
	section(theme, store, "settings.stemMode.label", "settings.stemMode.description", func() {
		stemMode := ui.NewSignal(string(model.StemModeFour))
		if v, ok := cfgValue(store, func(c *config.AppConfig) model.StemMode { return c.EffectiveStemMode() }); ok {
			stemMode.Set(string(v))
		}
		selectMode := func(mode model.StemMode) {
			stemMode.Set(string(mode))
			persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &mode })
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(6.5)).Children(func() {
			settingsChoiceButton(theme, trd(store, "settings.stemMode.twoStem"), trd(store, "settings.stemMode.twoStemDescription"), nil,
				func() bool { return stemMode.Get() == string(model.StemModeTwo) }, func() { selectMode(model.StemModeTwo) })
			settingsChoiceButton(theme, trd(store, "settings.stemMode.fourStem"), trd(store, "settings.stemMode.fourStemDescription"), nil,
				func() bool { return stemMode.Get() == string(model.StemModeFour) }, func() { selectMode(model.StemModeFour) })
		})

		hideUpgrade := ui.NewSignal(store.HideUpgradeAll.Peek())
		settingsCheckboxRow(store, theme, hideUpgrade, "settings.hideUpgradeAll.hide", "settings.hideUpgradeAll.description")
		ui.Watch(func() bool { return hideUpgrade.Get() }, func(v, _ bool) {
			store.HideUpgradeAll.Set(v)
			persistConfig(store, "Hide upgrade all", func(c *config.AppConfig) { c.HideUpgradeAll = &v })
		})
	})

	section(theme, store, "settings.modelVariant.label", "settings.modelVariant.description", func() {
		variant := ui.NewSignal(string(model.ModelVariantHtdemucs))
		if v, ok := cfgValue(store, func(c *config.AppConfig) model.ModelVariant { return c.EffectiveModelVariant() }); ok {
			variant.Set(string(v))
		}
		applyVariant := func(mv model.ModelVariant) {
			save := func() {
				variant.Set(string(mv))
				persistConfig(store, "Save model variant", func(c *config.AppConfig) { c.ModelVariant = &mv })
			}
			if store.Services != nil && store.Services.Separator != nil {
				if status, ok := statuses.Peek()[string(mv)]; !ok || !status.Downloaded {
					store.RunValue(tr(store, "settings.modelVariant.download"), func(ctx context.Context) (any, error) {
						return nil, store.Services.Separator.EnsureModel(ctx, mv)
					}, func(any) {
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
				confirm(store, tr(store, "settings.modelVariant.ftWarningTitle"),
					tr(store, "settings.modelVariant.ftWarningMessage"),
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
		ui.Row().Style(style.Width(style.Fill), style.Gap(6.5)).Children(func() {
			settingsChoiceButton(theme, trd(store, "settings.modelVariant.htdemucs"), trd(store, "settings.modelVariant.htdemucsDescription"), statusLabel(model.ModelVariantHtdemucs),
				func() bool { return variant.Get() == string(model.ModelVariantHtdemucs) }, func() { selectVariant(model.ModelVariantHtdemucs) })
			settingsChoiceButton(theme, trd(store, "settings.modelVariant.htdemucsFt"), trd(store, "settings.modelVariant.htdemucsFtDescription"), statusLabel(model.ModelVariantHtdemucsFT),
				func() bool { return variant.Get() == string(model.ModelVariantHtdemucsFT) }, func() { selectVariant(model.ModelVariantHtdemucsFT) })
		})

		ui.Show(func() bool { return store.ModelBootstrap.Get().State == model.ModelBootstrapDownloading }, func() {
			uikit.ProgressBar(theme, func() float64 {
				status := store.ModelBootstrap.Get()
				if status.DownloadedBytes == nil || status.TotalBytes == nil || *status.TotalBytes == 0 {
					return -1
				}
				return float64(*status.DownloadedBytes) / float64(*status.TotalBytes)
			})
		})

		if store.Services != nil && store.Services.Separator != nil {
			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.BorderLight), style.PaddingTop(9.75)).Children(func() {
				checkModelUpdates := func() {
					store.RunValue(tr(store, "settings.modelUpdate.checkButton"), func(ctx context.Context) (any, error) {
						return store.Services.Separator.ModelUpdateReport(ctx)
					}, func(v any) {
						if report, ok := v.(model.ModelUpdateReport); ok {
							updateReport.Set(&report)
						}
					})
				}
				settingsButton(theme, trd(store, "settings.modelUpdate.checkButton"), settingsButtonSecondary, checkModelUpdates).Style(style.AlignSelf(style.Start))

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
						ui.Text(trd(store, "settings.modelUpdate.upToDate")).Style(style.FontSize(11), style.TextColor(theme.TextDim))
						return
					}
					for _, update := range updates {
						update := update
						variantName := tr(store, "settings.modelVariant.htdemucs")
						if update.Variant == string(model.ModelVariantHtdemucsFT) {
							variantName = tr(store, "settings.modelVariant.htdemucsFt")
						}
						row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75), style.Padding(9.75), settingsPanel(theme, settingsButtonRad))
						row.Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
								ui.Text(tr(store, "settings.modelUpdate.updateAvailable", map[string]any{"variant": variantName, "version": update.AvailableVersion})).Style(style.FontSize(12), style.TextColor(theme.Text))
								version := update.AvailableVersion
								if update.InstalledVersion != nil {
									version = *update.InstalledVersion + " → " + update.AvailableVersion
								}
								ui.Text(version+" · "+fmtBytes(update.AvailableBytes)).Style(style.FontSize(10), style.TextColor(theme.TextDim))
							})
							settingsButton(theme, trd(store, "settings.modelUpdate.updateButton"), settingsButtonPrimary, func() {
								store.RunValue(tr(store, "settings.modelUpdate.updateButton"), func(ctx context.Context) (any, error) {
									return nil, store.Services.Separator.InstallModelUpdate(ctx, model.ModelVariant(update.Variant))
								}, func(any) {
									refreshStatuses()
									checkModelUpdates()
								})
							})
						})
					}
				})
			})
		}
	})

	section(theme, store, "settings.runtime.label", "settings.runtime.description", func() {
		ui.Column().Style(style.Gap(3.25)).Children(func() {
			ui.Text(func() string {
				status := store.RuntimeStatus.Get()
				switch status.State {
				case model.RuntimeReady:
					return tr(store, "settings.runtime.statusReady")
				case model.RuntimeMissing:
					return tr(store, "settings.runtime.statusMissing")
				case model.RuntimeCorrupt:
					return tr(store, "settings.runtime.corrupt")
				case model.RuntimeActivationFailedPreviousRestored:
					return tr(store, "settings.runtime.activationFailedPreviousRestored")
				case model.RuntimeCandidateReadyRestartRequired:
					return tr(store, "settings.runtime.candidateReadyRestartRequired", map[string]any{"version": strv(status.CandidateVersion, "")})
				case model.RuntimeDownloading:
					return tr(store, "settings.runtime.downloading")
				case model.RuntimeDownloadingCandidate:
					return tr(store, "settings.runtime.downloadingCandidate")
				default:
					return string(status.State)
				}
			}).Style(style.FontSize(12), style.TextColor(theme.Text))
			ui.Text(func() string {
				status := store.RuntimeStatus.Get()
				if status.Version == "" {
					return ""
				}
				return tr(store, "settings.runtime.version", map[string]any{"version": status.Version})
			}).Style(style.FontSize(11), style.TextColor(theme.TextDim))
			ui.Show(func() bool { return store.RuntimeStatus.Get().Error != nil }, func() {
				ui.Text(func() string {
					if err := store.RuntimeStatus.Get().Error; err != nil {
						return err.Message
					}
					return ""
				}).Style(style.FontSize(11), style.TextColor(theme.Danger))
			})
		})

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

		if store.Services != nil && store.Services.Separator != nil {
			ui.Show(func() bool {
				state := store.RuntimeStatus.Get().State
				return state == model.RuntimeMissing || state == model.RuntimeCorrupt
			}, func() {
				settingsButton(theme, trd(store, "settings.runtime.installButton"), settingsButtonPrimary, func() {
					store.Run(tr(store, "settings.runtime.installButton"), func(ctx context.Context) error {
						return store.Services.Separator.PrepareRuntime(ctx)
					})
				}).Style(style.AlignSelf(style.Start))
			})

			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.BorderLight), style.PaddingTop(9.75), style.MarginTop(3.25)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(6.5)).Children(func() {
					settingsButton(theme, trd(store, "settings.runtime.checkButton"), settingsButtonSecondary, func() {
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
					})
					settingsButton(theme, trd(store, "settings.runtime.updateButton"), settingsButtonPrimary, func() {
						store.Run(tr(store, "settings.runtime.updateButton"), func(ctx context.Context) error {
							return store.Services.Separator.InstallRuntimeUpdate(ctx)
						})
					})
				})

				policies := []config.UpdatePolicy{config.UpdateManual, config.UpdateNotify, config.UpdateAutoDownload}
				keys := map[config.UpdatePolicy][2]string{
					config.UpdateManual:       {"settings.runtime.updatePolicy.manual", "settings.runtime.updatePolicy.manualDescription"},
					config.UpdateNotify:       {"settings.runtime.updatePolicy.notify", "settings.runtime.updatePolicy.notifyDescription"},
					config.UpdateAutoDownload: {"settings.runtime.updatePolicy.autoDownload", "settings.runtime.updatePolicy.autoDownloadDescription"},
				}
				selected := ui.NewSignal(string(config.UpdateNotify))
				if v, ok := cfgValue(store, func(c *config.AppConfig) config.UpdatePolicy { return c.EffectiveUpdatePolicy() }); ok {
					selected.Set(string(v))
				}
				ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.BorderLight), style.PaddingTop(9.75), style.MarginTop(3.25)).Children(func() {
					settingsFieldLabel(theme, trd(store, "settings.runtime.updatePolicy.label"))
					settingsDescription(theme, trd(store, "settings.runtime.updatePolicy.description"))
					for _, policy := range policies {
						policy := policy
						labelKeys := keys[policy]
						ui.Row().Style(style.Align(style.Start), style.Gap(6.5)).Children(func() {
							settingsRadio(theme, tr(store, labelKeys[0]), func() bool { return selected.Get() == string(policy) }, func() {
								selected.Set(string(policy))
								persistConfig(store, "Save update policy", func(c *config.AppConfig) { c.UpdatePolicy = &policy })
							})
							ui.Column().Style(style.Gap(1)).Children(func() {
								ui.Text(trd(store, labelKeys[0])).Style(style.FontSize(13), style.TextColor(theme.Text))
								ui.Text(trd(store, labelKeys[1])).Style(style.FontSize(11), style.TextColor(theme.TextDim))
							})
						})
					}
				})
			})
		}
	})

	section(theme, store, "settings.executionProvider.label", "settings.executionProvider.description", func() {
		providers := config.AvailableExecutionProviders()
		selected := ui.NewSignal(string(config.DefaultExecutionProvider()))
		if v, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
			selected.Set(string(v))
		}
		selectProvider := func(provider model.ExecutionProvider) {
			selected.Set(string(provider))
			persistConfig(store, "Save execution provider", func(c *config.AppConfig) { c.ExecutionProvider = &provider })
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(6.5)).Children(func() {
			for _, provider := range providers {
				provider := provider
				titleKey := "settings.executionProvider.cpu"
				descKey := "settings.executionProvider.cpuDescription"
				if provider == model.ExecutionProviderXNNPACK {
					titleKey = "settings.executionProvider.xnnpack"
					descKey = "settings.executionProvider.xnnpackDescription"
				} else if provider == model.ExecutionProviderWebGPU {
					titleKey = "settings.executionProvider.webgpu"
					descKey = "settings.executionProvider.webgpuDescription"
				}
				title := trd(store, titleKey)
				if provider == model.ExecutionProviderWebGPU {
					title = func() string { return "WebGPU" }
				}
				settingsChoiceButton(theme, title, trd(store, descKey), nil,
					func() bool { return selected.Get() == string(provider) }, func() { selectProvider(provider) })
			}
		})
		settingsDescription(theme, trd(store, "settings.executionProvider.note"))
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
	return statuses, refresh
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
	section(theme, store, "settings.eq.label", "", func() {
		enabled := ui.NewSignal(store.EqSettings.Peek().Enabled)
		settingsCheckboxRow(store, theme, enabled, "settings.eq.enable", "settings.eq.description")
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

		ui.Column().Style(style.Gap(9.75), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13), style.Opacity(func() float32 {
			if enabled.Get() {
				return 1
			}
			return 0.5
		})).Children(func() {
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
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				settingsFieldLabel(theme, trd(store, "settings.eq.presetLabel")).Style(style.Grow(1))
				ui.Show(func() bool { return activePreset() == "" }, func() {
					ui.Text(trd(store, "settings.eq.presetCustom")).Style(style.FontSize(11), style.TextColor(theme.TextDim))
				})
			})
			presets := ui.Row().Style(style.Gap(4.875), style.Wrap(true))
			presets.Label(tr(store, "settings.eq.presetLabel"))
			presets.Children(func() {
				for _, preset := range eqPresets {
					preset := preset
					settingsPillButton(theme, trd(store, preset.key), func() bool { return activePreset() == preset.key }, func() { applyEqGains(store, preset.gains) })
				}
			})

			bandLabels := []string{
				"settings.eq.band60", "settings.eq.band230", "settings.eq.band910", "settings.eq.band3600", "settings.eq.band14000",
			}
			bandNames := []string{
				"settings.eq.bandNameBass", "settings.eq.bandNameLowMid", "settings.eq.bandNameMid", "settings.eq.bandNameHighMid", "settings.eq.bandNameTreble",
			}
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
				ui.Column().Style(style.Width(style.Fill), style.Gap(3.25)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.End)).Children(func() {
						ui.Row().Style(style.Gap(6.5), style.Align(style.End), style.Grow(1)).Children(func() {
							ui.Text(trd(store, bandNames[band])).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.Text))
							ui.Text(trd(store, bandLabels[band])).Style(style.FontSize(10), style.TextColor(theme.TextDim))
						})
						ui.Text(func() string {
							v := gain.Get()
							sign := ""
							if v > 0 {
								sign = "+"
							}
							return tr(store, "settings.eq.gainValue", map[string]any{"value": fmt.Sprintf("%s%.1f", sign, v)})
						}).Style(style.FontSize(11), style.TextColor(theme.TextDim))
					})
					settingsSlider(gain, -12, 12, 0.5, theme).Style(style.Width(style.Fill)).Label(tr(store, bandNames[band]) + " " + tr(store, bandLabels[band]))
				})
			}

			ui.Row().Style(style.Width(style.Fill)).Children(func() {
				ui.Text(trd(store, "settings.eq.minimumGain")).Style(style.FontSize(10), style.TextColor(theme.TextDim), style.Grow(1))
				ui.Text(trd(store, "settings.eq.neutralGain")).Style(style.FontSize(10), style.TextColor(theme.TextDim), style.Grow(1), style.TextAlign(style.Center))
				ui.Text(trd(store, "settings.eq.maximumGain")).Style(style.FontSize(10), style.TextColor(theme.TextDim), style.Grow(1), style.TextAlign(style.End))
			})
			settingsButton(theme, trd(store, "settings.eq.reset"), settingsButtonGhost, func() { applyEqGains(store, [5]float32{}) }).Style(
				style.MinHeight(0), style.Padding(0), style.BorderWidth(0), style.FontSize(11), style.Underline(true), style.AlignSelf(style.Start),
			)
		})
	})

	section(theme, store, "settings.crossfade.label", "", func() {
		enabled := ui.NewSignal(store.CrossfadeSettings.Peek().Enabled)
		settingsCheckboxRow(store, theme, enabled, "settings.crossfade.enable", "settings.crossfade.description")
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
		ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13), style.Opacity(func() float32 {
			if enabled.Get() {
				return 1
			}
			return 0.5
		})).Children(func() {
			ui.Row().Style(style.Width(style.Fill)).Children(func() {
				settingsFieldLabel(theme, trd(store, "settings.crossfade.duration")).Style(style.Grow(1))
				ui.Text(func() string {
					return fmt.Sprintf("%.1f s", duration.Get()/1000)
				}).Style(style.FontSize(11), style.TextColor(theme.TextDim))
			})
			settingsSlider(duration, 500, 10000, 100, theme).Style(style.Width(style.Fill)).Label(tr(store, "settings.crossfade.duration"))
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
	section(theme, store, "settings.language.label", "", func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(13)).Children(func() {
			ui.Column().Style(style.Gap(6.5)).Children(func() {
				settingsFieldLabel(theme, trd(store, "settings.appearance.label"))
				settingsDescription(theme, trd(store, "settings.appearance.description"))
				ui.Row().Style(style.Gap(13), style.Align(style.Center)).Children(func() {
					for _, pref := range []config.ThemePreference{config.ThemeSystem, config.ThemeLight, config.ThemeDark} {
						pref := pref
						key := "settings.appearance." + string(pref)
						settingsRadioRow(theme, trd(store, key), tr(store, key), func() bool { return store.ThemePreference.Get() == pref }, func() {
							store.ThemePreference.Set(pref)
							if pref == config.ThemeLight {
								store.DarkMode.Set(false)
							} else if pref == config.ThemeDark {
								store.DarkMode.Set(true)
							}
							persistConfig(store, "Save theme", func(c *config.AppConfig) { c.ThemePreference = &pref })
						})
					}
				})
			})

			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)).Children(func() {
				hideBatch := ui.NewSignal(store.HideBatchSeparate.Peek())
				settingsCheckboxRow(store, theme, hideBatch, "settings.hideBatchSeparate.hide", "settings.hideBatchSeparate.description")
				ui.Watch(func() bool { return hideBatch.Get() }, func(v, _ bool) {
					store.HideBatchSeparate.Set(v)
					persistConfig(store, "Save batch separation visibility", func(c *config.AppConfig) { c.HideBatchSeparate = &v })
				})
			})

			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)).Children(func() {
				hideBackdrop := ui.NewSignal(!store.CoverArtBackdrop.Peek())
				settingsCheckboxRow(store, theme, hideBackdrop, "settings.coverArtBackdrop.hide", "settings.coverArtBackdrop.description")
				ui.Watch(func() bool { return hideBackdrop.Get() }, func(v, _ bool) {
					enabled := !v
					store.CoverArtBackdrop.Set(enabled)
					persistConfig(store, "Save cover art backdrop", func(c *config.AppConfig) { c.CoverArtBackdrop = &enabled })
				})
			})

			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)).Children(func() {
				blur := ui.NewSignal(store.LyricsBlur.Peek())
				settingsCheckboxRow(store, theme, blur, "settings.lyricsBlurInactive.enable", "settings.lyricsBlurInactive.description")
				ui.Watch(func() bool { return blur.Get() }, func(v, _ bool) {
					store.LyricsBlur.Set(v)
					persistConfig(store, "Save lyrics blur", func(c *config.AppConfig) { c.LyricsBlurInactive = &v })
				})
			})

			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)).Children(func() {
				settingsFieldLabel(theme, trd(store, "settings.outputDevice.label"))
				output := ui.NewSignal(tr(store, "settings.outputDevice.systemDefault"))
				uikit.Select(theme, output, []string{tr(store, "settings.outputDevice.systemDefault")}).Style(settingsSelectStyle(theme), style.Width(style.Fill), style.FontSize(13))
			})

			ui.Column().Style(style.Gap(6.5), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)).Children(func() {
				settingsFieldLabel(theme, trd(store, "settings.language.label"))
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
				uikit.Select(theme, selected, names).Style(settingsSelectStyle(theme), style.Width(style.Fill), style.FontSize(13))
				ui.Watch(func() string { return selected.Get() }, func(v, _ string) {
					if code, ok := byName[v]; ok && code != store.Locale.Peek() {
						setLocale(store, code)
					}
				})
			})
		})
	})

	section(theme, store, "settings.about.label", "settings.about.description", func() {
		debugInfo := func() string {
			lines := []string{
				mygo.App.Version(),
				runtime.GOOS + " · " + runtime.GOARCH,
			}
			if ep, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
				lines = append(lines, string(ep))
			}
			if status := store.RuntimeStatus.Peek(); status.Version != "" {
				lines = append(lines, status.Version)
			}
			return strings.Join(lines, "\n")
		}
		aboutRow := func(label string, value func() string) {
			ui.Row().Style(style.Width(style.Fill), style.Gap(13), style.Align(style.Start)).Children(func() {
				ui.Text(label).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Width(112), style.NoShrink(true))
				ui.Text(value).Style(style.FontSize(12), style.TextColor(theme.Text), style.Grow(1))
			})
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(3.25)).Children(func() {
			aboutRow(tr(store, "settings.about.version"), func() string { return mygo.App.Version() })
			aboutRow(tr(store, "settings.about.system"), func() string { return runtime.GOOS + " · " + runtime.GOARCH })
			aboutRow(tr(store, "settings.about.model"), func() string {
				if v, ok := cfgValue(store, func(c *config.AppConfig) model.ModelVariant { return c.EffectiveModelVariant() }); ok {
					return string(v)
				}
				return "—"
			})
			aboutRow(tr(store, "settings.about.runtime"), func() string {
				status := store.RuntimeStatus.Get()
				if status.Version == "" {
					return string(status.State)
				}
				return string(status.State) + " · " + status.Version
			})
			aboutRow(tr(store, "settings.about.executionProvider"), func() string {
				if ep, ok := cfgValue(store, func(c *config.AppConfig) model.ExecutionProvider { return c.EffectiveExecutionProvider() }); ok {
					return string(ep)
				}
				return "—"
			})
		})
		settingsDescription(theme, trd(store, "settings.about.reportHint"))
		settingsButton(theme, trd(store, "settings.about.copyDebugInfo"), settingsButtonSecondary, func() {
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
		}).Style(style.AlignSelf(style.Start))
	})

	dangerZoneSection(store, theme)
}

func dangerZoneSection(store *uistate.AppStore, theme uikit.Theme) {
	card := ui.Column().Style(style.Width(style.Fill), settingsPanel(theme, settingsRadius), style.Padding(settingsCardPad), style.Gap(13))
	card.Children(func() {
		ui.Text(trd(store, "settings.dangerZone.label")).Style(
			style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Danger))

		danger := func(titleKey, descKey, buttonKey, confirmTitleKey, confirmMsgKey string, action func(context.Context) error) {
			row := ui.Row().Style(style.Align(style.Center), style.Gap(13))
			row.Children(func() {
				ui.Column().Style(style.Grow(1), style.Gap(1)).Children(func() {
					ui.Text(trd(store, titleKey)).Style(style.FontSize(13), style.TextColor(theme.Text))
					ui.Text(trd(store, descKey)).Style(style.FontSize(11), style.TextColor(theme.TextDim))
				})
				settingsButton(theme, trd(store, buttonKey), settingsButtonDangerOutline, func() {
					confirm(store, tr(store, confirmTitleKey), tr(store, confirmMsgKey),
						tr(store, buttonKey), true, func() {
							if action != nil {
								store.Run(tr(store, confirmTitleKey), action)
							}
						})
				})
			})
		}

		danger("settings.dangerZone.deleteStems", "settings.dangerZone.deleteStemsDescription",
			"settings.dangerZone.deleteStemsButton", "settings.confirmDeleteStems.title", "settings.confirmDeleteStems.message",
			func(ctx context.Context) error {
				if store.Services == nil || store.Services.Separator == nil {
					return nil
				}
				statuses, err := store.Services.Separator.AllStatuses(ctx)
				if err != nil {
					return err
				}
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
				statuses, err := store.Services.Separator.AllStatuses(ctx)
				if err != nil {
					return err
				}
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
