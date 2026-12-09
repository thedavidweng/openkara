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
	"github.com/thedavidweng/openkara/internal/config"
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

func lightTheme(theme uikit.Theme) bool { return theme.Name == "openkara-light" }

func sidebarControlBorder(theme uikit.Theme) style.Color {
	if lightTheme(theme) {
		return style.RGBA(29, 29, 31, 0.12)
	}
	return style.RGBA(255, 255, 255, 0.08)
}

func sidebarControlBG(theme uikit.Theme) style.Color {
	if lightTheme(theme) {
		return style.RGBA(29, 29, 31, 0.035)
	}
	return style.RGBA(255, 255, 255, 0.045)
}

func sidebarRowOverlay(theme uikit.Theme) style.Color {
	if lightTheme(theme) {
		return style.RGBA(0, 0, 0, 0.04)
	}
	return style.RGBA(255, 255, 255, 0.045)
}

func sectionLabel(theme uikit.Theme, label string) ui.Element {
	return ui.Text(label).Style(
		style.FontSize(11), style.FontWeight(style.Semibold), style.LetterSpacing(0.275),
		style.TextColor(theme.TextDim), style.Padding(0, 6.5, 3.25, 6.5),
	)
}

func navRow(theme uikit.Theme, icon *ui.SVG, iconColor style.Color, label string, count string, active bool, accessory func(), onClick func()) ui.Element {
	row := ui.Button("").Label(label).Focusable().Style(
		style.Width(style.Percent(100)), style.Align(style.Center), style.Justify(style.Start), style.Gap(6.5),
		style.Padding(4.875, 6.5), style.Radius(theme.Radius.SidebarItem), style.Cursor(style.CursorPointer),
		style.BorderWidth(1), style.FontSize(13), style.TextColor(theme.Text), style.NoShrink(true),
		style.Dynamic(func() style.Attr {
			if active {
				return style.Of(
					style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder),
					style.Shadow(style.BoxShadow{Spread: 1, Color: theme.SelectedBorder}),
				)
			}
			return style.Of(
				style.Background(style.Transparent), style.BorderColor(style.Transparent),
				style.Hover(style.Background(sidebarRowOverlay(theme))),
			)
		}),
	).OnClick(onClick)
	row.Children(func() {
		uikit.SvgIcon(icon, 14).Style(style.TextColor(iconColor), style.NoShrink(true))
		ui.Text(label).Style(style.FontSize(13), style.Grow(1), style.MinWidth(0.01), style.Ellipsis("…"), style.TextAlign(style.Start))
		if accessory != nil {
			accessory()
		} else if count != "" {
			ui.Text(count).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.FontFeatures("tnum"), style.NoShrink(true), style.Margin(0, 0, 0, 6.5))
		}
	})
	return row
}

