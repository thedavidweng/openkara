package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func controlBG() s.Color {
	return s.LightDark(s.RGBA(29, 29, 31, 0.035), s.RGBA(255, 255, 255, 0.045))
}
func rowOverlay() s.Color {
	return s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.045))
}

// softButton is the quiet filled button of the sidebar and title bar: no
// outline, a soft fill that deepens on hover.
func softButton(theme uikit.Theme) s.Attr {
	return s.Of(s.BorderWidth(0), s.Radius(8), s.Background(controlBG()), s.TextColor(theme.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(theme.SelectedBg)), s.Pressed(s.Background(theme.SelectedBg)), uikit.Tactilely(uikit.Raised))
}

func sectionLabel(theme uikit.Theme, label string) ui.Element {
	return txt(label, 11, theme.TextDim, s.FontWeight(s.Medium), s.Padding(0, 8, 4, 8)).Role(ui.RoleHeading).Level(2)
}

// navSection renders one padded navigation column; marginTop separates it
// from the section above.
func navSection(marginTop bool, children func()) ui.Element {
	attrs := []s.Attr{s.NoShrink(true), s.Gap(2), s.Padding(0, 8)}
	if marginTop {
		attrs = append(attrs, s.Margin(16, 0, 0, 0))
	}
	return ui.Column().Style(attrs...).Children(children)
}

func navRow(theme uikit.Theme, icon *ui.SVG, iconColor s.Color, label string, count string, active bool, accessory func(), onClick func()) ui.Element {
	row := ui.Button("").Label(label).Focusable().OnClick(onClick)
	if active {
		row.Current(ui.CurrentPage)
	}
	return row.Style(s.Width(s.Percent(100)), s.Height(28), s.Align(s.Center), s.Justify(s.Start), s.Gap(8), s.Padding(0, 8),
		s.Radius(6), s.Cursor(s.CursorPointer), s.BorderWidth(0), s.FontSize(13), s.TextColor(theme.Text), s.NoShrink(true),
		selectableAttr(theme, func() bool { return active })).Children(func() {
		uikit.SvgIcon(icon, 15).Style(s.TextColor(iconColor), s.NoShrink(true))
		txt(label, 13, theme.Text, s.Grow(1), s.MinWidth(0.01), s.Ellipsis("…"), s.TextAlign(s.Start))
		if accessory != nil {
			accessory()
		} else if count != "" {
			stat(theme, count, s.NoShrink(true), s.Margin(0, 0, 0, 8))
		}
	})
}

func installedStreamingSource(source model.StreamingSource) bool {
	return source.Enabled && source.InstalledVersion != nil && *source.InstalledVersion != ""
}

func isLibraryBuiltInSource(source model.StreamingSource) bool {
	return source.BuiltIn && source.SourceID == "itunes" && installedStreamingSource(source)
}

func onlineStreamingSource(source model.StreamingSource) bool {
	return installedStreamingSource(source) && !isLibraryBuiltInSource(source)
}

func sourceNavRow(store *appstate.Store, theme uikit.Theme, source model.StreamingSource, iconColor s.Color) {
	session, hasSession := store.StreamingSessions.Get()[source.SourceID]
	signedIn := hasSession && session.SignedIn && !session.Expired
	unavailable := !signedIn && (!source.Loaded || source.State != model.SourceReady)
	active := store.ActiveView.Get() == appstate.ViewStreaming && store.ActiveStreamingSourceID.Get() == source.SourceID
	accessory, status := func() {}, ""
	if signedIn {
		status = tr(store, "catalog.streaming.signedIn")
		accessory = func() { dot(6.5, theme.Success, s.Margin(0, 0, 0, 6.5)) }
	} else if unavailable {
		status = tr(store, "settings.streaming.states.unavailable")
		accessory = func() {
			uikit.Icon(uikit.IconWarning, 13).Style(s.TextColor(theme.Warning), s.NoShrink(true), s.Margin(0, 0, 0, 6.5))
		}
	}
	navRow(theme, music2SVG, iconColor, source.Name, "", active, accessory, func() {
		activateContentView(store, appstate.ViewStreaming, source.SourceID, "")
	}).Description(status)
}

