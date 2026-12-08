package windows

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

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
		return "Liked songs"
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

func playStreamingTrack(store *uistate.AppStore, track model.StreamingTrack) {
	if track.LibrarySongID != nil && *track.LibrarySongID != "" {
		store.PlaySong(*track.LibrarySongID)
		return
	}
	if store.Services == nil || store.Services.Catalog == nil {
		return
	}
	store.RunValue("Play streaming preview", func(ctx context.Context) (any, error) {
		return store.Services.Catalog.Preview(ctx, track.SourceID, track.RemoteTrackID)
	}, func(value any) {
		if preview, ok := value.(model.StreamingPreview); ok {
			store.PlayStreamingPreview(preview)
		}
	})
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
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(16.25, 19.5, 78, 19.5), style.Background(theme.Surface))
	root.Label("Streaming browser")

	requestedTab := ui.NewSignal("")
	selectedPlaylist := ui.NewSignal("")
	playlistDetail := ui.NewSignal[*model.StreamingPlaylistDetail](nil)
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
			if result.playlist != nil {
				detail := *result.playlist
				if more {
					if previous := playlistDetail.Peek(); previous != nil {
						detail.Tracks = append(append([]model.StreamingTrack(nil), previous.Tracks...), result.tracks...)
					}
				}
				playlistDetail.Set(&detail)
			} else if operation != "playlist_tracks" {
				playlistDetail.Set(nil)
			}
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
		ui.Dynamic(func() {
			source, session, tab, operation, playlistID := currentOperation()
			title := "Source unavailable"
			if source != nil {
				title = source.Name
				if title == "" {
					title = source.SourceID
				}
			} else if store.ActiveStreamingSourceID.Get() != "" {
				title = store.ActiveStreamingSourceID.Get()
			}
			header := ui.Row().Style(style.Width(style.Fill), style.MinHeight(29.25), style.Align(style.Center), style.Gap(9.75), style.MarginBottom(16.25))
			header.Children(func() {
				ui.Text(title).Style(style.FontSize(19.5), style.FontWeight(style.Semibold), style.LetterSpacing(-0.4875), style.TextColor(theme.Text), style.MinWidth(0), style.Ellipsis("…"))
				ui.Spacer()
				signedIn := session != nil && session.SignedIn && !session.Expired
				challengeActive := store.ActiveSignInChallenge.Get() != nil
				available := sourceAllows(source, operation, session)
				if signedIn {
					StreamingAccountMenu(store, signIn)
				} else if source != nil && streamingHasAuth(source.Manifest) && sourceReady(source) && available && !challengeActive {
					streamingButton(theme, "Sign in", streamingButtonDefault, func() {
						if signIn != nil {
							signIn.Begin(source.SourceID)
						}
					})
				}
			})

			if source == nil || !sourceReady(source) {
				ui.Text("Source unavailable. Open Preferences to manage it.").Style(style.TextColor(theme.TextDim), style.FontSize(13))
				return
			}
			tabs := streamingTabs(source, store.SearchQuery.Get() != "")
			if len(tabs) == 0 {
				ui.Text("This source has no supported browsing operations.").Style(style.TextColor(theme.TextDim), style.FontSize(13))
				return
			}

			if store.ActiveSignInChallenge.Get() != nil && sourceAllows(source, operation, session) {
				SignInChallengeView(store, signIn)
			}

			if manifestHas(source.Manifest, "search") {
				searchSection := ui.Column().Style(style.Width(style.Fill), style.Gap(4.875), style.MarginBottom(13))
				searchSection.Children(func() {
					form := ui.Row().Style(style.Width(style.Fill), style.Gap(6.5), style.Align(style.Center))
					form.Children(func() {
						fieldWrap := ui.Box().Style(style.Position(style.Relative), style.Grow(1), style.MinWidth(0))
						fieldWrap.Children(func() {
							uikit.TextField(theme, searchDraft, "Search source songs").Style(
								style.Width(style.Fill), style.Height(29.25), style.Radius(6.5), style.Padding(3.25, 29.25, 3.25, 26),
								style.FontSize(13), style.Background(style.Transparent), style.BorderColor(theme.Border),
								style.FocusVisible(style.BorderColor(theme.FocusRing), style.Shadow(style.BoxShadow{Spread: 3, Color: theme.FocusRing})),
							).OnKey(func(k ui.KeyEvent) bool {
								if k.Key == ui.KeyEnter {
									store.SearchQuery.Set(strings.TrimSpace(searchDraft.Peek()))
									requestedTab.Set("search")
									return true
								}
								return false
							})
							uikit.Icon(uikit.IconSearch, 13).Style(style.Position(style.Absolute), style.Left(8.125), style.Top(8.125), style.TextColor(theme.TextDim)).IgnoreInput(true)
							ui.Show(func() bool { return searchDraft.Get() != "" }, func() {
								clear := streamingIconButton(theme, "Clear search", uikit.IconClose, func() {
									searchDraft.Set("")
									store.SearchQuery.Set("")
								})
								clear.Style(style.Position(style.Absolute), style.Right(1.625), style.Top(1.625))
							})
						})
						search := streamingButton(theme, "Search", streamingButtonSecondary, func() {
							store.SearchQuery.Set(strings.TrimSpace(searchDraft.Peek()))
							requestedTab.Set("search")
						})
						search.Style(style.Height(29.25))
					})
					if !sourceAllows(source, "search", session) {
						ui.Text("Sign in to search "+source.Name).Style(style.FontSize(12), style.TextColor(theme.TextDim))
					}
				})
			}

			streamingLineTabs(theme, tabs, tab, func(next string) {
				requestedTab.Set(next)
				selectedPlaylist.Set("")
			})

			content := ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.MarginTop(13))
			content.Children(func() {
				isDetail := tab == "playlists" && playlistID != ""
				if isDetail {
					back := streamingButton(theme, "Back", streamingButtonGhost, func() { selectedPlaylist.Set("") })
					back.Style(style.AlignSelf(style.Start), style.MarginLeft(-8.125), style.MarginBottom(9.75), style.TextColor(theme.TextDim))
				}

				available := sourceAllows(source, operation, session)
				if !available {
					if requiresAuthentication(source.Manifest, operation) {
						SignInChallengeView(store, signIn)
					} else {
						ui.Text("Source unavailable. Open Preferences to manage it.").Style(style.TextColor(theme.TextDim), style.FontSize(13))
					}
					return
				}

				if isDetail {
					streamingPlaylistDetailHeader(playlistDetail.Get(), theme)
				}

				ui.Show(func() bool { return errorText.Get() != "" }, func() {
					uikit.Banner(theme, uikit.BannerOptions{Kind: uikit.BannerError, Title: "Couldn't load this list.", Message: errorText.Get()})
				})

				if tab == "playlists" && !isDetail {
					streamingPlaylistList(store, selectedPlaylist)
				} else {
					canImport := sourceAllows(source, "import", session)
					if canImport && len(store.StreamingTracks.Get()) > 0 {
						actions := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6.5), style.MarginBottom(9.75))
						actions.Children(func() {
							ui.Show(selectMode, func() {
								streamingButton(theme, func() string { return fmt.Sprintf("Import %d selected", selected.Len()) }, streamingButtonDefault, func() {
									ids := selectedRemoteIDs(selected, store.StreamingTracks.Peek())
									importTracks(source.SourceID, ids)
								}).Disabled(func() bool { return selected.Len() == 0 })
							}, func() {
								if isDetail {
									streamingButton(theme, "Import playlist", streamingButtonDefault, func() {
										if store.Services != nil && store.Services.Catalog != nil {
											store.Run("Import streaming playlist", func(ctx context.Context) error {
												_, err := store.Services.Catalog.ImportPlaylist(ctx, source.SourceID, playlistID)
												return err
											})
										}
									})
								}
							})
							label := "Select"
							if selectMode.Get() {
								label = "Done"
							}
							streamingButton(theme, label, streamingButtonOutline, func() {
								selectMode.Set(!selectMode.Peek())
								if selectMode.Peek() {
									for _, key := range selected.PeekKeys() {
										selected.Set(key, false)
									}
								}
							})
						})
					}
					streamingTrackList(store, selected, selectMode, importTracks)
				}

				ui.Show(loading, func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6.5), style.Padding(19.5, 0)).Children(func() {
						uikit.Spinner(theme)
						ui.Text("Loading…").Style(style.TextColor(theme.TextDim), style.FontSize(13))
					})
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
					message := "No results"
					if isDetail {
						message = "This playlist has no songs"
					} else if tab == "liked" {
						message = "No liked songs"
					} else if tab == "playlists" {
						message = "No playlists"
					} else if store.SearchQuery.Get() != "" {
						message = "No results for “" + store.SearchQuery.Get() + "”"
					}
					ui.Text(message).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.TextColor(theme.TextDim), style.Padding(32.5, 0), style.FontSize(13))
				})
				ui.Show(func() bool { return hasMore.Get() }, func() {
					row := ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.MarginTop(13))
					row.Children(func() {
						streamingButton(theme, "Load more", streamingButtonOutline, func() { loadPage(true) }).Disabled(loading)
					})
				})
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

