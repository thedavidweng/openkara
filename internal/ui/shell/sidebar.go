package shell

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func lightTheme(theme uikit.Theme) bool { return theme.Name == "openkara-light" }

func tint(theme uikit.Theme, light, dark s.Color) s.Color {
	if lightTheme(theme) {
		return light
	}
	return dark
}

func controlBorder(theme uikit.Theme) s.Color {
	return tint(theme, s.RGBA(29, 29, 31, 0.12), s.RGBA(255, 255, 255, 0.08))
}
func controlBG(theme uikit.Theme) s.Color {
	return tint(theme, s.RGBA(29, 29, 31, 0.035), s.RGBA(255, 255, 255, 0.045))
}
func rowOverlay(theme uikit.Theme) s.Color {
	return tint(theme, s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.045))
}

// controlSurface is the shared bordered control background of sidebar inputs and buttons.
func controlSurface(theme uikit.Theme) s.Attr {
	return s.Of(s.BorderWidth(1), s.BorderColor(controlBorder(theme)), s.Background(controlBG(theme)))
}

func sectionLabel(theme uikit.Theme, label string) ui.Element {
	return txt(label, 11, theme.TextDim, s.FontWeight(s.Medium), s.LetterSpacing(0.2), s.Padding(0, 6.5, 3.25, 6.5))
}

// navSection renders one padded navigation column; marginTop separates it
// from the section above.
func navSection(marginTop bool, children func()) ui.Element {
	attrs := []s.Attr{s.NoShrink(true), s.Gap(1.625), s.Padding(0, 6.5)}
	if marginTop {
		attrs = append(attrs, s.Margin(13, 0, 0, 0))
	}
	return ui.Column().Style(attrs...).Children(children)
}

func navRow(theme uikit.Theme, icon *ui.SVG, iconColor s.Color, label string, count string, active bool, accessory func(), onClick func()) ui.Element {
	return ui.Button("").Label(label).Focusable().OnClick(onClick).Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Justify(s.Start), s.Gap(6.5), s.Padding(4.875, 6.5),
		s.Radius(theme.Radius.SidebarItem), s.Cursor(s.CursorPointer), s.BorderWidth(0), s.FontSize(13), s.TextColor(theme.Text), s.NoShrink(true),
		selectableAttr(theme, func() bool { return active })).Children(func() {
		uikit.SvgIcon(icon, 14).Style(s.TextColor(iconColor), s.NoShrink(true))
		txt(label, 13, theme.Text, s.Grow(1), s.MinWidth(0.01), s.Ellipsis("…"), s.TextAlign(s.Start))
		if accessory != nil {
			accessory()
		} else if count != "" {
			stat(theme, count, s.NoShrink(true), s.Margin(0, 0, 0, 6.5))
		}
	})
}