func activateContentView(store *appstate.Store, view appstate.ViewID, streamingSourceID, playlistID string) {
	store.ActiveView.Set(view)
	store.ActiveStreamingSourceID.Set(streamingSourceID)
	store.ActivePlaylistID.Set(playlistID)
	store.SettingsOpen.Set(false)
}

func streamingSourceRows(store *appstate.Store, theme uikit.Theme) {
	ui.Dynamic(func() {
		if store.ActivePlaylistID.Get() != "" {
			return
		}
		sources := store.StreamingSources.Get()
		if !youtubeEnabled(store) && !slices.ContainsFunc(sources, onlineStreamingSource) {
			return
		}
		navSection(true, func() {
			sectionLabel(theme, tr(store, "sidebar.onlineSources"))
			for _, source := range sources {
				if !onlineStreamingSource(source) {
					continue
				}
				sourceNavRow(store, theme, source, theme.Text)
			}
			if youtubeEnabled(store) {
				navRow(theme, linkSVG, theme.Accent, tr(store, "sidebar.youtubeLink"), primaryShortcutDisplay("L"), false, nil, func() { openYouTubeLinkDialog(store) })
			}
		})
	})
}

func loadPlaylistTracks(store *appstate.Store, playlistID string, target *ui.Signal[map[string][]string]) {
	if playlistID == "" || store.Services == nil || store.Services.Library == nil {
		return
	}
	store.RunValue("Load playlist", func(ctx context.Context) (any, error) {
		return store.Services.Library.PlaylistSongs(ctx, playlistID)
	}, func(value any) {
		tracks, _ := value.([]model.PlaylistTrack)
		ids := make([]string, 0, len(tracks))
		for _, track := range tracks {
			ids = append(ids, track.SongHash)
		}
		all := map[string][]string{}
		for id, list := range target.Peek() {
			all[id] = list
		}
		all[playlistID] = ids
		target.Set(all)
	})
}

func loadAllPlaylistTracks(store *appstate.Store, target *ui.Signal[map[string][]string]) {
	for _, playlist := range store.Playlists.Peek() {
		loadPlaylistTracks(store, playlist.ID, target)
	}
}

func playlistRows(store *appstate.Store, theme uikit.Theme, tracks *ui.Signal[map[string][]string]) {
	navSection(true, func() {
		ui.Row().Style(s.Align(s.Center), s.Height(24), s.Padding(0, 4, 4, 8), s.NoShrink(true)).Children(func() {
			txt(tr(store, "playlist.section"), 11, theme.TextDim, s.FontWeight(s.Medium), s.Grow(1)).Role(ui.RoleHeading).Level(2)
			create := tr(store, "playlist.create")
			ui.Button("").Label(create).Tooltip(create).OnClick(func() { createPlaylistDialog(store, nil) }).Style(
				s.Width(24), s.Height(24), s.Padding(0), s.Radius(6), s.Justify(s.Center), s.Align(s.Center), s.BorderWidth(0), s.Background(s.Transparent),
				s.TextColor(theme.TextDim), s.Cursor(s.CursorPointer), s.Hover(s.TextColor(theme.Text), s.Background(rowOverlay()))).Children(func() {
				uikit.Icon(uikit.IconPlus, 14)
			})
		})
		ui.Dynamic(func() {
			playlists := store.Playlists.Get()
			if len(playlists) == 0 {
				txt(tr(store, "catalog.streaming.playlistsEmpty"), 12, theme.TextDimmer, s.Height(28), s.Padding(6, 8))
				return
			}
			for _, playlist := range playlists {
				playlist := playlist
				row := navRow(theme, listMusicSVG, theme.TextDim, playlist.Name, fmt.Sprint(playlist.SongCount), store.ActivePlaylistID.Get() == playlist.ID, nil, func() {
					activateContentView(store, appstate.ViewLibrary, "", playlist.ID)
					loadPlaylistTracks(store, playlist.ID, tracks)
				})
				attachContextMenu(row, func(m *ui.Menu) {
					m.Item(tr(store, "playlist.rename")).OnClick(func() { renamePlaylistDialog(store, playlist) })
					m.Item(tr(store, "playlist.delete")).Danger().OnClick(func() { confirmDeletePlaylist(store, playlist) })
				})
			}
		})
	})
}

