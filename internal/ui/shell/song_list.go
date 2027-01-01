package shell

import (
	"fmt"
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

func songCover(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Box().Style(s.Width(36), s.Height(36), s.NoShrink(true), s.Radius(6),
		s.Background(rowOverlay()), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip), uikit.Artwork).Children(func() {
		ui.DynamicOn(func() *ui.Bitmap {
			return store.CoverBitmap(&song, model.CoverArtThumb)
		}, func(bitmap *ui.Bitmap) {
			if bitmap != nil {
				ui.Image(bitmap).Fit(ui.Cover).Style(s.Width(36), s.Height(36))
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

func songStemBadge(store *appstate.Store, theme uikit.Theme, status model.SeparationStatus) {
	fourStem := status.StemPaths.Drums != nil
	digits, key := "2", "sidebar.twoStem"
	fg, bg := theme.Success, theme.SuccessSoft
	if fourStem {
		digits, key = "4", "sidebar.fourStem"
		fg, bg = theme.Accent, theme.AccentSoft
	}
	label := tr(store, key)
	ui.Box().Role(ui.RoleImage).Label(label).Tooltip(label).Style(
		s.Width(18), s.Height(18), s.MinWidth(18), s.Radius(4), s.Background(bg),
		s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true), uikit.Tactilely(uikit.Chip(fg)),
	).Children(func() {
		txt(digits, 10, fg, s.FontWeight(s.Semibold), s.LineHeight(1))
	})
}

func songTitleRow(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.MinWidth(0.01), s.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			playback := store.Playback.Get()
			current := playback.SongID != nil && *playback.SongID == song.Hash
			switch {
			case current && playback.IsPlaying:
				dot(6, theme.Accent)
			case current && playback.State == model.PlaybackLoading:
				ui.Spinner().Label(tr(store, "player.loading")).Style(s.Width(10), s.Height(10), s.TextColor(theme.TextDim), s.NoShrink(true))
			}
		})
		txt(songDisplayTitle(store, song), 13, theme.Text, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0.01), s.SingleLine(true), s.Ellipsis("…"))
		ui.Dynamic(func() {
			status, hasStatus := songSeparationStatus(store, song)
			if !hasStatus || status.State != model.SeparationCompleted {
				return
			}
			songStemBadge(store, theme, status)
		})
	})
}

func songBatchProgress(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Dynamic(func() {
		status, hasStatus := songSeparationStatus(store, song)
		if !batchSeparationInProgress(store.BatchSeparation.Get()) || !hasStatus || status.State != model.SeparationRunning {
			return
		}
		// Drawn over the row's bottom edge, under the text column, so the
		// row keeps its height while a batch runs.
		ui.ProgressBar(float64(status.Percent)/100).Label(tr(store, "songProperties.separating")).Style(s.Position(s.Absolute), s.Left(52), s.Right(8), s.Bottom(3), s.Height(2), s.Radius(9999))
	})
}

func songMetaRow(store *appstate.Store, theme uikit.Theme, song model.Song) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.MinWidth(0.01), s.NoShrink(true)).Children(func() {
		txt(songDisplayArtist(store, song), 12, theme.TextDim, s.Grow(1), s.MinWidth(0.01), s.SingleLine(true), s.Ellipsis("…"))
		if badge := mediaGBadgeLabel(song); badge != "" {
			txt(badge, 9, theme.TextDim, s.FontWeight(s.Semibold), s.LineHeight(1), s.LetterSpacing(0.72), s.Background(rowOverlay()), s.Padding(1, 4.875), s.Radius(3.25), s.NoShrink(true))
		}
		ui.Dynamic(func() {
			status, hasStatus := songSeparationStatus(store, song)
			percent := -1
			if hasStatus && status.State == model.SeparationRunning {
				percent = int(status.Percent)
			}
			if percent >= 0 {
				// Same width as the duration it replaces, so the artist
				// column does not jump while the percentage changes.
				ui.Row().Style(s.Width(42), s.MinWidth(42), s.Justify(s.End), s.Align(s.Center), s.Gap(3.25), s.NoShrink(true)).Children(func() {
					ui.Spinner().Label(tr(store, "songProperties.separating")).Style(s.Width(10), s.Height(10), s.TextColor(theme.TextDim))
					stat(theme, fmt.Sprintf("%d%%", percent))
				})
				return
			}
			stat(theme, formatDuration(song.DurationMS), s.Width(42), s.MinWidth(42), s.TextAlign(s.End), s.NoShrink(true))
		})
	})
}

