package windows

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

const (
	cardMinWidth  float32 = 132
	cardGap       float32 = 16
	cardTextSpace float32 = 44
	// gridCellInset is the padding ui.GridView puts inside every cell.
	gridCellInset float32 = 6
	searchDelay           = 300 * time.Millisecond
)

// playlistSections are the groups a source may sort its playlists into, in
// the order they show.
var playlistSections = []string{"personal", "charts", "featured", "genres"}

// sourcePage is one list the user opened in a source. A page keeps its items
// and its scroll position while another covers it, so going back is instant.
type sourcePage struct {
	operation string
	section   string
	playlist  *model.StreamingPlaylist
	track     *model.StreamingTrack
	query     string

	// local searches the downloaded songs only.
	local     bool
	tracks    *ui.Signal[[]model.StreamingTrack]
	playlists *ui.Signal[[]model.StreamingPlaylist]
	cursor    *ui.Signal[string]
	loading   *ui.Signal[bool]
	failed    *ui.Signal[bool]
	scroll    *ui.ScrollState
}

func newSourcePage(operation string) *sourcePage {
	return &sourcePage{
		operation: operation,
		tracks:    ui.NewSignalFunc[[]model.StreamingTrack](nil, nil),
		playlists: ui.NewSignalFunc[[]model.StreamingPlaylist](nil, nil),
		cursor:    ui.NewSignal(""), loading: ui.NewSignal(false), failed: ui.NewSignal(false),
		scroll: ui.NewScrollState(),
	}
}

func (p *sourcePage) empty() bool { return len(p.tracks.Get()) == 0 && len(p.playlists.Get()) == 0 }

type sourceBrowser struct {
	store    *appstate.Store
	theme    uikit.Theme
	source   *model.StreamingSource
	session  *model.StreamingSession
	tabs     []string
	tab      *ui.Signal[int]
	roots    map[string]*sourcePage
	pages    *ui.Signal[[]*sourcePage]
	query    *ui.Signal[string]
	likes    *ui.Signal[map[string]bool]
	selected *ui.Set[string]
	width    func() float32
	account  string
	left     time.Time
}

// SourceBrowsers keeps where the user was in each online source while another
// view shows, such as the lyrics of a song played from it.
type SourceBrowsers map[string]*sourceBrowser

// sourceBrowserLife is how long a source left alone keeps its lists before
// they load again.
const sourceBrowserLife = time.Hour

// open returns the browser kept for source, or a new one when it was left too
// long ago or belongs to another account or version.
func (kept SourceBrowsers) open(source *model.StreamingSource, session *model.StreamingSession) *sourceBrowser {
	account := *source.InstalledVersion
	if session != nil && session.SignedIn && !session.Expired {
		account += "\x00signed in\x00"
		if session.DisplayName != nil {
			account += *session.DisplayName
		}
	}
	b := kept[source.SourceID]
	if b == nil || b.account != account || time.Since(b.left) > sourceBrowserLife {
		b = &sourceBrowser{
			account: account, tabs: sourceTabs(source), tab: ui.NewSignal(0), roots: map[string]*sourcePage{},
			pages: ui.NewSignalFunc[[]*sourcePage](nil, nil), query: ui.NewSignal(""),
			likes: ui.NewSignalFunc(map[string]bool{}, nil), selected: ui.NewSet[string](),
		}
		kept[source.SourceID] = b
	}
	b.source, b.session = source, session
	return b
}

// sourceTabs are the lists a source opens with.
func sourceTabs(source *model.StreamingSource) []string {
	var tabs []string
	if source.Declares("playlists") && source.Declares("playlist_tracks") {
		tabs = append(tabs, "playlists")
	}
	if source.Declares("liked_tracks") {
		tabs = append(tabs, "liked_tracks")
	}
	if source.Declares("offline") {
		tabs = append(tabs, "offline")
	}
	return tabs
}

// StreamingBrowser is the capability-driven page for one online source.
func StreamingBrowser(store *appstate.Store, signIn *SignInManager, kept SourceBrowsers) ui.Element {
	theme := streamingTheme(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(14), style.Padding(16, 20, 0, 20), style.Background(theme.Surface)).Label(tr(store, "a11y.streamingBrowser"))
	size := root.Size()
	root.Children(func() {
		ui.DynamicOn(func() string {
			source := activeStreamingSource(store)
			session := streamingSession(store, source)
			active := store.ActiveSignInChallenge.Get()
			if source == nil || !source.Ready() {
				return ""
			}
			return fmt.Sprint(source.SourceID, "\x00", *source.InstalledVersion, "\x00", session != nil && session.SignedIn && !session.Expired, active != nil && active.SourceID == source.SourceID, store.Locale.Get())
		}, func(key string) {
			if key == "" {
				uikit.EmptyState(theme, uikit.IconGlobe, tr(store, "catalog.streaming.title"), tr(store, "catalog.streaming.unavailable"))
				return
			}
			source := ui.Untrack(func() *model.StreamingSource { return activeStreamingSource(store) })
			b := kept.open(source, ui.Untrack(func() *model.StreamingSession { return streamingSession(store, source) }))
			b.store, b.theme, b.width = store, theme, func() float32 { return size.Get().Width - 40 }
			ui.OnCleanup(func() { b.left = time.Now() })
			b.view(signIn)
		})
	})
	return root
}

