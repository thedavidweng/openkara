package windows

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func streamingTheme(store *appstate.Store) uikit.Theme {
	return uikit.AdaptiveTheme()
}
func sourceReady(source *model.StreamingSource) bool {
	return source != nil && source.InstalledVersion != nil && source.Enabled && source.Loaded && !slices.Contains([]model.SourceStatus{model.SourceNotInstalled, model.SourceDisabled, model.SourceUpdateRequired, model.SourceUnavailable, model.SourceCancelling}, source.State)
}
func manifestHas(manifest *model.SourceManifest, capability string) bool {
	return manifest != nil && slices.Contains(manifest.Capabilities, capability)
}
func requiresAuthentication(manifest *model.SourceManifest, capability string) bool {
	if mapped := map[string]string{"track_details": "tracks.get", "playlist_tracks": "playlist.tracks", "preview": "media.resolve", "import": "media.resolve"}[capability]; mapped != "" {
		capability = mapped
	}
	return manifest != nil && slices.Contains(manifest.RequiresAuthentication, capability)
}
func sourceAllows(source *model.StreamingSource, capability string, session *model.StreamingSession) bool {
	return sourceReady(source) && manifestHas(source.Manifest, capability) && (!requiresAuthentication(source.Manifest, capability) || (session != nil && session.SignedIn && !session.Expired))
}
func activeStreamingSource(store *appstate.Store) *model.StreamingSource {
	id, sources := store.ActiveStreamingSourceID.Get(), store.StreamingSources.Get()
	if id == "" && len(sources) != 0 {
		id = sources[0].SourceID
	}
	if i := slices.IndexFunc(sources, func(s model.StreamingSource) bool { return s.SourceID == id }); i >= 0 {
		return &sources[i]
	}
	return nil
}
func streamingSession(store *appstate.Store, source *model.StreamingSource) *model.StreamingSession {
	if source == nil {
		return nil
	}
	if session, ok := store.StreamingSessions.Get()[source.SourceID]; ok {
		return &session
	}
	return nil
}

func streamingSourceByID(store *appstate.Store, sourceID string) *model.StreamingSource {
	sources := store.StreamingSources.Get()
	if i := slices.IndexFunc(sources, func(source model.StreamingSource) bool { return source.SourceID == sourceID }); i >= 0 {
		return &sources[i]
	}
	return nil
}

func streamingTrackSource(store *appstate.Store, track model.StreamingTrack) (*model.StreamingSource, *model.StreamingSession) {
	source := streamingSourceByID(store, track.SourceID)
	return source, streamingSession(store, source)
}

func streamingTrackPreviewable(store *appstate.Store, track model.StreamingTrack) bool {
	if track.LibrarySongID != nil && *track.LibrarySongID != "" {
		return true
	}
	if track.Refusal != nil {
		return false
	}
	source, session := streamingTrackSource(store, track)
	return sourceAllows(source, "preview", session)
}

func notifyStreamingPlaybackUnavailable(store *appstate.Store, track model.StreamingTrack) {
	reason := model.ImportRefusalUnavailable
	if track.Refusal != nil {
		reason = track.Refusal.Reason
	}
	store.Notify(appstate.ToastWarning, tr(store, "catalog.streaming.cantPlayTitle", map[string]any{"title": track.Title}), tr(store, "catalog.streaming.refusalReason."+string(reason)))
}

func streamingQueueItem(store *appstate.Store, track model.StreamingTrack) (model.QueueItem, bool) {
	if !streamingTrackPreviewable(store, track) {
		return model.QueueItem{}, false
	}
	title, artist := track.Title, track.Artist
	if track.LibrarySongID != nil && *track.LibrarySongID != "" {
		return model.QueueItem{SongID: *track.LibrarySongID, Title: &title, Artist: &artist}, true
	}
	sourceName := track.SourceID
	if source, _ := streamingTrackSource(store, track); source != nil && source.Name != "" {
		sourceName = source.Name
	}
	return model.QueueItem{SongID: model.StreamingQueueID(track.SourceID, track.RemoteTrackID), Title: &title, Artist: &artist, Source: &sourceName}, true
}