func streamingSourceRows(store *uistate.AppStore, theme uikit.Theme) {
	ui.Dynamic(func() {
		if store.ActivePlaylistID.Get() != "" {
			return
		}
		sources := store.StreamingSources.Get()
		shown := youtubeEnabled(store)
		for _, source := range sources {
			if source.Enabled && source.InstalledVersion != nil && *source.InstalledVersion != "" {
				shown = true
				break
			}
		}
		if !shown {
			return
		}
		section := ui.Column().Style(style.NoShrink(true), style.Gap(1.625), style.Padding(0, 6.5), style.Margin(13, 0, 0, 0))
		section.Children(func() {
			sectionLabel(theme, "ONLINE SOURCES")
			for _, source := range sources {
				if !source.Enabled || source.InstalledVersion == nil || *source.InstalledVersion == "" {
					continue
				}
				source := source
				session, hasSession := store.StreamingSessions.Get()[source.SourceID]
				signedIn := hasSession && session.SignedIn && !session.Expired
				unavailable := !signedIn && (!source.Loaded || source.State != model.SourceReady)
				active := store.ActiveView.Get() == uistate.ViewStreaming && store.ActiveStreamingSourceID.Get() == source.SourceID
				accessory := func() {}
				if signedIn {
					accessory = func() {
						ui.Box().Style(style.Width(6.5), style.Height(6.5), style.Radius(9999), style.Background(theme.Success), style.NoShrink(true), style.Margin(0, 0, 0, 6.5))
					}
				} else if unavailable {
					accessory = func() {
						uikit.Icon(uikit.IconWarning, 13).Style(style.TextColor(theme.Warning), style.NoShrink(true), style.Margin(0, 0, 0, 6.5))
					}
				}
				navRow(theme, music2SVG, theme.Text, source.Name, "", active, accessory, func() {
					store.ActiveView.Set(uistate.ViewStreaming)
					store.ActiveStreamingSourceID.Set(source.SourceID)
					store.ActivePlaylistID.Set("")
					store.SettingsOpen.Set(false)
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
	section := ui.Column().Style(style.NoShrink(true), style.Gap(1.625), style.Padding(0, 6.5), style.Margin(13, 0, 0, 0))
	section.Children(func() {
		header := ui.Row().Style(style.Align(style.Center), style.Padding(0, 6.5, 3.25, 6.5), style.NoShrink(true))
		header.Children(func() {
			ui.Text("PLAYLISTS").Style(style.FontSize(11), style.FontWeight(style.Semibold), style.LetterSpacing(0.275), style.TextColor(theme.TextDim), style.Grow(1))
			create := ui.Button("+ New Playlist").Label("Create playlist").OnClick(func() { createPlaylistDialog(store, nil) })
			create.Style(
				style.MinHeight(19.5), style.Padding(0), style.BorderWidth(0), style.Background(style.Transparent),
				style.FontSize(11), style.TextColor(theme.Accent), style.Cursor(style.CursorPointer),
				style.Hover(style.TextColor(theme.AccentHover), style.Background(style.Transparent)),
				style.Pressed(style.TextColor(theme.AccentHover), style.Background(style.Transparent)),
			)
		})
		ui.Dynamic(func() {
			playlists := store.Playlists.Get()
			if len(playlists) == 0 {
				ui.Text("No playlists").Style(style.FontSize(11), style.TextColor(theme.TextDim), style.Padding(3.25, 6.5, 3.25, 6.5))
				return
			}
			for _, playlist := range playlists {
				playlist := playlist
				navRow(theme, listMusicSVG, theme.TextDim, playlist.Name, fmt.Sprint(playlist.SongCount), store.ActivePlaylistID.Get() == playlist.ID, nil, func() {
					store.ActiveView.Set(uistate.ViewLibrary)
					store.ActiveStreamingSourceID.Set("")
					store.ActivePlaylistID.Set(playlist.ID)
					store.SettingsOpen.Set(false)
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
	"mandarin", "cantonese", "japanese", "korean", "cyrillic", "thai", "devanagari",
	"gujarati", "gurmukhi", "telugu", "kannada", "odia", "tamil",
}

func songsForContext(store *uistate.AppStore, ids []string, fallback model.Song) []model.Song {
	byID := make(map[string]model.Song, len(store.Songs.Peek())+1)
	for _, song := range store.Songs.Peek() {
		byID[song.Hash] = song
	}
	byID[fallback.Hash] = fallback
	out := make([]model.Song, 0, len(ids))
	for _, id := range ids {
		if song, ok := byID[id]; ok {
			out = append(out, song)
		}
	}
	return out
}

func songSupportsInstrumentalFlag(song model.Song) bool { return !song.IsMediaG() }

func instrumentalState(songs []model.Song) string {
	supported := 0
	instrumental := 0
	for _, song := range songs {
		if !songSupportsInstrumentalFlag(song) {
			continue
		}
		supported++
		if song.Instrumental {
			instrumental++
		}
	}
	switch {
	case supported == 0 || instrumental == 0:
		return "unchecked"
	case instrumental == supported:
		return "checked"
	default:
		return "mixed"
	}
}

func sharedSongLanguage(songs []model.Song) *string {
	if len(songs) == 0 {
		return nil
	}
	first := songs[0].Language
	for _, song := range songs[1:] {
		if (song.Language == nil) != (first == nil) || (song.Language != nil && first != nil && *song.Language != *first) {
			return nil
		}
	}
	return first
}

func playlistMembership(ids []string, tracks map[string][]string, playlistID string) string {
	if len(ids) == 0 {
		return "unchecked"
	}
	set := make(map[string]bool, len(tracks[playlistID]))
	for _, id := range tracks[playlistID] {
		set[id] = true
	}
	matched := 0
	for _, id := range ids {
		if set[id] {
			matched++
		}
	}
	if matched == 0 {
		return "unchecked"
	}
	if matched == len(ids) {
		return "checked"
	}
	return "mixed"
}

func setSongsInstrumental(store *uistate.AppStore, ids []string, value bool) {
	if len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Set instrumental", func(ctx context.Context) error {
		for _, id := range ids {
			if err := store.Services.Library.SetSongInstrumental(ctx, id, value); err != nil {
				return err
			}
		}
		store.RefreshLibrary()
		return nil
	})
}

func setSongsLanguage(store *uistate.AppStore, ids []string, language *string) {
	if len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Set lyrics language", func(ctx context.Context) error {
		for _, id := range ids {
			if err := store.Services.Library.SetSongLanguage(ctx, id, language); err != nil {
				return err
			}
		}
		store.RefreshLibrary()
		return nil
	})
}

func extractEmbeddedCoverArt(store *uistate.AppStore, ids []string) {
	if len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	extractor, ok := store.Services.Library.(embeddedCoverExtractor)
	if !ok {
		return
	}
	store.Run("Extract embedded cover art", func(ctx context.Context) error {
		for _, id := range ids {
			if _, err := extractor.ExtractEmbeddedCoverArt(ctx, id); err != nil {
				return err
			}
		}
		store.RefreshLibrary()
		return nil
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
			item := sub.Item(playlist.Name).Checked(membership == "checked")
			item.OnClick(func() { changePlaylistSongs(store, playlist.ID, ids, membership == "checked", playlistTracks) })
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
			checked := shared != nil && *shared == language
			sub.Item(tr(store, "library.language_"+language)).Checked(checked).OnClick(func() {
				value := language
				setSongsLanguage(store, ids, &value)
			})
		}
	})
}

func songContextMenu(store *uistate.AppStore, song model.Song, playlistTracks *ui.Signal[map[string][]string]) func(*ui.Menu) {
	return func(m *ui.Menu) {
		ids := selectedSongIDs(store)
		if !slices.Contains(ids, song.Hash) {
			ids = []string{song.Hash}
		}
		ids = songIDsInLibraryOrder(store, ids)
		songs := songsForContext(store, ids, song)
		multi := len(ids) > 1 && slices.Contains(store.SelectedSongIDs.Peek(), song.Hash)
		count := len(ids)
		activePlaylistID := store.ActivePlaylistID.Peek()

		if multi {
			m.Item(tr(store, "library.queueAllSelected", map[string]any{"count": count})).OnClick(func() { queueSongs(store, ids, false) })
			addToPlaylistMenu(store, m, ids, playlistTracks)
			instrumentalIDs := make([]string, 0, len(songs))
			for _, candidate := range songs {
				if songSupportsInstrumentalFlag(candidate) {
					instrumentalIDs = append(instrumentalIDs, candidate.Hash)
				}
			}
			if len(instrumentalIDs) != 0 {
				state := instrumentalState(songs)
				m.Item(tr(store, "library.markInstrumentalSelected", map[string]any{"count": count})).Checked(state == "checked").OnClick(func() {
					setSongsInstrumental(store, instrumentalIDs, state != "checked")
				})
			}
			separable := false
			for _, candidate := range songs {
				if candidate.IsSeparable() {
					separable = true
					break
				}
			}
			if separable {
				m.Item(tr(store, "library.separateAllSelected", map[string]any{"count": count})).OnClick(func() { separateSongs(store, ids) })
			}
			lyricsLanguageMenu(store, m, ids, songs)
			m.Item(tr(store, "library.extractEmbeddedCoverArtSelected", map[string]any{"count": count})).OnClick(func() { extractEmbeddedCoverArt(store, ids) })
			if activePlaylistID != "" {
				m.Item(tr(store, "playlist.removeFromPlaylist")).OnClick(func() { changePlaylistSongs(store, activePlaylistID, ids, true, playlistTracks) })
			}
			m.Item(tr(store, "library.deleteSelected", map[string]any{"count": count})).Danger().OnClick(func() { deleteSongs(store, ids) })
			return
		}

		m.Item(tr(store, "library.playNow")).OnClick(func() { store.PlaySong(song.Hash) })
		m.Item(tr(store, "library.playNext")).OnClick(func() { queueSongs(store, []string{song.Hash}, true) })
		m.Item(tr(store, "library.addToQueue")).OnClick(func() { queueSongs(store, []string{song.Hash}, false) })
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
		m.Item(tr(store, "library.extractEmbeddedCoverArt")).OnClick(func() { extractEmbeddedCoverArt(store, []string{song.Hash}) })
		if !song.IsMediaGZip() {
			m.Item(tr(store, "library.extractEmbeddedLyrics")).OnClick(func() { extractEmbeddedLyrics(store, song) })
		}
		m.Item(tr(store, "library.fetchLyricsOnline")).OnClick(func() { fetchLyricsOnline(store, song) })
		lyricsLanguageMenu(store, m, []string{song.Hash}, songs)
		m.Item(tr(store, "library.editInfo")).OnClick(func() {
			store.SelectedSongIDs.Set([]string{song.Hash})
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSongEdit, SongEdit: &uistate.SongEditDialog{Song: song}})
		})
		m.Item(tr(store, "library.properties")).OnClick(func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSongProperties, SongProperties: &uistate.SongPropertiesDialog{SongID: song.Hash}})
		})
		m.Item(tr(store, "library.revealSongFile")).Disabled(song.FilePath == nil || *song.FilePath == "").OnClick(func() {
			if store.Services == nil || store.Services.Library == nil {
				return
			}
			store.Run("Reveal song file", func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, song.Hash) })
		})
		m.Item(tr(store, "library.revealStems")).Disabled(!songSeparated(store, song)).OnClick(func() { revealStems(store, song) })
		if activePlaylistID != "" {
			m.Item(tr(store, "playlist.removeFromPlaylist")).OnClick(func() { changePlaylistSongs(store, activePlaylistID, []string{song.Hash}, true, playlistTracks) })
		}
		m.Item(tr(store, "library.delete")).Danger().OnClick(func() { deleteSongs(store, []string{song.Hash}) })
	}
}

func batchSeparationInProgress(batch model.BatchSeparationStatus) bool {
	return batch.Total > 0 && batch.Completed+batch.Skipped+batch.Failed < batch.Total
}

func songSeparationStatus(store *uistate.AppStore, song model.Song) (model.SeparationStatus, bool) {
	status, ok := store.SeparationProgress.Get()[song.Hash]
	if !ok && song.IsRemoteStems() {
		return model.SeparationStatus{SongID: song.Hash, State: model.SeparationCompleted, Percent: 100}, true
	}
	return status, ok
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

func songActionButton(theme uikit.Theme, svg *ui.SVG, label string, color style.Color, disabled bool, onClick func()) ui.Element {
	button := ui.Button("").Label(label).Tooltip(label)
	if disabled {
		button.Disabled(true)
	}
	if onClick != nil {
		button.OnClick(onClick)
	}
	button.Style(
		style.Width(22.75), style.MinWidth(22.75), style.Height(22.75), style.MinHeight(22.75), style.Padding(0), style.Gap(0),
		style.Radius(4.875), style.BorderWidth(1), style.BorderColor(sidebarControlBorder(theme)), style.Background(sidebarControlBG(theme)),
		style.TextColor(color), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Hover(style.Background(theme.SelectedBg), style.TextColor(theme.Text)),
		style.Pressed(style.Background(theme.SelectedBg), style.TextColor(theme.Text)),
	)
	button.Children(func() { uikit.SvgIcon(svg, 13) })
	return button
}

func separateOneSong(store *uistate.AppStore, song model.Song) {
	if store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run("Separate stems", func(ctx context.Context) error {
		_, err := store.Services.Separator.Separate(ctx, song.Hash)
		return err
	})
}

func upgradeSongToFourStem(store *uistate.AppStore, song model.Song) {
	if store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run("Upgrade to 4-stem", func(ctx context.Context) error {
		_, err := store.Services.Separator.UpgradeStems(ctx, song.Hash, false)
		return err
	})
}

func compressSongToTwoStem(store *uistate.AppStore, song model.Song) {
	if store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run("Compress to 2-stem", func(ctx context.Context) error {
		_, err := store.Services.Separator.DowngradeStems(ctx, song.Hash)
		return err
	})
}

func cancelSongSeparation(store *uistate.AppStore, song model.Song) {
	if store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run("Cancel separation", func(ctx context.Context) error {
		return store.Services.Separator.Cancel(ctx, song.Hash)
	})
}

func separateAllSongs(store *uistate.AppStore) {
	ids := make([]string, 0, len(store.Songs.Peek()))
	for _, song := range store.Songs.Peek() {
		if song.IsSeparable() {
			ids = append(ids, song.Hash)
		}
	}
	separateSongs(store, ids)
}

func songRow(store *uistate.AppStore, theme uikit.Theme, song model.Song, r ui.ListRow, playlistTracks *ui.Signal[map[string][]string]) {
	row := r.Element().Label(displayTitle(song)).Style(
		style.Width(style.Percent(100)),
		style.Padding(6.5, 6.5), style.Radius(8), style.Cursor(style.CursorPointer), style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			selected := slices.Contains(store.SelectedSongIDs.Get(), song.Hash)
			playback := store.Playback.Get()
			current := playback.SongID != nil && *playback.SongID == song.Hash
			if selected || current {
				return style.Of(
					style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder), style.TextColor(theme.Text),
					style.Shadow(style.BoxShadow{Spread: 1, Color: theme.SelectedBorder}),
				)
			}
			return style.Of(
				style.Background(style.Transparent), style.BorderColor(style.Transparent), style.TextColor(theme.Text),
				style.Hover(style.Background(sidebarRowOverlay(theme))),
			)
		}),
	)
	attachContextMenu(row, songContextMenu(store, song, playlistTracks))
	row.Children(func() {
		content := ui.Row().Style(style.Width(style.Percent(100)), style.Align(style.Center), style.Gap(8.125))
		content.Children(func() {
			cover := ui.Box().Style(
				style.Width(40), style.Height(40), style.NoShrink(true), style.Radius(6),
				style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.82)), style.Background(theme.SurfaceMuted),
				style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip),
			)
			cover.Children(func() {
				if bitmap := coverBitmap(song); bitmap != nil {
					ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(40), style.Height(40))
				} else {
					ui.Box().Style(style.Width(8.125), style.Height(8.125), style.Radius(9999), style.Background(theme.TextDimmer))
				}
			})

			texts := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Justify(style.Center), style.Gap(1))
			texts.Children(func() {
				titleRow := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(4.875), style.MinWidth(0.01), style.NoShrink(true))
				titleRow.Children(func() {
					ui.Dynamic(func() {
						playback := store.Playback.Get()
						current := playback.SongID != nil && *playback.SongID == song.Hash
						switch {
						case current && playback.IsPlaying:
							ui.Box().Style(style.Width(4.875), style.Height(4.875), style.Radius(9999), style.Background(theme.Accent), style.NoShrink(true))
						case current && playback.State == model.PlaybackLoading:
							ui.Spinner().Style(style.Width(10), style.Height(10), style.TextColor(theme.TextDim), style.NoShrink(true))
						}
					})
					ui.Text(displayTitle(song)).Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.Grow(1), style.MinWidth(0.01), style.SingleLine(true), style.Ellipsis("…"))
					ui.Dynamic(func() {
						status, hasStatus := songSeparationStatus(store, song)
						if hasStatus && status.State == model.SeparationCompleted {
							label, color := "2", theme.TextDim
							if status.StemPaths.Drums != nil {
								label, color = "4", theme.Accent
							}
							badge := ui.Row().Label(label+"-stem separated").Style(style.Width(16.25), style.Height(16.25), style.Radius(3.25), style.Background(sidebarRowOverlay(theme)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
							badge.Children(func() {
								ui.Text(label).Style(style.FontSize(10), style.FontWeight(style.Semibold), style.LineHeight(1), style.TextColor(color))
							})
						}
					})
				})

				ui.Dynamic(func() {
					status, hasStatus := songSeparationStatus(store, song)
					batch := store.BatchSeparation.Get()
					if !(batchSeparationInProgress(batch) && hasStatus && status.State == model.SeparationRunning) {
						return
					}
					progress := ui.Box().Style(style.Margin(4.875, 0, 0, 0), style.NoShrink(true))
					progress.Children(func() {
						uikit.ProgressBar(theme, float64(status.Percent)/100).Style(style.Width(style.Percent(100)), style.Height(3.25), style.Radius(9999))
					})
				})

				metaRow := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6.5), style.MinWidth(0.01), style.NoShrink(true))
				metaRow.Children(func() {
					ui.Text(displayArtist(song)).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Grow(1), style.MinWidth(0.01), style.SingleLine(true), style.Ellipsis("…"))
					if badge := mediaGBadgeLabel(song); badge != "" {
						media := ui.Row().Style(style.Height(14), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Padding(0, 4.875), style.Radius(3.25), style.Background(sidebarRowOverlay(theme)))
						media.Children(func() {
							ui.Text(badge).Style(style.FontSize(9), style.FontWeight(style.Semibold), style.LineHeight(1), style.LetterSpacing(0.72), style.TextColor(theme.TextDim))
						})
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
							progress := ui.Row().Style(style.Align(style.Center), style.Gap(3.25), style.NoShrink(true))
							progress.Children(func() {
								ui.Spinner().Style(style.Width(10), style.Height(10), style.TextColor(theme.TextDim))
								ui.Text(fmt.Sprintf("%d%%", percent)).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.FontFeatures("tnum"))
							})
							return
						}
						ui.Text(formatDuration(song.DurationMS)).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.FontFeatures("tnum"), style.NoShrink(true))
					})
				})
			})

			actionSlot := ui.Box().Style(style.Width(22.75), style.Height(22.75), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center))
			actionSlot.Children(func() {
				ui.Dynamic(func() {
					status, hasStatus := songSeparationStatus(store, song)
					sepState := model.SeparationIdle
					if hasStatus {
						sepState = status.State
					}
					canSeparate := song.IsSeparable()
					modelState := store.ModelBootstrap.Get().State
					modelPreparing := modelState == model.ModelBootstrapPending || modelState == model.ModelBootstrapDownloading
					switch sepState {
					case model.SeparationIdle:
						if canSeparate {
							songActionButton(theme, layersSVG, "Separate", theme.TextDim, modelPreparing, func() { separateOneSong(store, song) })
						}
					case model.SeparationRunning:
						if !batchSeparationInProgress(store.BatchSeparation.Get()) {
							songActionButton(theme, closeSVG, "Cancel separation", theme.TextDim, false, func() { cancelSongSeparation(store, song) })
						}
					case model.SeparationCompleted:
					case model.SeparationFailed:
						if canSeparate {
							songActionButton(theme, retrySVG, "Retry separation", theme.Destructive, false, func() { separateOneSong(store, song) })
						}
					}
				})
			})
		})
	})
}