type streamingButtonVariant int

const (
	streamingButtonDefault streamingButtonVariant = iota
	streamingButtonSecondary
	streamingButtonOutline
	streamingButtonGhost
)

func streamingHasAuth(manifest *model.SourceManifest) bool {
	if manifest == nil || manifest.Authentication == nil {
		return false
	}
	flow, ok := manifest.Authentication["flow"].(string)
	return ok && flow != "" && flow != "none"
}

func streamingButton(theme uikit.Theme, label any, variant streamingButtonVariant, onClick func()) ui.Element {
	button := ui.ButtonBase()
	if text, ok := label.(string); ok {
		button.Label(text)
	}
	button.Style(
		style.MinHeight(26), style.Padding(0, 8.125), style.Gap(4.875), style.Radius(6.5),
		style.FontSize(13), style.FontWeight(style.Medium), style.BorderWidth(1), style.Align(style.Center), style.Justify(style.Center),
		style.Cursor(style.CursorPointer), style.NoShrink(true),
	)
	switch variant {
	case streamingButtonDefault:
		button.Style(
			style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg), style.BorderColor(style.Transparent),
			style.Hover(style.Background(theme.ControlPrimary.Alpha(0.8))), style.Pressed(style.Background(theme.ControlPrimary.Alpha(0.8))),
		)
	case streamingButtonSecondary:
		button.Style(
			style.Background(theme.Secondary), style.TextColor(theme.Text), style.BorderColor(style.Transparent),
			style.Hover(style.Background(theme.Active)), style.Pressed(style.Background(theme.Active)),
		)
	case streamingButtonOutline:
		button.Style(
			style.Background(theme.Surface), style.TextColor(theme.Text), style.BorderColor(theme.Border),
			style.Hover(style.Background(theme.SurfaceMuted)), style.Pressed(style.Background(theme.SurfaceMuted)),
		)
	case streamingButtonGhost:
		button.Style(
			style.Background(style.Transparent), style.TextColor(theme.TextDim), style.BorderColor(style.Transparent),
			style.Hover(style.Background(theme.SurfaceMuted), style.TextColor(theme.Text)), style.Pressed(style.Background(theme.SurfaceMuted), style.TextColor(theme.Text)),
		)
	}
	if onClick != nil {
		button.OnClick(onClick)
	}
	button.Children(func() {
		switch text := label.(type) {
		case string:
			ui.Text(text)
		case func() string:
			ui.Text(text)
		}
	})
	return button
}