func queueStreamingTrack(store *appstate.Store, track model.StreamingTrack, playNext bool) {
	item, ok := streamingQueueItem(store, track)
	if !ok {
		notifyStreamingPlaybackUnavailable(store, track)
		return
	}
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	action := "Add streaming track to queue"
	if playNext {
		action = "Play streaming track next"
	}
	store.Run(action, func(ctx context.Context) error {
		var err error
		if playNext {
			_, err = store.Services.Audio.PlayNextItems(ctx, []model.QueueItem{item}, "")
		} else {
			_, err = store.Services.Audio.EnqueueItems(ctx, []model.QueueItem{item}, "")
		}
		return err
	})
}
func streamingTabs(source *model.StreamingSource, hasQuery bool) []string {
	if source == nil || source.Manifest == nil {
		return nil
	}
	caps, tabs := source.Manifest.Capabilities, make([]string, 0, 3)
	if slices.Contains(caps, "liked_tracks") {
		tabs = append(tabs, "liked")
	}
	if slices.Contains(caps, "playlists") && slices.Contains(caps, "playlist_tracks") {
		tabs = append(tabs, "playlists")
	}
	if slices.Contains(caps, "search") && (hasQuery || len(tabs) == 0) {
		tabs = append(tabs, "search")
	}
	return tabs
}
func streamingTabLabel(store *appstate.Store, tab string) string {
	return tr(store, map[string]string{"liked": "catalog.streaming.liked", "playlists": "catalog.streaming.playlists", "search": "catalog.streaming.search"}[tab])
}
func streamingOperation(tab, playlistID string) string {
	if tab == "playlists" && playlistID != "" {
		return "playlist_tracks"
	}
	if tab == "liked" {
		return "liked_tracks"
	}
	return tab
}
func trackKey(track model.StreamingTrack) string {
	return track.SourceID + "\x00" + track.RemoteTrackID
}
func streamingDuration(ms *uint64) string {
	if ms == nil {
		return ""
	}
	sec := int64(*ms) / 1000
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}
func cursorState(next *string) (string, bool) {
	if next == nil {
		return "", false
	}
	return *next, true
}
func playLibrarySong(store *appstate.Store, songID string) {
	if store.Services != nil && store.Services.Audio != nil {
		runValue(store, "Play song", func(ctx context.Context) (model.PlaybackSnapshot, error) {
			return store.Services.Audio.Load(ctx, songID, 0, true)
		}, store.Playback.Set)
	}
}
func playStreamingTrack(store *appstate.Store, track model.StreamingTrack) {
	if track.LibrarySongID != nil && *track.LibrarySongID != "" {
		playLibrarySong(store, *track.LibrarySongID)
		return
	}
	if !streamingTrackPreviewable(store, track) {
		notifyStreamingPlaybackUnavailable(store, track)
		return
	}
	if store.Services != nil && store.Services.Catalog != nil {
		runValue(store, "Play streaming preview", func(ctx context.Context) (model.StreamingPreview, error) {
			return store.Services.Catalog.Preview(ctx, track.SourceID, track.RemoteTrackID)
		}, func(preview model.StreamingPreview) {
			if store.Services != nil && store.Services.Audio != nil {
				store.Run("Play streaming preview", func(ctx context.Context) error { return store.Services.Audio.PlayStream(ctx, preview) })
			}
		})
	}
}

type streamingPageResult struct {
	tracks    []model.StreamingTrack
	playlists []model.StreamingPlaylist
	cursor    string
	hasMore   bool
	err       error
}

func fetchStreamingPage(ctx context.Context, service *catalog.Service, sourceID, operation, playlistID, query, cursorValue string) streamingPageResult {
	result, cursor := streamingPageResult{}, nonEmptyPtr(cursorValue)
	var next *string
	switch operation {
	case "playlist_tracks":
		var detail model.StreamingPlaylistDetail
		detail, result.err = service.Playlist(ctx, sourceID, playlistID, cursor)
		result.tracks, next = detail.Tracks, detail.NextCursor
	case "playlists":
		var listing model.StreamingPlaylistListing
		listing, result.err = service.ListPlaylists(ctx, sourceID, cursor)
		result.playlists, next = listing.Items, listing.NextCursor
	case "search":
		var listing model.StreamingTrackListing
		listing, result.err = service.Search(ctx, sourceID, query, cursor)
		result.tracks, next = listing.Tracks, listing.NextCursor
	default:
		var listing model.StreamingTrackListing
		listing, result.err = service.Browse(ctx, sourceID, cursor)
		result.tracks, next = listing.Tracks, listing.NextCursor
	}
	if result.err == nil {
		result.cursor, result.hasMore = cursorState(next)
	}
	return result
}

