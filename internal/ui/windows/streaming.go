package windows

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func streamingTheme(store *uistate.AppStore) uikit.Theme {
	if store != nil && store.DarkMode != nil {
		return uikit.ThemeForMode(store.DarkMode.Peek())
	}
	return uikit.DarkTheme()
}

func sourceReady(source *model.StreamingSource) bool {
	if source == nil || source.InstalledVersion == nil || !source.Enabled || !source.Loaded {
		return false
	}
	switch source.State {
	case "not_installed", "disabled", "update_required", "unavailable", "cancelling":
		return false
	}
	return true
}

func manifestHas(manifest *model.SourceManifest, capability string) bool {
	if manifest == nil {
		return false
	}
	for _, item := range manifest.Capabilities {
		if item == capability {
			return true
		}
	}
	return false
}

func authRequirement(capability string) string {
	switch capability {
	case "track_details":
		return "tracks.get"
	case "playlist_tracks":
		return "playlist.tracks"
	case "preview", "import":
		return "media.resolve"
	default:
		return capability
	}
}

func requiresAuthentication(manifest *model.SourceManifest, capability string) bool {
	if manifest == nil {
		return false
	}
	need := authRequirement(capability)
	for _, item := range manifest.RequiresAuthentication {
		if item == need {
			return true
		}
	}
	return false
}

func sourceAllows(source *model.StreamingSource, capability string, session *model.StreamingSession) bool {
	if !sourceReady(source) || !manifestHas(source.Manifest, capability) {
		return false
	}
	if !requiresAuthentication(source.Manifest, capability) {
		return true
	}
	return session != nil && session.SignedIn && !session.Expired
}

func activeStreamingSource(store *uistate.AppStore) *model.StreamingSource {
	id := store.ActiveStreamingSourceID.Get()
	sources := store.StreamingSources.Get()
	if id == "" && len(sources) > 0 {
		id = sources[0].SourceID
	}
	for i := range sources {
		if sources[i].SourceID == id {
			return &sources[i]
		}
	}
	return nil
}

func streamingTabs(source *model.StreamingSource, hasQuery bool) []string {
	if source == nil || source.Manifest == nil {
		return nil
	}
	caps := source.Manifest.Capabilities
	has := func(capability string) bool {
		for _, item := range caps {
			if item == capability {
				return true
			}
		}
		return false
	}
	tabs := make([]string, 0, 3)
	if has("liked_tracks") {
		tabs = append(tabs, "liked")
	}
	if has("playlists") && has("playlist_tracks") {
		tabs = append(tabs, "playlists")
	}
	if has("search") && (hasQuery || len(tabs) == 0) {
		tabs = append(tabs, "search")
	}
	return tabs
}

func streamingTabLabel(tab string) string {
	switch tab {
	case "liked":
		return "Liked Tracks"
	case "playlists":
		return "Playlists"
	default:
		return "Search"
	}
}

func validStreamingTab(requested string, tabs []string) string {
	for _, tab := range tabs {
		if tab == requested {
			return requested
		}
	}
	if len(tabs) > 0 {
		return tabs[0]
	}
	return ""
}

func trackKey(track model.StreamingTrack) string {
	return "stream:" + track.SourceID + ":" + url.QueryEscape(track.RemoteTrackID)
}

func canFindPlayableMatch(sources []model.StreamingSource, track model.StreamingTrack) bool {
	if track.Refusal == nil || track.Refusal.Reason != model.ImportRefusalEmptyURL {
		return false
	}
	for i := range sources {
		source := &sources[i]
		if source.SourceID != track.SourceID && sourceReady(source) && manifestHas(source.Manifest, "search") {
			return true
		}
	}
	return false
}

type streamingPageResult struct {
	tracks    []model.StreamingTrack
	playlists []model.StreamingPlaylist
	playlist  *model.StreamingPlaylistDetail
	cursor    string
	hasMore   bool
	err       error
}