func (b *sourceBrowser) tr(key string, vars ...map[string]any) string {
	return tr(b.store, "catalog.streaming."+key, vars...)
}

func (b *sourceBrowser) songCount(count uint32) string {
	return b.store.Services.I18n.TCount("catalog.streaming.songCount", int(count))
}

func (b *sourceBrowser) allows(capability string) bool {
	// Downloads belong to an account.
	if capability == "offline" && (b.session == nil || !b.session.SignedIn || b.session.Expired) {
		return false
	}
	return b.source.Allows(capability, b.session)
}

func (b *sourceBrowser) view(signIn *SignInManager) {
	searchable := b.source.Declares("search")
	open := slices.ContainsFunc(append([]string{"search"}, b.tabs...), b.allows)
	b.header(signIn, searchable && open)
	if active := b.store.ActiveSignInChallenge.Peek(); active != nil && active.SourceID == b.source.SourceID {
		SignInChallengeView(b.store, signIn)
		return
	}
	if len(b.tabs) == 0 && !searchable {
		uikit.EmptyState(b.theme, uikit.IconGlobe, b.source.Name, b.tr("noOperations"))
		return
	}
	if !open {
		streamingConnectCard(b.store, b.theme, signIn, b.source)
		return
	}
	if len(b.tabs) != 0 {
		ui.Watch(b.tab.Get, func(i, _ int) { b.openTab(i) })
	}
	sessionSigFor := func(sessions map[string]model.StreamingSession) string {
		s := sessions[b.source.SourceID]
		if !s.SignedIn {
			return "out"
		}
		return "in:" + s.AccountID
	}
	initialSession := sessionSigFor(b.store.StreamingSessions.Peek())
	ui.Watch(func() string { return sessionSigFor(b.store.StreamingSessions.Get()) }, func(next, _ string) {
		if next != initialSession {
			initialSession = next
			b.reloadPages()
		}
	})
	if b.allows("offline") {
		b.watchOffline()
	}
	ui.Show(func() bool { return len(b.tabs) > 1 && len(b.pages.Get()) == 1 }, func() {
		uikit.Row(12, func() {
			labels := map[string]string{"playlists": b.tr("playlists"), "liked_tracks": b.tr("liked"), "offline": b.tr("offline.tab")}
			names := make([]string, len(b.tabs))
			for i, name := range b.tabs {
				names[i] = labels[name]
			}
			uikit.Segmented(b.theme, b.tab, b.tr("tabsLabel"), names...)
			ui.Spacer()
			if b.allows("offline") {
				ui.DynamicOn(b.tab.Get, func(i int) {
					switch b.tabs[i] {
					case "liked_tracks":
						b.downloadAllButton("")
					case "offline":
						b.offlineHeader()
					}
				})
			}
		}).Style(style.Width(style.Fill), style.Align(style.Center), style.NoShrink(true))
	})
	ui.DynamicOn(b.top, func(page *sourcePage) {
		if page == nil {
			uikit.EmptyState(b.theme, uikit.IconSearch, b.tr("searchSource", map[string]any{"name": b.source.Name}), "")
			return
		}
		b.page(page)
	})
	b.offlineBar()
	ui.Show(func() bool { return b.store.StreamingImport.Get() != nil }, func() {
		StreamingImportBar(b.store).Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 0, 12, 0))
	})
}

// header names the source, or leads back from a page opened inside it.
func (b *sourceBrowser) header(signIn *SignInManager, searchable bool) {
	uikit.Row(12, func() {
		uikit.Row(4, func() {
			ui.Show(func() bool { return len(b.pages.Get()) > 1 }, func() {
				uikit.IconBtn(b.theme, uikit.IconChevronLeft, b.tr("back"), b.back).Tooltip(b.tr("back"))
			})
			ui.Text(b.source.Name).Role(ui.RoleHeading).Level(1).Style(style.FontSize(20), style.FontWeight(style.Semibold), style.TextColor(b.theme.Text), style.SingleLine(true), style.Ellipsis("…"))
		}).Style(style.NoShrink(true), style.MaxWidth(220), style.Align(style.Center))
		ui.Spacer()
		if searchable {
			label := func() string {
				if pages := b.pages.Get(); len(pages) != 0 && pages[0].operation == "offline" {
					return b.tr("offline.search")
				}
				return b.tr("searchSource", map[string]any{"name": b.source.Name})
			}
			field := uikit.ProtectTextInput(ui.SearchField(b.query).Placeholder(label))
			field.Label(label).Style(style.Width(240), style.MinWidth(80))
			field.OnSubmit(func() { b.search(b.query.Peek()) })
			b.searchWhileTyping()
		}
		uikit.IconBtn(b.theme, uikit.IconRefresh, b.tr("refresh"), b.refresh).Tooltip(b.tr("refresh"))
		StreamingAccountMenu(b.store, b.source, signIn)
	}).Style(style.Width(style.Fill), style.Align(style.Center), style.NoShrink(true))
}