// StreamingBrowser is the capability-driven page for one online source.
func StreamingBrowser(store *appstate.Store, signIn *SignInManager) ui.Element {
	theme := streamingTheme(store)
	tabIndex, selectedPlaylist := ui.NewSignal(0), ui.NewSignal("")
	loading, loadingMore, errorText := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal("")
	cursor, hasMore := ui.NewSignal(""), ui.NewSignal(false)
	selected, scroll, serial := ui.NewSet[string](), ui.NewScrollState(), 0
	current := func() (*model.StreamingSource, *model.StreamingSession, []string, string, string) {
		source := activeStreamingSource(store)
		tabs := streamingTabs(source, store.SearchQuery.Get() != "")
		if len(tabs) == 0 {
			return source, streamingSession(store, source), tabs, "", selectedPlaylist.Get()
		}
		return source, streamingSession(store, source), tabs, tabs[max(0, min(tabIndex.Get(), len(tabs)-1))], selectedPlaylist.Get()
	}
	load := func(more bool) {
		source, session, _, tab, playlistID := current()
		operation := streamingOperation(tab, playlistID)
		if source == nil || operation == "" || !sourceAllows(source, operation, session) || store.Services == nil || store.Services.Catalog == nil || (operation == "search" && strings.TrimSpace(store.SearchQuery.Peek()) == "") {
			return
		}
		cursorValue := ""
		if more {
			if !hasMore.Peek() || loading.Peek() || loadingMore.Peek() {
				return
			}
			cursorValue = cursor.Peek()
			loadingMore.Set(true)
		} else {
			loading.Set(true)
		}
		errorText.Set("")
		generation, catalogService := serial, store.Services.Catalog
		runValue(store, "Load streaming catalog", func(ctx context.Context) (streamingPageResult, error) {
			return fetchStreamingPage(ctx, catalogService, source.SourceID, operation, playlistID, store.SearchQuery.Peek(), cursorValue), nil
		}, func(result streamingPageResult) {
			if generation != serial {
				return
			}
			loading.Set(false)
			loadingMore.Set(false)
			if result.err != nil {
				errorText.Set(result.err.Error())
				return
			}
			cursor.Set(result.cursor)
			hasMore.Set(result.hasMore)
			if operation == "playlists" {
				items := result.playlists
				if more {
					items = slices.Concat(store.StreamingPlaylists.Peek(), items)
				}
				store.StreamingPlaylists.Set(items)
				return
			}
			tracks := result.tracks
			if more {
				tracks = slices.Concat(store.StreamingTracks.Peek(), tracks)
			}
			store.StreamingTracks.Set(tracks)
		})
	}
	ui.Watch(func() string {
		source, session, tabs, tab, playlistID := current()
		if source == nil || len(tabs) == 0 {
			return ""
		}
		return strings.Join([]string{source.SourceID, tab, playlistID, store.SearchQuery.Get(), fmt.Sprint(session != nil && session.SignedIn, session != nil && session.Expired)}, "\x00")
	}, func(key, _ string) {
		if key == "" {
			return
		}
		serial++
		cursor.Set("")
		hasMore.Set(false)
		errorText.Set("")
		selected.Clear()
		store.StreamingTracks.Set(nil)
		store.StreamingPlaylists.Set(nil)
		load(false)
	})
	ui.Watch(func() string {
		count := len(store.StreamingTracks.Get())
		if !hasMore.Get() || count == 0 || loading.Get() || loadingMore.Get() || (scroll.MaxY() != 0 && scroll.Y() < scroll.MaxY()-240) {
			return ""
		}
		return fmt.Sprintf("%g/%g/%d", scroll.Y(), scroll.MaxY(), count)
	}, func(key, _ string) {
		if key != "" {
			load(true)
		}
	})
	importTracks := func(sourceID string, ids []string) {
		if len(ids) == 0 || store.Services == nil || store.Services.Catalog == nil {
			return
		}
		selected.Clear()
		runValue(store, "Import streaming tracks", func(ctx context.Context) (model.StreamingImportProgress, error) {
			return store.Services.Catalog.ImportTracks(ctx, sourceID, ids)
		}, func(progress model.StreamingImportProgress) {
			applyImportProgress(store, progress)
		})
	}
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(10), style.Padding(16), style.Background(theme.Surface)).Label(tr(store, "a11y.streamingBrowser"))
	root.Children(func() {
		ui.Dynamic(func() {
			source, session, tabs, tab, playlistID := current()
			if source == nil || !sourceReady(source) {
				uikit.EmptyState(theme, uikit.IconGlobe, tr(store, "catalog.streaming.title"), tr(store, "catalog.streaming.unavailable"))
				return
			}
			streamingHeader(store, theme, source, session, signIn)
			if len(tabs) == 0 {
				uikit.EmptyState(theme, uikit.IconGlobe, source.Name, tr(store, "catalog.streaming.noOperations"))
				return
			}
			labels := make([]string, len(tabs))
			for i, tab := range tabs {
				labels[i] = streamingTabLabel(store, tab)
			}
			uikit.Segmented(uikit.AdaptiveTheme(), tabIndex, tr(store, "catalog.streaming.tabsLabel"), labels...)
			if active := store.ActiveSignInChallenge.Get(); active != nil && active.SourceID == source.SourceID {
				SignInChallengeView(store, signIn)
				return
			}
			operation := streamingOperation(tab, playlistID)
			if !sourceAllows(source, operation, session) {
				streamingConnectCard(store, theme, signIn, source)
				return
			}
			if tab == "search" {
				searchStreamingHeader(store, theme)
			}
			if playlistID != "" {
				uikit.Row(8, func() {
					uikit.Button(theme, tr(store, "catalog.streaming.back"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { selectedPlaylist.Set("") }})
					if sourceAllows(source, "import", session) {
						uikit.Button(theme, tr(store, "catalog.streaming.importPlaylist"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
							if store.Services != nil && store.Services.Catalog != nil {
								runValue(store, "Import streaming playlist", func(ctx context.Context) (model.StreamingImportProgress, error) {
									return store.Services.Catalog.ImportPlaylist(ctx, source.SourceID, playlistID)
								}, func(progress model.StreamingImportProgress) {
									applyImportProgress(store, progress)
								})
							}
						}})
					}
				})
			}
			if errorText.Get() != "" {
				uikit.EmptyState(theme, uikit.IconWarning, tr(store, "catalog.streaming.loadFailed"), "")
				uikit.Button(theme, tr(store, "common.retry"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { load(false) }})
			} else if operation == "playlists" {
				if len(store.StreamingPlaylists.Get()) == 0 && !loading.Get() {
					streamingEmpty(store, theme, tr(store, "catalog.streaming.playlistsEmpty"))
				} else {
					streamingPlaylistList(store, theme, selectedPlaylist)
				}
			} else if len(store.StreamingTracks.Get()) == 0 && !loading.Get() {
				key := map[string]string{"liked_tracks": "catalog.streaming.likedEmpty", "playlist_tracks": "catalog.streaming.playlistTracksEmpty", "search": "catalog.streaming.resultsEmpty"}[operation]
				if key == "" {
					key = "catalog.streaming.likedEmpty"
				}
				streamingEmpty(store, theme, tr(store, key, map[string]any{"query": store.SearchQuery.Get()}))
			} else {
				streamingTrackList(store, theme, selected, scroll, importTracks, sourceAllows(source, "import", session))
			}
			ui.Show(loading, func() { uikit.Spinner(theme) })
			ui.Show(loadingMore, func() { streamingEmpty(store, theme, tr(store, "catalog.streaming.loadingMore")) })
			streamingImportSelectionBar(store, theme, selected, importTracks, sourceAllows(source, "import", session))
			StreamingImportBar(store)
		})
	})
	return root
}