// StreamingBrowser is the capability-driven native streaming catalog browser.
func StreamingBrowser(store *uistate.AppStore, signIn *SignInManager) ui.Element {
	theme := streamingTheme(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(10), style.Padding(12), style.Background(theme.Background))
	root.Label("Streaming browser")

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
		} else if tab == "search" {
			operation = "search"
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
		if source == nil || operation == "" || !sourceAllows(source, operation, session) || store.Services == nil || store.Services.Catalog == nil {
			return
		}
		if operation == "search" && strings.TrimSpace(store.SearchQuery.Peek()) == "" {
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
		sourceID := source.SourceID
		query := store.SearchQuery.Peek()
		catalog := store.Services.Catalog
		store.RunValue("Load streaming catalog", func(ctx context.Context) (any, error) {
			result := streamingPageResult{}
			var cursorPtr *string
			if cursorValue != "" {
				cursorPtr = &cursorValue
			}
			switch {
			case operation == "playlist_tracks":
				detail, err := catalog.Playlist(ctx, sourceID, playlistID, cursorPtr)
				result.err = err
				if err == nil {
					result.tracks = detail.Tracks
					copy := detail
					result.playlist = &copy
					if detail.NextCursor != nil {
						result.cursor = *detail.NextCursor
						result.hasMore = true
					}
				}
			case operation == "playlists":
				listing, err := catalog.ListPlaylists(ctx, sourceID, cursorPtr)
				result.err = err
				if err == nil {
					result.playlists = listing.Items
					if listing.NextCursor != nil {
						result.cursor = *listing.NextCursor
						result.hasMore = true
					}
				}
			case operation == "search":
				listing, err := catalog.Search(ctx, sourceID, query, cursorPtr)
				result.err = err
				if err == nil {
					result.tracks = listing.Tracks
					if listing.NextCursor != nil {
						result.cursor = *listing.NextCursor
						result.hasMore = true
					}
				}
			default:
				listing, err := catalog.Browse(ctx, sourceID, cursorPtr)
				result.err = err
				if err == nil {
					result.tracks = listing.Tracks
					if listing.NextCursor != nil {
						result.cursor = *listing.NextCursor
						result.hasMore = true
					}
				}
			}
			return result, nil
		}, func(value any) {
			if serial != loadSerial {
				return
			}
			result := value.(streamingPageResult)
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
					items = append(append([]model.StreamingPlaylist(nil), store.StreamingPlaylists.Peek()...), items...)
				}
				store.StreamingPlaylists.Set(items)
				return
			}
			tracks := result.tracks
			if more {
				tracks = append(append([]model.StreamingTrack(nil), store.StreamingTracks.Peek()...), tracks...)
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
		store.RunValue("Import streaming tracks", func(ctx context.Context) (any, error) {
			return store.Services.Catalog.ImportTracks(ctx, sourceID, remoteIDs)
		}, func(value any) {
			if progress, ok := value.(model.StreamingImportProgress); ok {
				state := &uistate.StreamingImportState{SourceID: sourceID, Active: progress.Status == model.StreamingImportAwaitingDecision, Total: uint32(len(remoteIDs))}
				copy := progress
				state.Result = &copy
				store.StreamingImport.Set(state)
			}
		})
	}

	root.Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text("Source").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			ui.For(store.StreamingSources, func(source model.StreamingSource) string { return source.SourceID }, func(source model.StreamingSource) {
				variant := uikit.ButtonGhost
				if source.SourceID == store.ActiveStreamingSourceID.Peek() || (store.ActiveStreamingSourceID.Peek() == "" && source.SourceID == store.StreamingSources.Peek()[0].SourceID) {
					variant = uikit.ButtonSecondary
				}
				uikit.Button(theme, source.Name, uikit.ButtonOptions{Variant: variant, Size: uikit.ButtonSmall, OnClick: func() {
					store.ActiveStreamingSourceID.Set(source.SourceID)
					selectedPlaylist.Set("")
					requestedTab.Set("")
				}})
			})
			ui.Box().Style(style.Grow(1))
			StreamingAccountMenu(store, signIn)
		})

		ui.Dynamic(func() {
			source, session, tab, operation, playlistID := currentOperation()
			if source == nil {
				uikit.EmptyState(theme, uikit.IconMusic, "No streaming source", "Install or enable a streaming source to browse online karaoke.")
				return
			}
			tabs := streamingTabs(source, store.SearchQuery.Get() != "")
			if len(tabs) == 0 {
				uikit.EmptyState(theme, uikit.IconMusic, source.Name, "This source does not expose liked tracks, playlists or search.")
				return
			}

			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				for _, item := range tabs {
					tabName := item
					variant := uikit.ButtonGhost
					if tabName == tab {
						variant = uikit.ButtonSecondary
					}
					uikit.Button(theme, streamingTabLabel(tabName), uikit.ButtonOptions{Variant: variant, Size: uikit.ButtonSmall, OnClick: func() {
						requestedTab.Set(tabName)
						selectedPlaylist.Set("")
					}})
				}
				ui.Box().Style(style.Grow(1))
				if manifestHas(source.Manifest, "search") {
					uikit.TextField(theme, searchDraft, "Search this source").Style(style.Width(260)).OnKey(func(k ui.KeyEvent) bool {
						if k.Key == ui.KeyEnter {
							store.SearchQuery.Set(strings.TrimSpace(searchDraft.Peek()))
							requestedTab.Set("search")
							return true
						}
						return false
					})
					uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconSearch, AriaLabel: "Search", OnClick: func() {
						store.SearchQuery.Set(strings.TrimSpace(searchDraft.Peek()))
						requestedTab.Set("search")
					}})
				}
			})

			if !sourceAllows(source, operation, session) {
				if requiresAuthentication(source.Manifest, operation) {
					SignInChallengeView(store, signIn)
				} else {
					uikit.EmptyState(theme, uikit.IconMusic, "Source unavailable", streamingSourceStateText(source))
				}
				return
			}

			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				if playlistID != "" {
					uikit.Button(theme, "Back to playlists", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { selectedPlaylist.Set("") }})
				}
				uikit.Button(theme, func() string {
					if selectMode.Get() {
						return "Done selecting"
					}
					return "Select"
				}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
					selectMode.Set(!selectMode.Peek())
					if selectMode.Peek() {
						for _, key := range selected.PeekKeys() {
							selected.Set(key, false)
						}
					}
				}})
				ui.Show(func() bool { return selectMode.Get() && selected.Len() > 0 }, func() {
					uikit.Button(theme, func() string { return fmt.Sprintf("Import %d selected", selected.Len()) }, uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonSmall, OnClick: func() {
						ids := selectedRemoteIDs(selected, store.StreamingTracks.Peek())
						importTracks(source.SourceID, ids)
					}})
				})
				ui.Show(loading, func() { uikit.Spinner(theme) })
			})

			ui.Show(func() bool { return errorText.Get() != "" }, func() {
				uikit.Banner(theme, uikit.BannerOptions{Kind: uikit.BannerError, Title: "Streaming catalog", Message: errorText.Get()})
			})

			if tab == "playlists" && playlistID == "" {
				streamingPlaylistList(store, selectedPlaylist)
			} else {
				streamingTrackList(store, selected, selectMode, importTracks)
			}
			ui.Show(func() bool { return hasMore.Get() }, func() {
				uikit.Button(theme, "Load More", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { loadPage(true) }, Disabled: loading}).Style(style.AlignSelf(style.Center))
			})
			StreamingImportBar(store)
		})
	})
	return root
}