var songLanguageIDs = []string{
	"mandarin", "cantonese", "japanese", "korean", "cyrillic", "thai", "devanagari", "gujarati", "gurmukhi", "telugu", "kannada", "odia", "tamil",
}

func searchCapableSource(source model.StreamingSource) bool {
	if source.InstalledVersion == nil || !source.Enabled || !source.Loaded || source.Manifest == nil {
		return false
	}
	switch source.State {
	case model.SourceNotInstalled, model.SourceDisabled, model.SourceUpdateRequired, model.SourceUnavailable, model.SourceCancelling:
		return false
	}
	return slices.Contains(source.Manifest.Capabilities, "search")
}

func hasSearchCapableSource(sources []model.StreamingSource) bool {
	return slices.ContainsFunc(sources, searchCapableSource)
}

func searchBox(store *appstate.Store, theme uikit.Theme) ui.Element {
	return ui.Column().Role(ui.RoleSearch).Style(s.Padding(12, 8), s.NoShrink(true), s.Gap(4)).Children(func() {
		field := uikit.ProtectTextInput(ui.SearchField(store.SearchQuery).Placeholder(tr(store, "common.search")))
		field.Label(tr(store, "common.search"))
		field.Style(s.Width(s.Percent(100)), s.Height(30), s.FontSize(13), s.Radius(8), s.BorderWidth(0), s.Background(controlBG()), uikit.Tactilely(uikit.Well))
		field.OnSubmit(func() {
			if strings.TrimSpace(store.SearchQuery.Peek()) != "" && hasSearchCapableSource(store.StreamingSources.Peek()) {
				activateContentView(store, appstate.ViewGlobalSearch, "", "")
			}
		})
		seenFocusRequest := searchFocusRequest.Peek()
		ui.Watch(searchFocusRequest.Get, func(request, _ int) {
			if request != seenFocusRequest {
				seenFocusRequest = request
				field.Focus()
			}
		})
		ui.Show(func() bool {
			return strings.TrimSpace(store.SearchQuery.Get()) != "" && hasSearchCapableSource(store.StreamingSources.Get())
		}, func() {
			label := func() string {
				return tr(store, "globalSearch.searchSources", map[string]any{"query": strings.TrimSpace(store.SearchQuery.Get())})
			}
			ui.Button("").Label(label).OnClick(func() {
				activateContentView(store, appstate.ViewGlobalSearch, "", "")
			}).Style(s.Width(s.Percent(100)), s.MinHeight(22.75), s.Align(s.Center), s.Justify(s.Start), s.Gap(6.5), s.Padding(3.25, 6.5),
				s.Radius(theme.Radius.SidebarItem), s.BorderWidth(1), s.BorderColor(s.Transparent), s.Background(s.Transparent),
				s.TextColor(theme.Text), s.FontSize(12), s.Cursor(s.CursorPointer), s.Hover(s.Background(rowOverlay()), s.TextColor(theme.Text))).Children(func() {
				uikit.SvgIcon(globeSVG, 13).Style(s.TextColor(theme.Accent), s.NoShrink(true))
				txt(label, 12, theme.Text, s.Ellipsis("…"), s.TextAlign(s.Start))
			})
		})
	})
}

func playlistHeader(store *appstate.Store, theme uikit.Theme) {
	ui.Show(func() bool { return store.ActivePlaylistID.Get() != "" }, func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6.5), s.Padding(6.5, 13), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.Border.Alpha(0.86)), s.NoShrink(true)).Children(func() {
			ui.Button("").Label(tr(store, "a11y.backToLibrary")).OnClick(func() { store.ActivePlaylistID.Set("") }).Style(
				s.Width(24), s.Height(24), s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(theme.TextDim), s.Cursor(s.CursorPointer),
				s.Hover(s.TextColor(theme.ControlPrimary), s.Background(s.Transparent))).Children(func() { uikit.SvgIcon(arrowLeftSVG, 14) })
			txt(func() string {
				playlistID := store.ActivePlaylistID.Get()
				for _, playlist := range store.Playlists.Get() {
					if playlist.ID == playlistID {
						return playlist.Name
					}
				}
				return tr(store, "playlist.section")
			}, 13, theme.ControlPrimary, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0.01), s.Ellipsis("…")).Role(ui.RoleHeading).Level(2)
		})
	})
}