func (b *sourceBrowser) refresh() {
	if b.store.Services != nil && b.store.Services.SourceHost != nil {
		sourceID := b.source.SourceID
		b.store.Run(b.tr("refresh"), func(ctx context.Context) error {
			err := b.store.Services.SourceHost.RefreshSource(ctx, sourceID)
			b.store.RefreshStreaming()
			b.store.Post(func() { b.reloadPages() })
			return err
		})
		return
	}
	b.reloadPages()
}

func (b *sourceBrowser) reloadPages() {
	b.roots = map[string]*sourcePage{}
	pages := b.pages.Peek()
	if len(pages) == 0 {
		if len(b.tabs) > 0 {
			b.openTab(b.tab.Peek())
		}
		return
	}
	top := pages[len(pages)-1]
	fresh := newSourcePage(top.operation)
	fresh.query = top.query
	fresh.local = top.local
	fresh.playlist = top.playlist
	fresh.track = top.track
	fresh.section = top.section
	if len(pages) == 1 {
		b.roots[fresh.operation] = fresh
		b.show([]*sourcePage{fresh})
	} else {
		next := slices.Clone(pages)
		next[len(next)-1] = fresh
		b.show(next)
	}
	b.load(fresh)
}

func (b *sourceBrowser) searchWhileTyping() {
	var pending *time.Timer
	ui.Watch(b.query.Get, func(query, _ string) {
		if pending != nil {
			pending.Stop()
		}
		if strings.TrimSpace(query) == "" {
			b.search("")
			return
		}
		pending = time.AfterFunc(searchDelay, func() {
			b.store.Post(func() {
				if b.query.Peek() == query {
					b.search(query)
				}
			})
		})
	})
}

func (b *sourceBrowser) top() *sourcePage {
	if pages := b.pages.Get(); len(pages) != 0 {
		return pages[len(pages)-1]
	}
	return nil
}

func (b *sourceBrowser) openTab(i int) {
	operation := b.tabs[i]
	page := b.roots[operation]
	if page == nil {
		page = newSourcePage(operation)
		b.roots[operation] = page
		b.load(page)
	}
	if pages := b.pages.Peek(); len(pages) == 0 || pages[0] != page {
		b.show([]*sourcePage{page})
	}
}

func (b *sourceBrowser) show(pages []*sourcePage) {
	b.selected.Clear()
	b.pages.Set(pages)
}

func (b *sourceBrowser) push(page *sourcePage) {
	b.show(append(slices.Clone(b.pages.Peek()), page))
}

func (b *sourceBrowser) back() {
	pages := b.pages.Peek()
	last := len(pages) - 1
	b.show(slices.Clone(pages[:last]))
	if pages[last].operation == "search" {
		b.query.Set("")
	}
}

// search shows results for query over the page the search started from. An
// empty query returns to that page.
func (b *sourceBrowser) search(query string) {
	query = strings.TrimSpace(query)
	pages := slices.Clone(b.pages.Peek())
	if i := slices.IndexFunc(pages, func(p *sourcePage) bool { return p.operation == "search" }); i >= 0 {
		if pages[i].query == query {
			return
		}
		pages = pages[:i]
	}
	if query == "" {
		if len(pages) != len(b.pages.Peek()) {
			b.show(pages)
		}
		return
	}
	page := newSourcePage("search")
	page.query, page.local = query, len(pages) != 0 && pages[0].operation == "offline"
	b.load(page)
	b.show(append(pages, page))
}

func (b *sourceBrowser) openPlaylist(playlist model.StreamingPlaylist) {
	page := newSourcePage("playlist_tracks")
	page.playlist = &playlist
	b.load(page)
	b.push(page)
}

func (b *sourceBrowser) openSection(home *sourcePage, section string) {
	page := *home
	page.section, page.scroll = section, ui.NewScrollState()
	b.push(&page)
}

func (b *sourceBrowser) openSimilar(track model.StreamingTrack) {
	page := newSourcePage("similar_tracks")
	page.track = &track
	b.load(page)
	b.push(page)
}

type sourcePageItems struct {
	tracks    []model.StreamingTrack
	playlists []model.StreamingPlaylist
	next      *string
	err       error
}