func installedStreamingSource(source model.StreamingSource) bool {
	return source.Enabled && source.InstalledVersion != nil && *source.InstalledVersion != ""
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
		if !youtubeEnabled(store) && !slices.ContainsFunc(sources, installedStreamingSource) {
			return
		}
		navSection(true, func() {
			sectionLabel(theme, tr(store, "sidebar.onlineSources"))
			for _, source := range sources {
				if !installedStreamingSource(source) {
					continue
				}
				source := source
				session, hasSession := store.StreamingSessions.Get()[source.SourceID]
				signedIn := hasSession && session.SignedIn && !session.Expired
				unavailable := !signedIn && (!source.Loaded || source.State != model.SourceReady)
				active := store.ActiveView.Get() == appstate.ViewStreaming && store.ActiveStreamingSourceID.Get() == source.SourceID
				accessory := func() {}
				if signedIn {
					accessory = func() { dot(6.5, theme.Success, s.Margin(0, 0, 0, 6.5)) }
				} else if unavailable {
					accessory = func() {
						uikit.Icon(uikit.IconWarning, 13).Style(s.TextColor(theme.Warning), s.NoShrink(true), s.Margin(0, 0, 0, 6.5))
					}
				}
				navRow(theme, music2SVG, theme.Text, source.Name, "", active, accessory, func() {
					activateContentView(store, appstate.ViewStreaming, source.SourceID, "")
				})
			}
			if youtubeEnabled(store) {
				navRow(theme, linkSVG, theme.Accent, "YouTube link", primaryShortcutDisplay("L"), false, nil, func() { openYouTubeLinkDialog(store) })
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
		ui.Row().Style(s.Align(s.Center), s.Padding(0, 6.5, 3.25, 6.5), s.NoShrink(true)).Children(func() {
			txt(tr(store, "playlist.section"), 11, theme.TextDim, s.FontWeight(s.Medium), s.LetterSpacing(0.2), s.Grow(1))
			createLabel := func() string {
				store.Locale.Get()
				return "+ " + tr(store, "playlist.create")
			}
			ui.Button(createLabel).Label(createLabel).Tooltip(tr(store, "playlist.create")).OnClick(func() { createPlaylistDialog(store, nil) }).Style(
				s.MinWidth(24), s.Height(24), s.MinHeight(24), s.Padding(0, 2), s.Radius(6), s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(11), s.TextColor(theme.Accent), s.Cursor(s.CursorPointer),
				s.Hover(s.TextColor(theme.Text), s.Background(theme.GhostHover)), s.Pressed(s.TextColor(theme.Text), s.Background(theme.GhostHover)))
		})
		ui.Dynamic(func() {
			playlists := store.Playlists.Get()
			if len(playlists) == 0 {
				txt(tr(store, "catalog.streaming.playlistsEmpty"), 11, theme.TextDim, s.Padding(3.25, 6.5))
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

func songSupportsInstrumentalFlag(song model.Song) bool { return !song.IsMediaG() }
func separable(song model.Song) bool                    { return song.IsSeparable() }

// triState maps a matched/total pair to a checkbox state.
func triState(matched, total int) string {
	switch {
	case total == 0 || matched == 0:
		return "unchecked"
	case matched == total:
		return "checked"
	default:
		return "mixed"
	}
}

func instrumentalState(songs []model.Song) string {
	supported, instrumental := 0, 0
	for _, song := range songs {
		if !songSupportsInstrumentalFlag(song) {
			continue
		}
		supported++
		if song.Instrumental {
			instrumental++
		}
	}
	return triState(instrumental, supported)
}

func sharedSongLanguage(songs []model.Song) *string {
	if len(songs) == 0 {
		return nil
	}
	first := songs[0].Language
	for _, song := range songs[1:] {
		equal := song.Language == first || song.Language != nil && first != nil && *song.Language == *first
		if !equal {
			return nil
		}
	}
	return first
}

func playlistMembership(ids []string, tracks map[string][]string, playlistID string) string {
	matched := 0
	for _, id := range ids {
		if slices.Contains(tracks[playlistID], id) {
			matched++
		}
	}
	return triState(matched, len(ids))
}

func runLibrarySongOperation(store *appstate.Store, action string, ids []string, op func(context.Context, string) error) {
	if len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run(action, func(ctx context.Context) error {
		for _, id := range ids {
			if err := op(ctx, id); err != nil {
				return err
			}
		}
		store.RefreshLibrary()
		return nil
	})
}

func setSongsInstrumental(store *appstate.Store, ids []string, value bool) {
	runLibrarySongOperation(store, "Set instrumental", ids, func(ctx context.Context, id string) error {
		return store.Services.Library.SetSongInstrumental(ctx, id, value)
	})
}

func setSongsLanguage(store *appstate.Store, ids []string, language *string) {
	runLibrarySongOperation(store, "Set lyrics language", ids, func(ctx context.Context, id string) error {
		return store.Services.Library.SetSongLanguage(ctx, id, language)
	})
}

func extractEmbeddedCoverArt(store *appstate.Store, ids []string) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	runLibrarySongOperation(store, "Extract embedded cover art", ids, func(ctx context.Context, id string) error {
		_, err := store.Services.Library.ExtractEmbeddedCoverArt(ctx, id)
		return err
	})
}

func extractEmbeddedLyrics(store *appstate.Store, song model.Song) {
	if store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.Run("Extract embedded lyrics", func(ctx context.Context) error {
		// shortcut: without a force-extraction API, clear the cache and use the
		// cold load path that imports embedded lyrics; upgrade when the contract exposes one.
		if err := store.Services.Lyrics.Delete(ctx, song.Hash); err != nil {
			return err
		}
		_, err := store.Services.Lyrics.Lyrics(ctx, song.Hash, nil)
		return err
	})
}

func fetchLyricsOnline(store *appstate.Store, song model.Song) {
	if store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.RunValue("Fetch lyrics online", func(ctx context.Context) (any, error) {
		return store.Services.Lyrics.FetchOnline(ctx, song.Hash)
	}, func(value any) {
		result, ok := value.(model.LyricsFetchResult)
		if !ok {
			return
		}
		if id := store.Playback.Peek().SongID; id != nil && *id == song.Hash {
			doc := result.Document
			store.Lyrics.Set(&doc)
			store.LyricsOffsetMs.Set(doc.OffsetMS)
		}
	})
}

func changePlaylistSongs(store *appstate.Store, playlistID string, ids []string, remove bool, playlistTracks *ui.Signal[map[string][]string]) {
	if playlistID == "" || len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	action := "Add to playlist"
	if remove {
		action = "Remove from playlist"
	}
	store.Run(action, func(ctx context.Context) error {
		if remove {
			for _, id := range ids {
				if err := store.Services.Library.RemoveSongFromPlaylist(ctx, playlistID, id); err != nil {
					return err
				}
			}
		} else if err := store.Services.Library.AddSongsToPlaylist(ctx, playlistID, ids); err != nil {
			return err
		}
		key := "playlist.addedToast"
		if remove {
			key = "playlist.removedFromPlaylistToast"
		}
		store.Notify(appstate.ToastSuccess, tr(store, key, map[string]any{"count": len(ids)}), "")
		store.RefreshLibrary()
		loadAllPlaylistTracks(store, playlistTracks)
		return nil
	})
}

func revealStems(store *appstate.Store, song model.Song) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Reveal stems", func(ctx context.Context) error {
		path, err := store.Services.Library.StemDirectory(ctx, song.Hash)
		if err != nil {
			return err
		}
		return revealFolderPath(path)
	})
}

func addToPlaylistMenu(store *appstate.Store, m *ui.Menu, ids []string, playlistTracks *ui.Signal[map[string][]string]) {
	m.Submenu(tr(store, "playlist.addTo"), func(sub *ui.Menu) {
		for _, playlist := range store.Playlists.Peek() {
			playlist := playlist
			membership := playlistMembership(ids, playlistTracks.Peek(), playlist.ID)
			sub.Item(playlist.Name).Checked(membership == "checked").OnClick(func() {
				changePlaylistSongs(store, playlist.ID, ids, membership == "checked", playlistTracks)
			})
		}
		sub.Item(tr(store, "playlist.newPlaylist")).OnClick(func() { createPlaylistDialog(store, ids) })
	})
}

func lyricsLanguageMenu(store *appstate.Store, m *ui.Menu, ids []string, songs []model.Song) {
	m.Submenu(tr(store, "library.language"), func(sub *ui.Menu) {
		shared := sharedSongLanguage(songs)
		sub.Item(tr(store, "library.languageAuto")).Checked(shared == nil).OnClick(func() { setSongsLanguage(store, ids, nil) })
		for _, language := range songLanguageIDs {
			language := language
			sub.Item(tr(store, "library.language_"+language)).Checked(shared != nil && *shared == language).OnClick(func() {
				setSongsLanguage(store, ids, &language)
			})
		}
	})
}

func songContextMenu(store *appstate.Store, song model.Song, playlistTracks *ui.Signal[map[string][]string]) func(*ui.Menu) {
	return func(m *ui.Menu) {
		ids := append([]string(nil), store.SelectedSongIDs.Peek()...)
		if !slices.Contains(ids, song.Hash) {
			ids = []string{song.Hash}
		}
		ids = songIDsInLibraryOrder(store, ids)
		songs := orderedPlaylistSongs(store.Songs.Peek(), ids, song)
		multi := len(ids) > 1 && slices.Contains(store.SelectedSongIDs.Peek(), song.Hash)
		activePlaylistID := store.ActivePlaylistID.Peek()
		item := func(key string, onClick func()) *ui.MenuItem { return m.Item(tr(store, key)).OnClick(onClick) }
		counted := func(key string, onClick func()) *ui.MenuItem {
			return m.Item(tr(store, key, map[string]any{"count": len(ids)})).OnClick(onClick)
		}
		removeFromPlaylist := func() {
			if activePlaylistID != "" {
				item("playlist.removeFromPlaylist", func() { changePlaylistSongs(store, activePlaylistID, ids, true, playlistTracks) })
			}
		}

		if multi {
			counted("library.queueAllSelected", func() { queueSongs(store, ids, false) })
			addToPlaylistMenu(store, m, ids, playlistTracks)
			instrumentalIDs := make([]string, 0, len(songs))
			for _, candidate := range songs {
				if songSupportsInstrumentalFlag(candidate) {
					instrumentalIDs = append(instrumentalIDs, candidate.Hash)
				}
			}
			if len(instrumentalIDs) != 0 {
				state := instrumentalState(songs)
				counted("library.markInstrumentalSelected", func() { setSongsInstrumental(store, instrumentalIDs, state != "checked") }).Checked(state == "checked")
			}
			if slices.ContainsFunc(songs, separable) {
				counted("library.separateAllSelected", func() { separateSongs(store, ids) }).Disabled(store.ModelPreparing())
			}
			lyricsLanguageMenu(store, m, ids, songs)
			counted("library.extractEmbeddedCoverArtSelected", func() { extractEmbeddedCoverArt(store, ids) })
			removeFromPlaylist()
			counted("library.deleteSelected", func() { deleteSongs(store, ids) }).Danger()
			return
		}

		item("library.playNow", func() { playNow(store, song.Hash) })
		item("library.playNext", func() { queueSongs(store, []string{song.Hash}, true) })
		item("library.addToQueue", func() { queueSongs(store, []string{song.Hash}, false) })
		addToPlaylistMenu(store, m, []string{song.Hash}, playlistTracks)
		if songSupportsInstrumentalFlag(song) {
			label := tr(store, "library.markInstrumental")
			if song.Instrumental {
				label = tr(store, "library.removeInstrumental")
			}
			m.Item(label).Checked(song.Instrumental).OnClick(func() { setSongsInstrumental(store, []string{song.Hash}, !song.Instrumental) })
		}
		status, hasStatus := songSeparationStatus(store, song)
		separated := hasStatus && status.State == model.SeparationCompleted
		running := hasStatus && status.State == model.SeparationRunning
		fourStem := separated && status.StemPaths.Drums != nil
		switch {
		case song.IsSeparable() && separated && !fourStem:
			m.Item(tr(store, "library.upgradeToFourStem")).OnClick(func() { upgradeSongToFourStem(store, song) })
		case song.IsSeparable() && fourStem:
			m.Item(tr(store, "library.compressToTwoStem")).OnClick(func() { compressSongToTwoStem(store, song) })
		case song.IsSeparable() && !running:
			m.Item(tr(store, "library.separateStems")).OnClick(func() { separateSongs(store, []string{song.Hash}) }).Disabled(store.ModelPreparing())
		}
		if running {
			item("library.cancelSeparation", func() { cancelSongSeparation(store, song) })
		}
		item("library.extractEmbeddedCoverArt", func() { extractEmbeddedCoverArt(store, []string{song.Hash}) })
		if !song.IsMediaGZip() {
			item("library.extractEmbeddedLyrics", func() { extractEmbeddedLyrics(store, song) })
		}
		item("library.fetchLyricsOnline", func() { fetchLyricsOnline(store, song) })
		lyricsLanguageMenu(store, m, []string{song.Hash}, songs)
		item("library.editInfo", func() {
			store.SelectedSongIDs.Set([]string{song.Hash})
			copy := song
			openSongInfo(song.Hash, &copy, true)
		})
		item("library.properties", func() { openSongInfo(song.Hash, nil, false) })
		item("library.revealSongFile", func() {
			if store.Services != nil && store.Services.Library != nil {
				store.Run("Reveal song file", func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, song.Hash) })
			}
		}).Disabled(song.FilePath == nil || *song.FilePath == "")
		item("library.revealStems", func() { revealStems(store, song) }).Disabled(!songSeparated(store, song))
		removeFromPlaylist()
		item("library.delete", func() { deleteSongs(store, []string{song.Hash}) }).Danger()
	}
}

func batchSeparationInProgress(batch model.BatchSeparationStatus) bool {
	return batch.Total > 0 && batch.Completed+batch.Skipped+batch.Failed < batch.Total
}

func storedSeparationStatus(song model.Song, statuses map[string]model.SeparationStatus) (model.SeparationStatus, bool) {
	status, ok := statuses[song.Hash]
	if !ok && song.IsRemoteStems() {
		return model.SeparationStatus{SongID: song.Hash, State: model.SeparationCompleted, Percent: 100}, true
	}
	return status, ok
}

func songSeparationStatus(store *appstate.Store, song model.Song) (model.SeparationStatus, bool) {
	return storedSeparationStatus(song, store.SeparationProgress.Get())
}

func songSeparated(store *appstate.Store, song model.Song) bool {
	status, ok := songSeparationStatus(store, song)
	return ok && status.State == model.SeparationCompleted
}

func mediaGBadgeLabel(song model.Song) string {
	if song.MediaGContainer != nil {
		switch *song.MediaGContainer {
		case model.MediaGPaired:
			return "CDG"
		case model.MediaGZip:
			return "ZIP+G"
		}
	}
	if song.CdgPath != nil {
		return "CDG"
	}
	return ""
}

// songActionButton is the small square per-row action button.

// stemOperation runs one separator operation for a song with the standard service guard.
func stemOperation(store *appstate.Store, action string, op func(context.Context) error) {
	if store.Services != nil && store.Services.Separator != nil {
		store.Run(action, op)
	}
}

func upgradeSongToFourStem(store *appstate.Store, song model.Song) {
	stemOperation(store, "Upgrade to 4-stem", func(ctx context.Context) error {
		_, err := store.Services.Separator.UpgradeStems(ctx, song.Hash, false)
		return err
	})
}

func compressSongToTwoStem(store *appstate.Store, song model.Song) {
	stemOperation(store, "Compress to 2-stem", func(ctx context.Context) error {
		_, err := store.Services.Separator.DowngradeStems(ctx, song.Hash)
		return err
	})
}

func reSeparateSong(store *appstate.Store, song model.Song, mode model.StemMode) {
	stemOperation(store, "Re-separate", func(ctx context.Context) error {
		_, err := store.Services.Separator.ReSeparate(ctx, song.Hash, mode)
		return err
	})
}

func cancelSongSeparation(store *appstate.Store, song model.Song) {
	stemOperation(store, "Cancel separation", func(ctx context.Context) error { return store.Services.Separator.Cancel(ctx, song.Hash) })
}

func separateAllSongs(store *appstate.Store) {
	songs := filterSongs(store.Songs.Peek(), separable)
	ids := make([]string, 0, len(songs))
	for _, song := range songs {
		ids = append(ids, song.Hash)
	}
	separateSongs(store, ids)
}

func songCover(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Dynamic(func() {
		appstate.CoverArtVersion.Get()
		ui.Box().Style(s.Width(40), s.Height(40), s.NoShrink(true), s.Radius(6), s.BorderWidth(1), s.BorderColor(theme.Border.Alpha(0.82)),
			s.Background(theme.SurfaceMuted), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Children(func() {
			if bitmap := store.CoverBitmap(&song, model.CoverArtThumb); bitmap != nil {
				ui.Image(bitmap).Fit(ui.Cover).Style(s.Width(40), s.Height(40))
			} else {
				uikit.Icon(uikit.IconMusic, 16).Style(s.TextColor(theme.TextDimmer.Alpha(0.55)))
			}
		})
	})
}

func songDisplayTitle(store *appstate.Store, song model.Song) string {
	if title := displayTitle(song); title != "" {
		return title
	}
	return tr(store, "common.unknownTitle")
}

func songDisplayArtist(store *appstate.Store, song model.Song) string {
	if artist := displayArtist(song); artist != "" {
		return artist
	}
	return tr(store, "common.unknownArtist")
}

func songTitleRow(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4.875), s.MinWidth(0.01), s.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			playback := store.Playback.Get()
			current := playback.SongID != nil && *playback.SongID == song.Hash
			switch {
			case current && playback.IsPlaying:
				dot(4.875, theme.Accent)
			case current && playback.State == model.PlaybackLoading:
				ui.Spinner().Style(s.Width(10), s.Height(10), s.TextColor(theme.TextDim), s.NoShrink(true))
			}
		})
		txt(songDisplayTitle(store, song), 14, theme.Text, s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0.01), s.SingleLine(true), s.Ellipsis("…"))
		ui.Dynamic(func() {
			status, hasStatus := songSeparationStatus(store, song)
			if !hasStatus || status.State != model.SeparationCompleted {
				return
			}
			txt(tr(store, "sidebar.separated"), 10, theme.Accent, s.FontWeight(s.Medium), s.LineHeight(1), s.Background(theme.AccentSoft), s.Padding(2, 5), s.Radius(4), s.NoShrink(true))
		})
	})
}