func streamingSourceStateText(source *model.StreamingSource) string {
	if source == nil {
		return "No source is selected."
	}
	if source.LastError != nil && source.LastError.Message != "" {
		return source.LastError.Message
	}
	if !source.Enabled {
		return "This source is disabled."
	}
	if !source.Loaded {
		return "This source is not loaded."
	}
	return "This source cannot be used right now."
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

func streamingCover(url *string, size float32) ui.Element {
	if url != nil && *url != "" {
		return netimage.Image(*url, netimage.Options{MaxSide: int(size * 3)}).Style(style.Width(size), style.Height(size), style.Radius(6), style.NoShrink(true))
	}
	return ui.Box().Style(style.Width(size), style.Height(size), style.Radius(6), style.Background(style.RGBA(255, 255, 255, 0.08)), style.NoShrink(true)).Children(func() {
		uikit.Icon(uikit.IconMusic, size*0.48).Style(style.TextColor(style.RGBA(255, 255, 255, 0.35)))
	})
}

func streamingTrackList(store *uistate.AppStore, selected *ui.Set[string], selectMode *ui.Signal[bool], importTracks func(string, []string)) {
	theme := streamingTheme(store)
	ui.Show(func() bool { return len(store.StreamingTracks.Get()) == 0 }, func() {
		uikit.EmptyState(theme, uikit.IconMusic, "No tracks", "Tracks from this streaming source will appear here.")
	})
	list := ui.List(store.StreamingTracks, trackKey, func(track model.StreamingTrack, row ui.ListRow) {
		_ = row
		ui.Row().Style(style.Height(56), style.Align(style.Center), style.Gap(10), style.Padding(4, 8)).Children(func() {
			ui.Show(selectMode, func() {
				key := trackKey(track)
				checked := ui.NewSignal(selected.PeekHas(key)).OwnedWrite()
				ui.Effect(func() { checked.Set(selected.Has(key)) })
				box := ui.Checkbox(checked, "")
				box.Label("Select " + track.Title)
				box.OnChange(func() {
					selected.Set(key, checked.Peek())
				})
			})
			streamingCover(track.CoverURL, 40)
			ui.Column().Style(style.Grow(1), style.Gap(2), style.MinWidth(0)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Text(track.Title).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.Ellipsis("…"))
					if track.LibrarySongID != nil {
						uikit.Badge(theme, "In library", uikit.BadgeSuccess)
					} else if canFindPlayableMatch(store.StreamingSources.Peek(), track) {
						uikit.Badge(theme, "Match", uikit.BadgeAccent)
					} else if track.Refusal != nil {
						uikit.Badge(theme, "Unavailable", uikit.BadgeWarning)
					}
				})
				artist := track.Artist
				if track.Album != nil && *track.Album != "" {
					artist += " · " + *track.Album
				}
				ui.Text(artist).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small), style.Ellipsis("…"))
			})
			if track.DurationMS != nil {
				ui.Text(formatMS(*track.DurationMS)).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			}
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPlay, AriaLabel: "Preview " + track.Title, OnClick: func() {
				store.PlaySong(trackKey(track))
			}})
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconDownload, AriaLabel: "Import " + track.Title, OnClick: func() {
				importTracks(track.SourceID, []string{track.RemoteTrackID})
			}})
		})
	}).RowHeight(56).EstimatedRowHeight(56).Overscan(8)
	list.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(160))
}

