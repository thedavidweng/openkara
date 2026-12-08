package shell

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

var coverCache sync.Map // hash -> *ui.Bitmap

func coverBitmap(song model.Song) *ui.Bitmap {
	if cached, ok := coverCache.Load(song.Hash); ok {
		return cached.(*ui.Bitmap)
	}
	var data []byte
	if len(song.CoverArt) > 0 {
		data = song.CoverArt
	} else if song.ArtworkThumbPath != nil && *song.ArtworkThumbPath != "" {
		data, _ = os.ReadFile(*song.ArtworkThumbPath)
	}
	if len(data) == 0 {
		return nil
	}
	bitmap, err := ui.DecodeBitmapScaled(data, 96)
	if err != nil {
		return nil
	}
	coverCache.Store(song.Hash, bitmap)
	return bitmap
}

func navRow(theme uikit.Theme, icon uikit.IconName, label string, count string, active bool, onClick func()) ui.Element {
	row := ui.Row().Label(label).Focusable().Style(
		style.Width(style.Percent(100)), style.MinHeight(30), style.Align(style.Center), style.Gap(8),
		style.Padding(5, 8), style.Radius(8), style.Cursor(style.CursorPointer),
		style.Dynamic(func() style.Attr {
			if active {
				return style.Of(style.Background(theme.AccentSoft), style.TextColor(theme.Text))
			}
			return style.Of(style.TextColor(theme.Text), style.Hover(style.Background(theme.SurfaceRaised)))
		}),
	).OnClick(onClick)
	row.Children(func() {
		uikit.Icon(icon, 14).Style(style.TextColor(theme.Accent), style.NoShrink(true))
		ui.Text(label).Style(style.FontSize(13), style.Grow(1), style.MinWidth(0.01), style.Ellipsis("…"))
		if count != "" {
			ui.Text(count).Style(style.FontSize(11), style.TextColor(theme.TextMuted), style.NoShrink(true))
		}
	})
	return row
}

func sectionLabel(theme uikit.Theme, label string) ui.Element {
	return ui.Text(label).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextMuted), style.Padding(0, 8, 4, 8))
}

func streamingSourceRows(store *uistate.AppStore, theme uikit.Theme) {
	ui.Dynamic(func() {
		sources := store.StreamingSources.Get()
		shown := false
		for _, source := range sources {
			if source.Enabled && source.InstalledVersion != nil && *source.InstalledVersion != "" {
				shown = true
				break
			}
		}
		if !shown && !youtubeEnabled(store) {
			return
		}
		sectionLabel(theme, "ONLINE SOURCES")
		for _, source := range sources {
			if !source.Enabled || source.InstalledVersion == nil || *source.InstalledVersion == "" {
				continue
			}
			source := source
			session, hasSession := store.StreamingSessions.Get()[source.SourceID]
			active := store.ActiveView.Get() == uistate.ViewStreaming && store.ActiveStreamingSourceID.Get() == source.SourceID
			label := source.Name
			if hasSession && session.SignedIn && !session.Expired {
				label += "  ●"
			} else if source.State != model.SourceReady {
				label += "  !"
			}
			navRow(theme, uikit.IconMusic, label, "", active, func() {
				store.ActiveView.Set(uistate.ViewStreaming)
				store.ActiveStreamingSourceID.Set(source.SourceID)
				store.ActivePlaylistID.Set("")
			})
		}
		if youtubeEnabled(store) {
			navRow(theme, uikit.IconYouTube, "YouTube link", "Ctrl+L", false, func() { openYouTubeLinkDialog(store) })
		}
	})
}

