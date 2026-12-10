package windows

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"maps"
	"net/url"
	"slices"
	"strings"
)

func streamingTheme(store *appstate.Store) uikit.Theme {
	return uikit.ThemeForMode(store.DarkMode.Peek())
}
func sourceReady(source *model.StreamingSource) bool {
	return source != nil && source.InstalledVersion != nil && source.Enabled && source.Loaded &&
		!slices.Contains([]model.SourceStatus{"not_installed", "disabled", "update_required", "unavailable", "cancelling"}, source.State)
}
func manifestHas(manifest *model.SourceManifest, capability string) bool {
	return manifest != nil && slices.Contains(manifest.Capabilities, capability)
}
func authRequirement(capability string) string {
	mapped := map[string]string{"track_details": "tracks.get", "playlist_tracks": "playlist.tracks", "preview": "media.resolve", "import": "media.resolve"}
	return choose(mapped[capability] != "", mapped[capability], capability)
}
func requiresAuthentication(manifest *model.SourceManifest, capability string) bool {
	return manifest != nil && slices.Contains(manifest.RequiresAuthentication, authRequirement(capability))
}
func sourceAllows(source *model.StreamingSource, capability string, session *model.StreamingSession) bool {
	return sourceReady(source) && manifestHas(source.Manifest, capability) &&
		(!requiresAuthentication(source.Manifest, capability) || (session != nil && session.SignedIn && !session.Expired))
}
func activeStreamingSource(store *appstate.Store) *model.StreamingSource {
	id := store.ActiveStreamingSourceID.Get()
	sources := store.StreamingSources.Get()
	if id == "" && len(sources) > 0 {
		id = sources[0].SourceID
	}
	if i := slices.IndexFunc(sources, func(source model.StreamingSource) bool { return source.SourceID == id }); i >= 0 {
		return &sources[i]
	}
	return nil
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
func streamingTabLabel(tab string) string {
	labels := map[string]string{"liked": "Liked songs", "playlists": "Playlists", "search": "Search"}
	return labels[tab]
}
func validStreamingTab(requested string, tabs []string) string {
	if slices.Contains(tabs, requested) {
		return requested
	}
	if len(tabs) > 0 {
		return tabs[0]
	}
	return ""
}
func trackKey(track model.StreamingTrack) string {
	return "stream:" + track.SourceID + ":" + url.QueryEscape(track.RemoteTrackID)
}
func playStreamingTrack(store *appstate.Store, track model.StreamingTrack) {
	if track.LibrarySongID != nil && *track.LibrarySongID != "" {
		playSong(store, *track.LibrarySongID)
		return
	}
	if store.Services != nil && store.Services.Catalog != nil {
		runValue(store, "Play streaming preview", func(ctx context.Context) (model.StreamingPreview, error) {
			return store.Services.Catalog.Preview(ctx, track.SourceID, track.RemoteTrackID)
		}, func(preview model.StreamingPreview) {
			if store.Services != nil && store.Services.Audio != nil {
				store.Run("Play streaming preview", func(ctx context.Context) error {
					return store.Services.Audio.PlayStream(ctx, preview)
				})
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

func smallButton[V ui.StringValue](theme uikit.Theme, label V, variant uikit.ButtonVariant, onClick func()) ui.Element {
	return uikit.Button(theme, label, uikit.ButtonOptions{Variant: variant, Size: uikit.ButtonSmall, OnClick: onClick})
}
func dimText[V ui.StringValue](theme uikit.Theme, value V, attrs ...style.Attr) ui.Element {
	return ui.Text(value).Style(append([]style.Attr{style.TextColor(theme.TextDim), style.FontSize(13)}, attrs...)...)
}
func fetchStreamingPage(ctx context.Context, service *catalog.Service, sourceID, operation, playlistID, query, cursorValue string) streamingPageResult {
	result, cursorPtr := streamingPageResult{}, nonEmptyPtr(cursorValue)
	var next *string
	var err error
	switch operation {
	case "playlist_tracks":
		var detail model.StreamingPlaylistDetail
		detail, err = service.Playlist(ctx, sourceID, playlistID, cursorPtr)
		result.tracks, next = detail.Tracks, detail.NextCursor
	case "playlists":
		var listing model.StreamingPlaylistListing
		listing, err = service.ListPlaylists(ctx, sourceID, cursorPtr)
		result.playlists, next = listing.Items, listing.NextCursor
	case "search":
		var listing model.StreamingTrackListing
		listing, err = service.Search(ctx, sourceID, query, cursorPtr)
		result.tracks, next = listing.Tracks, listing.NextCursor
	default:
		var listing model.StreamingTrackListing
		listing, err = service.Browse(ctx, sourceID, cursorPtr)
		result.tracks, next = listing.Tracks, listing.NextCursor
	}
	result.err = err
	if err == nil {
		result.cursor, result.hasMore = cursorState(next)
	}
	return result
}

// StreamingBrowser is the capability-driven native streaming catalog browser.
func StreamingBrowser(store *appstate.Store, signIn *SignInManager) ui.Element {
	theme := streamingTheme(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(10), style.Padding(16), style.Background(theme.Surface))
	root.Label(tr(store, "a11y.streamingBrowser"))
	requestedTab := ui.NewSignal("")
	selectedPlaylist := ui.NewSignal("")
	loading := ui.NewSignal(false)
	errorText := ui.NewSignal("")
	cursor := ui.NewSignal("")
	hasMore := ui.NewSignal(false)
	selectMode := ui.NewSignal(false)
	selected := ui.NewSet[string]()
	searchDraft := ui.NewSignal(store.SearchQuery.Peek())
	currentOperation := func() (source *model.StreamingSource, session *model.StreamingSession, tab, operation, playlistID string) {
		source = activeStreamingSource(store)
		tab = validStreamingTab(requestedTab.Get(), streamingTabs(source, store.SearchQuery.Get() != ""))
		playlistID = selectedPlaylist.Get()
		operation = tab
		if tab == "playlists" && playlistID != "" {
			operation = "playlist_tracks"
		} else if tab == "liked" {
			operation = "liked_tracks"
		}
		if source != nil {
			if value, ok := store.StreamingSessions.Get()[source.SourceID]; ok {
				copy := value
				session = &copy
			}
		}
		return
	}
	loadSerial := 0
	loadPage := func(more bool) {
		serial := loadSerial
		source, session, _, operation, playlistID := currentOperation()
		if source == nil || operation == "" || !sourceAllows(source, operation, session) || store.Services == nil || store.Services.Catalog == nil ||
			(operation == "search" && strings.TrimSpace(store.SearchQuery.Peek()) == "") {
			return
		}
		cursorValue := ""
		if more {
			if !hasMore.Peek() || loading.Peek() {
				return
			}
			cursorValue = cursor.Peek()
		}
		loading.Set(true)
		errorText.Set("")
		sourceID, query, catalog := source.SourceID, store.SearchQuery.Peek(), store.Services.Catalog
		runValue(store, "Load streaming catalog", func(ctx context.Context) (streamingPageResult, error) {
			return fetchStreamingPage(ctx, catalog, sourceID, operation, playlistID, query, cursorValue), nil
		}, func(result streamingPageResult) {
			if serial != loadSerial {
				return
			}
			loading.Set(false)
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
		source, session, tab, operation, playlistID := currentOperation()
		if source == nil || tab == "" {
			return ""
		}
		signedIn, expired := false, false
		if session != nil {
			signedIn, expired = session.SignedIn, session.Expired
		}
		return strings.Join([]string{source.SourceID, fmt.Sprintf("%t:%t", signedIn, expired), tab, operation, playlistID, store.SearchQuery.Get()}, "\x00")
	}, func(key, _ string) {
		if key == "" {
			return
		}
		cursor.Set("")
		hasMore.Set(false)
		errorText.Set("")
		store.StreamingTracks.Set(nil)
		store.StreamingPlaylists.Set(nil)
		loadSerial++
		loadPage(false)
	})
	importTracks := func(sourceID string, remoteIDs []string) {
		if len(remoteIDs) == 0 || store.Services == nil || store.Services.Catalog == nil {
			return
		}
		runValue(store, "Import streaming tracks", func(ctx context.Context) (model.StreamingImportProgress, error) {
			return store.Services.Catalog.ImportTracks(ctx, sourceID, remoteIDs)
		}, func(progress model.StreamingImportProgress) {
			store.StreamingImport.Set(&appstate.StreamingImportState{
				SourceID: sourceID, Active: progress.Status == model.StreamingImportAwaitingDecision, Total: uint32(len(remoteIDs)), Result: &progress})
		})
	}
	root.Children(func() {
		ui.Dynamic(func() {
			source, session, tab, operation, playlistID := currentOperation()
			title := firstNonEmpty(store.ActiveStreamingSourceID.Get(), "Source unavailable")
			if source != nil {
				title = firstNonEmpty(source.Name, source.SourceID)
			}
			uikit.Row(8, func() {
				ui.Text(title).Style(style.FontSize(18), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.MinWidth(0), style.Ellipsis("…"))
				ui.Spacer()
				signedIn := session != nil && session.SignedIn && !session.Expired
				if signedIn {
					StreamingAccountMenu(store, signIn)
				} else if source != nil && streamingHasAuth(source.Manifest) && sourceReady(source) && sourceAllows(source, operation, session) && store.ActiveSignInChallenge.Get() == nil {
					smallButton(theme, "Sign in", uikit.ButtonPrimary, func() {
						if signIn != nil {
							signIn.Begin(source.SourceID)
						}
					})
				}
			}).Style(style.Width(style.Fill), style.Align(style.Center))
			if source == nil || !sourceReady(source) {
				dimText(theme, "Source unavailable. Open Preferences to manage it.")
				return
			}
			tabs := streamingTabs(source, store.SearchQuery.Get() != "")
			if len(tabs) == 0 {
				dimText(theme, "This source has no supported browsing operations.")
				return
			}
			available := sourceAllows(source, operation, session)
			ui.Show(func() bool {
				return store.ActiveSignInChallenge.Get() != nil && (available || requiresAuthentication(source.Manifest, operation))
			}, func() { SignInChallengeView(store, signIn) })
			if manifestHas(source.Manifest, "search") {
				submitSearch := func() {
					store.SearchQuery.Set(strings.TrimSpace(searchDraft.Peek()))
					requestedTab.Set("search")
				}
				uikit.Row(6, func() {
					uikit.TextField(theme, searchDraft, "Search source songs").OnSubmit(submitSearch).Style(style.Width(style.Fill), style.Height(28))
					ui.Show(func() bool { return searchDraft.Get() != "" }, func() {
						uikit.IconBtn(theme, uikit.IconClose, "Clear search", func() { searchDraft.Set(""); store.SearchQuery.Set("") })
					})
					smallButton(theme, "Search", uikit.ButtonSecondary, submitSearch)
				}).Style(style.Width(style.Fill), style.Align(style.Center))
				ui.Show(func() bool { return !sourceAllows(source, "search", session) }, func() { dimText(theme, "Sign in to search "+source.Name, style.FontSize(12)) })
			}
			uikit.Row(4, func() {
				for _, item := range tabs {
					name := item
					variant := choose(name == tab, uikit.ButtonSecondary, uikit.ButtonGhost)
					smallButton(theme, streamingTabLabel(name), variant, func() { requestedTab.Set(name); selectedPlaylist.Set("") })
				}
			}).Label(tr(store, "a11y.sourceSections"))
			isDetail := tab == "playlists" && playlistID != ""
			ui.Show(isDetail, func() {
				smallButton(theme, "Back", uikit.ButtonGhost, func() { selectedPlaylist.Set("") }).Style(style.AlignSelf(style.Start))
			})
			if !available {
				if !requiresAuthentication(source.Manifest, operation) {
					dimText(theme, "Source unavailable. Open Preferences to manage it.")
				}
				return
			}
			ui.Show(func() bool { return errorText.Get() != "" }, func() {
				uikit.Banner(theme, uikit.BannerOptions{Kind: uikit.BannerError, Title: "Couldn't load this list.", Message: errorText.Get()})
			})
			if tab == "playlists" && !isDetail {
				streamingPlaylistList(store, selectedPlaylist)
			} else {
				if sourceAllows(source, "import", session) && len(store.StreamingTracks.Get()) > 0 {
					uikit.Row(6, func() {
						ui.Show(selectMode, func() {
							smallButton(theme, func() string { return fmt.Sprintf("Import %d selected", selected.Len()) }, uikit.ButtonPrimary, func() {
								importTracks(source.SourceID, selectedRemoteIDs(selected, store.StreamingTracks.Peek()))
							}).Disabled(func() bool { return selected.Len() == 0 })
						})
						ui.Show(func() bool { return !selectMode.Get() && isDetail }, func() {
							smallButton(theme, "Import playlist", uikit.ButtonPrimary, func() {
								if store.Services != nil && store.Services.Catalog != nil {
									store.Run("Import streaming playlist", func(ctx context.Context) error {
										_, err := store.Services.Catalog.ImportPlaylist(ctx, source.SourceID, playlistID)
										return err
									})
								}
							})
						})
						smallButton(theme, func() string { return whenElse(selectMode.Get, "Done", "Select") }, uikit.ButtonSecondary, func() {
							selectMode.Set(!selectMode.Peek())
							if selectMode.Peek() {
								selected.Clear()
							}
						})
					}).Style(style.Align(style.Center))
				}
				streamingTrackList(store, selected, selectMode, importTracks)
			}
			ui.Show(loading, func() {
				uikit.Row(6, func() { uikit.Spinner(theme); dimText(theme, "Loading…") }).Style(style.Align(style.Center), style.Justify(style.Center), style.Width(style.Fill))
			})
			ui.Show(func() bool {
				if loading.Get() {
					return false
				}
				if tab == "playlists" && playlistID == "" {
					return len(store.StreamingPlaylists.Get()) == 0
				}
				return len(store.StreamingTracks.Get()) == 0
			}, func() {
				message := choose(isDetail, "This playlist has no songs", choose(tab == "liked", "No liked songs", choose(tab == "playlists", "No playlists", "No results")))
				if message == "No results" && store.SearchQuery.Get() != "" {
					message = "No results for “" + store.SearchQuery.Get() + "”"
				}
				dimText(theme, message, style.Width(style.Fill), style.TextAlign(style.Center), style.Padding(24, 0))
			})
			ui.Show(func() bool { return hasMore.Get() }, func() {
				smallButton(theme, "Load more", uikit.ButtonSecondary, func() { loadPage(true) }).Disabled(loading)
			})
			StreamingImportBar(store)
		})
	})
	return root
}
func cursorState(next *string) (string, bool) {
	if next == nil {
		return "", false
	}
	return *next, true
}
func selectedRemoteIDs(selected *ui.Set[string], tracks []model.StreamingTrack) []string {
	ids := make([]string, 0, selected.PeekLen())
	for _, track := range tracks {
		if selected.PeekHas(trackKey(track)) {
			ids = append(ids, track.RemoteTrackID)
		}
	}
	return ids
}
func streamingHasAuth(manifest *model.SourceManifest) bool {
	if manifest == nil || manifest.Authentication == nil {
		return false
	}
	flow, ok := manifest.Authentication["flow"].(string)
	return ok && flow != "" && flow != "none"
}
func streamingSongCount(count uint32) string {
	return whenElse(func() bool { return count == 1 }, "1 song", fmt.Sprintf("%d songs", count))
}
func streamingTrackList(store *appstate.Store, selected *ui.Set[string], selectMode *ui.Signal[bool], importTracks func(string, []string)) {
	theme := streamingTheme(store)
	list := ui.List(store.StreamingTracks, trackKey, func(track model.StreamingTrack, row ui.ListRow) {
		row.Element().ContextMenu(func(m *ui.Menu) {
			m.Item("Play Preview").OnClick(func() { playStreamingTrack(store, track) })
			m.Item("Import to Library").Disabled(track.Refusal != nil || track.LibrarySongID != nil).OnClick(func() {
				importTracks(track.SourceID, []string{track.RemoteTrackID})
			})
		})
		key := trackKey(track)
		playing := func() bool {
			id := store.Playback.Get().SongID
			return id != nil && *id == key
		}
		unavailable := track.Refusal != nil && track.LibrarySongID == nil
		rowEl := ui.Row().Style(style.Height(40), style.Align(style.Center), style.Gap(8), style.Padding(0, 6), style.Radius(7), style.Cursor(style.CursorPointer), style.When(playing, style.Background(theme.GhostHover)), style.Hover(style.Background(theme.GhostHover)), style.When(unavailable, style.Opacity(0.35)))
		rowEl.Group()
		rowEl.Label("Streaming track " + track.Title)
		rowEl.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
				playStreamingTrack(store, track)
			}
		})
		rowEl.Children(func() {
			ui.Show(selectMode, func() {
				checked := ui.NewSignal(selected.PeekHas(key)).OwnedWrite()
				ui.Effect(func() { checked.Set(selected.Has(key)) })
				box := ui.Checkbox(checked, "")
				box.Label("Select " + track.Title)
				box.Disabled(track.Refusal != nil || track.LibrarySongID != nil)
				box.OnChange(func() { selected.Set(key, checked.Peek()) })
			})
			uikit.Col(1, func() {
				ui.Text(track.Title).Style(style.FontSize(14), style.FontWeight(style.Semibold), style.Ellipsis("…"), style.When(playing, style.TextColor(theme.Accent)), style.When(func() bool { return !playing() }, style.TextColor(theme.Text)))
				ui.Text(track.Artist).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Ellipsis("…"))
			}).Style(style.Grow(1), style.MinWidth(0))
			ui.Show(func() bool { return track.LibrarySongID != nil }, func() {
				uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(theme.Success)).Label(tr(store, "catalog.streaming.statusImported"))
			})
			ui.Show(func() bool { return track.LibrarySongID == nil && track.Refusal == nil }, func() {
				uikit.IconBtn(theme, uikit.IconDownload, "Import "+track.Title, func() { importTracks(track.SourceID, []string{track.RemoteTrackID}) })
			})
		})
	}).RowHeight(40).EstimatedRowHeight(40).Overscan(10)
	list.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(40)).Label(tr(store, "globalSearch.library"))
}
func streamingPlaylistList(store *appstate.Store, selectedPlaylist *ui.Signal[string]) {
	theme := streamingTheme(store)
	list := ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(80), style.Gap(2)).Label(tr(store, "catalog.streaming.playlists"))
	list.Children(func() {
		ui.For(store.StreamingPlaylists, func(p model.StreamingPlaylist) string { return p.SourceID + ":" + p.RemoteID }, func(playlist model.StreamingPlaylist) {
			item := ui.ButtonBase().Label(playlist.Name).Style(style.Width(style.Fill), style.MinHeight(40), style.Padding(5, 8), style.Gap(8), style.Radius(7), style.BorderWidth(0), style.Background(style.Transparent), style.Align(style.Center), style.Justify(style.Start), style.Cursor(style.CursorPointer), style.Hover(style.Background(theme.Hover)), style.Pressed(style.Background(theme.Hover))).OnClick(func() { selectedPlaylist.Set(playlist.RemoteID) })
			item.Children(func() {
				uikit.Col(1, func() {
					ui.Text(playlist.Name).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.TextAlign(style.Start), style.Ellipsis("…"))
					ui.Show(func() bool { return playlist.TrackCount != nil }, func() {
						ui.Text(streamingSongCount(*playlist.TrackCount)).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.TextAlign(style.Start))
					})
				}).Style(style.Grow(1), style.MinWidth(0))
				uikit.Icon(uikit.IconChevronRight, 14).Style(style.TextColor(theme.TextDim))
			})
		})
	})
}