var retrySVG = shellSVG(`<path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/>`)

func orderedPlaylistSongs(songs []model.Song, ids []string) []model.Song {
	byHash := make(map[string]model.Song, len(songs))
	for _, song := range songs {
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
		if pos+d < len(buckets) {
			if i, ok := index[buckets[pos+d]]; ok {
				return i, true
			}
		}
		if pos-d >= 0 {
			if i, ok := index[buckets[pos-d]]; ok {
				return i, true
			}
		}
	}
	return 0, false
}

func emptyLibrary(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	empty := ui.Column().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(9.75), style.Padding(26, 13), style.Grow(1))
	empty.Children(func() {
		uikit.Icon(uikit.IconMusic, 32).Style(style.TextColor(theme.TextDimmer))
		ui.Text("No tracks yet").Style(style.FontSize(12), style.TextColor(theme.TextDim), style.TextAlign(style.Center))
		button := uikit.Button(theme, "Import Music", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Import Music", OnClick: func() { promptImport(store) }})
		button.Style(
			style.Radius(4.875), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Background(theme.Hover),
			style.Padding(3.25, 9.75), style.FontSize(12), style.FontWeight(style.Regular), style.TextColor(theme.Text),
			style.Hover(style.Background(theme.Active), style.TextColor(theme.Text)),
		)
	})
	return empty
}