func loadPlaylistTracks(store *uistate.AppStore, playlistID string, target *ui.Signal[map[string][]string]) {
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

func playlistRows(store *uistate.AppStore, theme uikit.Theme, tracks *ui.Signal[map[string][]string]) {
	header := ui.Row().Style(style.Align(style.Center), style.Padding(0, 8, 3, 8))
	header.Children(func() {
		ui.Text("PLAYLISTS").Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextMuted), style.Grow(1))
		uikit.Button(theme, "+ Create", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: "Create playlist", OnClick: func() {
			createPlaylistDialog(store, nil)
		}})
	})
	ui.Dynamic(func() {
		playlists := store.Playlists.Get()
		if len(playlists) == 0 {
			ui.Text("No playlists yet").Style(style.FontSize(11), style.TextColor(theme.TextMuted), style.Padding(2, 8, 4, 8))
			return
		}
		for _, playlist := range playlists {
			playlist := playlist
			navRow(theme, uikit.IconQueue, playlist.Name, fmt.Sprint(playlist.SongCount), store.ActivePlaylistID.Get() == playlist.ID, func() {
				store.ActiveView.Set(uistate.ViewLibrary)
				store.ActiveStreamingSourceID.Set("")
				store.ActivePlaylistID.Set(playlist.ID)
				loadPlaylistTracks(store, playlist.ID, tracks)
			})
		}
	})
}

func songContextMenu(store *uistate.AppStore, song model.Song) func(*ui.Menu) {
	return func(m *ui.Menu) {
		ids := selectedSongIDs(store)
		if !slices.Contains(ids, song.Hash) {
			ids = []string{song.Hash}
		}
		m.Item("Play").OnClick(func() { store.PlaySong(song.Hash) })
		m.Item("Play Next").OnClick(func() { queueSongs(store, ids, true) })
		m.Item("Add to Queue").OnClick(func() { queueSongs(store, ids, false) })
		m.Submenu("Add to Playlist", func(sub *ui.Menu) {
			playlists := store.Playlists.Peek()
			if len(playlists) == 0 {
				sub.Item("No playlists").Disabled(true)
			}
			for _, playlist := range playlists {
				playlist := playlist
				sub.Item(playlist.Name).OnClick(func() {
					if store.Services == nil || store.Services.Library == nil {
						return
					}
					store.Run("Add to playlist", func(ctx context.Context) error {
						if err := store.Services.Library.AddSongsToPlaylist(ctx, playlist.ID, ids); err != nil {
							return err
						}
						store.RefreshLibrary()
						return nil
					})
				})
			}
			sub.Separator()
			sub.Item("New Playlist…").OnClick(func() { createPlaylistDialog(store, ids) })
		})
		m.Separator()
		m.Item("Separate Stems").Disabled(!song.IsSeparable()).OnClick(func() { separateSongs(store, ids) })
		m.Item("Edit Metadata…").OnClick(func() {
			store.SelectedSongIDs.Set([]string{song.Hash})
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSongEdit, SongEdit: &uistate.SongEditDialog{Song: song}})
		})
		m.Item("Song Properties…").OnClick(func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSongProperties, SongProperties: &uistate.SongPropertiesDialog{SongID: song.Hash}})
		})
		m.Item("Reveal in Finder").OnClick(func() {
			if store.Services == nil || store.Services.Library == nil {
				return
			}
			store.Run("Reveal song", func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, song.Hash) })
		})
		m.Separator()
		m.Item("Delete…").Danger().OnClick(func() { deleteSongs(store, ids) })
	}
}

func songBadges(store *uistate.AppStore, song model.Song) []struct {
	text    string
	variant uikit.BadgeVariant
} {
	var badges []struct {
		text    string
		variant uikit.BadgeVariant
	}
	if progress, ok := store.SeparationProgress.Get()[song.Hash]; ok && progress.Percent < 100 {
		badges = append(badges, struct {
			text    string
			variant uikit.BadgeVariant
		}{fmt.Sprintf("Separating %d%%", progress.Percent), uikit.BadgeWarning})
	} else if song.IsRemoteStems() {
		badges = append(badges, struct {
			text    string
			variant uikit.BadgeVariant
		}{"Stems", uikit.BadgeSuccess})
	}
	if status, ok := store.RemoteSyncStatus.Get()[song.Hash]; ok && status.State == model.UploadRunning {
		badges = append(badges, struct {
			text    string
			variant uikit.BadgeVariant
		}{fmt.Sprintf("Uploading %d%%", status.Percent), uikit.BadgeAccent})
	}
	if song.Instrumental {
		badges = append(badges, struct {
			text    string
			variant uikit.BadgeVariant
		}{"Instrumental", uikit.BadgeNeutral})
	}
	return badges
}