func librarySection(store *appstate.Store, theme uikit.Theme, libraryFilter *ui.Signal[string], libraryIndex *LibraryIndex) {
	ui.Dynamic(func() {
		if store.ActivePlaylistID.Get() != "" {
			return
		}
		navSection(false, func() {
			sectionLabel(theme, tr(store, "sidebar.library"))
			librarySyncStatus(store, theme)
			libraryActive := store.ActiveView.Get() == appstate.ViewLibrary && store.ActiveStreamingSourceID.Get() == "" && store.ActivePlaylistID.Get() == ""
			navRow(theme, folderSVG, theme.Accent, tr(store, "sidebar.allTracks"), fmt.Sprint(len(store.Songs.Get())), libraryActive && libraryFilter.Get() == "all", nil, func() {
				libraryFilter.Set("all")
				activateContentView(store, appstate.ViewLibrary, "", "")
			})
			libraryIndex.UpdateSongs(store.Songs.Get())
			libraryIndex.UpdateSeparations(store.SeparationProgress.Get())
			separated := libraryIndex.SeparatedCount()
			navRow(theme, checkCircleSVG, theme.Accent, tr(store, "sidebar.separated"), fmt.Sprint(separated), libraryActive && libraryFilter.Get() == "separated", nil, func() {
				libraryFilter.Set("separated")
				activateContentView(store, appstate.ViewLibrary, "", "")
			})
			for _, source := range store.StreamingSources.Get() {
				if isLibraryBuiltInSource(source) {
					sourceNavRow(store, theme, source, theme.Accent)
				}
			}
		})
	})
}

// sortSelector is a quiet menu button: the current order and a small
// chevron, a soft fill only on hover, the choices in a drawn menu.
func sortSelector(store *appstate.Store, theme uikit.Theme) ui.Element {
	modes := []config.LibrarySortMode{config.LibrarySortRecentlyImported, config.LibrarySortTitleAsc, config.LibrarySortArtistAsc}
	current := func() string { return sortModeOption(store, store.SortMode.Get()) }
	button := ui.Button("").Label(tr(store, "sidebar.sortMode.label")).Value(current).Role(ui.RolePopUpButton).Style(
		s.Align(s.Center), s.Gap(4), s.Height(24), s.Padding(0, 6, 0, 8), s.Radius(6), s.BorderWidth(0), s.Background(s.Transparent),
		s.TextColor(theme.TextDim), s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.Background(rowOverlay()), s.TextColor(theme.Text)))
	button.Children(func() {
		ui.Text(current).Style(s.FontSize(12), s.FontWeight(s.Medium))
		uikit.Icon(uikit.IconChevronDown, 12).Style(s.NoShrink(true))
	})
	return button.PopoverMenuButton(func(m *ui.Menu) {
		current := store.SortMode.Peek()
		for _, mode := range modes {
			m.Item(sortModeOption(store, mode)).Radio(sortModeOption(store, current) == sortModeOption(store, mode)).OnClick(func() { setSortMode(store, mode) })
		}
	})
}

func localMusicSection(store *appstate.Store, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string], libraryIndex *LibraryIndex) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0.01), s.Overflow(s.Clip), s.Padding(0, 8), s.Margin(16, 0, 0, 0)).Children(func() {
		ui.Show(func() bool { return store.ActivePlaylistID.Get() == "" }, func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Padding(0, 2, 4, 8), s.NoShrink(true)).Children(func() {
				txt(tr(store, "sidebar.localMusic"), 11, theme.TextDim, s.FontWeight(s.Medium), s.Grow(1)).Role(ui.RoleHeading).Level(2)
				sortSelector(store, theme)
			})
		})
		songList(store, theme, playlistTracks, libraryFilter, libraryIndex)
	})
}