func streamingPlaylistList(store *uistate.AppStore, selectedPlaylist *ui.Signal[string]) {
	theme := streamingTheme(store)
	ui.Show(func() bool { return len(store.StreamingPlaylists.Get()) == 0 }, func() {
		uikit.EmptyState(theme, uikit.IconMusic, "No playlists", "Playlists from this streaming source will appear here.")
	})
	list := ui.List(store.StreamingPlaylists, func(p model.StreamingPlaylist) string { return p.SourceID + ":" + p.RemoteID }, func(playlist model.StreamingPlaylist, row ui.ListRow) {
		_ = row
		rowEl := ui.Row().Style(style.Height(64), style.Align(style.Center), style.Gap(10), style.Padding(5, 8))
		rowEl.OnClick(func() { selectedPlaylist.Set(playlist.RemoteID) })
		rowEl.Children(func() {
			streamingCover(playlist.CoverURL, 44)
			ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
				ui.Text(playlist.Name).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium))
				count := "Playlist"
				if playlist.TrackCount != nil {
					count = fmt.Sprintf("%d tracks", *playlist.TrackCount)
				}
				ui.Text(count).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			})
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconDownload, AriaLabel: "Import " + playlist.Name, OnClick: func() {
				if store.Services != nil && store.Services.Catalog != nil {
					store.Run("Import streaming playlist", func(ctx context.Context) error {
						_, err := store.Services.Catalog.ImportPlaylist(ctx, playlist.SourceID, playlist.RemoteID)
						return err
					})
				}
			}})
		})
	}).RowHeight(64).EstimatedRowHeight(64).Overscan(8).OnActivate(func(playlist model.StreamingPlaylist) {
		selectedPlaylist.Set(playlist.RemoteID)
	})
	list.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(160))
}