func streamingIconButton(theme uikit.Theme, label string, icon uikit.IconName, onClick func()) ui.Element {
	button := ui.ButtonBase().Label(label).Style(
		style.Width(26), style.MinWidth(26), style.Height(26), style.MinHeight(26), style.Padding(0), style.Radius(9999),
		style.Background(style.Transparent), style.TextColor(theme.TextDim), style.BorderWidth(0),
		style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
	).OnClick(onClick)
	button.Children(func() { uikit.Icon(icon, 13) })
	return button
}

func streamingLineTabs(theme uikit.Theme, tabs []string, active string, onSelect func(string)) ui.Element {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(3.25), style.Background(style.Transparent)).Label("Source library sections")
	row.Children(func() {
		for _, item := range tabs {
			name := item
			button := ui.ButtonBase().Label(streamingTabLabel(name)).Style(
				style.Height(26), style.Padding(1.625, 9.75), style.Background(style.Transparent), style.Radius(0),
				style.BorderWidth(0, 0, 1.625, 0), style.FontSize(13), style.FontWeight(style.Medium), style.Cursor(style.CursorPointer),
				style.Dynamic(func() style.Attr {
					if name == active {
						return style.Of(style.TextColor(theme.Text), style.BorderColor(theme.Text))
					}
					return style.Of(style.TextColor(theme.TextDim), style.BorderColor(style.Transparent))
				}),
				style.Hover(style.TextColor(theme.Text)),
			).OnClick(func() { onSelect(name) })
			button.Children(func() { ui.Text(streamingTabLabel(name)) })
		}
	})
	return row
}

