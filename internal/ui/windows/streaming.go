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
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func streamingTheme(store *appstate.Store) uikit.Theme {
	return uikit.AdaptiveTheme()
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
	return source.Allows("preview", session)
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
func playLibrarySong(store *appstate.Store, songID string) {
	if store.Services != nil && store.Services.Audio != nil {
		runValue(store, "Play song", func(ctx context.Context) (model.PlaybackSnapshot, error) {
			return store.Services.Audio.Load(ctx, songID, 0, true)
		}, func(snapshot model.PlaybackSnapshot) {
			store.Playback.Set(snapshot)
			leaveSourceForLyrics(store)
		})
	}
}

// leaveSourceForLyrics shows the song just played from a source's page.
func leaveSourceForLyrics(store *appstate.Store) {
	if store.ActiveView.Peek() == appstate.ViewStreaming {
		store.ActiveView.Set(appstate.ViewLibrary)
	}
}

func maybeShowStreamingPreviewImportHint(store *appstate.Store) {
	if store == nil || store.Services == nil || store.Services.Config == nil {
		return
	}
	cfg := store.Services.Config.Config()
	if cfg.EffectiveStreamingPreviewImportHintSeen() {
		return
	}
	var shouldNotify bool
	if err := store.Services.Config.Update(func(c *config.AppConfig) {
		if c.EffectiveStreamingPreviewImportHintSeen() {
			return
		}
		seen := true
		c.StreamingPreviewImportHintSeen = &seen
		shouldNotify = true
	}); err != nil || !shouldNotify {
		return
	}
	store.Notify(
		appstate.ToastInfo,
		store.T("catalog.streaming.previewImportHintTitle"),
		store.T("catalog.streaming.previewImportHintBody"),
	)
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
	canImport := false
	if source, session := streamingTrackSource(store, track); source != nil {
		canImport = source.Allows("import", session)
	}
	if store.Services != nil && store.Services.Catalog != nil {
		runValue(store, "Play streaming preview", func(ctx context.Context) (model.StreamingPreview, error) {
			return store.Services.Catalog.Preview(ctx, track.SourceID, track.RemoteTrackID)
		}, func(preview model.StreamingPreview) {
			leaveSourceForLyrics(store)
			if store.Services != nil && store.Services.Audio != nil {
				store.Run("Play streaming preview", func(ctx context.Context) error {
					if err := store.Services.Audio.PlayStream(ctx, preview); err != nil {
						return err
					}
					if canImport && preview.Multitrack == nil {
						maybeShowStreamingPreviewImportHint(store)
					}
					return nil
				})
			}
		})
	}
}

func streamingConnectCard(store *appstate.Store, theme uikit.Theme, signIn *SignInManager, source *model.StreamingSource) {
	ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		uikit.Col(10, func() {
			ui.Text(tr(store, "catalog.streaming.connectTitle")).Role(ui.RoleHeading).Level(1).Style(style.FontSize(17), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.TextAlign(style.Center))
			imports := source.Declares("import")
			body := tr(store, "catalog.streaming.connectBodyPlay", map[string]any{"name": source.Name})
			if imports {
				body = tr(store, "catalog.streaming.connectBody")
			}
			ui.Text(body).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextMuted), style.TextAlign(style.Center), style.Wrap(true))
			if imports {
				ui.Text(tr(store, "catalog.streaming.connectHintRights")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.TextAlign(style.Center), style.Wrap(true))
			}
			uikit.Button(theme, tr(store, "catalog.streaming.connect"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() {
				if signIn != nil {
					signIn.Begin(source.SourceID)
				}
			}})
		}).Style(style.MaxWidth(420), style.Align(style.Center))
	})
}