func (b *sourceBrowser) fetch(ctx context.Context, page *sourcePage, cursor *string) sourcePageItems {
	service, id := b.store.Services.Catalog, b.source.SourceID
	if page.operation == "playlists" {
		listing, err := service.ListPlaylists(ctx, id, cursor)
		return sourcePageItems{playlists: listing.Items, next: listing.NextCursor, err: err}
	}
	if page.operation == "playlist_tracks" {
		detail, err := service.Playlist(ctx, id, page.playlist.RemoteID, cursor)
		return sourcePageItems{tracks: detail.Tracks, next: detail.NextCursor, err: err}
	}
	var listing model.StreamingTrackListing
	var err error
	switch page.operation {
	case "offline":
		listing.Tracks, err = service.OfflineTracks(id, "")
	case "search":
		if page.local {
			listing.Tracks, err = service.OfflineTracks(id, page.query)
			break
		}
		listing, err = service.Search(ctx, id, page.query, cursor)
	case "similar_tracks":
		listing, err = service.SimilarTracks(ctx, id, page.track.RemoteTrackID, cursor)
	default:
		listing, err = service.Browse(ctx, id, cursor)
	}
	return sourcePageItems{tracks: listing.Tracks, next: listing.NextCursor, err: err}
}

// load adds the next items of page to it: the first ones when it has none.
func (b *sourceBrowser) load(page *sourcePage) {
	if page.loading.Peek() || b.store.Services == nil || b.store.Services.Catalog == nil {
		return
	}
	page.loading.Set(true)
	page.failed.Set(false)
	cursor := nonEmptyPtr(page.cursor.Peek())
	runValue(b.store, "Load streaming catalog", func(ctx context.Context) (sourcePageItems, error) {
		return b.fetch(ctx, page, cursor), nil
	}, func(items sourcePageItems) {
		page.loading.Set(false)
		if items.err != nil {
			page.failed.Set(true)
			return
		}
		next := ""
		if items.next != nil {
			next = *items.next
		}
		page.cursor.Set(next)
		if cursor != nil {
			items.tracks = slices.Concat(page.tracks.Peek(), items.tracks)
			items.playlists = slices.Concat(page.playlists.Peek(), items.playlists)
		}
		page.tracks.Set(items.tracks)
		page.playlists.Set(items.playlists)
	})
}

func (b *sourceBrowser) loadNearEnd(page *sourcePage) {
	ui.Watch(func() string {
		scroll := page.scroll
		if page.cursor.Get() == "" || page.loading.Get() || page.failed.Get() || (scroll.MaxY() != 0 && scroll.Y() < scroll.MaxY()-400) {
			return ""
		}
		return page.cursor.Get()
	}, func(cursor, _ string) {
		if cursor != "" {
			b.load(page)
		}
	})
}

func (b *sourceBrowser) page(page *sourcePage) {
	b.loadNearEnd(page)
	b.pageHeader(page)
	ui.Dynamic(func() {
		if !page.empty() {
			b.pageItems(page)
			return
		}
		ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			switch {
			case page.failed.Get():
				uikit.Col(12, func() {
					ui.Text(b.tr("loadFailed")).Style(style.FontSize(b.theme.Type.Body), style.TextColor(b.theme.TextMuted))
					uikit.Button(b.theme, tr(b.store, "common.retry"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { b.load(page) }})
				}).Style(style.Align(style.Center))
			case page.loading.Get():
				uikit.Spinner(b.theme).Label(tr(b.store, "common.loading"))
			default:
				empty := map[string]string{"playlists": "playlistsEmpty", "liked_tracks": "likedEmpty", "playlist_tracks": "playlistTracksEmpty", "search": "resultsEmpty", "similar_tracks": "similarEmpty", "offline": "offline.empty"}[page.operation]
				ui.Text(b.tr(empty, map[string]any{"query": page.query})).Style(style.FontSize(b.theme.Type.Body), style.TextColor(b.theme.TextMuted), style.TextAlign(style.Center), style.Wrap(true))
			}
		})
	})
}

func (b *sourceBrowser) pageItems(page *sourcePage) {
	if page.operation == "playlists" {
		sectioned := ui.Untrack(func() bool {
			return slices.ContainsFunc(page.playlists.Peek(), func(p model.StreamingPlaylist) bool { return p.Section != "" })
		})
		if sectioned && page.section == "" {
			b.sections(page)
		} else {
			b.playlistGrid(page)
		}
		return
	}
	actions := trackActions{selected: b.selected, liked: b.liked}
	if b.allows("import") {
		actions.importTracks = b.importTracks
	}
	if b.allows("like_tracks") {
		actions.like = b.like
	}
	if b.allows("similar_tracks") {
		actions.similar = b.openSimilar
	}
	if b.allows("offline") {
		actions.offline, actions.download, actions.removeDownload = b.offlineState, b.download, b.removeDownload
	}
	streamingTrackList(b.store, b.theme, page.tracks, page.scroll, actions, b.width)
	streamingImportSelectionBar(b.store, b.theme, page.tracks, b.selected, b.importTracks, b.allows("import"))
}