func streamingPlaylistDetailHeader(detail *model.StreamingPlaylistDetail, theme uikit.Theme) ui.Element {
	root := ui.Box().Style(style.Width(style.Fill), style.MarginBottom(16.25))
	if detail == nil {
		return root
	}
	root.Children(func() {
		row := ui.Row().Style(style.Width(style.Fill), style.Align(style.End), style.Gap(16.25))
		row.Children(func() {
			cover := ui.Box().Style(style.Width(104), style.Height(104), style.NoShrink(true), style.Position(style.Relative))
			cover.Children(func() {
				streamingCoverGlow(theme, detail.CoverURL)
				streamingCoverRounded(theme, detail.CoverURL, 104, 9.75)
			})
			column := ui.Column().Style(style.Grow(1), style.MinWidth(0))
			column.Children(func() {
				ui.Text(detail.Name).Style(style.FontSize(19.5), style.FontWeight(style.Semibold), style.LetterSpacing(-0.4875), style.TextColor(theme.Text), style.Ellipsis("…"))
				meta := make([]string, 0, 3)
				if detail.Creator != nil && *detail.Creator != "" {
					meta = append(meta, "by "+*detail.Creator)
				}
				if detail.TrackCount != nil {
					meta = append(meta, streamingSongCount(*detail.TrackCount))
				}
				if detail.UpdatedAtMS != nil && *detail.UpdatedAtMS > 0 {
					meta = append(meta, "updated "+time.UnixMilli(int64(*detail.UpdatedAtMS)).Format("Jan 2, 2006"))
				}
				if len(meta) > 0 {
					ui.Text(strings.Join(meta, " · ")).Style(style.MarginTop(3.25), style.TextColor(theme.TextDim), style.FontSize(13), style.Ellipsis("…"))
				}
				if detail.Description != nil && *detail.Description != "" {
					ui.Text(*detail.Description).Style(style.MarginTop(3.25), style.TextColor(theme.TextDim), style.FontSize(13), style.MaxLines(2))
				}
			})
		})
	})
	return root
}

func streamingCoverGlow(theme uikit.Theme, url *string) {
	if url == nil || *url == "" {
		return
	}
	netimage.Image(*url, netimage.Options{MaxSide: 312}).Style(
		style.Position(style.Absolute), style.Left(0), style.Top(9.75), style.Width(104), style.Height(104),
		style.Radius(9.75), style.Opacity(0.6), style.Blur(16), style.ScaleX(0.92), style.ScaleY(0.96),
		style.Background(theme.SurfaceMuted),
	).IgnoreInput(true)
}

func streamingSongCount(count uint32) string {
	if count == 1 {
		return "1 song"
	}
	return fmt.Sprintf("%d songs", count)
}

func streamingCover(theme uikit.Theme, url *string, size float32) ui.Element {
	return streamingCoverRounded(theme, url, size, 4.875)
}

func streamingCoverRounded(theme uikit.Theme, url *string, size, radius float32) ui.Element {
	if url != nil && *url != "" {
		return netimage.Image(*url, netimage.Options{MaxSide: int(size * 3)}).Style(
			style.Width(size), style.Height(size), style.Radius(radius), style.NoShrink(true),
			style.BorderWidth(1), style.BorderColor(theme.Border), style.Background(theme.SurfaceMuted),
		)
	}
	return ui.Box().Style(
		style.Width(size), style.Height(size), style.Radius(radius), style.Background(theme.SurfaceMuted),
		style.BorderWidth(1), style.BorderColor(theme.Border), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center),
	).Children(func() {
		uikit.Icon(uikit.IconMusic, size*0.36).Style(style.TextColor(theme.TextDim))
	})
}