// StreamingAccountMenu is the source account control: sign in, refresh or sign out.
func StreamingAccountMenu(store *uistate.AppStore, signIn *SignInManager) ui.Element {
	theme := streamingTheme(store)
	open := ui.NewSignal(false)
	label := func() string {
		source := activeStreamingSource(store)
		if source == nil {
			return "Account"
		}
		if session, ok := store.StreamingSessions.Get()[source.SourceID]; ok && session.SignedIn {
			if session.DisplayName != nil && *session.DisplayName != "" {
				return *session.DisplayName
			}
			return "Signed in"
		}
		return "Sign in"
	}
	button := uikit.Button(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconGlobe, OnClick: func() {
		source := activeStreamingSource(store)
		if source == nil {
			return
		}
		session := store.StreamingSessions.Peek()[source.SourceID]
		if session.SignedIn {
			open.Set(!open.Peek())
		} else if signIn != nil {
			signIn.Begin(source.SourceID)
		}
	}})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(180), style.Padding(8), style.Background(theme.SurfaceOverlay), style.BorderColor(theme.Border))
		uikit.Button(theme, "Refresh account", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			source := activeStreamingSource(store)
			if source != nil && store.Services != nil && store.Services.SourceHost != nil {
				store.RunValue("Refresh streaming account", func(ctx context.Context) (any, error) {
					return store.Services.SourceHost.Session(ctx, source.SourceID)
				}, func(value any) {
					if session, ok := value.(model.StreamingSession); ok {
						sessions := make(map[string]model.StreamingSession, len(store.StreamingSessions.Peek())+1)
						for id, item := range store.StreamingSessions.Peek() {
							sessions[id] = item
						}
						sessions[session.SourceID] = session
						store.StreamingSessions.Set(sessions)
					}
				})
			}
		}}).Style(style.Width(style.Fill))
		uikit.Button(theme, "Sign out", uikit.ButtonOptions{Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			source := activeStreamingSource(store)
			if source == nil || store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			doSignOut := func() {
				store.Run("Sign out streaming source", func(ctx context.Context) error {
					return store.Services.SourceHost.SignOut(ctx, source.SourceID)
				})
			}
			if len(source.ActiveWork) > 0 {
				store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogConfirmation, Confirmation: &uistate.ConfirmationDialog{
					Title: "Sign out?", Message: "This source has active work. Signing out may cancel it.", ConfirmLabel: "Sign out", CancelLabel: "Cancel", Danger: true,
					OnConfirm: func() { store.CloseDialog(); doSignOut() },
				}})
			} else {
				doSignOut()
			}
		}}).Style(style.Width(style.Fill))
	})
	return button
}

// StreamingImportBar renders active import progress, cancellation and the
// completion/failure summary.
func StreamingImportBar(store *uistate.AppStore) ui.Element {
	theme := streamingTheme(store)
	expanded := ui.NewSignal(false)
	box := ui.Column().Style(style.Gap(6))
	box.Children(func() {
		ui.Show(func() bool { return store.StreamingImport.Get() != nil }, func() {
			state := store.StreamingImport.Get()
			if state == nil {
				return
			}
			card := uikit.Card(theme).Style(style.Padding(10), style.Gap(6))
			card.Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					if state.Active {
						uikit.Spinner(theme)
					}
					title := "Import complete"
					if state.Active {
						title = fmt.Sprintf("Importing %d/%d", state.Completed, state.Total)
						if state.LastTrack != nil && state.LastTrack.Title != "" {
							title += " · " + state.LastTrack.Title
						}
					} else if state.Result != nil {
						title = fmt.Sprintf("Imported %d tracks", len(state.Result.ImportedSongIDs))
					}
					ui.Text(title).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.Grow(1))
					if state.Active {
						uikit.Button(theme, "Cancel", uikit.ButtonOptions{Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, OnClick: func() {
							if store.Services != nil && store.Services.Catalog != nil && state.JobID != "" {
								store.Run("Cancel streaming import", func(ctx context.Context) error {
									return store.Services.Catalog.CancelImport(ctx, state.SourceID, state.JobID)
								})
							}
						}})
					} else {
						uikit.Button(theme, "Dismiss", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { store.StreamingImport.Set(nil) }})
					}
				})
				if state.Active && state.Total > 0 {
					uikit.ProgressBar(theme, float64(state.Completed)/float64(state.Total)).Style(style.Width(style.Fill))
				}
				if state.Result != nil && len(state.Result.Failed) > 0 {
					uikit.Button(theme, func() string {
						if expanded.Get() {
							return fmt.Sprintf("Hide %d failures", len(state.Result.Failed))
						}
						return fmt.Sprintf("Show %d failures", len(state.Result.Failed))
					}, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { expanded.Set(!expanded.Peek()) }})
					ui.Show(expanded, func() {
						for _, failure := range state.Result.Failed {
							ui.Text(fmt.Sprintf("%s — %s (%s)", failure.Title, failure.Artist, failure.Reason)).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						}
					})
				}
			})
		})
	})
	return box
}

