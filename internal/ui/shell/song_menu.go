package shell

import (
	"context"
	"runtime"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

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
			txt(tr(store, key), 11, color, s.Padding(0, 6.5, 4.875, 6.5))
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
	ui.Row().Style(s.Width(s.Percent(100)), s.Padding(10, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.Border), s.NoShrink(true)).Children(func() {
		ui.Button(label).Label(label).OnClick(func() {
			if upgrade {
				confirmSeparateAll(store, true)
			} else {
				separateAllSongs(store)
			}
		}).Style(s.Width(s.Percent(100)), s.Height(30), s.FontSize(12), s.FontWeight(s.Medium), softButton(theme))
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
