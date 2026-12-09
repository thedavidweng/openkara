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
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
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
	return txt(label, 11, theme.TextDim, s.FontWeight(s.Semibold), s.LetterSpacing(0.275), s.Padding(0, 6.5, 3.25, 6.5))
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
		s.Radius(theme.Radius.SidebarItem), s.Cursor(s.CursorPointer), s.BorderWidth(1), s.FontSize(13), s.TextColor(theme.Text), s.NoShrink(true),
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

func activateContentView(store *uistate.AppStore, view uistate.ViewID, streamingSourceID, playlistID string) {
	store.ActiveView.Set(view)
	store.ActiveStreamingSourceID.Set(streamingSourceID)
	store.ActivePlaylistID.Set(playlistID)
	store.SettingsOpen.Set(false)
}

func streamingSourceRows(store *uistate.AppStore, theme uikit.Theme) {
	ui.Dynamic(func() {
		if store.ActivePlaylistID.Get() != "" {
			return
		}
		sources := store.StreamingSources.Get()
		if !youtubeEnabled(store) && !slices.ContainsFunc(sources, installedStreamingSource) {
			return
		}
		navSection(true, func() {
			sectionLabel(theme, "ONLINE SOURCES")
			for _, source := range sources {
				if !installedStreamingSource(source) {
					continue
				}
				source := source
				session, hasSession := store.StreamingSessions.Get()[source.SourceID]
				signedIn := hasSession && session.SignedIn && !session.Expired
				unavailable := !signedIn && (!source.Loaded || source.State != model.SourceReady)
				active := store.ActiveView.Get() == uistate.ViewStreaming && store.ActiveStreamingSourceID.Get() == source.SourceID
				accessory := func() {}
				if signedIn {
					accessory = func() { dot(6.5, theme.Success, s.Margin(0, 0, 0, 6.5)) }
				} else if unavailable {
					accessory = func() {
						uikit.Icon(uikit.IconWarning, 13).Style(s.TextColor(theme.Warning), s.NoShrink(true), s.Margin(0, 0, 0, 6.5))
					}
				}
				navRow(theme, music2SVG, theme.Text, source.Name, "", active, accessory, func() {
					activateContentView(store, uistate.ViewStreaming, source.SourceID, "")
				})
			}
			if youtubeEnabled(store) {
				navRow(theme, linkSVG, theme.Accent, "YouTube link", primaryShortcutDisplay("L"), false, nil, func() { openYouTubeLinkDialog(store) })
			}
		})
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

func loadAllPlaylistTracks(store *uistate.AppStore, target *ui.Signal[map[string][]string]) {
	for _, playlist := range store.Playlists.Peek() {
		loadPlaylistTracks(store, playlist.ID, target)
	}
}

func playlistRows(store *uistate.AppStore, theme uikit.Theme, tracks *ui.Signal[map[string][]string]) {
	navSection(true, func() {
		ui.Row().Style(s.Align(s.Center), s.Padding(0, 6.5, 3.25, 6.5), s.NoShrink(true)).Children(func() {
			txt("PLAYLISTS", 11, theme.TextDim, s.FontWeight(s.Semibold), s.LetterSpacing(0.275), s.Grow(1))
			ui.Button("+ New Playlist").Label("Create playlist").OnClick(func() { createPlaylistDialog(store, nil) }).Style(
				s.MinHeight(19.5), s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(11), s.TextColor(theme.Accent), s.Cursor(s.CursorPointer),
				s.Hover(s.TextColor(theme.AccentHover), s.Background(s.Transparent)), s.Pressed(s.TextColor(theme.AccentHover), s.Background(s.Transparent)))
		})
		ui.Dynamic(func() {
			playlists := store.Playlists.Get()
			if len(playlists) == 0 {
				txt("No playlists", 11, theme.TextDim, s.Padding(3.25, 6.5))
				return
			}
			for _, playlist := range playlists {
				playlist := playlist
				navRow(theme, listMusicSVG, theme.TextDim, playlist.Name, fmt.Sprint(playlist.SongCount), store.ActivePlaylistID.Get() == playlist.ID, nil, func() {
					activateContentView(store, uistate.ViewLibrary, "", playlist.ID)
					loadPlaylistTracks(store, playlist.ID, tracks)
				})
			}
		})
	})
}

type embeddedCoverExtractor interface {
	ExtractEmbeddedCoverArt(context.Context, string) ([]model.Song, error)
}
type embeddedLyricsExtractor interface {
	ExtractEmbeddedLyrics(context.Context, string) error
}
type stemDirectoryProvider interface {
	StemDirectory(context.Context, string) (string, error)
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

func runLibrarySongOperation(store *uistate.AppStore, action string, ids []string, op func(context.Context, string) error) {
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

func setSongsInstrumental(store *uistate.AppStore, ids []string, value bool) {
	runLibrarySongOperation(store, "Set instrumental", ids, func(ctx context.Context, id string) error {
		return store.Services.Library.SetSongInstrumental(ctx, id, value)
	})
}

func setSongsLanguage(store *uistate.AppStore, ids []string, language *string) {
	runLibrarySongOperation(store, "Set lyrics language", ids, func(ctx context.Context, id string) error {
		return store.Services.Library.SetSongLanguage(ctx, id, language)
	})
}

func extractEmbeddedCoverArt(store *uistate.AppStore, ids []string) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	extractor, ok := store.Services.Library.(embeddedCoverExtractor)
	if !ok {
		return
	}
	runLibrarySongOperation(store, "Extract embedded cover art", ids, func(ctx context.Context, id string) error {
		_, err := extractor.ExtractEmbeddedCoverArt(ctx, id)
		return err
	})
}

func extractEmbeddedLyrics(store *uistate.AppStore, song model.Song) {
	if store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.Run("Extract embedded lyrics", func(ctx context.Context) error {
		if extractor, ok := store.Services.Lyrics.(embeddedLyricsExtractor); ok {
			return extractor.ExtractEmbeddedLyrics(ctx, song.Hash)
		}
		// shortcut: without a force-extraction API, clear the cache and use the
		// cold load path that imports embedded lyrics; upgrade when the contract exposes one.
		if err := store.Services.Lyrics.Delete(ctx, song.Hash); err != nil {
			return err
		}
		_, err := store.Services.Lyrics.Lyrics(ctx, song.Hash, nil)
		return err
	})
}

func fetchLyricsOnline(store *uistate.AppStore, song model.Song) {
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

func changePlaylistSongs(store *uistate.AppStore, playlistID string, ids []string, remove bool, playlistTracks *ui.Signal[map[string][]string]) {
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
		store.RefreshLibrary()
		loadAllPlaylistTracks(store, playlistTracks)
		return nil
	})
}

func revealStems(store *uistate.AppStore, song model.Song) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	provider, ok := store.Services.Library.(stemDirectoryProvider)
	if !ok {
		return
	}
	store.Run("Reveal stems", func(ctx context.Context) error {
		path, err := provider.StemDirectory(ctx, song.Hash)
		if err != nil {
			return err
		}
		return revealFolderPath(path)
	})
}

func addToPlaylistMenu(store *uistate.AppStore, m *ui.Menu, ids []string, playlistTracks *ui.Signal[map[string][]string]) {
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

func lyricsLanguageMenu(store *uistate.AppStore, m *ui.Menu, ids []string, songs []model.Song) {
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

func songContextMenu(store *uistate.AppStore, song model.Song, playlistTracks *ui.Signal[map[string][]string]) func(*ui.Menu) {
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
				counted("library.separateAllSelected", func() { separateSongs(store, ids) })
			}
			lyricsLanguageMenu(store, m, ids, songs)
			counted("library.extractEmbeddedCoverArtSelected", func() { extractEmbeddedCoverArt(store, ids) })
			removeFromPlaylist()
			counted("library.deleteSelected", func() { deleteSongs(store, ids) }).Danger()
			return
		}

		item("library.playNow", func() { store.PlaySong(song.Hash) })
		item("library.playNext", func() { queueSongs(store, []string{song.Hash}, true) })
		item("library.addToQueue", func() { queueSongs(store, []string{song.Hash}, false) })
		addToPlaylistMenu(store, m, []string{song.Hash}, playlistTracks)
		if songSupportsInstrumentalFlag(song) {
			label := trOr(store, "library.markInstrumental", "Mark as Instrumental")
			if song.Instrumental {
				label = trOr(store, "library.removeInstrumental", "Remove Instrumental")
			}
			m.Item(label).Checked(song.Instrumental).OnClick(func() { setSongsInstrumental(store, []string{song.Hash}, !song.Instrumental) })
		}
		status, hasStatus := songSeparationStatus(store, song)
		separated := hasStatus && status.State == model.SeparationCompleted
		running := hasStatus && status.State == model.SeparationRunning
		fourStem := separated && status.StemPaths.Drums != nil
		switch {
		case song.IsSeparable() && separated && !fourStem:
			m.Item(trOr(store, "library.upgradeToFourStem", "Upgrade to 4-stem")).OnClick(func() { upgradeSongToFourStem(store, song) })
		case song.IsSeparable() && fourStem:
			m.Item(trOr(store, "library.compressToTwoStem", "Compress to 2-stem")).OnClick(func() { compressSongToTwoStem(store, song) })
		case song.IsSeparable() && !running:
			m.Item(trOr(store, "library.separateStems", "Separate Stems")).OnClick(func() { separateSongs(store, []string{song.Hash}) })
		}
		item("library.extractEmbeddedCoverArt", func() { extractEmbeddedCoverArt(store, []string{song.Hash}) })
		if !song.IsMediaGZip() {
			item("library.extractEmbeddedLyrics", func() { extractEmbeddedLyrics(store, song) })
		}
		item("library.fetchLyricsOnline", func() { fetchLyricsOnline(store, song) })
		lyricsLanguageMenu(store, m, []string{song.Hash}, songs)
		item("library.editInfo", func() {
			store.SelectedSongIDs.Set([]string{song.Hash})
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSongEdit, SongEdit: &uistate.SongEditDialog{Song: song}})
		})
		item("library.properties", func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSongProperties, SongProperties: &uistate.SongPropertiesDialog{SongID: song.Hash}})
		})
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