// pageHeader says what a page opened inside the source lists.
func (b *sourceBrowser) pageHeader(page *sourcePage) {
	switch {
	case page.section != "":
		b.pageTitle(b.sectionName(page.section))
	case page.operation == "search":
		b.pageTitle(b.tr("resultsTab", map[string]any{"query": page.query}))
	case page.operation == "similar_tracks":
		uikit.Row(14, func() {
			artworkBox(b.store, b.theme, page.track.CoverURL, model.CoverArtCard, 64, 8)
			uikit.Col(2, func() {
				b.pageTitle(b.tr("similarTo", map[string]any{"title": page.track.Title}))
				ui.Text(page.track.Artist).Style(style.FontSize(b.theme.Type.Body), style.TextColor(b.theme.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
			}).Style(style.Grow(1), style.MinWidth(0.01))
		}).Style(style.Width(style.Fill), style.Align(style.Center), style.NoShrink(true))
	case page.playlist != nil:
		b.playlistHeader(page.playlist)
	case page.operation == "offline":
		ui.Show(func() bool { status := b.offlineStatus(); return status.Downloaded != 0 && !status.Playable }, func() {
			ui.Text(b.tr("offline.paused")).Style(style.FontSize(b.theme.Type.Body), style.TextColor(b.theme.TextMuted), style.Wrap(true), style.NoShrink(true))
		})
	}
}

func (b *sourceBrowser) pageTitle(title string) {
	ui.Text(title).Role(ui.RoleHeading).Level(2).Style(style.FontSize(17), style.FontWeight(style.Semibold), style.TextColor(b.theme.Text), style.SingleLine(true), style.Ellipsis("…"), style.NoShrink(true))
}

func (b *sourceBrowser) playlistHeader(playlist *model.StreamingPlaylist) {
	uikit.Row(16, func() {
		artworkBox(b.store, b.theme, playlist.CoverURL, model.CoverArtCard, 104, 10)
		uikit.Col(4, func() {
			b.pageTitle(playlist.Name)
			if playlist.Description != nil && *playlist.Description != "" {
				ui.Text(*playlist.Description).Style(style.FontSize(b.theme.Type.Body), style.TextColor(b.theme.TextMuted), style.MaxLines(2), style.Ellipsis("…"))
			}
			if playlist.TrackCount != nil {
				ui.Text(b.songCount(*playlist.TrackCount)).Style(style.FontSize(b.theme.Type.Small), style.TextColor(b.theme.TextDim))
			}
			if b.allows("import") {
				uikit.Button(b.theme, b.tr("importPlaylist"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
					runValue(b.store, "Import streaming playlist", func(ctx context.Context) (model.StreamingImportProgress, error) {
						return b.store.Services.Catalog.ImportPlaylist(ctx, b.source.SourceID, playlist.RemoteID)
					}, func(progress model.StreamingImportProgress) { applyImportProgress(b.store, progress) })
				}}).Style(style.Margin(4, 0, 0, 0), style.AlignSelf(style.Start))
			}
			if b.allows("offline") {
				b.downloadAllButton(playlist.RemoteID).Style(style.Margin(4, 0, 0, 0), style.AlignSelf(style.Start))
			}
		}).Style(style.Grow(1), style.MinWidth(0.01), style.Justify(style.Center))
	}).Style(style.Width(style.Fill), style.Align(style.Center), style.NoShrink(true))
}

func (b *sourceBrowser) sectionName(section string) string {
	if !slices.Contains(playlistSections, section) {
		return b.tr("sections.other")
	}
	return b.tr("sections." + section)
}

func inSection(playlists []model.StreamingPlaylist, section string) []model.StreamingPlaylist {
	return slices.DeleteFunc(slices.Clone(playlists), func(p model.StreamingPlaylist) bool {
		if section == "other" {
			return slices.Contains(playlistSections, p.Section)
		}
		return p.Section != section
	})
}

// cardLayout fits square cards into width: how many fit in a row, and how wide
// each is.
func cardLayout(width float32) (columns int, card float32) {
	columns = max(1, int((width+cardGap)/(cardMinWidth+cardGap)))
	return columns, (width - cardGap*float32(columns-1)) / float32(columns)
}

// sections shows the start of every group of playlists, one row each.
func (b *sourceBrowser) sections(page *sourcePage) {
	columns := ui.NewMemo(func() int { n, _ := cardLayout(b.width()); return n })
	view := ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0.01), style.Gap(26), style.Padding(0, 0, 20, 0))
	view.TrackScroll(page.scroll)
	view.Children(func() {
		for _, section := range append(slices.Clone(playlistSections), "other") {
			playlists := inSection(page.playlists.Peek(), section)
			if len(playlists) == 0 {
				continue
			}
			uikit.Col(10, func() {
				uikit.Row(8, func() {
					ui.Text(b.sectionName(section)).Style(style.FontSize(15), style.FontWeight(style.Semibold), style.TextColor(b.theme.Text), style.Grow(1), style.MinWidth(0.01))
					ui.Show(func() bool { return len(playlists) > columns.Get() }, func() {
						uikit.Button(b.theme, b.tr("showAll"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall,
							AriaLabel: b.tr("showAllOf", map[string]any{"section": b.sectionName(section)}),
							OnClick:   func() { b.openSection(page, section) }}).Style(style.Margin(0, -9, 0, 0))
					})
				}).Style(style.Width(style.Fill), style.Align(style.Center), style.Height(24))
				ui.DynamicOn(columns.Get, func(n int) {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(cardGap)).Children(func() {
						for i := range n {
							ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0.01)).Children(func() {
								if i < len(playlists) {
									b.card(playlists[i])
								}
							})
						}
					})
				})
			}).Style(style.Width(style.Fill), style.NoShrink(true))
		}
	})
}