func songBatchProgress(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Dynamic(func() {
		status, hasStatus := songSeparationStatus(store, song)
		if !batchSeparationInProgress(store.BatchSeparation.Get()) || !hasStatus || status.State != model.SeparationRunning {
			return
		}
		ui.ProgressBar(float64(status.Percent)/100).Style(s.Width(s.Percent(100)), s.Height(3.25), s.Radius(9999), s.Margin(4.875, 0, 0, 0), s.NoShrink(true))
	})
}

func songMetaRow(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6.5), s.MinWidth(0.01), s.NoShrink(true)).Children(func() {
		txt(songDisplayArtist(store, song), 12, theme.TextDim, s.Grow(1), s.MinWidth(0.01), s.SingleLine(true), s.Ellipsis("…"))
		if badge := mediaGBadgeLabel(song); badge != "" {
			txt(badge, 9, theme.TextDim, s.FontWeight(s.Semibold), s.LineHeight(1), s.LetterSpacing(0.72), s.Background(rowOverlay(theme)), s.Padding(1, 4.875), s.Radius(3.25), s.NoShrink(true))
		}
		ui.Dynamic(func() {
			status, hasStatus := songSeparationStatus(store, song)
			percent := -1
			if hasStatus && status.State == model.SeparationRunning {
				percent = int(status.Percent)
			}
			if percent >= 0 {
				ui.Row().Style(s.Align(s.Center), s.Gap(3.25), s.NoShrink(true)).Children(func() {
					ui.Spinner().Style(s.Width(10), s.Height(10), s.TextColor(theme.TextDim))
					stat(theme, fmt.Sprintf("%d%%", percent))
				})
				return
			}
			txt(formatDuration(song.DurationMS), 11, theme.TextDim, s.Width(42), s.MinWidth(42), s.TextAlign(s.End), s.NoShrink(true))
		})
	})
}