func songSeparationStatus(store *uistate.AppStore, song model.Song) (model.SeparationStatus, bool) {
	return storedSeparationStatus(song, store.SeparationProgress.Get())
}

func songSeparated(store *uistate.AppStore, song model.Song) bool {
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
func songActionButton(theme uikit.Theme, svg *ui.SVG, label string, color s.Color, disabled bool, onClick func()) ui.Element {
	button := ui.Button("").Label(label).Tooltip(label).OnClick(onClick)
	if disabled {
		button.Disabled(true)
	}
	return button.Style(s.Width(22.75), s.MinWidth(22.75), s.Height(22.75), s.MinHeight(22.75), s.Padding(0), s.Gap(0), s.Radius(4.875), s.TextColor(color), s.Cursor(s.CursorPointer), s.NoShrink(true), controlSurface(theme),
		s.Hover(s.Background(theme.SelectedBg), s.TextColor(theme.Text)), s.Pressed(s.Background(theme.SelectedBg), s.TextColor(theme.Text))).Children(func() { uikit.SvgIcon(svg, 13) })
}

// stemOperation runs one separator operation for a song with the standard service guard.
func stemOperation(store *uistate.AppStore, action string, op func(context.Context) error) {
	if store.Services != nil && store.Services.Separator != nil {
		store.Run(action, op)
	}
}

func separateOneSong(store *uistate.AppStore, song model.Song) {
	stemOperation(store, "Separate stems", func(ctx context.Context) error {
		_, err := store.Services.Separator.Separate(ctx, song.Hash)
		return err
	})
}

func upgradeSongToFourStem(store *uistate.AppStore, song model.Song) {
	stemOperation(store, "Upgrade to 4-stem", func(ctx context.Context) error {
		_, err := store.Services.Separator.UpgradeStems(ctx, song.Hash, false)
		return err
	})
}

func compressSongToTwoStem(store *uistate.AppStore, song model.Song) {
	stemOperation(store, "Compress to 2-stem", func(ctx context.Context) error {
		_, err := store.Services.Separator.DowngradeStems(ctx, song.Hash)
		return err
	})
}

func cancelSongSeparation(store *uistate.AppStore, song model.Song) {
	stemOperation(store, "Cancel separation", func(ctx context.Context) error { return store.Services.Separator.Cancel(ctx, song.Hash) })
}

func separateAllSongs(store *uistate.AppStore) {
	songs := filterSongs(store.Songs.Peek(), separable)
	ids := make([]string, 0, len(songs))
	for _, song := range songs {
		ids = append(ids, song.Hash)
	}
	separateSongs(store, ids)
}

func songCover(store *uistate.AppStore, theme uikit.Theme, song model.Song) {
	ui.Box().Style(s.Width(40), s.Height(40), s.NoShrink(true), s.Radius(6), s.BorderWidth(1), s.BorderColor(theme.Border.Alpha(0.82)),
		s.Background(theme.SurfaceMuted), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Children(func() {
		if bitmap := store.CoverBitmap(&song, model.CoverArtThumb); bitmap != nil {
			ui.Image(bitmap).Fit(ui.Cover).Style(s.Width(40), s.Height(40))
		} else {
			dot(8.125, theme.TextDimmer)
		}
	})
}

func songTitleRow(store *uistate.AppStore, theme uikit.Theme, song model.Song) {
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
		txt(displayTitle(song), 14, theme.Text, s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0.01), s.SingleLine(true), s.Ellipsis("…"))
		ui.Dynamic(func() {
			status, hasStatus := songSeparationStatus(store, song)
			if !hasStatus || status.State != model.SeparationCompleted {
				return
			}
			label, color := "2", theme.TextDim
			if status.StemPaths.Drums != nil {
				label, color = "4", theme.Accent
			}
			txt(label, 10, color, s.FontWeight(s.Semibold), s.LineHeight(1), s.Background(rowOverlay(theme)), s.Padding(2, 4), s.Radius(3.25), s.NoShrink(true)).Label(label + "-stem separated")
		})
	})
}