func songRow(store *appstate.Store, theme uikit.Theme, song model.Song, r ui.ListRow, focusVisible func() bool, playlistTracks *ui.Signal[map[string][]string]) {
	// The list sets the row element's style itself as rows are chosen and
	// the focus moves, so the row's look lives on a box inside it.
	row := r.Element().Label(songDisplayTitle(store, song)).Description(songDisplayArtist(store, song))
	playing := func() bool {
		id := store.Playback.Get().SongID
		return id != nil && *id == song.Hash
	}
	ui.Effect(func() {
		if playing() {
			row.Current(ui.CurrentItem)
		} else {
			row.Current(ui.CurrentNone)
		}
	})
	attachContextMenu(row, songContextMenu(store, song, playlistTracks))
	row.Children(func() {
		look := ui.Box().FocusRingOffset(-2).Style(s.Width(s.Percent(100)), s.Position(s.Relative), s.Padding(6, 8, 6, 6), s.Radius(8), s.Cursor(s.CursorPointer), s.TextColor(theme.Text),
			selectableAttr(theme, func() bool {
				return playing() || slices.Contains(store.SelectedSongIDs.Get(), song.Hash)
			}),
		)
		ui.Effect(func() {
			if r.Focused() && focusVisible() {
				look.DrawOver(func(p *ui.Painter, box ui.Rect) { p.FocusRing(box, 8) })
			} else {
				look.DrawOver(nil)
			}
		})
		look.Children(func() {
			ui.Row().Style(s.Width(s.Percent(100)), s.Align(s.Center), s.Gap(10)).Children(func() {
				songCover(store, theme, song)
				ui.Column().Style(s.Grow(1), s.MinWidth(0.01), s.Justify(s.Center), s.Gap(1)).Children(func() {
					songTitleRow(store, theme, song)
					songMetaRow(store, theme, song)
				})
			})
			songBatchProgress(store, theme, song)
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
	buckets := alphabetLetters[:]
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

func songList(store *appstate.Store, theme uikit.Theme, playlistTracks *ui.Signal[map[string][]string], libraryFilter *ui.Signal[string], libraryIndex *LibraryIndex) ui.Element {
	libraryView := useSidebarLibraryIndex(store, libraryIndex, libraryFilter)
	visible := ui.NewMemoFunc(func() []model.Song {
		songs := store.Songs.Get()
		playlistID := store.ActivePlaylistID.Get()
		if playlistID != "" {
			libraryIndex.UpdateSongs(songs)
			songs = orderedPlaylistSongs(songs, playlistTracks.Get()[playlistID])
			return libraryIndex.FilterOrderedSongs(songs, store.SearchQuery.Get())
		}
		return libraryView.Get().Songs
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
		var list *ui.ListElement[model.Song, string]
		list = ui.List(visible, func(song model.Song) string { return song.Hash }, func(song model.Song, r ui.ListRow) {
			songRow(store, theme, song, r, list.FocusVisible, playlistTracks)
		})
		// The rows paint their own selected look; the list adds none of its own.
		list.EstimatedRowHeight(48).Overscan(8).SelectMany(selected).SelectionColor(s.Transparent).OnActivate(func(song model.Song) { playSong(store, song.Hash) })
		list.Label(func() string {
			if store.ActivePlaylistID.Get() != "" {
				return tr(store, "playlist.section")
			}
			return tr(store, "sidebar.localMusic")
		}).Style(s.Grow(1), s.MinHeight(0.01), s.Width(s.Percent(100)), s.Height(s.Percent(100)), s.Gap(4),
			s.Dynamic(func() s.Attr {
				if showRail() {
					return s.Padding(0, 24, 0, 0)
				}
				return s.Padding(0)
			}),
		)

		railButtons := map[string]ui.Element{}
		jumpToLetter := func(letter string) {
			if i, bucket, ok := resolveAlphabetIndex(libraryView.Get().AlphabetIndex, letter); ok {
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