// StreamingAccountMenu is the signed-in source account menu.
func StreamingAccountMenu(store *appstate.Store, signIn *SignInManager) ui.Element {
	theme := streamingTheme(store)
	open := ui.NewSignal(false)
	displayName := func() string {
		source := activeStreamingSource(store)
		if source == nil {
			return "Account"
		}
		if session, ok := store.StreamingSessions.Get()[source.SourceID]; ok && session.SignedIn && session.DisplayName != nil && strings.TrimSpace(*session.DisplayName) != "" {
			return strings.TrimSpace(*session.DisplayName)
		}
		return "Account"
	}
	button := uikit.Button(theme, displayName, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Account menu", OnClick: func() {
		source := activeStreamingSource(store)
		if source == nil {
			return
		}
		if store.StreamingSessions.Peek()[source.SourceID].SignedIn {
			open.Set(!open.Peek())
		} else if signIn != nil {
			signIn.Begin(source.SourceID)
		}
	}})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(120), style.Padding(4), style.Background(theme.SurfaceOverlay), style.BorderColor(theme.Border), style.Radius(6))
		uikit.Button(theme, "Sign out", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			source := activeStreamingSource(store)
			if source == nil || store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			doSignOut := func() {
				store.Run("Sign out streaming source", func(ctx context.Context) error { return store.Services.SourceHost.SignOut(ctx, source.SourceID) })
			}
			if len(source.ActiveWork) > 0 {
				store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogConfirmation, Confirmation: &appstate.ConfirmationDialog{
					Title: "Sign out?", Message: "This source has active work. Signing out may cancel it.", ConfirmLabel: "Sign out", CancelLabel: "Cancel", Danger: true, OnConfirm: func() { store.CloseDialog(); doSignOut() }}})
			} else {
				doSignOut()
			}
		}})
	})
	return button
}