func songBatchProgress(store *uistate.AppStore, theme uikit.Theme, song model.Song) {
	ui.Dynamic(func() {
		status, hasStatus := songSeparationStatus(store, song)
		if !batchSeparationInProgress(store.BatchSeparation.Get()) || !hasStatus || status.State != model.SeparationRunning {
			return
		}
		uikit.ProgressBar(theme, float64(status.Percent)/100).Style(s.Width(s.Percent(100)), s.Height(3.25), s.Radius(9999), s.Margin(4.875, 0, 0, 0), s.NoShrink(true))
	})
}

func songMetaRow(store *uistate.AppStore, theme uikit.Theme, song model.Song) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6.5), s.MinWidth(0.01), s.NoShrink(true)).Children(func() {
		txt(displayArtist(song), 12, theme.TextDim, s.Grow(1), s.MinWidth(0.01), s.SingleLine(true), s.Ellipsis("…"))
		if badge := mediaGBadgeLabel(song); badge != "" {
			txt(badge, 9, theme.TextDim, s.FontWeight(s.Semibold), s.LineHeight(1), s.LetterSpacing(0.72), s.Background(rowOverlay(theme)), s.Padding(1, 4.875), s.Radius(3.25), s.NoShrink(true))
		}
		ui.Dynamic(func() {
			status, hasStatus := songSeparationStatus(store, song)
			percent := -1
			if hasStatus && status.State == model.SeparationRunning {
				percent = int(status.Percent)
			} else if upload, ok := store.RemoteSyncStatus.Get()[song.Hash]; ok && upload.State == model.UploadRunning {
				percent = int(upload.Percent)
			}
			if percent >= 0 {
				ui.Row().Style(s.Align(s.Center), s.Gap(3.25), s.NoShrink(true)).Children(func() {
					ui.Spinner().Style(s.Width(10), s.Height(10), s.TextColor(theme.TextDim))
					stat(theme, fmt.Sprintf("%d%%", percent))
				})
				return
			}
			stat(theme, formatDuration(song.DurationMS), s.NoShrink(true))
		})
	})
}