func streamingHeader(store *appstate.Store, theme uikit.Theme, source *model.StreamingSource, session *model.StreamingSession, signIn *SignInManager) {
	uikit.Row(10, func() {
		uikit.Col(2, func() {
			ui.Text(source.Name).Style(style.FontSize(20), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.Ellipsis("…"))
			if session != nil && session.SignedIn && session.DisplayName != nil {
				ui.Text(*session.DisplayName).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted), style.Ellipsis("…"))
			}
		}).Style(style.Grow(1), style.MinWidth(0.01))
		StreamingAccountMenu(store, signIn)
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func searchStreamingHeader(store *appstate.Store, theme uikit.Theme) {
	query := ui.NewSignal(store.SearchQuery.Peek())
	ui.Watch(store.SearchQuery.Get, func(value, _ string) {
		if query.Peek() != value {
			query.Set(value)
		}
	})
	field := uikit.TextField(theme, query, tr(store, "catalog.streaming.searchPlaceholder")).Style(style.Width(style.Fill)).Label(tr(store, "catalog.streaming.searchPlaceholder"))
	field.OnChange(func() { store.SearchQuery.Set(strings.TrimSpace(query.Peek())) })
}

func streamingConnectCard(store *appstate.Store, theme uikit.Theme, signIn *SignInManager, source *model.StreamingSource) {
	ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		uikit.Col(10, func() {
			ui.Text(tr(store, "catalog.streaming.connectTitle")).Style(style.FontSize(17), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.TextAlign(style.Center))
			ui.Text(tr(store, "catalog.streaming.connectBody")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextMuted), style.TextAlign(style.Center), style.Wrap(true))
			ui.Text(tr(store, "catalog.streaming.connectHintRights")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.TextAlign(style.Center), style.Wrap(true))
			uikit.Button(theme, tr(store, "catalog.streaming.connect"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() {
				if signIn != nil {
					signIn.Begin(source.SourceID)
				}
			}})
		}).Style(style.MaxWidth(420), style.Align(style.Center))
	})
}