func songRow(store *appstate.Store, theme uikit.Theme, song model.Song, r ui.ListRow, playlistTracks *ui.Signal[map[string][]string]) {
	row := r.Element().Label(songDisplayTitle(store, song)).Style(s.Width(s.Percent(100)), s.Padding(6.5, 6.5), s.Radius(8), s.Cursor(s.CursorPointer), s.BorderWidth(1), s.TextColor(theme.Text),
		selectableAttr(theme, func() bool {
			playback := store.Playback.Get()
			current := playback.SongID != nil && *playback.SongID == song.Hash
			return current || slices.Contains(store.SelectedSongIDs.Get(), song.Hash)
		}),
	)
	attachContextMenu(row, songContextMenu(store, song, playlistTracks))
	row.Children(func() {
		ui.Row().Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Gap(8.125)).Children(func() {
			songCover(store, theme, song)
			ui.Column().Style(s.Grow(1), s.MinWidth(0.01), s.Justify(s.Center), s.Gap(1)).Children(func() {
				songTitleRow(store, theme, song)
				songBatchProgress(store, theme, song)
				songMetaRow(store, theme, song)
			})
		})
	})
}

func orderedPlaylistSongs(songs []model.Song, ids []string, overrides ...model.Song) []model.Song {
	byHash := make(map[string]model.Song, len(songs)+len(overrides))
	for _, song := range songs {
		byHash[song.Hash] = song
	}
	for _, song := range overrides {
		byHash[song.Hash] = song
	}
	out := make([]model.Song, 0, len(ids))
	for _, id := range ids {
		if song, ok := byHash[id]; ok {
			out = append(out, song)
		}
	}
	return out
}