func songAction(store *uistate.AppStore, theme uikit.Theme, song model.Song) {
	status, hasStatus := songSeparationStatus(store, song)
	sepState := model.SeparationIdle
	if hasStatus {
		sepState = status.State
	}
	modelState := store.ModelBootstrap.Get().State
	modelPreparing := modelState == model.ModelBootstrapPending || modelState == model.ModelBootstrapDownloading
	switch sepState {
	case model.SeparationIdle:
		if song.IsSeparable() {
			songActionButton(theme, layersSVG, "Separate", theme.TextDim, modelPreparing, func() { separateOneSong(store, song) })
		}
	case model.SeparationRunning:
		if !batchSeparationInProgress(store.BatchSeparation.Get()) {
			songActionButton(theme, closeSVG, "Cancel separation", theme.TextDim, false, func() { cancelSongSeparation(store, song) })
		}
	case model.SeparationFailed:
		if song.IsSeparable() {
			songActionButton(theme, retrySVG, "Retry separation", theme.Destructive, false, func() { separateOneSong(store, song) })
		}
	}
}

func songRow(store *uistate.AppStore, theme uikit.Theme, song model.Song, r ui.ListRow, playlistTracks *ui.Signal[map[string][]string]) {
	row := r.Element().Label(displayTitle(song)).Style(s.Width(s.Percent(100)), s.Padding(6.5, 6.5), s.Radius(8), s.Cursor(s.CursorPointer), s.BorderWidth(1), s.TextColor(theme.Text),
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
			ui.Box().Style(s.Width(22.75), s.Height(22.75), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Dynamic(func() { songAction(store, theme, song) })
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

func resolveAlphabetIndex(index map[string]int, requested string) (int, bool) {
	if len(index) == 0 {
		return 0, false
	}
	if i, ok := index[requested]; ok {
		return i, true
	}
	buckets := strings.Split("ABCDEFGHIJKLMNOPQRSTUVWXYZ#", "")
	pos := slices.Index(buckets, requested)
	for d := 1; d < len(buckets); d++ {
		for _, try := range []int{pos + d, pos - d} {
			if try >= 0 && try < len(buckets) {
				if i, ok := index[buckets[try]]; ok {
					return i, true
				}
			}
		}
	}
	return 0, false
}

func emptyLibrary(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	return ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(9.75), s.Padding(26, 13), s.Grow(1)).Children(func() {
		uikit.Icon(uikit.IconMusic, 32).Style(s.TextColor(theme.TextDimmer))
		txt("No tracks yet", 12, theme.TextDim, s.TextAlign(s.Center))
		uikit.Button(theme, "Import Music", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Import Music", OnClick: func() { promptImport(store) }}).Style(
			s.Radius(4.875), s.BorderWidth(1), s.BorderColor(theme.BorderLight), s.Background(theme.Hover), s.Padding(3.25, 9.75),
			s.FontSize(12), s.FontWeight(s.Regular), s.TextColor(theme.Text), s.Hover(s.Background(theme.Active), s.TextColor(theme.Text)))
	})
}

func songList(store *uistate.AppStore, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string]) ui.Element {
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

	return ui.Row().Style(s.Grow(1), s.MinHeight(0.01), s.Width(s.Percent(100)), s.Position(s.Relative), s.Overflow(s.Clip)).Children(func() {
		list := ui.List(visible, func(song model.Song) string { return song.Hash }, func(song model.Song, r ui.ListRow) {
			songRow(store, theme, song, r, playlistTracks)
		})
		list.EstimatedRowHeight(68).Overscan(8).SelectMany(selected).OnActivate(func(song model.Song) { store.PlaySong(song.Hash) })
		list.Style(s.Grow(1), s.MinHeight(0.01), s.Width(s.Percent(100)), s.Height(s.Percent(100)), s.Gap(4),
			s.Dynamic(func() s.Attr {
				if showRail() {
					return s.Padding(0, 24, 0, 0)
				}
				return s.Padding(0)
			}),
		)

		activeLetter := ui.NewSignal("")
		ui.Column().Label("Alphabet rail").Hidden(func() bool { return !showRail() }).Style(
			s.Position(s.Absolute), s.Right(2), s.Top(6.5), s.Bottom(6.5), s.Width(22), s.NoShrink(true), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			for _, letter := range strings.Split("ABCDEFGHIJKLMNOPQRSTUVWXYZ#", "") {
				letter := letter
				ui.Button(letter).Label("Jump to "+letter).OnClick(func() {
					activeLetter.Set(letter)
					if i, ok := resolveAlphabetIndex(alphabetIndex(visible.Peek(), store.SortMode.Peek()), letter); ok {
						list.ScrollTo(i, s.Start)
					}
				}).Style(s.Width(22), s.Grow(1), s.MinHeight(0.01), s.Padding(0), s.BorderWidth(0), s.FontSize(9), s.LineHeight(1),
					s.Background(s.Transparent), s.TextColor(theme.TextDim), s.Hover(s.TextColor(theme.Text), s.Background(s.Transparent)),
					s.Dynamic(func() s.Attr {
						if activeLetter.Get() == letter {
							return s.Of(s.Background(theme.AccentSoft), s.TextColor(theme.Accent), s.Radius(theme.Radius.Pill))
						}
						return s.Of()
					}),
				)
			}
		})

		emptyLibrary(store, theme).Hidden(func() bool { return len(visible.Get()) != 0 }).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0))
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

func currentStemMode(store *uistate.AppStore) model.StemMode {
	if store.Services != nil && store.Services.Config != nil {
		cfg := store.Services.Config.Config()
		return (&cfg).EffectiveStemMode()
	}
	return model.StemModeFour
}

func batchFooterPlanFor(store *uistate.AppStore) batchFooterPlan {
	return planBatchFooter(store.Songs.Get(), store.SeparationProgress.Get(), store.HideBatchSeparate.Get(), store.HideUpgradeAll.Get(), currentStemMode(store), store.BatchSeparation.Get())
}

func batchActionButton(theme uikit.Theme, label, suffix string, onClick func()) ui.Element {
	return ui.Button("").Label(label).OnClick(onClick).Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Justify(s.Center), s.Gap(6.5), s.Padding(6.5, 9.75), s.Radius(12),
		s.TextColor(theme.Text), s.FontSize(13), s.Cursor(s.CursorPointer), controlSurface(theme),
		s.Hover(s.Background(rowOverlay(theme)), s.BorderColor(controlBorder(theme)), s.TextColor(theme.Text))).Children(func() {
		uikit.SvgIcon(layersSVG, 12)
		txt(label, 13, theme.Text, s.NoShrink(true))
		if suffix != "" {
			txt(suffix, 10, theme.TextDimmer, s.NoShrink(true))
		}
	})
}