func streamingEmpty(store *appstate.Store, theme uikit.Theme, message string) {
	ui.Text(message).Style(style.Width(style.Fill), style.Padding(32, 0), style.TextAlign(style.Center), style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Body), style.Wrap(true))
}

func streamingTrackList(store *appstate.Store, theme uikit.Theme, selected *ui.Set[string], scroll *ui.ScrollState, importTracks func(string, []string), canImport bool) ui.Element {
	columns := []ui.TableColumn{{Title: tr(store, "catalog.streaming.trackListLabel"), MinWidth: 240}, {Title: "", Width: 96, Align: style.End, Fixed: true}, {Title: "", Width: 112, Align: style.End, Fixed: true}, {Title: "", Width: 56, Align: style.End, Fixed: true}}
	table := ui.Table(store.StreamingTracks, trackKey, columns, func(track model.StreamingTrack, col int) {
		switch col {
		case 0:
			uikit.Col(1, func() {
				ui.Text(track.Title).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Ellipsis("…"), style.SingleLine(true))
				ui.Text(track.Artist).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Ellipsis("…"), style.SingleLine(true))
			})
		case 1:
			streamingTrackChip(store, theme, track)
		case 2:
			ui.Dynamic(func() {
				if streamingTrackPreviewable(store, track) {
					previewLabel := tr(store, "settings.streaming.work.preview")
					playNextLabel := tr(store, "library.playNext")
					addQueueLabel := tr(store, "library.addToQueue")
					uikit.Row(2, func() {
						uikit.IconBtn(theme, uikit.IconPlay, previewLabel, func() { playStreamingTrack(store, track) }).Tooltip(previewLabel)
						uikit.IconBtn(theme, uikit.IconNext, playNextLabel, func() { queueStreamingTrack(store, track, true) }).Tooltip(playNextLabel)
						uikit.IconBtn(theme, uikit.IconQueue, addQueueLabel, func() { queueStreamingTrack(store, track, false) }).Tooltip(addQueueLabel)
					}).Style(style.Justify(style.End))
				}
			})
		case 3:
			ui.Text(streamingDuration(track.DurationMS)).Style(style.TextAlign(style.End), style.FontSize(12), style.TextColor(theme.TextDim), style.FontFeatures("tnum"))
		}
	}).SelectMany(selected).OnActivate(func(track model.StreamingTrack) { playStreamingTrack(store, track) }).CellMenu(func(menu *ui.Menu, track model.StreamingTrack, _ int) {
		menu.Item(tr(store, "settings.streaming.work.preview")).OnClick(func() { playStreamingTrack(store, track) })
		if streamingTrackPreviewable(store, track) {
			menu.Item(tr(store, "library.playNext")).OnClick(func() { queueStreamingTrack(store, track, true) })
			menu.Item(tr(store, "library.addToQueue")).OnClick(func() { queueStreamingTrack(store, track, false) })
		}
		if canImport {
			menu.Item(tr(store, "catalog.streaming.importToSing")).Disabled(track.Refusal != nil || track.LibrarySongID != nil).OnClick(func() { importTracks(track.SourceID, []string{track.RemoteTrackID}) })
		}
	}).RowHeight(44).RowLabel(func(track model.StreamingTrack) string { return track.Title })
	table.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(80)).Label(tr(store, "catalog.streaming.trackListLabel"))
	table.Rows.Element.TrackScroll(scroll)
	return table.Element
}

func streamingTrackChip(store *appstate.Store, theme uikit.Theme, track model.StreamingTrack) {
	key, color := "", theme.TextDim
	if track.LibrarySongID != nil {
		key, color = "catalog.streaming.statusImported", theme.Success
	} else if track.Refusal != nil {
		key, color = "catalog.streaming.statusNoRights", theme.Warning
		if track.Refusal.Reason == model.ImportRefusalTrialClip {
			key = "catalog.streaming.statusTrial"
		}
	} else {
		return
	}
	ui.Text(tr(store, key)).Style(style.FontSize(10), style.FontWeight(style.Medium), style.TextColor(color), style.Padding(2, 6), style.Radius(999), style.Background(theme.SurfaceMuted), style.NoShrink(true))
}