func railSortMode(mode config.LibrarySortMode) config.LibrarySortMode {
	if mode == config.LibrarySortTitleAsc || mode == config.LibrarySortArtistAsc {
		return mode
	}
	return ""
}

func resolveAlphabetIndex(index map[string]int, requested string) (int, string, bool) {
	if len(index) == 0 {
		return 0, "", false
	}
	if i, ok := index[requested]; ok {
		return i, requested, true
	}
	buckets := strings.Split("ABCDEFGHIJKLMNOPQRSTUVWXYZ#", "")
	pos := slices.Index(buckets, requested)
	for d := 1; d < len(buckets); d++ {
		for _, try := range []int{pos + d, pos - d} {
			if try >= 0 && try < len(buckets) {
				if i, ok := index[buckets[try]]; ok {
					return i, buckets[try], true
				}
			}
		}
	}
	return 0, "", false
}

func emptyLibrary(store *appstate.Store, theme uikit.Theme) ui.Element {
	return ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(9.75), s.Padding(26, 13), s.Grow(1)).Children(func() {
		uikit.Icon(uikit.IconMusic, 32).Style(s.TextColor(theme.TextDimmer))
		txt(tr(store, "library.noTracks"), 12, theme.TextDim, s.TextAlign(s.Center))
		uikit.Button(theme, tr(store, "library.importMusic"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: tr(store, "library.importMusic"), OnClick: func() { promptImport(store) }}).Style(
			s.Radius(4.875), s.BorderWidth(1), s.BorderColor(theme.BorderLight), s.Background(theme.Hover), s.Padding(3.25, 9.75),
			s.FontSize(12), s.FontWeight(s.Regular), s.TextColor(theme.Text), s.Hover(s.Background(theme.Active), s.TextColor(theme.Text)))
	})
}

var (
	railEase   = ui.CubicBezier(0.23, 1, 0.32, 1)
	railFade   = &ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: railEase}, Opacity: true}
	letterGlow = &ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: railEase}, Colors: true}
)

func emptyPlaylist(store *appstate.Store, theme uikit.Theme) ui.Element {
	return ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(9.75), s.Padding(26, 13), s.Grow(1)).Children(func() {
		uikit.Icon(uikit.IconMusic, 32).Style(s.TextColor(theme.TextDimmer))
		txt(tr(store, "playlist.empty"), 12, theme.TextDim, s.TextAlign(s.Center))
	})
}

func songList(store *appstate.Store, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string]) ui.Element {
	visible := ui.NewMemoFunc(func() []model.Song {
		songs := store.Songs.Get()
		playlistID := store.ActivePlaylistID.Get()
		if playlistID != "" {
			songs = orderedPlaylistSongs(songs, playlistTracks.Get()[playlistID])
			return filterSongs(songs, func(song model.Song) bool { return songMatchesQuery(song, store.SearchQuery.Get()) })
		} else if libraryFilter.Get() == "separated" {
			songs = filterSongs(songs, func(song model.Song) bool { return songSeparated(store, song) })
		}
		return filteredSortedSongs(songs, store.SearchQuery.Get(), store.SortMode.Get())
	}, nil)

	selected := ui.NewSet(store.SelectedSongIDs.Peek()...)
	syncing := false
	sync := func(get func() []string, apply func([]string)) {
		ui.WatchFunc(get, func(ids, _ []string) {
			if syncing {
				return
			}
			syncing = true
			apply(ids)
			syncing = false
		}, slices.Equal)
	}
	sync(store.SelectedSongIDs.Get, func(ids []string) { selected.Replace(ids...) })
	sync(selected.Keys, func(ids []string) { store.SelectedSongIDs.Set(ids) })

	viewport := ui.Current().Size()
	showRail := func() bool {
		return store.ActivePlaylistID.Get() == "" && len(visible.Get()) > 0 && railSortMode(store.SortMode.Get()) != "" && viewport.Get().Width >= 600
	}

	// The rail stays out of the way: it fades in while the list scrolls, or
	// under the pointer or keyboard focus, and fades out once scrolling rests.
	scrolling := ui.NewSignal(false)
	stopScrolling := func() {}
	onScroll := func(ui.ScrollEvent) bool {
		scrolling.Set(true)
		stopScrolling()
		stopScrolling = ui.Current().After(900*time.Millisecond, func() { scrolling.Set(false) })
		return false
	}

	return ui.Row().OnScroll(onScroll).Style(s.Grow(1), s.MinHeight(0.01), s.Width(s.Percent(100)), s.Position(s.Relative), s.Overflow(s.Clip)).Children(func() {
		list := ui.List(visible, func(song model.Song) string { return song.Hash }, func(song model.Song, r ui.ListRow) {
			songRow(store, theme, song, r, playlistTracks)
		})
		list.EstimatedRowHeight(68).Overscan(8).SelectMany(selected).OnActivate(func(song model.Song) { playSong(store, song.Hash) })
		list.Style(s.Grow(1), s.MinHeight(0.01), s.Width(s.Percent(100)), s.Height(s.Percent(100)), s.Gap(4),
			s.Dynamic(func() s.Attr {
				if showRail() {
					return s.Padding(0, 24, 0, 0)
				}
				return s.Padding(0)
			}),
		)

		railButtons := map[string]ui.Element{}
		jumpToLetter := func(letter string) {
			if i, bucket, ok := resolveAlphabetIndex(alphabetIndex(visible.Peek(), store.SortMode.Peek()), letter); ok {
				for railLetter, button := range railButtons {
					if railLetter == bucket {
						button.Current(ui.CurrentItem)
					} else {
						button.Current(ui.CurrentNone)
					}
				}
				list.ScrollTo(i, s.Start)
			}
		}
		rail := ui.Column().FocusGroup(ui.Vertical).Role(ui.RoleNavigation).Label(tr(store, "sidebar.alphabetRail.label")).Hidden(func() bool { return !showRail() }).Style(
			s.Position(s.Absolute), s.Right(2), s.Top(6.5), s.Bottom(6.5), s.Width(22), s.NoShrink(true), s.Align(s.Center), s.Overflow(s.Clip),
			s.Dynamic(func() s.Attr {
				if scrolling.Get() {
					return s.Opacity(1)
				}
				return s.Opacity(0)
			}),
			s.Hover(s.Opacity(1)), s.FocusWithin(s.Opacity(1)), ui.Animate(railFade))
		scrubbing := false
		scrubMoved := false
		suppressClick := false
		bucketAtWindowY := func(windowY float32) string {
			bounds := rail.Bounds()
			if bounds.H <= 0 {
				return "#"
			}
			index := int((windowY - bounds.Y) * 27 / bounds.H)
			if index < 0 {
				index = 0
			}
			if index > 26 {
				index = 26
			}
			return string("ABCDEFGHIJKLMNOPQRSTUVWXYZ#"[index])
		}
		scrubPointer := func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 0 {
					scrubbing = true
					scrubMoved = false
					jumpToLetter(bucketAtWindowY(ev.Window.Y))
				}
			case ui.PointerMove:
				if scrubbing {
					scrubMoved = true
					jumpToLetter(bucketAtWindowY(ev.Window.Y))
				}
			case ui.PointerRelease:
				if scrubbing && scrubMoved {
					suppressClick = true
				}
				scrubbing = false
			case ui.PointerCancel:
				scrubbing = false
			}
		}
		rail.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods != 0 || k.Key < ui.KeyA || k.Key > ui.KeyZ {
				return false
			}
			letter := string(rune('A' + int(k.Key-ui.KeyA)))
			if button, ok := railButtons[letter]; ok {
				button.Focus()
			}
			jumpToLetter(letter)
			return true
		})
		rail.Children(func() {
			for _, letter := range strings.Split("ABCDEFGHIJKLMNOPQRSTUVWXYZ#", "") {
				button := ui.Button(letter).Label(tr(store, "sidebar.alphabetRail.jumpTo", map[string]any{"letter": letter})).OnPointer(scrubPointer).OnClick(func() {
					if suppressClick {
						suppressClick = false
						return
					}
					jumpToLetter(letter)
				}).Style(
					s.Width(22), s.Grow(1), s.MinHeight(0.01), s.Padding(0), s.BorderWidth(0), s.FontSize(9), s.LineHeight(1),
					s.Background(s.Transparent), s.TextColor(theme.TextDimmer),
					s.Hover(s.TextColor(theme.Text), s.Background(s.Transparent)),
					s.FocusVisible(s.TextColor(theme.Accent)), ui.Animate(letterGlow))
				railButtons[letter] = button
			}
		})

		ui.Dynamic(func() {
			if len(visible.Get()) != 0 {
				return
			}
			if store.ActivePlaylistID.Get() != "" && strings.TrimSpace(store.SearchQuery.Get()) == "" {
				emptyPlaylist(store, theme).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0))
			} else {
				emptyLibrary(store, theme).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0))
			}
		})
	})
}