func songRow(store *uistate.AppStore, theme uikit.Theme, song model.Song, r ui.ListRow) {
	row := r.Element().Label(displayTitle(song)).Style(
		style.Width(style.Percent(100)), style.MinHeight(52), style.Align(style.Center), style.Gap(9),
		style.Padding(5, 8), style.Radius(8), style.Cursor(style.CursorPointer),
		style.Dynamic(func() style.Attr {
			playing := false
			if current := store.CurrentSong.Get(); current != nil {
				playing = current.Hash == song.Hash
			}
			if !playing {
				if playback := store.Playback.Get(); playback.SongID != nil {
					playing = *playback.SongID == song.Hash && playback.State != model.PlaybackIdle
				}
			}
			if playing {
				return style.Of(style.Background(theme.AccentSoft), style.BorderWidth(0, 0, 0, 2), style.BorderColor(theme.Accent))
			}
			return style.Of(style.Hover(style.Background(theme.SurfaceRaised)))
		}),
	)
	row.ContextMenu(songContextMenu(store, song))
	row.Children(func() {
		cover := ui.Box().Style(style.Width(40), style.Height(40), style.NoShrink(true), style.Radius(7), style.Background(theme.Secondary), style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip))
		cover.Children(func() {
			if bitmap := coverBitmap(song); bitmap != nil {
				ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(40), style.Height(40))
			} else {
				uikit.Icon(uikit.IconMusic, 17).Style(style.TextColor(theme.TextMuted))
			}
		})

		texts := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2))
		texts.Children(func() {
			ui.Text(displayTitle(song)).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Ellipsis("…"), style.NoShrink(true))
			ui.Text(displayArtist(song)).Style(style.FontSize(11), style.TextColor(theme.TextMuted), style.Ellipsis("…"), style.NoShrink(true))
			ui.Dynamic(func() {
				badges := songBadges(store, song)
				if len(badges) == 0 {
					return
				}
				badgeRow := ui.Row().Style(style.Gap(4), style.NoShrink(true))
				badgeRow.Children(func() {
					for _, badge := range badges {
						uikit.Badge(theme, badge.text, badge.variant)
					}
				})
			})
		})
		ui.Text(formatDuration(song.DurationMS)).Style(style.FontSize(11), style.TextColor(theme.TextMuted), style.NoShrink(true))
	})
}

func playlistTrackSet(tracks map[string][]string, playlistID string) map[string]bool {
	out := map[string]bool{}
	for _, id := range tracks[playlistID] {
		out[id] = true
	}
	return out
}