func streamingPlaylistList(store *appstate.Store, theme uikit.Theme, selectedPlaylist *ui.Signal[string]) {
	list := ui.List(store.StreamingPlaylists, func(p model.StreamingPlaylist) string { return p.SourceID + "\x00" + p.RemoteID }, func(playlist model.StreamingPlaylist, row ui.ListRow) {
		row.Element().Label(playlist.Name).OnClick(func() { selectedPlaylist.Set(playlist.RemoteID) })
		row.Element().Children(func() {
			uikit.Row(8, func() {
				uikit.Col(1, func() {
					ui.Text(playlist.Name).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Ellipsis("…"))
					if playlist.TrackCount != nil {
						ui.Text(tr(store, "catalog.streaming.songCount_other", map[string]any{"count": *playlist.TrackCount})).Style(style.FontSize(12), style.TextColor(theme.TextDim))
					}
				}).Style(style.Grow(1), style.MinWidth(0.01))
				uikit.Icon(uikit.IconChevronRight, 14).Style(style.TextColor(theme.TextDim))
			}).Style(style.Width(style.Fill), style.Height(44), style.Align(style.Center), style.Padding(0, 8), style.Radius(7), style.Hover(style.Background(theme.Hover)))
		})
	}).RowHeight(44).EstimatedRowHeight(44).Overscan(8)
	list.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(80)).Label(tr(store, "catalog.streaming.playlists"))
}

func streamingImportSelectionBar(store *appstate.Store, theme uikit.Theme, selected *ui.Set[string], importTracks func(string, []string), canImport bool) {
	ui.Dynamic(func() {
		if !canImport || selected.Len() == 0 {
			return
		}
		ids, sourceID := make([]string, 0, selected.Len()), ""
		for _, track := range store.StreamingTracks.Get() {
			if selected.Has(trackKey(track)) {
				ids, sourceID = append(ids, track.RemoteTrackID), track.SourceID
			}
		}
		uikit.Row(10, func() {
			ui.Text(tr(store, "catalog.streaming.importSelected", map[string]any{"selected": len(ids)})).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.Grow(1))
			uikit.Button(theme, tr(store, "catalog.streaming.importTrack"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonSmall, OnClick: func() { importTracks(sourceID, ids) }})
		}).Style(style.Width(style.Fill), style.Align(style.Center), style.Padding(8, 10), style.Radius(theme.Radius.MD), style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border))
	})
}

// StreamingAccountMenu is the account entry point in the source header.
func StreamingAccountMenu(store *appstate.Store, signIn *SignInManager) ui.Element {
	theme, open := streamingTheme(store), ui.NewSignal(false)
	source := activeStreamingSource(store)
	signedIn := func() bool { return source != nil && store.StreamingSessions.Get()[source.SourceID].SignedIn }
	button := uikit.Button(theme, func() string {
		if signedIn() {
			if name := store.StreamingSessions.Get()[source.SourceID].DisplayName; name != nil && *name != "" {
				return *name
			}
			return tr(store, "catalog.streaming.signedIn")
		}
		return tr(store, "catalog.streaming.connect")
	}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: tr(store, "catalog.streaming.accountMenu"), OnClick: func() {
		if source == nil {
			return
		}
		if signedIn() {
			open.Set(!open.Peek())
		} else if signIn != nil {
			signIn.Begin(source.SourceID)
		}
	}})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(140), style.Padding(4), style.Background(theme.SurfaceOverlay), style.BorderColor(theme.Border), style.Radius(theme.Radius.MD), uikit.Popover)
		uikit.Button(theme, tr(store, "catalog.streaming.signOut"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			if source != nil && store.Services != nil && store.Services.SourceHost != nil {
				store.Run("Sign out streaming source", func(ctx context.Context) error { return store.Services.SourceHost.SignOut(ctx, source.SourceID) })
			}
		}})
	}, ui.Placement{Side: ui.SideBottom, Align: style.End})
	return button
}

// applyImportProgress shows where an import call left its job.
func applyImportProgress(store *appstate.Store, progress model.StreamingImportProgress) {
	state := appstate.StreamingImportState{}
	if current := store.StreamingImport.Peek(); current != nil && current.JobID == progress.JobID {
		state = *current
	}
	state.SourceID, state.JobID = progress.SourceID, progress.JobID
	state.Active = progress.Status == model.StreamingImportAwaitingDecision
	state.Result = &progress
	store.StreamingImport.Set(&state)
}