type batchFooterPlan struct {
	Hide        bool
	Running     bool
	Present     bool
	ShowUpgrade bool
}

func planBatchFooter(songs []model.Song, statuses map[string]model.SeparationStatus, hideBatch, hideUpgrade bool, stemMode model.StemMode, batch model.BatchSeparationStatus) batchFooterPlan {
	separableSongs := filterSongs(songs, separable)
	allSeparated := len(separableSongs) > 0
	allMatchCurrentMode := allSeparated
	for _, song := range separableSongs {
		status, ok := storedSeparationStatus(song, statuses)
		if !ok || (status.State != model.SeparationCompleted && status.State != model.SeparationRunning) {
			allSeparated, allMatchCurrentMode = false, false
			continue
		}
		if status.State == model.SeparationCompleted && stemMode == model.StemModeFour && status.StemPaths.Drums == nil {
			allMatchCurrentMode = false
		}
	}
	needsUpgrade := allSeparated && !allMatchCurrentMode && stemMode == model.StemModeFour
	plan := batchFooterPlan{
		Running: batchSeparationInProgress(batch), Present: batch.Total > 0, ShowUpgrade: needsUpgrade && !hideUpgrade,
	}
	plan.Hide = hideBatch || len(separableSongs) == 0 || (allSeparated && allMatchCurrentMode) || (needsUpgrade && hideUpgrade)
	return plan
}

func currentStemMode(store *appstate.Store) model.StemMode {
	if store.Services != nil && store.Services.Config != nil {
		cfg := store.Services.Config.Config()
		return (&cfg).EffectiveStemMode()
	}
	return model.StemModeFour
}

func batchFooterPlanFor(store *appstate.Store) batchFooterPlan {
	return planBatchFooter(store.Songs.Get(), store.SeparationProgress.Get(), store.HideBatchSeparate.Get(), store.HideUpgradeAll.Get(), currentStemMode(store), store.BatchSeparation.Get())
}

func activeSyncedLibraryID(store *appstate.Store) string {
	if store.Services == nil || store.Services.Config == nil {
		return ""
	}
	cfg := store.Services.Config.Config()
	active := cfg.ActiveLibrary()
	if active == nil || (active.Kind != model.LibraryKindRemote && active.Kind != model.LibraryKindSyncedFolder) {
		return ""
	}
	return active.ID
}

func librarySyncStatus(store *appstate.Store, theme uikit.Theme) {
	ui.Show(func() bool { return activeSyncedLibraryID(store) != "" && store.RemoteState.Get() != "" }, func() {
		ui.Dynamic(func() {
			key := "sidebar.sync.upToDate"
			color := theme.TextDimmer
			switch store.RemoteState.Get() {
			case "publishing":
				key, color = "sidebar.sync.publishing", theme.TextDim
			case "offline":
				key, color = "sidebar.sync.offline", theme.Warning
			case "choice_needed":
				key, color = "sidebar.sync.choiceNeeded", theme.Warning
			}
			label := tr(store, key)
			progress := store.RemoteReconcile.Get()
			store.Locale.Get()
			if progress.Running {
				label = tr(store, "settings.remoteStatus.checkingFiles", map[string]any{"checked": progress.Checked, "total": progress.Total})
				color = theme.TextDim
			} else if progress.Finished {
				label = tr(store, "settings.remoteStatus.reconcileResult", map[string]any{"added": progress.AddedSongs, "missing": progress.MissingEntries})
			}
			txt(label, 11, color, s.Padding(0, 6.5, 4.875, 6.5))
		})
	})
}

func resolveRemoteChoice(store *appstate.Store, keepLocal bool) {
	id := activeSyncedLibraryID(store)
	if id == "" || store.Services == nil || store.Services.Remote == nil {
		return
	}
	store.Run("Resolve library sync", func(ctx context.Context) error {
		if err := store.Services.Remote.Resolve(ctx, id, keepLocal); err != nil {
			return err
		}
		store.RefreshLibrary()
		return nil
	})
}