func streamingTrackList(store *uistate.AppStore, selected *ui.Set[string], selectMode *ui.Signal[bool], importTracks func(string, []string)) {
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
		matchable := canFindPlayableMatch(store.StreamingSources.Peek(), track)
		unavailable := track.Refusal != nil && track.LibrarySongID == nil && !matchable
		rowEl := ui.Row().Style(
			style.Height(56), style.Align(style.Center), style.Gap(11.375), style.Padding(0, 6.5), style.Radius(10),
			style.Cursor(style.CursorPointer),
			style.Dynamic(func() style.Attr {
				if playing() {
					return style.Of(style.Background(theme.GhostHover))
				}
				return style.Of(style.Background(style.Transparent))
			}),
			style.Hover(style.Background(theme.GhostHover)),
		)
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
				box.Style(style.Width(13), style.Height(13), style.NoShrink(true))
				box.Disabled(track.Refusal != nil || track.LibrarySongID != nil)
				box.OnChange(func() { selected.Set(key, checked.Peek()) })
			})
			content := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Gap(11.375))
			if unavailable {
				content.Style(style.Opacity(0.3))
			}
			content.Children(func() {
				streamingCover(theme, track.CoverURL, 32.5)
				info := ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1))
				info.Children(func() {
					ui.Text(track.Title).Style(
						style.FontSize(15), style.FontWeight(style.Semibold), style.Ellipsis("…"),
						style.Dynamic(func() style.Attr {
							if playing() {
								return style.Of(style.TextColor(theme.Accent))
							}
							return style.Of(style.TextColor(theme.Text))
						}),
					)
					ui.Text(track.Artist).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Ellipsis("…"))
				})
				album := ""
				if track.Album != nil {
					album = *track.Album
				}
				ui.Text(album).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13), style.TextColor(theme.TextDim), style.Ellipsis("…"))
				duration := "—"
				if track.DurationMS != nil {
					duration = formatMS(*track.DurationMS)
				}
				ui.Text(duration).Style(style.Width(39), style.NoShrink(true), style.TextAlign(style.End), style.FontSize(13), style.FontFeatures("tnum"), style.TextColor(theme.TextDim))
			})
			actions := ui.Row().Style(style.Width(52), style.NoShrink(true), style.Align(style.Center), style.Justify(style.End))
			actions.Children(func() {
				if track.LibrarySongID != nil {
					ui.Box().Style(style.Width(26), style.Height(26), style.Align(style.Center), style.Justify(style.Center)).Label("In library").Children(func() {
						uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(theme.Success))
					})
				} else if track.Refusal == nil {
					streamingIconButton(theme, "Import "+track.Title, uikit.IconDownload, func() {
						importTracks(track.SourceID, []string{track.RemoteTrackID})
					}).Style(style.Opacity(0), style.GroupHover(style.Opacity(1)), style.FocusVisible(style.Opacity(1)))
				} else if matchable {
					find := ui.Button("Find a playable version").Label("Find a playable version of "+track.Title).Style(
						style.MinHeight(26), style.Padding(0, 9.75), style.Radius(9999), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
						style.Background(style.Transparent), style.TextColor(theme.Text), style.FontSize(12), style.Cursor(style.CursorPointer),
						style.Hover(style.Background(theme.GhostHover)),
					)
					find.Children(func() { ui.Text("Find a playable version") })
				}
			})
		})
	}).RowHeight(56).EstimatedRowHeight(56).Overscan(10)
	list.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(56)).Label("Songs")
}

func streamingPlaylistList(store *uistate.AppStore, selectedPlaylist *ui.Signal[string]) {
	theme := streamingTheme(store)
	grid := ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(210), style.Gap(6.5), style.MarginX(-6.5)).Label("Playlists")
	size := grid.Size()
	grid.Style(style.Columns(func() style.TrackList {
		width := size.Get().Width
		columns := max(1, int((width+6.5)/156.5))
		return style.Repeat(columns, style.Fr(1))
	}))
	grid.Children(func() {
		ui.For(store.StreamingPlaylists, func(p model.StreamingPlaylist) string { return p.SourceID + ":" + p.RemoteID }, func(playlist model.StreamingPlaylist) {
			card := ui.ButtonBase().Label(playlist.Name).Style(
				style.Width(style.Fill), style.Padding(6.5), style.Radius(9.75), style.BorderWidth(0),
				style.Background(style.Transparent), style.Align(style.Start), style.Justify(style.Start), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(theme.Hover)), style.Pressed(style.Background(theme.Hover)),
			).OnClick(func() { selectedPlaylist.Set(playlist.RemoteID) })
			card.Children(func() {
				column := ui.Column().Style(style.Width(style.Fill), style.Align(style.Start))
				column.Children(func() {
					streamingPlaylistCover(playlist.CoverURL, theme)
					ui.Text(playlist.Name).Style(style.Width(style.Fill), style.MarginTop(6.5), style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.TextAlign(style.Start), style.Ellipsis("…"))
					if playlist.TrackCount != nil {
						ui.Text(streamingSongCount(*playlist.TrackCount)).Style(style.Width(style.Fill), style.FontSize(12), style.TextColor(theme.TextDim), style.TextAlign(style.Start), style.Ellipsis("…"))
					}
				})
			})
		})
	})
}