// StreamingImportBar is the single progress owner for catalog imports.
func StreamingImportBar(store *appstate.Store) ui.Element {
	theme, promptedConflict := streamingTheme(store), ""
	conflictDialog := ui.NewSignal[*model.ImportConflictPrompt](nil)
	ui.Effect(func() {
		state := store.StreamingImport.Get()
		if state == nil || state.Result == nil || state.Result.Conflict == nil {
			return
		}
		key := state.JobID + ":" + state.Result.Conflict.RemoteTrackID
		if promptedConflict != key {
			promptedConflict = key
			conflict := *state.Result.Conflict
			conflictDialog.Set(&conflict)
		}
	})
	bar := ui.Column()
	bar.Children(func() {
		importDecisionDialog(store, conflictDialog)
		ui.Dynamic(func() {
			state := store.StreamingImport.Get()
			if state == nil {
				return
			}
			title := tr(store, "catalog.streaming.importingProgress", map[string]any{"completed": state.Completed, "total": state.Total})
			if state.Result != nil && !state.Active {
				title = tr(store, "catalog.streaming.importDone", map[string]any{"imported": len(state.Result.ImportedSongIDs), "skipped": len(state.Result.Failed)})
			}
			if state.Active && state.LastTrack != nil && state.LastTrack.Title != "" {
				title += " · " + state.LastTrack.Title
			}
			actionLabel, action := tr(store, "a11y.dismiss"), func() { store.StreamingImport.Set(nil) }
			if state.Active {
				actionLabel = tr(store, "catalog.streaming.cancelImport")
				action = func() {
					if store.Services != nil && store.Services.Catalog != nil && state.JobID != "" {
						store.Run("Cancel streaming import", func(ctx context.Context) error {
							return store.Services.Catalog.CancelImport(ctx, state.SourceID, state.JobID)
						})
					}
				}
			}
			ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.Padding(8, 10), style.Background(theme.SurfaceRaised), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(theme.Radius.MD)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10)).Children(func() {
					ui.Text(title).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Grow(1), style.MinWidth(0.01))
					uikit.PlainButton(actionLabel).OnClick(action).Style(style.MinHeight(24))
				})
				if state.Active {
					progress := -1.0
					if state.Total != 0 {
						progress = float64(state.Completed) / float64(state.Total)
					}
					ui.ProgressBar(progress).Style(style.Width(style.Fill))
				}
			})
		})
	})
	return bar
}

type streamingSearchState struct {
	tracks  []model.StreamingTrack
	err     string
	loading bool
}

// GlobalSearchView groups local library results first, then signed-in source results.
func GlobalSearchView(store *appstate.Store) ui.Element {
	theme := streamingTheme(store)
	states := ui.NewSignalFunc(map[string]streamingSearchState{}, nil)
	update := func(id string, mutate func(*streamingSearchState)) {
		next := maps.Clone(states.Peek())
		state := next[id]
		mutate(&state)
		next[id] = state
		states.Set(next)
	}
	search := func(source model.StreamingSource, query string) {
		if query == "" || store.Services == nil || store.Services.Catalog == nil {
			return
		}
		update(source.SourceID, func(s *streamingSearchState) { s.loading, s.err = true, "" })
		type result struct {
			listing model.StreamingTrackListing
			err     error
		}
		runValue(store, "Search streaming source", func(ctx context.Context) (result, error) {
			listing, err := store.Services.Catalog.Search(ctx, source.SourceID, query, nil)
			return result{listing, err}, nil
		}, func(result result) {
			if strings.TrimSpace(store.SearchQuery.Peek()) != query {
				return
			}
			update(source.SourceID, func(s *streamingSearchState) {
				s.loading, s.tracks = false, result.listing.Tracks
				if result.err != nil {
					s.err = result.err.Error()
				}
			})
		})
	}
	ui.Watch(func() string {
		key := strings.TrimSpace(store.SearchQuery.Get())
		for _, source := range store.StreamingSources.Get() {
			session := store.StreamingSessions.Get()[source.SourceID]
			key += fmt.Sprint("\x00", source.SourceID, sourceAllows(&source, "search", &session))
		}
		return key
	}, func(_, _ string) {
		query := strings.TrimSpace(store.SearchQuery.Peek())
		states.Set(map[string]streamingSearchState{})
		if query == "" {
			return
		}
		for _, source := range store.StreamingSources.Peek() {
			session := store.StreamingSessions.Peek()[source.SourceID]
			if sourceAllows(&source, "search", &session) {
				search(source, query)
			}
		}
	})
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(14), style.Padding(16), style.Background(theme.Background)).Label(tr(store, "globalSearch.regionLabel"))
	root.Children(func() {
		ui.Dynamic(func() {
			query := strings.TrimSpace(store.SearchQuery.Get())
			if query == "" {
				uikit.EmptyState(theme, uikit.IconSearch, tr(store, "common.search"), tr(store, "globalSearch.searchSources", map[string]any{"query": ""}))
				return
			}
			ui.Text(tr(store, "globalSearch.title", map[string]any{"query": query})).Style(style.FontSize(20), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			globalSearchSection(store, theme, tr(store, "globalSearch.library"), func() {
				local := localSongMatches(store.Songs.Get(), query, 8)
				if len(local) == 0 {
					globalSearchEmpty(store, theme, tr(store, "globalSearch.libraryEmpty"))
				}
				for _, song := range local {
					song := song
					searchResultRow(store, theme, stringOrNil(song.Title, tr(store, "common.unknownTitle")), stringOrNil(song.Artist, tr(store, "common.unknownArtist")), song.DurationMS, func() { playLibrarySong(store, song.Hash) })
				}
			})
			for _, source := range store.StreamingSources.Get() {
				if !manifestHas(source.Manifest, "search") {
					continue
				}
				source := source
				globalSearchSection(store, theme, source.Name, func() {
					session := store.StreamingSessions.Get()[source.SourceID]
					state := states.Get()[source.SourceID]
					switch {
					case !sourceAllows(&source, "search", &session):
						globalSearchEmpty(store, theme, tr(store, "globalSearch.signInToSearch", map[string]any{"name": source.Name}))
					case state.loading && len(state.tracks) == 0:
						globalSearchEmpty(store, theme, tr(store, "globalSearch.searching"))
					case state.err != "":
						globalSearchEmpty(store, theme, tr(store, "globalSearch.searchFailed", map[string]any{"name": source.Name}))
					case len(state.tracks) == 0:
						globalSearchEmpty(store, theme, tr(store, "globalSearch.libraryEmpty"))
					}
					for _, track := range state.tracks {
						track := track
						var duration int64
						if track.DurationMS != nil {
							duration = int64(*track.DurationMS)
						}
						row := searchResultRow(store, theme, track.Title, track.Artist, duration, func() { playStreamingTrack(store, track) }, func() {
							ui.Dynamic(func() {
								if streamingTrackPreviewable(store, track) {
									playNextLabel := tr(store, "library.playNext")
									addQueueLabel := tr(store, "library.addToQueue")
									uikit.IconBtn(theme, uikit.IconNext, playNextLabel, func() { queueStreamingTrack(store, track, true) }).Tooltip(playNextLabel)
									uikit.IconBtn(theme, uikit.IconQueue, addQueueLabel, func() { queueStreamingTrack(store, track, false) }).Tooltip(addQueueLabel)
								}
							})
						})
						attachStreamingContextMenu(row, func(menu *ui.Menu) {
							menu.Item(tr(store, "settings.streaming.work.preview")).OnClick(func() { playStreamingTrack(store, track) })
							if streamingTrackPreviewable(store, track) {
								menu.Item(tr(store, "library.playNext")).OnClick(func() { queueStreamingTrack(store, track, true) })
								menu.Item(tr(store, "library.addToQueue")).OnClick(func() { queueStreamingTrack(store, track, false) })
							}
						})
					}
				})
			}
		})
	})
	return root
}