func (b *sourceBrowser) playlistGrid(page *sourcePage) {
	items := func() []model.StreamingPlaylist {
		if page.section == "" {
			return page.playlists.Get()
		}
		return inSection(page.playlists.Get(), page.section)
	}
	grid := ui.GridView(items, func(p model.StreamingPlaylist) string { return p.RemoteID }, func(p model.StreamingPlaylist, _ ui.ListRow) { b.card(p) })
	grid.Style(style.AlignSelf(style.Stretch), style.Grow(1), style.MinHeight(0.01), style.Gap(cardGap-2*gridCellInset), style.Margin(-gridCellInset, -gridCellInset, 0, -gridCellInset), style.Padding(0, 0, 20, 0)).Label(b.tr("playlists"))
	grid.TrackScroll(page.scroll)
	ui.Effect(func() {
		_, card := cardLayout(b.width())
		grid.CellSize(cardMinWidth+2*gridCellInset, card+cardTextSpace+2*gridCellInset)
	})
}

func (b *sourceBrowser) card(playlist model.StreamingPlaylist) {
	card := ui.Button("").Label(playlist.Name).OnClick(func() { b.openPlaylist(playlist) }).Group().Style(
		style.Width(style.Fill), style.Direction(style.Vertical), style.Align(style.Stretch), style.Justify(style.Start), style.Gap(2), style.Padding(0),
		style.BorderWidth(0), style.Background(style.Transparent), style.Radius(10), style.TextAlign(style.Start), style.Cursor(style.CursorPointer))
	card.Children(func() {
		cover := ui.Box().Style(style.Width(style.Fill), style.AspectRatio(1), style.Radius(10), style.Background(b.theme.SurfaceMuted), style.Align(style.Center), style.Justify(style.Center),
			style.Overflow(style.Clip), style.Margin(0, 0, 6, 0), uikit.Artwork, style.GroupHover(style.Opacity(0.86)))
		cover.Children(func() { artworkImage(b.store, b.theme, playlist.CoverURL, model.CoverArtCard, 28) })
		ui.Text(playlist.Name).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(b.theme.Text), style.SingleLine(true), style.Ellipsis("…"))
		if playlist.TrackCount != nil {
			ui.Text(b.songCount(*playlist.TrackCount)).Style(style.FontSize(12), style.TextColor(b.theme.TextDim), style.SingleLine(true))
		}
	})
}

func artworkImage(store *appstate.Store, theme uikit.Theme, url *string, size model.CoverArtSize, iconSize float32) {
	coverImage(theme, iconSize, func() *ui.Bitmap { return store.ArtworkBitmap(url, size) })
}

func coverImage(theme uikit.Theme, iconSize float32, load func() *ui.Bitmap) {
	ui.DynamicOn(load, func(bitmap *ui.Bitmap) {
		if bitmap == nil {
			uikit.Icon(uikit.IconMusic, iconSize).Style(style.TextColor(theme.TextDimmer.Alpha(0.55)))
			return
		}
		ui.Image(bitmap).Fit(ui.Cover).Style(style.Width(style.Fill), style.Height(style.Fill))
	})
}

func artworkBox(store *appstate.Store, theme uikit.Theme, url *string, size model.CoverArtSize, side, radius float32) {
	coverBox(theme, side, radius, func() { artworkImage(store, theme, url, size, side/2.3) })
}

func coverBox(theme uikit.Theme, side, radius float32, image func()) {
	ui.Box().Style(style.Width(side), style.Height(side), style.NoShrink(true), style.Radius(radius), style.Background(theme.SurfaceMuted),
		style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip), uikit.Artwork).Children(image)
}

func artworkThumb(store *appstate.Store, theme uikit.Theme, url *string) {
	artworkBox(store, theme, url, model.CoverArtThumb, 36, 6)
}

func songCover(theme uikit.Theme, load func() *ui.Bitmap) {
	coverBox(theme, 36, 6, func() { coverImage(theme, 16, load) })
}