func batchCompletionLabel(batch model.BatchSeparationStatus) string {
	label := fmt.Sprintf("Separation complete: %d done", batch.Completed)
	if batch.Skipped > 0 {
		label += fmt.Sprintf(", %d skipped", batch.Skipped)
	}
	if batch.Failed > 0 {
		label += fmt.Sprintf(", %d failed", batch.Failed)
	}
	return label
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

func batchFooter(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool {
		plan := batchFooterPlanFor(store)
		return !(plan.Hide && !plan.Running && !plan.Present)
	}, func() {
		ui.Box().Style(s.Width(s.Percent(100)), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.Border), s.Padding(9.75)).Children(func() {
			ui.Dynamic(func() {
				batch := store.BatchSeparation.Get()
				plan := batchFooterPlanFor(store)
				if plan.Present {
					label := batchCompletionLabel(batch)
					if plan.Running {
						label = fmt.Sprintf("Separating %d/%d", min(batch.Completed+1, batch.Total), batch.Total)
					}
					txt(label, 11, theme.TextDim, s.Width(s.Percent(100)), s.TextAlign(s.Center))
					return
				}
				if plan.ShowUpgrade {
					batchActionButton(theme, "Upgrade All to 4-stem", "", func() {
						store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogConfirmation, Confirmation: &uistate.ConfirmationDialog{
							Title: "Upgrade All Songs to 4-Stem", Message: "This will re-separate all songs using 4-stem mode. Disk space usage for stems will approximately double.",
							ConfirmLabel: "Upgrade All", CancelLabel: "Cancel", OnConfirm: func() {
								store.CloseDialog()
								separateAllSongs(store)
							},
						}})
					})
					return
				}
				suffix := "(4-stem)"
				if currentStemMode(store) == model.StemModeTwo {
					suffix = "(2-stem)"
				}
				batchActionButton(theme, "Separate All", suffix, func() { separateAllSongs(store) })
			})
		})
	})
}