func songList(store *uistate.AppStore, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string]) ui.Element {
	visible := ui.NewMemoFunc(func() []model.Song {
		songs := store.Songs.Get()
		playlistID := store.ActivePlaylistID.Get()
		if playlistID != "" {
			set := playlistTrackSet(playlistTracks.Get(), playlistID)
			if len(set) > 0 {
				filtered := make([]model.Song, 0, len(songs))
				for _, song := range songs {
					if set[song.Hash] {
						filtered = append(filtered, song)
					}
				}
				songs = filtered
			} else {
				songs = nil
			}
		}
		return filteredSortedSongs(songs, store.SearchQuery.Get(), store.SortMode.Get())
	}, nil)

	selected := ui.NewSet(store.SelectedSongIDs.Peek()...)
	syncing := false
	ui.WatchFunc(func() []string { return store.SelectedSongIDs.Get() }, func(ids, _ []string) {
		if syncing {
			return
		}
		syncing = true
		selected.Replace(ids...)
		syncing = false
	}, slices.Equal)
	ui.WatchFunc(func() []string { return selected.Keys() }, func(ids, _ []string) {
		if syncing {
			return
		}
		syncing = true
		store.SelectedSongIDs.Set(ids)
		syncing = false
	}, slices.Equal)

	list := ui.List(visible, func(song model.Song) string { return song.Hash }, func(song model.Song, r ui.ListRow) {
		songRow(store, theme, song, r)
	})
	list.RowHeight(52).SelectMany(selected).OnActivate(func(song model.Song) { store.PlaySong(song.Hash) })
	list.Style(style.Grow(1), style.MinHeight(0.01), style.Width(style.Percent(100)), style.Padding(0, 2))

	wrap := ui.Row().Style(style.Grow(1), style.MinHeight(0.01), style.Width(style.Percent(100)), style.Position(style.Relative))
	wrap.Children(func() {
		list.Style(style.Grow(1))
		rail := ui.Column().Label("Alphabet rail").Style(style.Width(18), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Gap(1))
		rail.Children(func() {
			for _, letter := range strings.Split("ABCDEFGHIJKLMNOPQRSTUVWXYZ#", "") {
				letter := letter
				button := ui.Button(letter).Style(style.Width(16), style.Height(15), style.Padding(0), style.FontSize(9), style.Background(style.Transparent), style.TextColor(theme.TextMuted))
				button.OnClick(func() {
					idx := alphabetIndex(visible.Peek(), store.SortMode.Peek())
					if i, ok := idx[letter]; ok {
						list.ScrollTo(i, style.Start)
					}
				})
			}
		})

		ui.Show(func() bool { return len(store.Songs.Get()) == 0 }, func() {
			empty := uikit.EmptyState(theme, uikit.IconMusic, "No music yet", "Import karaoke files to build your library.")
			empty.Children(func() {
				uikit.Button(theme, "Import Files", uikit.ButtonOptions{Icon: uikit.IconPlus, AriaLabel: "Import files", OnClick: func() { promptImport(store) }})
			})
			empty.Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0), style.Background(theme.Surface))
		})
	})

	return wrap
}

func batchFooter(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	footer := ui.Box().Style(style.Width(style.Percent(100)), style.NoShrink(true), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.Padding(10, 12))
	footer.Children(func() {
		ui.Dynamic(func() {
			batch := store.BatchSeparation.Get()
			if batch.Total > 0 {
				if batch.Completed+batch.Skipped+batch.Failed < batch.Total {
					ui.Text(fmt.Sprintf("Separating %d of %d…", batch.Completed, batch.Total)).Style(style.FontSize(11), style.TextColor(theme.TextMuted), style.Width(style.Percent(100)), style.TextAlign(style.Center))
				} else {
					ui.Text(fmt.Sprintf("Separation complete: %d done, %d skipped, %d failed", batch.Completed, batch.Skipped, batch.Failed)).Style(style.FontSize(11), style.TextColor(theme.TextMuted), style.Width(style.Percent(100)), style.TextAlign(style.Center))
				}
				return
			}
			separable := 0
			for _, song := range store.Songs.Get() {
				if song.IsSeparable() {
					separable++
				}
			}
			uikit.Button(theme, fmt.Sprintf("Separate All (%d)", separable), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconSparkles,
				Disabled: separable == 0, AriaLabel: "Separate all songs",
				OnClick: func() { separateSongs(store, nil) },
			}).Style(style.Width(style.Percent(100)))
		})
	})
	return footer
}