// nextSidebarWidth is the width a double click on the sidebar's edge gives
// it: the next of the narrowest, the middle and the widest.
func nextSidebarWidth(width float32) float32 {
	for _, next := range []float32{appstate.SidebarMinWidth, (appstate.SidebarMinWidth + appstate.SidebarMaxWidth) / 2, appstate.SidebarMaxWidth} {
		if next > width {
			return next
		}
	}
	return appstate.SidebarMinWidth
}

// Sidebar renders the resizable library navigation column.
func Sidebar(store *appstate.Store) ui.Element {
	theme := uikit.AdaptiveTheme()
	libraryIndex := NewLibraryIndex()
	playlistTracks := ui.NewSignalFunc(map[string][]string{}, nil)
	libraryFilter := ui.NewSignal("all")
	root := ui.Row().Role(ui.RoleNavigation).Label(tr(store, "a11y.sidebar"))
	root.Hidden(func() bool { return !store.SidebarOpen.Get() })
	root.Style(s.NoShrink(true), s.Height(s.Percent(100)), s.Background(theme.Sidebar), s.Position(s.Relative), s.BorderWidth(0, 1, 0, 0), s.BorderColor(theme.Border), s.Dynamic(func() s.Attr { return s.Width(float32(store.SidebarWidth.Get())) }))

	root.Children(func() {
		DialogHost(store)
		ui.Watch(func() string {
			ids := make([]string, 0, len(store.Playlists.Get()))
			for _, playlist := range store.Playlists.Get() {
				ids = append(ids, playlist.ID)
			}
			return strings.Join(ids, "|")
		}, func(string, string) { loadAllPlaylistTracks(store, playlistTracks) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0.01), s.Height(s.Percent(100))).Children(func() {
			searchBox(store, theme)
			playlistHeader(store, theme)
			librarySection(store, theme, libraryFilter, libraryIndex)
			streamingSourceRows(store, theme)
			playlistRows(store, theme, playlistTracks)
			localMusicSection(store, theme, playlistTracks, libraryFilter, libraryIndex)
			separationTaskBar(store, theme)
		})

		sidebarWidth := func() float64 { return float64(store.SidebarWidth.Get()) }
		rail := ui.Box().Role(ui.RoleSplitter).Label(tr(store, "sidebar.resize")).Focusable().FocusRingOffset(-2).
			Orientation(ui.Vertical).Range(float64(appstate.SidebarMinWidth), float64(appstate.SidebarMaxWidth), sidebarWidth).Step(16).
			Value(func() string { return tr(store, "sidebar.widthValue", map[string]any{"width": int(sidebarWidth())}) }).Style(
			s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(4.875), s.Background(s.Transparent), s.Cursor(s.CursorResizeEW), s.Hover(s.Background(theme.GhostHover)))
		dragging := false
		startX, startWidth := float32(0), float32(0)
		rail.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods != 0 {
				return false
			}
			width := store.SidebarWidth.Peek()
			switch k.Key {
			case ui.KeyLeft:
				width -= 16
			case ui.KeyRight:
				width += 16
			case ui.KeyHome:
				width = appstate.SidebarMinWidth
			case ui.KeyEnd:
				width = appstate.SidebarMaxWidth
			default:
				return false
			}
			store.SetSidebarWidth(width)
			return true
		})
		rail.OnPointer(func(e ui.PointerEvent) {
			switch e.Kind {
			case ui.PointerPress:
				if e.Button != 0 {
					return
				}
				if e.Clicks == 2 {
					// The way to resize without dragging (WCAG 2.5.7).
					store.SetSidebarWidth(nextSidebarWidth(store.SidebarWidth.Peek()))
					return
				}
				dragging = true
				startX = e.Window.X
				startWidth = store.SidebarWidth.Peek()
			case ui.PointerMove:
				if dragging {
					store.SetSidebarWidth(startWidth + e.Window.X - startX)
				}
			case ui.PointerRelease, ui.PointerCancel:
				dragging = false
			}
		})
	})
	return root
}