func searchBox(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	return ui.Column().Style(s.Padding(9.75), s.NoShrink(true), s.Gap(3.25)).Children(func() {
		ui.Row().Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Overflow(s.Clip), s.Radius(14), controlSurface(theme)).Children(func() {
			uikit.Icon(uikit.IconSearch, 14).Style(s.TextColor(theme.TextDim), s.NoShrink(true), s.Margin(0, 0, 0, 9.75))
			field := uikit.TextField(theme, store.SearchQuery, "Search")
			field.Label("Search library")
			field.Style(s.Grow(1), s.MinWidth(0.01), s.Background(s.Transparent), s.BorderWidth(0), s.Radius(0), s.TextColor(theme.Text), s.FontSize(14), s.Padding(6.5, 9.75, 6.5, 5.5))
			field.OnSubmit(func() {
				if strings.TrimSpace(store.SearchQuery.Peek()) == "" || !hasSearchCapableSource(store.StreamingSources.Peek()) {
					return
				}
				activateContentView(store, uistate.ViewGlobalSearch, "", "")
			})
			seenFocusRequest := searchFocusRequest.Peek()
			ui.Watch(searchFocusRequest.Get, func(request, _ int) {
				if request != seenFocusRequest {
					seenFocusRequest = request
					field.Focus()
				}
			})
		})
		ui.Show(func() bool {
			return strings.TrimSpace(store.SearchQuery.Get()) != "" && hasSearchCapableSource(store.StreamingSources.Get())
		}, func() {
			ui.Button("").Label("Search online sources").OnClick(func() {
				activateContentView(store, uistate.ViewGlobalSearch, "", "")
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

func playlistHeader(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool { return store.ActivePlaylistID.Get() != "" }, func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6.5), s.Padding(6.5, 13), s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.Border.Alpha(0.86)), s.NoShrink(true)).Children(func() {
			ui.Button("").Label("Back to library").OnClick(func() { store.ActivePlaylistID.Set("") }).Style(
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

func librarySection(store *uistate.AppStore, theme uikit.Theme, libraryFilter *ui.Signal[string]) {
	ui.Dynamic(func() {
		if store.ActivePlaylistID.Get() != "" {
			return
		}
		navSection(false, func() {
			sectionLabel(theme, "LIBRARY")
			libraryActive := store.ActiveView.Get() == uistate.ViewLibrary && store.ActiveStreamingSourceID.Get() == "" && store.ActivePlaylistID.Get() == ""
			navRow(theme, folderSVG, theme.Accent, "All Tracks", fmt.Sprint(len(store.Songs.Get())), libraryActive && libraryFilter.Get() == "all", nil, func() {
				libraryFilter.Set("all")
				activateContentView(store, uistate.ViewLibrary, "", "")
			})
			separated := len(filterSongs(store.Songs.Get(), func(song model.Song) bool { return songSeparated(store, song) }))
			navRow(theme, checkCircleSVG, theme.Accent, "Separated", fmt.Sprint(separated), libraryActive && libraryFilter.Get() == "separated", nil, func() {
				libraryFilter.Set("separated")
				activateContentView(store, uistate.ViewLibrary, "", "")
			})
		})
	})
}

func sortSelector(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	sortSignal := ui.NewSignal(sortModeOption(store.SortMode.Peek()))
	updating := false
	update := func(apply func()) {
		if !updating {
			updating = true
			apply()
			updating = false
		}
	}
	ui.Watch(sortSignal.Get, func(option, _ string) { update(func() { setSortMode(store, option) }) })
	ui.Watch(func() string { return sortModeOption(store.SortMode.Get()) }, func(option, _ string) {
		if sortSignal.Peek() != option {
			update(func() { sortSignal.Set(option) })
		}
	})
	return uikit.Select(theme, sortSignal, []string{"Recently imported", "Title A–Z", "Artist A–Z"}).Style(
		s.Radius(8), s.Padding(1.625, 4.875), s.FontSize(11), s.TextColor(theme.Text), s.NoShrink(true), controlSurface(theme))
}

func localMusicSection(store *uistate.AppStore, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string]) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0.01), s.Overflow(s.Clip), s.Padding(0, 6.5), s.Margin(13, 0, 0, 0)).Children(func() {
		ui.Show(func() bool { return store.ActivePlaylistID.Get() == "" }, func() {
			ui.Row().Style(s.Align(s.Center), s.Padding(0, 6.5, 3.25, 6.5), s.NoShrink(true)).Children(func() {
				txt("LOCAL MUSIC", 11, theme.TextDim, s.FontWeight(s.Semibold), s.LetterSpacing(0.275), s.Grow(1))
				sortSelector(store, theme)
			})
		})
		songList(store, theme, playlistTracks, libraryFilter)
	})
}

// Sidebar renders the resizable library navigation column.
func Sidebar(store *uistate.AppStore) ui.Element {
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	playlistTracks := ui.NewSignalFunc(map[string][]string{}, nil)
	libraryFilter := ui.NewSignal("all")
	root := ui.Row().Label("Sidebar")
	root.Hidden(func() bool { return !store.SidebarOpen.Get() })
	root.Style(s.NoShrink(true), s.Height(s.Percent(100)), s.Background(theme.Sidebar), s.Position(s.Relative), s.Dynamic(func() s.Attr { return s.Width(float32(store.SidebarWidth.Get())) }))

	root.Children(func() {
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
			batchFooter(store, theme)
		})

		rail := ui.Box().Label("Resize sidebar").Focusable().Style(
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
				width = uistate.SidebarMinWidth
			case ui.KeyEnd:
				width = uistate.SidebarMaxWidth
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