func globalSearchSection(store *appstate.Store, theme uikit.Theme, title string, children func()) {
	uikit.Col(5, func() {
		uikit.SectionHeader(theme, title)
		children()
	}).Style(style.Width(style.Fill))
}
func globalSearchEmpty(store *appstate.Store, theme uikit.Theme, text string) {
	ui.Text(text).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small), style.Wrap(true))
}
func attachStreamingContextMenu(row ui.Element, build func(*ui.Menu)) {
	if runtime.GOOS == "darwin" {
		// shortcut: beta.6's system popup path is unreliable on macOS in the
		// live app; use the in-window menu there until MyGo's popup is fixed.
		row.PopoverMenu(build)
		return
	}
	row.ContextMenu(build)
}

func searchResultRow(store *appstate.Store, theme uikit.Theme, title, artist string, durationMS int64, action func(), extra ...func()) ui.Element {
	row := uikit.Row(10, func() {
		uikit.Col(1, func() {
			ui.Text(title).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.Ellipsis("…"), style.SingleLine(true))
			ui.Text(artist).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small), style.Ellipsis("…"), style.SingleLine(true))
		}).Style(style.Grow(1), style.MinWidth(0.01))
		if durationMS != 0 {
			ms := uint64(durationMS)
			ui.Text(streamingDuration(&ms)).Style(style.Width(48), style.TextAlign(style.End), style.TextColor(theme.TextDim), style.FontSize(12), style.FontFeatures("tnum"), style.NoShrink(true))
		}
		uikit.IconBtn(theme, uikit.IconPlay, title, action)
		for _, child := range extra {
			child()
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center), style.MinHeight(36), style.Padding(4, 8), style.Radius(theme.Radius.MD), style.Hover(style.Background(theme.Hover)))
	row.Label(title)
	return row
}
func stringOrNil(value *string, fallback string) string {
	if value != nil && *value != "" {
		return *value
	}
	return fallback
}
func localSongMatches(songs []model.Song, query string, limit int) []model.Song {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	out := make([]model.Song, 0, min(limit, len(songs)))
	for _, song := range songs {
		if strings.Contains(strings.ToLower(stringOrNil(song.Title, "")+" "+stringOrNil(song.Artist, "")+" "+stringOrNil(song.Album, "")), needle) {
			out = append(out, song)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}