func songList(store *uistate.AppStore, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string]) ui.Element {
	visible := ui.NewMemoFunc(func() []model.Song {
		songs := store.Songs.Get()
		playlistID := store.ActivePlaylistID.Get()
		if playlistID != "" {
			songs = orderedPlaylistSongs(songs, playlistTracks.Get()[playlistID])
			filtered := make([]model.Song, 0, len(songs))
			for _, song := range songs {
				if songMatchesQuery(song, store.SearchQuery.Get()) {
					filtered = append(filtered, song)
				}
			}
			return filtered
		} else if libraryFilter.Get() == "separated" {
			filtered := make([]model.Song, 0, len(songs))
			for _, song := range songs {
				if songSeparated(store, song) {
					filtered = append(filtered, song)
				}
			}
			songs = filtered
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

	viewport := ui.Current().Size()
	showRail := func() bool {
		return store.ActivePlaylistID.Get() == "" && len(visible.Get()) > 0 && railSortMode(store.SortMode.Get()) != "" && viewport.Get().Width >= 600
	}

	wrap := ui.Row().Style(style.Grow(1), style.MinHeight(0.01), style.Width(style.Percent(100)), style.Position(style.Relative), style.Overflow(style.Clip))
	wrap.Children(func() {
		list := ui.List(visible, func(song model.Song) string { return song.Hash }, func(song model.Song, r ui.ListRow) {
			songRow(store, theme, song, r, playlistTracks)
		})
		list.EstimatedRowHeight(68).Overscan(8).SelectMany(selected).OnActivate(func(song model.Song) { store.PlaySong(song.Hash) })
		list.Style(
			style.Grow(1), style.MinHeight(0.01), style.Width(style.Percent(100)), style.Height(style.Percent(100)), style.Gap(4),
			style.Dynamic(func() style.Attr {
				if showRail() {
					return style.Padding(0, 24, 0, 0)
				}
				return style.Padding(0)
			}),
		)

		activeLetter := ui.NewSignal("")
		rail := ui.Column().Label("Alphabet rail").Hidden(func() bool { return !showRail() }).Style(
			style.Position(style.Absolute), style.Right(2), style.Top(6.5), style.Bottom(6.5), style.Width(22),
			style.NoShrink(true), style.Align(style.Center), style.Overflow(style.Clip),
		)
		rail.Children(func() {
			for _, letter := range strings.Split("ABCDEFGHIJKLMNOPQRSTUVWXYZ#", "") {
				letter := letter
				button := ui.Button(letter).Label("Jump to "+letter).Style(
					style.Width(22), style.Grow(1), style.MinHeight(0.01), style.Padding(0), style.BorderWidth(0),
					style.FontSize(9), style.LineHeight(1), style.Background(style.Transparent), style.TextColor(theme.TextDim),
					style.Hover(style.TextColor(theme.Text), style.Background(style.Transparent)),
				)
				button.OnClick(func() {
					activeLetter.Set(letter)
					idx := alphabetIndex(visible.Peek(), store.SortMode.Peek())
					if i, ok := resolveAlphabetIndex(idx, letter); ok {
						list.ScrollTo(i, style.Start)
					}
				})
				button.Style(style.Dynamic(func() style.Attr {
					if activeLetter.Get() == letter {
						return style.Of(style.Background(theme.AccentSoft), style.TextColor(theme.Accent), style.Radius(theme.Radius.Pill))
					}
					return style.Of()
				}))
			}
		})

		empty := emptyLibrary(store, theme)
		empty.Hidden(func() bool { return len(visible.Get()) != 0 })
		empty.Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0))
	})
	return wrap
}

type batchFooterPlan struct {
	Hide        bool
	Running     bool
	Present     bool
	ShowUpgrade bool
}

func planBatchFooter(songs []model.Song, statuses map[string]model.SeparationStatus, hideBatch, hideUpgrade bool, stemMode model.StemMode, batch model.BatchSeparationStatus) batchFooterPlan {
	separable := make([]model.Song, 0, len(songs))
	for _, song := range songs {
		if song.IsSeparable() {
			separable = append(separable, song)
		}
	}
	allSeparated := len(separable) > 0
	for _, song := range separable {
		status, ok := statuses[song.Hash]
		if !ok && song.IsRemoteStems() {
			status, ok = model.SeparationStatus{State: model.SeparationCompleted}, true
		}
		if !ok || (status.State != model.SeparationCompleted && status.State != model.SeparationRunning) {
			allSeparated = false
			break
		}
	}
	allMatchCurrentMode := allSeparated
	if allSeparated {
		for _, song := range separable {
			status, ok := statuses[song.Hash]
			if !ok && song.IsRemoteStems() {
				status, ok = model.SeparationStatus{State: model.SeparationCompleted}, true
			}
			if !ok {
				allMatchCurrentMode = false
				break
			}
			if status.State == model.SeparationRunning {
				continue
			}
			if status.State != model.SeparationCompleted || (stemMode == model.StemModeFour && status.StemPaths.Drums == nil) {
				allMatchCurrentMode = false
				break
			}
		}
	}
	needsUpgrade := allSeparated && !allMatchCurrentMode && stemMode == model.StemModeFour
	plan := batchFooterPlan{
		Running:     batchSeparationInProgress(batch),
		Present:     batch.Total > 0,
		ShowUpgrade: needsUpgrade && !hideUpgrade,
	}
	plan.Hide = hideBatch || len(separable) == 0 || (allSeparated && allMatchCurrentMode) || (needsUpgrade && hideUpgrade)
	return plan
}

func currentStemMode(store *uistate.AppStore) model.StemMode {
	if store.Services != nil && store.Services.Config != nil {
		cfg := store.Services.Config.Config()
		return (&cfg).EffectiveStemMode()
	}
	return model.StemModeFour
}

func batchActionButton(theme uikit.Theme, label, suffix string, onClick func()) ui.Element {
	button := ui.Button("").Label(label).OnClick(onClick)
	button.Style(
		style.Width(style.Percent(100)), style.Align(style.Center), style.Justify(style.Center), style.Gap(6.5),
		style.Padding(6.5, 9.75), style.Radius(12), style.BorderWidth(1), style.BorderColor(sidebarControlBorder(theme)),
		style.Background(sidebarControlBG(theme)), style.TextColor(theme.Text), style.FontSize(13), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(sidebarRowOverlay(theme)), style.BorderColor(sidebarControlBorder(theme)), style.TextColor(theme.Text)),
	)
	button.Children(func() {
		uikit.SvgIcon(layersSVG, 12)
		ui.Text(label).Style(style.FontSize(13), style.TextColor(theme.Text), style.NoShrink(true))
		if suffix != "" {
			ui.Text(suffix).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.NoShrink(true))
		}
	})
	return button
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