func (b *sourceBrowser) importTracks(ids []string) {
	b.selected.Clear()
	runValue(b.store, "Import streaming tracks", func(ctx context.Context) (model.StreamingImportProgress, error) {
		return b.store.Services.Catalog.ImportTracks(ctx, b.source.SourceID, ids)
	}, func(progress model.StreamingImportProgress) { applyImportProgress(b.store, progress) })
}

func (b *sourceBrowser) liked(track model.StreamingTrack) bool {
	if liked, changed := b.likes.Get()[track.RemoteTrackID]; changed {
		return liked
	}
	return track.Liked != nil && *track.Liked
}

func (b *sourceBrowser) setLiked(id string, liked bool) {
	next := maps.Clone(b.likes.Peek())
	next[id] = liked
	b.likes.Set(next)
}

func (b *sourceBrowser) like(track model.StreamingTrack, liked bool) {
	b.setLiked(track.RemoteTrackID, liked)
	runValue(b.store, "Change liked songs", func(ctx context.Context) (bool, error) {
		return b.store.Services.Catalog.SetTrackLiked(ctx, track.SourceID, track.RemoteTrackID, liked) == nil, nil
	}, func(changed bool) {
		if !changed {
			b.setLiked(track.RemoteTrackID, !liked)
			b.store.Notify(appstate.ToastError, b.tr("likeFailed", map[string]any{"title": track.Title}), "")
			return
		}
		// The list of liked songs loads again when it is next opened.
		delete(b.roots, "liked_tracks")
	})
}

type trackActions struct {
	selected     *ui.Set[string]
	importTracks func(ids []string)
	liked        func(model.StreamingTrack) bool
	like         func(track model.StreamingTrack, liked bool)
	similar      func(model.StreamingTrack)
	// offline, download and removeDownload are set together.
	offline        func(model.StreamingTrack) model.OfflineSongState
	download       func(model.StreamingTrack)
	removeDownload func(model.StreamingTrack)
}

func streamingTrackList(store *appstate.Store, theme uikit.Theme, tracks *ui.Signal[[]model.StreamingTrack], scroll *ui.ScrollState, actions trackActions, width func() float32) {
	// A narrow page gives up the year, then the key, to keep the buttons.
	has := func(minWidth float32, field func(model.StreamingTrack) bool) *ui.Memo[bool] {
		return ui.NewMemo(func() bool { return width() >= minWidth && slices.ContainsFunc(tracks.Get(), field) })
	}
	hasKey, hasYear := has(480, func(t model.StreamingTrack) bool { return t.Key != nil }), has(560, func(t model.StreamingTrack) bool { return t.ReleaseYear != nil })
	ui.Dynamic(func() {
		buttons := float32(100)
		if actions.like != nil {
			buttons = 130
		}
		if actions.offline != nil {
			buttons += 30
		}
		type column struct {
			ui.TableColumn
			cell func(model.StreamingTrack)
		}
		dim := func(text string) {
			ui.Text(text).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.FontFeatures("tnum"), style.SingleLine(true))
		}
		columns := []column{{ui.TableColumn{Title: tr(store, "catalog.streaming.trackListLabel"), MinWidth: 140}, func(track model.StreamingTrack) { streamingTrackTitle(store, theme, track) }}}
		if hasKey.Get() {
			columns = append(columns, column{ui.TableColumn{Title: tr(store, "player.key"), Width: 60, Fixed: true}, func(track model.StreamingTrack) {
				if track.Key != nil {
					dim(uikit.KeyName(*track.Key))
				}
			}})
		}
		if hasYear.Get() {
			columns = append(columns, column{ui.TableColumn{Title: tr(store, "catalog.streaming.year"), Width: 56, Fixed: true}, func(track model.StreamingTrack) {
				if track.ReleaseYear != nil {
					dim(fmt.Sprint(*track.ReleaseYear))
				}
			}})
		}
		columns = append(columns,
			column{ui.TableColumn{ID: "actions", Width: buttons, Align: style.End, Fixed: true}, func(track model.StreamingTrack) { streamingTrackButtons(store, theme, track, actions) }},
			column{ui.TableColumn{ID: "duration", Width: 56, Align: style.End, Fixed: true}, func(track model.StreamingTrack) { dim(streamingDuration(track.DurationMS)) }})
		specs := make([]ui.TableColumn, len(columns))
		for i, column := range columns {
			specs[i] = column.TableColumn
		}
		table := ui.Table(tracks, trackKey, specs, func(track model.StreamingTrack, col int) { columns[col].cell(track) })
		table.SelectMany(actions.selected).OnActivate(func(track model.StreamingTrack) {
			if actions.selected != nil {
				actions.selected.Clear()
			}
			playStreamingTrack(store, track)
		}).
			CellMenu(func(menu *ui.Menu, track model.StreamingTrack, _ int) {
				streamingTrackMenu(store, menu, track, actions)
			}).
			RowHeight(52).RowLabel(func(track model.StreamingTrack) string { return track.Title })
		table.Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(80)).Label(tr(store, "catalog.streaming.trackListLabel"))
		table.Rows.Element.TrackScroll(scroll)
	})
}