// StreamingImportBar renders active import progress, cancellation and the completion/failure summary.
func StreamingImportBar(store *appstate.Store) ui.Element {
	theme := streamingTheme(store)
	promptedConflict := ""
	ui.Effect(func() {
		state := store.StreamingImport.Get()
		if state == nil || state.Result == nil || state.Result.Conflict == nil {
			return
		}
		key := state.JobID + ":" + state.Result.Conflict.SourceID + ":" + state.Result.Conflict.RemoteTrackID
		if promptedConflict != key {
			promptedConflict = key
			conflict := *state.Result.Conflict
			store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogLibraryDecision, LibraryDecision: &appstate.LibraryDecisionDialog{Conflict: conflict}})
		}
	})
	expanded := ui.NewSignal(false)
	return uikit.Col(6, func() {
		ui.Show(func() bool { return store.StreamingImport.Get() != nil }, func() {
			state := store.StreamingImport.Get()
			title := "Import complete"
			if state.Active {
				title = fmt.Sprintf("Importing %d/%d", state.Completed, state.Total)
				if state.LastTrack != nil && state.LastTrack.Title != "" {
					title += " · " + state.LastTrack.Title
				}
			} else if state.Result != nil {
				title = fmt.Sprintf("Imported %d tracks", len(state.Result.ImportedSongIDs))
			}
			actionLabel, action := "Dismiss", func() { store.StreamingImport.Set(nil) }
			if state.Active {
				actionLabel = "Cancel"
				action = func() {
					if store.Services != nil && store.Services.Catalog != nil && state.JobID != "" {
						store.Run("Cancel streaming import", func(ctx context.Context) error {
							return store.Services.Catalog.CancelImport(ctx, state.SourceID, state.JobID)
						})
					}
				}
			}
			kind := uikit.BannerInfo
			progress := -1.0
			if state.Active {
				kind = uikit.BannerProgress
				if state.Total > 0 {
					progress = float64(state.Completed) / float64(state.Total)
				}
			}
			uikit.Banner(theme, uikit.BannerOptions{Kind: kind, Title: title, ActionLabel: actionLabel, OnAction: action, Progress: progress, Indeterminate: state.Active && state.Total == 0})
			if state.Result != nil && len(state.Result.Failed) > 0 {
				uikit.Button(theme, func() string {
					return whenElse(expanded.Get, fmt.Sprintf("Hide %d failures", len(state.Result.Failed)), fmt.Sprintf("Show %d failures", len(state.Result.Failed)))
				}, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { expanded.Set(!expanded.Peek()) }})
				ui.Show(expanded, func() {
					for _, failure := range state.Result.Failed {
						ui.Text(fmt.Sprintf("%s — %s (%s)", failure.Title, failure.Artist, failure.Reason)).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
					}
				})
			}
		})
	})
}