// GlobalSearchView groups local library results first, then results from each
// capable streaming source.
func GlobalSearchView(store *uistate.AppStore) ui.Element {
	theme := streamingTheme(store)
	results := ui.NewSignalFunc(map[string][]model.StreamingTrack{}, nil)
	cursors := ui.NewSignalFunc(map[string]string{}, nil)
	more := ui.NewSignalFunc(map[string]bool{}, nil)
	loading := ui.NewSignalFunc(map[string]bool{}, nil)
	errorsBySource := ui.NewSignalFunc(map[string]string{}, nil)

	copyMap := func(in map[string][]model.StreamingTrack) map[string][]model.StreamingTrack {
		out := make(map[string][]model.StreamingTrack, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	copyStrings := func(in map[string]string) map[string]string {
		out := make(map[string]string, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	copyBools := func(in map[string]bool) map[string]bool {
		out := make(map[string]bool, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}

	searchSource := func(source model.StreamingSource, query string, appendMore bool) {
		if query == "" || store.Services == nil || store.Services.Catalog == nil {
			return
		}
		loadingMap := copyBools(loading.Peek())
		loadingMap[source.SourceID] = true
		loading.Set(loadingMap)
		cursorValue := ""
		if appendMore {
			cursorValue = cursors.Peek()[source.SourceID]
		}
		catalog := store.Services.Catalog
		store.RunValue("Search streaming source", func(ctx context.Context) (any, error) {
			var cursorPtr *string
			if cursorValue != "" {
				cursorPtr = &cursorValue
			}
			listing, err := catalog.Search(ctx, source.SourceID, query, cursorPtr)
			return struct {
				listing model.StreamingTrackListing
				err     error
			}{listing: listing, err: err}, nil
		}, func(value any) {
			out := value.(struct {
				listing model.StreamingTrackListing
				err     error
			})
			if strings.TrimSpace(store.SearchQuery.Peek()) != query {
				return
			}
			loadingMap := copyBools(loading.Peek())
			loadingMap[source.SourceID] = false
			loading.Set(loadingMap)
			if out.err != nil {
				errorMap := copyStrings(errorsBySource.Peek())
				errorMap[source.SourceID] = out.err.Error()
				errorsBySource.Set(errorMap)
				return
			}
			resultMap := copyMap(results.Peek())
			if appendMore {
				resultMap[source.SourceID] = append(resultMap[source.SourceID], out.listing.Tracks...)
			} else {
				resultMap[source.SourceID] = out.listing.Tracks
			}
			results.Set(resultMap)
			cursorMap := copyStrings(cursors.Peek())
			moreMap := copyBools(more.Peek())
			if out.listing.NextCursor != nil {
				cursorMap[source.SourceID] = *out.listing.NextCursor
				moreMap[source.SourceID] = true
			} else {
				delete(cursorMap, source.SourceID)
				moreMap[source.SourceID] = false
			}
			cursors.Set(cursorMap)
			more.Set(moreMap)
			errorMap := copyStrings(errorsBySource.Peek())
			delete(errorMap, source.SourceID)
			errorsBySource.Set(errorMap)
		})
	}

	ui.Watch(func() string {
		query := strings.TrimSpace(store.SearchQuery.Get())
		sources := store.StreamingSources.Get()
		sessions := store.StreamingSessions.Get()
		keyParts := make([]string, 0, len(sources)+1)
		keyParts = append(keyParts, query)
		for _, source := range sources {
			session := sessions[source.SourceID]
			keyParts = append(keyParts, fmt.Sprintf("%s:%t:%t:%t:%s:%v", source.SourceID, session.SignedIn, session.Expired, sourceReady(&source), source.State, source.Manifest.Capabilities))
		}
		return strings.Join(keyParts, "\x00")
	}, func(_, _ string) {
		query := strings.TrimSpace(store.SearchQuery.Peek())
		sources := store.StreamingSources.Peek()
		sessions := store.StreamingSessions.Peek()
		results.Set(map[string][]model.StreamingTrack{})
		cursors.Set(map[string]string{})
		more.Set(map[string]bool{})
		errorsBySource.Set(map[string]string{})
		if query == "" {
			return
		}
		for _, source := range sources {
			session := sessions[source.SourceID]
			if sourceAllows(&source, "search", &session) {
				searchSource(source, query, false)
			}
		}
	})

	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(14), style.Padding(16), style.Background(theme.Background))
	root.Label("Global search")
	root.Children(func() {
		ui.Dynamic(func() {
			query := strings.TrimSpace(store.SearchQuery.Get())
			if query == "" {
				uikit.EmptyState(theme, uikit.IconSearch, "Search everywhere", "Search the local library and signed-in streaming sources.")
				return
			}
			local := localSongMatches(store.Songs.Get(), query, 8)
			ui.Column().Style(style.Gap(6)).Children(func() {
				uikit.SectionHeader(theme, "Local library")
				if len(local) == 0 {
					ui.Text("No local matches").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
				}
				for _, song := range local {
					s := song
					row := ui.Row().Style(style.Align(style.Center), style.Gap(10), style.Padding(6, 8), style.Radius(theme.Radius.MD), style.Background(theme.Surface))
					row.Children(func() {
						ui.Column().Style(style.Grow(1)).Children(func() {
							ui.Text(stringOrNil(s.Title, "Untitled")).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium))
							ui.Text(stringOrNil(s.Artist, "")).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						})
						uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPlay, AriaLabel: "Play " + stringOrNil(s.Title, "song"), OnClick: func() { store.PlaySong(s.Hash) }})
					})
				}
			})

			for _, source := range store.StreamingSources.Get() {
				source := source
				if !manifestHas(source.Manifest, "search") {
					continue
				}
				session := store.StreamingSessions.Get()[source.SourceID]
				ui.Column().Style(style.Gap(6)).Children(func() {
					uikit.SectionHeader(theme, source.Name)
					if !sourceAllows(&source, "search", &session) {
						ui.Text("Sign in to search this source.").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						return
					}
					if errorsBySource.Get()[source.SourceID] != "" {
						ui.Text(errorsBySource.Get()[source.SourceID]).Style(style.TextColor(theme.Danger), style.FontSize(theme.Type.Small))
						return
					}
					tracks := results.Get()[source.SourceID]
					if loading.Get()[source.SourceID] && len(tracks) == 0 {
						ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
							uikit.Spinner(theme)
							ui.Text("Searching…").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						})
						return
					}
					if len(tracks) == 0 {
						ui.Text("No matches").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
						return
					}
					for _, track := range tracks {
						track := track
						row := ui.Row().Style(style.Align(style.Center), style.Gap(10), style.Padding(5, 8), style.Radius(theme.Radius.MD), style.Background(theme.Surface))
						row.Children(func() {
							streamingCover(track.CoverURL, 34)
							ui.Column().Style(style.Grow(1)).Children(func() {
								ui.Text(track.Title).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium))
								ui.Text(track.Artist).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
							})
							uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPlay, AriaLabel: "Preview " + track.Title, OnClick: func() { store.PlaySong(trackKey(track)) }})
						})
					}
					if more.Get()[source.SourceID] {
						uikit.Button(theme, "Load More", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() { searchSource(source, query, true) }})
					}
				})
			}
		})
	})
	return root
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