func streamingTrackTitle(store *appstate.Store, theme uikit.Theme, track model.StreamingTrack) {
	uikit.Row(10, func() {
		artworkThumb(store, theme, track.CoverURL)
		uikit.Col(1, func() {
			uikit.Row(6, func() {
				ui.Text(track.Title).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Ellipsis("…"), style.SingleLine(true), style.MinWidth(0.01))
				if track.Singers != nil && *track.Singers > 1 {
					trackChip(theme, tr(store, "catalog.streaming.duet"), theme.TextDim)
				}
				streamingTrackStatus(store, theme, track)
			}).Style(style.Align(style.Center))
			ui.Text(track.Artist).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Ellipsis("…"), style.SingleLine(true))
		}).Style(style.Grow(1), style.MinWidth(0.01))
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func trackChip(theme uikit.Theme, label string, color style.Color) {
	ui.Text(label).Style(style.FontSize(10), style.FontWeight(style.Medium), style.TextColor(color), style.Padding(2, 6), style.Radius(999), style.Background(theme.SurfaceMuted), style.NoShrink(true))
}

func streamingTrackStatus(store *appstate.Store, theme uikit.Theme, track model.StreamingTrack) {
	switch {
	case track.LibrarySongID != nil:
		trackChip(theme, tr(store, "catalog.streaming.statusImported"), theme.Success)
	case track.Refusal != nil && track.Refusal.Reason == model.ImportRefusalTrialClip:
		trackChip(theme, tr(store, "catalog.streaming.statusTrial"), theme.Warning)
	case track.Refusal != nil:
		trackChip(theme, tr(store, "catalog.streaming.statusNoRights"), theme.Warning)
	}
}

func streamingTrackButtons(store *appstate.Store, theme uikit.Theme, track model.StreamingTrack, actions trackActions) {
	button := func(icon uikit.IconName, key string, run func()) {
		label := tr(store, key)
		uikit.IconBtn(theme, icon, label, run).Tooltip(label)
	}
	uikit.Row(2, func() {
		if actions.like != nil {
			ui.DynamicOn(func() bool { return actions.liked(track) }, func(liked bool) {
				if liked {
					button(uikit.IconHeartFilled, "catalog.streaming.unlike", func() { actions.like(track, false) })
				} else {
					button(uikit.IconHeart, "catalog.streaming.like", func() { actions.like(track, true) })
				}
			})
		}
		ui.Show(func() bool { return streamingTrackPreviewable(store, track) }, func() {
			if actions.offline != nil {
				offlineButton(store, theme, track, actions)
			}
			button(uikit.IconPlay, "player.play", func() { playStreamingTrack(store, track) })
			button(uikit.IconNext, "library.playNext", func() { queueStreamingTrack(store, track, true) })
			button(uikit.IconQueue, "library.addToQueue", func() { queueStreamingTrack(store, track, false) })
		})
	}).Style(style.Justify(style.End))
}

func streamingTrackMenu(store *appstate.Store, menu *ui.Menu, track model.StreamingTrack, actions trackActions) {
	menu.Item(tr(store, "player.play")).OnClick(func() { playStreamingTrack(store, track) })
	if streamingTrackPreviewable(store, track) {
		menu.Item(tr(store, "library.playNext")).OnClick(func() { queueStreamingTrack(store, track, true) })
		menu.Item(tr(store, "library.addToQueue")).OnClick(func() { queueStreamingTrack(store, track, false) })
	}
	if actions.like != nil {
		if actions.liked(track) {
			menu.Item(tr(store, "catalog.streaming.unlike")).OnClick(func() { actions.like(track, false) })
		} else {
			menu.Item(tr(store, "catalog.streaming.like")).OnClick(func() { actions.like(track, true) })
		}
	}
	if actions.similar != nil {
		menu.Item(tr(store, "catalog.streaming.findSimilar")).OnClick(func() { actions.similar(track) })
	}
	if actions.offline != nil {
		switch actions.offline(track) {
		case model.OfflineSongDownloaded:
			menu.Item(tr(store, "catalog.streaming.offline.remove")).OnClick(func() { actions.removeDownload(track) })
		case "":
			menu.Item(tr(store, "catalog.streaming.offline.download")).Disabled(track.Refusal != nil).OnClick(func() { actions.download(track) })
		}
	}
	if actions.importTracks != nil {
		menu.Item(tr(store, "catalog.streaming.importToSing")).Disabled(track.Refusal != nil || track.LibrarySongID != nil).OnClick(func() { actions.importTracks([]string{track.RemoteTrackID}) })
	}
}