type streamingSearchState struct {
	tracks      []model.StreamingTrack
	cursor, err string
	hasMore     bool
	loading     bool
}

// GlobalSearchView groups local library results first, then results from each capable streaming source.
func GlobalSearchView(store *appstate.Store) ui.Element {
	theme := streamingTheme(store)
	states := ui.NewSignalFunc(map[string]streamingSearchState{}, nil)
	updateState := func(sourceID string, mutate func(*streamingSearchState)) {
		next := maps.Clone(states.Peek())
		if next == nil {
			next = make(map[string]streamingSearchState, 1)
		}
		state := next[sourceID]
		mutate(&state)
		next[sourceID] = state
		states.Set(next)
	}
	searchSource := func(source model.StreamingSource, query string, more bool) {
		if query == "" || store.Services == nil || store.Services.Catalog == nil {
			return
		}
		cursorValue := (*string)(nil)
		if more {
			state := states.Peek()[source.SourceID]
			if !state.hasMore || state.loading {
				return
			}
			cursorValue = nonEmptyPtr(state.cursor)
		}
		updateState(source.SourceID, func(state *streamingSearchState) { state.loading, state.err = true, "" })
		runValue(store, "Search streaming source", func(ctx context.Context) (streamingPageResult, error) {
			listing, err := store.Services.Catalog.Search(ctx, source.SourceID, query, cursorValue)
			cursor, hasMore := cursorState(listing.NextCursor)
			return streamingPageResult{tracks: listing.Tracks, cursor: cursor, hasMore: hasMore, err: err}, nil
		}, func(result streamingPageResult) {
			if strings.TrimSpace(store.SearchQuery.Peek()) != query {
				return
			}
			if result.err != nil {
				store.ReportError("Search streaming source", result.err)
			}
			updateState(source.SourceID, func(state *streamingSearchState) {
				state.loading = false
				if result.err != nil {
					state.err = result.err.Error()
					return
				}
				state.cursor, state.hasMore = result.cursor, result.hasMore
				if more {
					state.tracks = slices.Concat(state.tracks, result.tracks)
				} else {
					state.tracks = result.tracks
				}
			})
		})
	}
	ui.Watch(func() string {
		query := strings.TrimSpace(store.SearchQuery.Get())
		sources := store.StreamingSources.Get()
		sessions := store.StreamingSessions.Get()
		return query + "\x00" + fmt.Sprint(sources, sessions)
	}, func(_, _ string) {
		query := strings.TrimSpace(store.SearchQuery.Peek())
		states.Set(map[string]streamingSearchState{})
		if query == "" {
			return
		}
		sessions := store.StreamingSessions.Peek()
		for _, source := range store.StreamingSources.Peek() {
			session := sessions[source.SourceID]
			if sourceAllows(&source, "search", &session) {
				searchSource(source, query, false)
			}
		}
	})
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(12), style.Padding(16), style.Background(theme.Background))
	root.Label(tr(store, "globalSearch.regionLabel"))
	root.Children(func() {
		ui.Dynamic(func() {
			query := strings.TrimSpace(store.SearchQuery.Get())
			if query == "" {
				uikit.EmptyState(theme, uikit.IconSearch, "Search everywhere", "Search the local library and signed-in streaming sources.")
				return
			}
			uikit.Col(6, func() {
				uikit.SectionHeader(theme, "Local library")
				local := localSongMatches(store.Songs.Get(), query, 8)
				if len(local) == 0 {
					ui.Text(tr(store, "globalSearch.libraryEmpty")).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
				}
				for _, song := range local {
					searchResultRow(theme, stringOrNil(song.Title, "Untitled"), stringOrNil(song.Artist, ""), "Play "+stringOrNil(song.Title, "song"), func() { playSong(store, song.Hash) })
				}
			})
			for _, source := range store.StreamingSources.Get() {
				if !manifestHas(source.Manifest, "search") {
					continue
				}
				session := store.StreamingSessions.Get()[source.SourceID]
				uikit.Col(6, func() {
					uikit.SectionHeader(theme, source.Name)
					if !sourceAllows(&source, "search", &session) {
						ui.Text(func() string { return tr(store, "globalSearch.signInToSearch", map[string]any{"name": source.Name}) }).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						return
					}
					state := states.Get()[source.SourceID]
					if state.loading && len(state.tracks) == 0 {
						uikit.Row(8, func() {
							uikit.Spinner(theme)
							ui.Text(tr(store, "globalSearch.searching")).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						})
					} else if state.err != "" {
						ui.Text(state.err).Style(style.TextColor(theme.Destructive), style.FontSize(theme.Type.Small), style.Wrap(true))
					} else if len(state.tracks) == 0 {
						ui.Text(tr(store, "globalSearch.libraryEmpty")).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
					}
					for _, track := range state.tracks {
						track := track
						searchResultRow(theme, track.Title, track.Artist, "Preview "+track.Title, func() { playStreamingTrack(store, track) })
					}
					ui.Show(func() bool { return state.hasMore }, func() {
						smallButton(theme, "Load more", uikit.ButtonSecondary, func() { searchSource(source, query, true) }).Disabled(state.loading)
					})
				})
			}
		})
	})
	return root
}
func searchResultRow(theme uikit.Theme, title, subtitle, actionLabel string, action func()) ui.Element {
	return uikit.Row(10, func() {
		uikit.Col(1, func() {
			ui.Text(title).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.Ellipsis("…"))
			ui.Text(subtitle).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small), style.Ellipsis("…"))
		}).Style(style.Grow(1), style.MinWidth(0))
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPlay, AriaLabel: actionLabel, OnClick: action})
	}).Style(style.Align(style.Center), style.Padding(5, 8), style.Radius(theme.Radius.MD), style.Background(theme.Surface), style.Width(style.Fill))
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
		text := strings.ToLower(stringOrNil(song.Title, "") + " " + stringOrNil(song.Artist, "") + " " + stringOrNil(song.Album, ""))
		if strings.Contains(text, needle) {
			out = append(out, song)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}