func batchFooter(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool {
		plan := planBatchFooter(store.Songs.Get(), store.SeparationProgress.Get(), store.HideBatchSeparate.Get(), store.HideUpgradeAll.Get(), currentStemMode(store), store.BatchSeparation.Get())
		return !(plan.Hide && !plan.Running && !plan.Present)
	}, func() {
		footer := ui.Box().Style(style.Width(style.Percent(100)), style.NoShrink(true), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.Padding(9.75, 9.75))
		footer.Children(func() {
			ui.Dynamic(func() {
				batch := store.BatchSeparation.Get()
				plan := planBatchFooter(store.Songs.Get(), store.SeparationProgress.Get(), store.HideBatchSeparate.Get(), store.HideUpgradeAll.Get(), currentStemMode(store), batch)
				if plan.Present {
					if plan.Running {
						current := min(batch.Completed+1, batch.Total)
						ui.Text(fmt.Sprintf("Separating %d/%d", current, batch.Total)).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.Width(style.Percent(100)), style.TextAlign(style.Center))
					} else {
						ui.Text(batchCompletionLabel(batch)).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.Width(style.Percent(100)), style.TextAlign(style.Center))
					}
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
	wrap := ui.Column().Style(style.Padding(9.75, 9.75, 9.75, 9.75), style.NoShrink(true), style.Gap(3.25))
	wrap.Children(func() {
		box := ui.Row().Style(
			style.Width(style.Percent(100)), style.Align(style.Center), style.Overflow(style.Clip), style.Radius(14),
			style.BorderWidth(1), style.BorderColor(sidebarControlBorder(theme)), style.Background(sidebarControlBG(theme)),
		)
		box.Children(func() {
			uikit.Icon(uikit.IconSearch, 14).Style(style.TextColor(theme.TextDim), style.NoShrink(true), style.Margin(0, 0, 0, 9.75))
			field := uikit.TextField(theme, store.SearchQuery, "Search")
			field.Label("Search library")
			field.Style(
				style.Grow(1), style.MinWidth(0.01), style.Background(style.Transparent), style.BorderWidth(0), style.Radius(0),
				style.TextColor(theme.Text), style.FontSize(14), style.Padding(6.5, 9.75, 6.5, 5.5),
			)
			field.OnSubmit(func() {
				query := strings.TrimSpace(store.SearchQuery.Peek())
				if query == "" {
					return
				}
				for _, source := range store.StreamingSources.Peek() {
					if searchCapableSource(source) {
						store.ActiveView.Set(uistate.ViewGlobalSearch)
						store.ActivePlaylistID.Set("")
						store.SettingsOpen.Set(false)
						return
					}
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
		ui.Show(func() bool {
			query := strings.TrimSpace(store.SearchQuery.Get())
			if query == "" {
				return false
			}
			for _, source := range store.StreamingSources.Get() {
				if searchCapableSource(source) {
					return true
				}
			}
			return false
		}, func() {
			button := ui.Button("").Label("Search online sources").OnClick(func() {
				store.ActiveView.Set(uistate.ViewGlobalSearch)
				store.ActivePlaylistID.Set("")
				store.SettingsOpen.Set(false)
			})
			button.Style(
				style.Width(style.Percent(100)), style.MinHeight(22.75), style.Align(style.Center), style.Justify(style.Start), style.Gap(6.5),
				style.Padding(3.25, 6.5), style.Radius(theme.Radius.SidebarItem), style.BorderWidth(1), style.BorderColor(style.Transparent),
				style.Background(style.Transparent), style.TextColor(theme.Text), style.FontSize(12), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(sidebarRowOverlay(theme)), style.TextColor(theme.Text)),
			)
			button.Children(func() {
				uikit.SvgIcon(globeSVG, 13).Style(style.TextColor(theme.Accent), style.NoShrink(true))
				ui.Text(func() string {
					return fmt.Sprintf("Search online sources for “%s”", strings.TrimSpace(store.SearchQuery.Get()))
				}).Style(style.FontSize(12), style.TextColor(theme.Text), style.Ellipsis("…"), style.TextAlign(style.Start))
			})
		})
	})
	return wrap
}

func playlistHeader(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool { return store.ActivePlaylistID.Get() != "" }, func() {
		header := ui.Row().Style(style.Align(style.Center), style.Gap(6.5), style.Padding(6.5, 13), style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border.Alpha(0.86)), style.NoShrink(true))
		header.Children(func() {
			back := ui.Button("").Label("Back to library").OnClick(func() { store.ActivePlaylistID.Set("") })
			back.Style(style.Width(20), style.Height(20), style.Padding(0), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDim), style.Cursor(style.CursorPointer), style.Hover(style.TextColor(theme.ControlPrimary), style.Background(style.Transparent)))
			back.Children(func() { uikit.SvgIcon(arrowLeftSVG, 14) })
			ui.Text(func() string {
				playlistID := store.ActivePlaylistID.Get()
				for _, playlist := range store.Playlists.Get() {
					if playlist.ID == playlistID {
						return playlist.Name
					}
				}
				return "Playlist"
			}).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.ControlPrimary), style.Grow(1), style.MinWidth(0.01), style.Ellipsis("…"))
		})
	})
}

func librarySection(store *uistate.AppStore, theme uikit.Theme, libraryFilter *ui.Signal[string]) {
	ui.Dynamic(func() {
		if store.ActivePlaylistID.Get() != "" {
			return
		}
		section := ui.Column().Style(style.NoShrink(true), style.Gap(1.625), style.Padding(0, 6.5))
		section.Children(func() {
			sectionLabel(theme, "LIBRARY")
			libraryActive := store.ActiveView.Get() == uistate.ViewLibrary && store.ActiveStreamingSourceID.Get() == "" && store.ActivePlaylistID.Get() == ""
			navRow(theme, folderSVG, theme.Accent, "All Tracks", fmt.Sprint(len(store.Songs.Get())), libraryActive && libraryFilter.Get() == "all", nil, func() {
				libraryFilter.Set("all")
				store.ActiveView.Set(uistate.ViewLibrary)
				store.ActiveStreamingSourceID.Set("")
				store.ActivePlaylistID.Set("")
				store.SettingsOpen.Set(false)
			})
			separated := 0
			for _, song := range store.Songs.Get() {
				if songSeparated(store, song) {
					separated++
				}
			}
			navRow(theme, checkCircleSVG, theme.Accent, "Separated", fmt.Sprint(separated), libraryActive && libraryFilter.Get() == "separated", nil, func() {
				libraryFilter.Set("separated")
				store.ActiveView.Set(uistate.ViewLibrary)
				store.ActiveStreamingSourceID.Set("")
				store.ActivePlaylistID.Set("")
				store.SettingsOpen.Set(false)
			})
		})
	})
}

func sortSelector(store *uistate.AppStore, theme uikit.Theme) ui.Element {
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
	return uikit.Select(theme, sortSignal, []string{"Recently imported", "Title A–Z", "Artist A–Z"}).Style(
		style.Radius(8), style.BorderWidth(1), style.BorderColor(sidebarControlBorder(theme)), style.Background(sidebarControlBG(theme)),
		style.Padding(1.625, 4.875), style.FontSize(11), style.TextColor(theme.Text), style.NoShrink(true),
	)
}

func localMusicSection(store *uistate.AppStore, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string]) {
	section := ui.Column().Style(style.Grow(1), style.MinHeight(0.01), style.Overflow(style.Clip), style.Padding(0, 6.5), style.Margin(13, 0, 0, 0))
	section.Children(func() {
		ui.Show(func() bool { return store.ActivePlaylistID.Get() == "" }, func() {
			header := ui.Row().Style(style.Align(style.Center), style.Padding(0, 6.5, 3.25, 6.5), style.NoShrink(true))
			header.Children(func() {
				ui.Text("LOCAL MUSIC").Style(style.FontSize(11), style.FontWeight(style.Semibold), style.LetterSpacing(0.275), style.TextColor(theme.TextDim), style.Grow(1))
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
	root.Style(
		style.NoShrink(true), style.Height(style.Percent(100)), style.Background(theme.Sidebar), style.Position(style.Relative),
		style.Dynamic(func() style.Attr { return style.Width(float32(store.SidebarWidth.Get())) }),
	)

	root.Children(func() {
		ui.Watch(func() string {
			ids := make([]string, 0, len(store.Playlists.Get()))
			for _, playlist := range store.Playlists.Get() {
				ids = append(ids, playlist.ID)
			}
			return strings.Join(ids, "|")
		}, func(string, string) { loadAllPlaylistTracks(store, playlistTracks) })
		content := ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Height(style.Percent(100)))
		content.Children(func() {
			searchBox(store, theme)
			playlistHeader(store, theme)
			librarySection(store, theme, libraryFilter)
			streamingSourceRows(store, theme)
			playlistRows(store, theme, playlistTracks)
			localMusicSection(store, theme, playlistTracks, libraryFilter)
			batchFooter(store, theme)
		})

		rail := ui.Box().Label("Resize sidebar").Focusable().Style(
			style.Position(style.Absolute), style.Right(0), style.Top(0), style.Bottom(0), style.Width(4.875),
			style.Background(style.Transparent), style.Cursor(style.CursorResizeEW),
			style.Hover(style.Background(theme.GhostHover)),
		)
		dragging := false
		startX := float32(0)
		startWidth := float32(0)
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