func syncChoiceBanner(store *appstate.Store, theme uikit.Theme) {
	ui.Show(func() bool { return activeSyncedLibraryID(store) != "" && store.RemoteState.Get() == "choice_needed" }, func() {
		ui.Row().Label(tr(store, "sidebar.sync.choiceNeeded")).Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Gap(6.5), s.Padding(8, 10), s.Background(theme.Warning.Alpha(0.12)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.Warning.Alpha(0.35)), s.NoShrink(true)).Children(func() {
			uikit.Icon(uikit.IconWarning, 14).Style(s.TextColor(theme.Warning), s.NoShrink(true))
			txt(tr(store, "sidebar.sync.choiceNeeded"), 12, theme.Text, s.Grow(1), s.MinWidth(0.01))
			keepKey := "sidebar.sync.keepThisComputer"
			if runtime.GOOS == "darwin" {
				keepKey = "sidebar.sync.keepThisMac"
			}
			uikit.Button(theme, tr(store, keepKey), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonSmall, AriaLabel: tr(store, keepKey), OnClick: func() { resolveRemoteChoice(store, true) }})
			uikit.Button(theme, tr(store, "sidebar.sync.useOtherDevice"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: tr(store, "sidebar.sync.useOtherDevice"), OnClick: func() { resolveRemoteChoice(store, false) }})
		})
	})
}

func batchProgressFraction(batch model.BatchSeparationStatus) float64 {
	if batch.Total <= 0 {
		return 0
	}
	done := float64(batch.Completed + batch.Skipped + batch.Failed)
	if batch.CurrentSongID != nil {
		done += float64(batch.CurrentPercent) / 100
	}
	return max(0, min(1, done/float64(batch.Total)))
}

func cancelBatchSeparation(store *appstate.Store) {
	if store.Services != nil && store.Services.Separator != nil {
		store.Run("Cancel batch separation", func(ctx context.Context) error { return store.Services.Separator.CancelBatch(ctx) })
	}
}

func firstRunningSeparation(store *appstate.Store) (model.SeparationStatus, bool) {
	statuses := store.SeparationProgress.Get()
	ids := make([]string, 0, len(statuses))
	for id := range statuses {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if status := statuses[id]; status.State == model.SeparationRunning {
			return status, true
		}
	}
	return model.SeparationStatus{}, false
}

func separationBatchButton(store *appstate.Store, theme uikit.Theme, label string, upgrade bool) {
	ui.Row().Style(s.Width(s.Percent(100)), s.Padding(8, 13), s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.Border), s.NoShrink(true)).Children(func() {
		ui.Button(label).Label(label).OnClick(func() {
			if upgrade {
				confirmSeparateAll(store, true)
			} else {
				separateAllSongs(store)
			}
		}).Style(s.Width(s.Percent(100)), s.MinHeight(28), s.FontSize(12))
	})
}

func separationTaskBar(store *appstate.Store, theme uikit.Theme) {
	ui.Dynamic(func() {
		store.Locale.Get()
		batch := store.BatchSeparation.Get()
		plan := batchFooterPlanFor(store)
		if batchSeparationInProgress(batch) {
			current := min(batch.Total, batch.Completed+batch.Skipped+batch.Failed+1)
			ui.Row().Label(tr(store, "sidebar.separating", map[string]any{"current": current, "total": batch.Total})).Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Gap(6.5), s.Padding(8, 13), s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.Border), s.NoShrink(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0.01), s.Gap(4)).Children(func() {
					txt(tr(store, "sidebar.separating", map[string]any{"current": current, "total": batch.Total}), 11, theme.Text)
					ui.ProgressBar(batchProgressFraction(batch)).Style(s.Width(s.Percent(100)), s.Height(3.25))
				})
				ui.Button(tr(store, "common.cancel")).Label(tr(store, "common.cancel")).OnClick(func() { cancelBatchSeparation(store) }).Style(s.MinHeight(22), s.FontSize(11))
			})
			return
		}
		if batch.Total > 0 {
			label := tr(store, "sidebar.separationComplete", map[string]any{"done": batch.Completed})
			if batch.Skipped > 0 {
				label += ", " + tr(store, "sidebar.skipped", map[string]any{"count": batch.Skipped})
			}
			if batch.Failed > 0 {
				label += ", " + tr(store, "sidebar.failed", map[string]any{"count": batch.Failed})
			}
			ui.Row().Label(label).Style(s.Width(s.Percent(100)), s.Justify(s.Center), s.Padding(8, 13), s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.Border), s.NoShrink(true)).Children(func() {
				txt(label, 11, theme.TextDim, s.TextAlign(s.Center))
			})
			return
		}
		if !plan.Hide {
			if plan.ShowUpgrade {
				separationBatchButton(store, theme, tr(store, "sidebar.upgradeAll"), true)
			} else {
				separationBatchButton(store, theme, tr(store, "sidebar.separateAll")+" ("+stemModeLabel(store)+")", false)
			}
			return
		}
		status, running := firstRunningSeparation(store)
		if !running {
			return
		}
		title := status.SongID
		for _, song := range store.Songs.Get() {
			if song.Hash == status.SongID {
				title = displayTitle(song)
				break
			}
		}
		label := tr(store, "songProperties.separating") + " " + title
		ui.Row().Label(label).Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Gap(6.5), s.Padding(8, 13), s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.Border), s.NoShrink(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0.01), s.Gap(4)).Children(func() {
				txt(label, 11, theme.Text, s.Ellipsis("…"))
				ui.ProgressBar(float64(status.Percent)/100).Style(s.Width(s.Percent(100)), s.Height(3.25))
			})
			ui.Button(tr(store, "common.cancel")).Label(tr(store, "common.cancel")).OnClick(func() {
				if store.Services != nil && store.Services.Separator != nil {
					store.Run("Cancel separation", func(ctx context.Context) error { return store.Services.Separator.Cancel(ctx, status.SongID) })
				}
			}).Style(s.MinHeight(22), s.FontSize(11))
		})
	})
}

func stemModeLabel(store *appstate.Store) string {
	if currentStemMode(store) == model.StemModeTwo {
		return tr(store, "sidebar.twoStem")
	}
	return tr(store, "sidebar.fourStem")
}