// Sidebar renders the resizable library navigation column.
func Sidebar(store *uistate.AppStore) ui.Element {
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	playlistTracks := ui.NewSignalFunc(map[string][]string{}, nil)
	root := ui.Row().Label("Sidebar")
	root.Hidden(func() bool { return !store.SidebarOpen.Get() })
	root.Style(
		style.NoShrink(true), style.Height(style.Percent(100)), style.Background(theme.Surface),
		style.BorderWidth(0, 1, 0, 0), style.BorderColor(theme.Border), style.Position(style.Relative),
		style.Dynamic(func() style.Attr { return style.Width(float32(store.SidebarWidth.Get())) }),
	)

	root.Children(func() {
		content := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Height(style.Percent(100)), style.Padding(10, 0, 0, 0), style.Gap(8))
		content.Children(func() {
			searchWrap := ui.Box().Style(style.Padding(0, 10), style.NoShrink(true))
			searchWrap.Children(func() {
				field := uikit.TextField(theme, store.SearchQuery, "Search")
				field.Label("Search library")
				field.OnSubmit(func() {
					if strings.TrimSpace(store.SearchQuery.Peek()) != "" {
						store.ActiveView.Set(uistate.ViewStreaming)
					}
				})
				seenFocusRequest := searchFocusRequest.Peek()
				ui.Watch(func() int { return searchFocusRequest.Get() }, func(request, _ int) {
					if request != seenFocusRequest {
						seenFocusRequest = request
						field.Focus()
					}
				})
			})

			ui.Dynamic(func() {
				playlistID := store.ActivePlaylistID.Get()
				if playlistID == "" {
					return
				}
				name := "Playlist"
				for _, playlist := range store.Playlists.Get() {
					if playlist.ID == playlistID {
						name = playlist.Name
						break
					}
				}
				back := ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Padding(0, 10), style.NoShrink(true))
				back.Children(func() {
					uikit.Button(theme, "‹", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: "Back to library", OnClick: func() {
						store.ActivePlaylistID.Set("")
					}})
					ui.Text(name).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.Accent), style.Grow(1), style.Ellipsis("…"))
				})
			})

			ui.Dynamic(func() {
				if store.ActivePlaylistID.Get() != "" {
					return
				}
				ui.Column().Style(style.NoShrink(true), style.Gap(2), style.Padding(0, 4)).Children(func() {
					sectionLabel(theme, "LIBRARY")
					navRow(theme, uikit.IconFolder, "All Tracks", fmt.Sprint(len(store.Songs.Get())), store.ActiveView.Get() == uistate.ViewLibrary && store.ActiveStreamingSourceID.Get() == "", func() {
						store.ActiveView.Set(uistate.ViewLibrary)
						store.ActiveStreamingSourceID.Set("")
						store.ActivePlaylistID.Set("")
					})
				})
			})

			ui.Box().Style(style.NoShrink(true), style.Padding(0, 4)).Children(func() { streamingSourceRows(store, theme) })
			ui.Box().Style(style.NoShrink(true), style.Padding(0, 4)).Children(func() { playlistRows(store, theme, playlistTracks) })

			libraryHeader := ui.Row().Style(style.Align(style.Center), style.Padding(0, 10, 0, 10), style.NoShrink(true))
			libraryHeader.Children(func() {
				ui.Text("LOCAL MUSIC").Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextMuted), style.Grow(1))
				sortSignal := ui.NewSignal(sortModeOption(store.SortMode.Peek()))
				updating := false
				ui.Watch(func() string { return sortSignal.Get() }, func(option, _ string) {
					if !updating {
						updating = true
						setSortMode(store, option)
						updating = false
					}
				})
				ui.Watch(func() string { return sortModeOption(store.SortMode.Get()) }, func(option, _ string) {
					if !updating && sortSignal.Peek() != option {
						updating = true
						sortSignal.Set(option)
						updating = false
					}
				})
				uikit.Select(theme, sortSignal, []string{"recent", "title", "artist", "duration"}).Style(style.Width(92), style.FontSize(11))
			})

			songList(store, theme, playlistTracks)
			batchFooter(store, theme)
		})

		rail := ui.Box().Label("Resize sidebar").Style(style.Position(style.Absolute), style.Right(-3), style.Top(0), style.Bottom(0), style.Width(6), style.Cursor(style.CursorResizeEW))
		dragging := false
		startX := float32(0)
		startWidth := float32(0)
		rail.OnPointer(func(e ui.PointerEvent) {
			switch e.Kind {
			case ui.PointerPress:
				if e.Button != 0 {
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