func streamingImportSelectionBar(store *appstate.Store, theme uikit.Theme, tracks *ui.Signal[[]model.StreamingTrack], selected *ui.Set[string], importTracks func([]string), canImport bool) {
	ui.Dynamic(func() {
		if !canImport || selected.Len() == 0 {
			return
		}
		ids := make([]string, 0, selected.Len())
		for _, track := range tracks.Get() {
			if selected.Has(trackKey(track)) {
				ids = append(ids, track.RemoteTrackID)
			}
		}
		uikit.Row(10, func() {
			ui.Text(tr(store, "catalog.streaming.importSelected", map[string]any{"selected": len(ids)})).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.Grow(1))
			uikit.Button(theme, tr(store, "catalog.streaming.importTrack"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonSmall, OnClick: func() { importTracks(ids) }})
		}).Style(style.Width(style.Fill), style.Align(style.Center), style.Padding(8, 10), style.Radius(theme.Radius.MD), style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border))
	})
}

// StreamingAccountMenu is the account entry point in the source header.
func StreamingAccountMenu(store *appstate.Store, source *model.StreamingSource, signIn *SignInManager) ui.Element {
	theme, open := streamingTheme(store), ui.NewSignal(false)
	signedIn := func() bool { return store.StreamingSessions.Get()[source.SourceID].SignedIn }
	button := uikit.Button(theme, func() string {
		if signedIn() {
			if name := store.StreamingSessions.Get()[source.SourceID].DisplayName; name != nil && *name != "" {
				return *name
			}
			return tr(store, "catalog.streaming.signedIn")
		}
		return tr(store, "catalog.streaming.connect")
	}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: tr(store, "catalog.streaming.accountMenu"), OnClick: func() {
		if signedIn() {
			open.Set(!open.Peek())
		} else if source.SourceID == "itunes" && store.Services != nil && store.Services.Apple != nil {
			store.SettingsTab.Set(appstate.SettingsTabOnlineSources)
			store.SettingsOpen.Set(true)
		} else if signIn != nil {
			signIn.Begin(source.SourceID)
		}
	}})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(140), style.Padding(4), style.Background(theme.SurfaceOverlay), style.BorderColor(theme.Border), style.Radius(theme.Radius.MD), uikit.Popover)
		uikit.Button(theme, tr(store, "catalog.streaming.signOut"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			if store.Services != nil && store.Services.SourceHost != nil {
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
					ui.ProgressBar(progress).Label(title).Style(style.Width(style.Fill))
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
			key += fmt.Sprint("\x00", source.SourceID, source.Allows("search", &session))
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
			if source.Allows("search", &session) {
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
			ui.Text(tr(store, "globalSearch.title", map[string]any{"query": query})).Role(ui.RoleHeading).Level(1).Style(style.FontSize(20), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			globalSearchSection(store, theme, tr(store, "globalSearch.library"), func() {
				local := localSongMatches(store.Songs.Get(), query, 8)
				if len(local) == 0 {
					globalSearchEmpty(store, theme, tr(store, "globalSearch.libraryEmpty"))
				}
				for _, song := range local {
					song := song
					searchResultRow(store, theme, func() { songCover(theme, func() *ui.Bitmap { return store.CoverBitmap(&song, model.CoverArtThumb) }) }, stringOrNil(song.Title, tr(store, "common.unknownTitle")), stringOrNil(song.Artist, tr(store, "common.unknownArtist")), song.DurationMS, func() { playLibrarySong(store, song.Hash) })
				}
			})
			for _, source := range store.StreamingSources.Get() {
				if !source.Declares("search") {
					continue
				}
				source := source
				globalSearchSection(store, theme, source.Name, func() {
					session := store.StreamingSessions.Get()[source.SourceID]
					state := states.Get()[source.SourceID]
					switch {
					case !source.Allows("search", &session):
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
						row := searchResultRow(store, theme, func() { artworkThumb(store, theme, track.CoverURL) }, track.Title, track.Artist, duration, func() { playStreamingTrack(store, track) }, func() {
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
							menu.Item(tr(store, "player.play")).OnClick(func() { playStreamingTrack(store, track) })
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

func searchResultRow(store *appstate.Store, theme uikit.Theme, cover func(), title, artist string, durationMS int64, action func(), extra ...func()) ui.Element {
	row := uikit.Row(10, func() {
		cover()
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