func confirmSeparateAll(store *appstate.Store, upgrade bool) {
	mode := stemModeLabel(store)
	title, message, confirm := tr(store, "sidebar.confirmSeparateAll.title"), tr(store, "sidebar.confirmSeparateAll.message", map[string]any{"mode": mode}), tr(store, "sidebar.confirmSeparateAll.confirm")
	if upgrade {
		title, message, confirm = tr(store, "sidebar.confirmUpgrade.title"), tr(store, "sidebar.confirmUpgrade.message"), tr(store, "sidebar.confirmUpgrade.confirm")
	}
	askConfirm(title, message, confirm, false, func() { separateAllSongs(store) })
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
	return ui.Column().Style(s.Padding(9.75), s.NoShrink(true), s.Gap(3.25)).Children(func() {
		field := uikit.ProtectTextInput(ui.SearchField(store.SearchQuery).Placeholder(tr(store, "common.search")))
		field.Label(tr(store, "common.search"))
		field.Style(s.Width(s.Percent(100)), s.FontSize(13))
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
			ui.Button("").Label(tr(store, "a11y.searchOnlineSources")).OnClick(func() {
				activateContentView(store, appstate.ViewGlobalSearch, "", "")
			}).Style(s.Width(s.Percent(100)), s.MinHeight(22.75), s.Align(s.Center), s.Justify(s.Start), s.Gap(6.5), s.Padding(3.25, 6.5),
				s.Radius(theme.Radius.SidebarItem), s.BorderWidth(1), s.BorderColor(s.Transparent), s.Background(s.Transparent),
				s.TextColor(theme.Text), s.FontSize(12), s.Cursor(s.CursorPointer), s.Hover(s.Background(rowOverlay(theme)), s.TextColor(theme.Text))).Children(func() {
				uikit.SvgIcon(globeSVG, 13).Style(s.TextColor(theme.Accent), s.NoShrink(true))
				txt(func() string {
					return fmt.Sprintf("Search online sources for “%s”", strings.TrimSpace(store.SearchQuery.Get()))
				}, 12, theme.Text, s.Ellipsis("…"), s.TextAlign(s.Start))
			})
		})
	})
}

func playlistHeader(store *appstate.Store, theme uikit.Theme) {
	ui.Show(func() bool { return store.ActivePlaylistID.Get() != "" }, func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6.5), s.Padding(6.5, 13), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.Border.Alpha(0.86)), s.NoShrink(true)).Children(func() {
			ui.Button("").Label(tr(store, "a11y.backToLibrary")).OnClick(func() { store.ActivePlaylistID.Set("") }).Style(
				s.Width(20), s.Height(20), s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(theme.TextDim), s.Cursor(s.CursorPointer),
				s.Hover(s.TextColor(theme.ControlPrimary), s.Background(s.Transparent))).Children(func() { uikit.SvgIcon(arrowLeftSVG, 14) })
			txt(func() string {
				playlistID := store.ActivePlaylistID.Get()
				for _, playlist := range store.Playlists.Get() {
					if playlist.ID == playlistID {
						return playlist.Name
					}
				}
				return "Playlist"
			}, 13, theme.ControlPrimary, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0.01), s.Ellipsis("…"))
		})
	})
}

func librarySection(store *appstate.Store, theme uikit.Theme, libraryFilter *ui.Signal[string]) {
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
			separated := len(filterSongs(store.Songs.Get(), func(song model.Song) bool { return songSeparated(store, song) }))
			navRow(theme, checkCircleSVG, theme.Accent, tr(store, "sidebar.separated"), fmt.Sprint(separated), libraryActive && libraryFilter.Get() == "separated", nil, func() {
				libraryFilter.Set("separated")
				activateContentView(store, appstate.ViewLibrary, "", "")
			})
		})
	})
}

func sortSelector(store *appstate.Store, theme uikit.Theme) ui.Element {
	sortSignal := ui.NewSignal(sortModeOption(store, store.SortMode.Peek()))
	updating := false
	update := func(apply func()) {
		if !updating {
			updating = true
			apply()
			updating = false
		}
	}
	ui.Watch(sortSignal.Get, func(option, _ string) { update(func() { setSortMode(store, option) }) })
	ui.Watch(func() string { return sortModeOption(store, store.SortMode.Get()) }, func(option, _ string) {
		if sortSignal.Peek() != option {
			update(func() { sortSignal.Set(option) })
		}
	})
	return ui.Select(sortSignal, []string{tr(store, "sidebar.sortMode.recently_imported"), tr(store, "sidebar.sortMode.title_asc"), tr(store, "sidebar.sortMode.artist_asc")}).Label(tr(store, "sidebar.sortMode.label")).Style(
		s.Radius(8), s.Padding(1.625, 4.875), s.FontSize(11), s.TextColor(theme.Text), s.NoShrink(true), controlSurface(theme))
}

func localMusicSection(store *appstate.Store, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string]) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0.01), s.Overflow(s.Clip), s.Padding(0, 6.5), s.Margin(13, 0, 0, 0)).Children(func() {
		ui.Show(func() bool { return store.ActivePlaylistID.Get() == "" }, func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(4.875), s.Padding(0, 6.5, 3.25, 6.5), s.NoShrink(true)).Children(func() {
				txt(tr(store, "sidebar.localMusic"), 11, theme.TextDim, s.FontWeight(s.Medium), s.LetterSpacing(0.2), s.Grow(1))
				sortSelector(store, theme)
			})
		})
		syncChoiceBanner(store, theme)
		songList(store, theme, playlistTracks, libraryFilter)
	})
}

// Sidebar renders the resizable library navigation column.
func Sidebar(store *appstate.Store) ui.Element {
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	playlistTracks := ui.NewSignalFunc(map[string][]string{}, nil)
	libraryFilter := ui.NewSignal("all")
	root := ui.Row().Label(tr(store, "a11y.sidebar"))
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
			librarySection(store, theme, libraryFilter)
			streamingSourceRows(store, theme)
			playlistRows(store, theme, playlistTracks)
			localMusicSection(store, theme, playlistTracks, libraryFilter)
			separationTaskBar(store, theme)
		})

		rail := ui.Box().Label(tr(store, "sidebar.resize")).Focusable().Style(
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