func streamingPlaylistCover(url *string, theme uikit.Theme) ui.Element {
	if url != nil && *url != "" {
		return netimage.Image(*url, netimage.Options{MaxSide: 480}).Style(style.Width(style.Fill), style.AspectRatio(1), style.Radius(6.5), style.NoShrink(true), style.BorderWidth(1), style.BorderColor(theme.Border), style.Background(theme.SurfaceMuted))
	}
	return ui.Box().Style(style.Width(style.Fill), style.AspectRatio(1), style.Radius(6.5), style.Background(theme.SurfaceMuted), style.BorderWidth(1), style.BorderColor(theme.Border), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		uikit.Icon(uikit.IconMusic, 54).Style(style.TextColor(theme.TextDim))
	})
}

// StreamingAccountMenu is the signed-in source account menu.
func StreamingAccountMenu(store *uistate.AppStore, signIn *SignInManager) ui.Element {
	theme := streamingTheme(store)
	open := ui.NewSignal(false)
	displayName := func() string {
		source := activeStreamingSource(store)
		if source == nil {
			return ""
		}
		if session, ok := store.StreamingSessions.Get()[source.SourceID]; ok && session.SignedIn && session.DisplayName != nil {
			return strings.TrimSpace(*session.DisplayName)
		}
		return ""
	}
	button := ui.ButtonBase().Label("Account menu").Style(
		style.Height(29.25), style.MaxWidth(208), style.Padding(0, 8.125, 0, 3.25), style.Gap(6.5), style.Radius(6.5),
		style.Background(style.Transparent), style.BorderWidth(0), style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Hover(style.Background(theme.SurfaceMuted)), style.Pressed(style.Background(theme.SurfaceMuted)),
	).OnClick(func() {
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
	})
	button.Children(func() {
		avatar := ui.Box().Style(style.Width(22.75), style.Height(22.75), style.Radius(9999), style.Background(theme.Secondary), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
		avatar.Children(func() {
			name := displayName()
			if name == "" {
				audienceLucideIcon(`<path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/><circle cx="12" cy="7" r="4"/>`, 13).Style(style.TextColor(theme.Text))
			} else {
				runes := []rune(name)
				ui.Text(strings.ToUpper(string(runes[0]))).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			}
		})
		ui.Show(func() bool { return displayName() != "" }, func() {
			ui.Text(displayName).Style(style.FontSize(13), style.TextColor(theme.Text), style.MinWidth(0), style.Ellipsis("…"))
		})
		uikit.Icon(uikit.IconChevronDown, 13).Style(style.TextColor(theme.TextDim), style.NoShrink(true))
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(130), style.Padding(3.25), style.Background(theme.SurfaceOverlay), style.BorderColor(theme.Border), style.Radius(6.5))
		item := ui.ButtonBase().Label("Sign out").Style(
			style.Width(style.Fill), style.MinHeight(26), style.Padding(3.25, 6.5), style.Gap(6.5), style.Radius(4.875),
			style.Background(style.Transparent), style.BorderWidth(0), style.Align(style.Center), style.Justify(style.Start), style.FontSize(13), style.TextColor(theme.Text), style.Cursor(style.CursorPointer),
			style.Hover(style.Background(theme.Hover)),
		).OnClick(func() {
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
		})
		item.Children(func() {
			audienceLucideIcon(`<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="m16 17 5-5-5-5"/><path d="M21 12H9"/>`, 13)
			ui.Text("Sign out")
		})
	})
	return button
}

// StreamingImportBar renders active import progress, cancellation and the
// completion/failure summary.
func StreamingImportBar(store *uistate.AppStore) ui.Element {
	theme := streamingTheme(store)
	promptedConflict := ""
	ui.Effect(func() {
		state := store.StreamingImport.Get()
		if state == nil || state.Result == nil || state.Result.Conflict == nil {
			return
		}
		key := state.JobID + ":" + state.Result.Conflict.SourceID + ":" + state.Result.Conflict.RemoteTrackID
		if promptedConflict == key {
			return
		}
		promptedConflict = key
		conflict := *state.Result.Conflict
		store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogLibraryDecision, LibraryDecision: &uistate.LibraryDecisionDialog{Conflict: conflict}})
	})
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
							streamingCover(theme, track.CoverURL, 34)
							ui.Column().Style(style.Grow(1)).Children(func() {
								ui.Text(track.Title).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body), style.FontWeight(style.Medium))
								ui.Text(track.Artist).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
							})
							uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPlay, AriaLabel: "Preview " + track.Title, OnClick: func() { playStreamingTrack(store, track) }})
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
