package windows

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/video"
)

var youtubeWebViews = ui.NewSignal[ui.NativeWebView](nil).OwnedWrite()

// youtubePointer counts the pointer's moves over the audience window's page.
var youtubePointer = ui.NewSignal(0).OwnedWrite()

var youtubeRuntime struct {
	mu        sync.Mutex
	owner     *mygo.Window
	view      *mygo.WebView
	loadedRaw string
}

// AttachYoutubeWindow creates the YouTube webview for a native-UI window. A
// MyGo webview belongs to its creating window, so moving playback destroys the
// old view and carries the position in the replacement URL. The video fills the
// audience window's view.
func AttachYoutubeWindow(store *appstate.Store, win *mygo.Window, audience bool) error {
	if win == nil {
		return fmt.Errorf("youtube window is nil")
	}
	youtubeRuntime.mu.Lock()
	if youtubeRuntime.owner == win && youtubeRuntime.view != nil && !youtubeRuntime.view.IsDestroyed() {
		youtubeRuntime.mu.Unlock()
		return nil
	}
	old := youtubeRuntime.view
	youtubeRuntime.owner, youtubeRuntime.view, youtubeRuntime.loadedRaw = nil, nil, ""
	youtubeRuntime.mu.Unlock()
	if old != nil && !old.IsDestroyed() {
		old.Destroy()
	}
	rawURL := store.ActiveYoutubeURL.Peek()
	loadURL := firstNonEmpty(youtubeURLWithPosition(rawURL, store.PlaybackPositionMS.Peek()), "about:blank")
	preload := ""
	if audience {
		preload = video.FillPageScript
	}
	view, err := win.NewWebView(mygo.WebViewOptions{URL: loadURL, BackgroundColor: "#000000", Page: mygo.PageOptions{Untrusted: true, PreloadScript: preload, Autoplay: mygo.AutoplayAllow, BackgroundThrottling: mygo.ThrottlingOff}})
	if err != nil {
		return err
	}
	if audience {
		view.Page().OnConsoleMessage(func(m mygo.ConsoleMessage) {
			if m.Text == video.PagePointerMessage {
				youtubePointer.Set(youtubePointer.Peek() + 1)
			}
		})
	}
	// The webview is a playback surface for one queued video, not a browser:
	// block in-page navigation away from its video, as YouTube's autoplay-next
	// countdown or a clicked suggestion would otherwise steal the page (and
	// keep playing audio nobody queued). Our own loads — the watch page of
	// the same video, and the about:blank teardown — stay allowed.
	view.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL == "about:blank" {
			return
		}
		youtubeRuntime.mu.Lock()
		loaded := youtubeRuntime.loadedRaw
		youtubeRuntime.mu.Unlock()
		target, targetErr := video.NormalizeWatchURL(e.URL)
		current, currentErr := video.NormalizeWatchURL(loaded)
		if targetErr != nil || currentErr != nil || target != current {
			e.PreventDefault()
		}
	})
	youtubeRuntime.mu.Lock()
	youtubeRuntime.owner, youtubeRuntime.view, youtubeRuntime.loadedRaw = win, view, rawURL
	youtubeRuntime.mu.Unlock()
	youtubeWebViews.Set(view)
	return nil
}

func DetachYoutubeWindow(win *mygo.Window) {
	youtubeRuntime.mu.Lock()
	if youtubeRuntime.owner != win {
		youtubeRuntime.mu.Unlock()
		return
	}
	view := youtubeRuntime.view
	youtubeRuntime.owner, youtubeRuntime.view, youtubeRuntime.loadedRaw = nil, nil, ""
	youtubeRuntime.mu.Unlock()
	youtubeWebViews.Set(nil)
	if view != nil && !view.IsDestroyed() {
		view.Destroy()
	}
}

// YoutubePage returns the window-owned watch webview page for the video
// transport, or nil when no live webview exists.
func YoutubePage() *mygo.Page {
	youtubeRuntime.mu.Lock()
	view := youtubeRuntime.view
	youtubeRuntime.mu.Unlock()
	if view == nil || view.IsDestroyed() {
		return nil
	}
	return view.Page()
}

// LoadYoutubeURL navigates the window-owned webview and records the loaded URL
// so the stage view's sync does not reload over the transport's navigation.
// The URL is recorded before the load starts because the navigation guard
// compares against it while the load is in flight.
func LoadYoutubeURL(rawURL string) error {
	youtubeRuntime.mu.Lock()
	view := youtubeRuntime.view
	if view != nil && !view.IsDestroyed() {
		youtubeRuntime.loadedRaw = rawURL
	}
	youtubeRuntime.mu.Unlock()
	if view == nil || view.IsDestroyed() {
		return fmt.Errorf("youtube webview is not available")
	}
	return view.Page().LoadURL(rawURL)
}

func syncYouTubeRuntime(rawURL string, positionMS uint64) {
	youtubeRuntime.mu.Lock()
	view, loaded := youtubeRuntime.view, youtubeRuntime.loadedRaw
	youtubeRuntime.mu.Unlock()
	if view == nil || view.IsDestroyed() || rawURL == loaded {
		return
	}
	load := firstNonEmpty(youtubeURLWithPosition(rawURL, positionMS), "about:blank")
	if err := view.Page().LoadURL(load); err == nil {
		youtubeRuntime.mu.Lock()
		if youtubeRuntime.view == view {
			youtubeRuntime.loadedRaw = rawURL
		}
		youtubeRuntime.mu.Unlock()
	}
}

// youtubeURLWithPosition carries the transport position across a webview
// recreation. Positions under three seconds keep the user's original URL.
func youtubeURLWithPosition(raw string, positionMS uint64) string {
	if raw == "" || positionMS < 3000 {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return raw
	}
	q := u.Query()
	q.Set("t", fmt.Sprintf("%ds", positionMS/1000))
	u.RawQuery = q.Encode()
	return u.String()
}

// YoutubeStageView embeds the window-owned YouTube webview in the main stage.
func YoutubeStageView(store *appstate.Store) ui.Element { return youtubeStageView(store, false) }

// AudienceYoutubeStageView embeds the same webview after ownership moves to the audience window.
func AudienceYoutubeStageView(store *appstate.Store) ui.Element { return youtubeStageView(store, true) }

func youtubeStageView(store *appstate.Store, audience bool) ui.Element {
	theme := uikit.DarkTheme()
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#000000"))).Label(tr(store, "a11y.youtubeStage"))
	root.Children(func() {
		ui.Effect(func() { syncYouTubeRuntime(store.ActiveYoutubeURL.Get(), store.PlaybackPositionMS.Get()) })
		ui.Dynamic(func() {
			if store.ActiveYoutubeURL.Get() == "" {
				uikit.EmptyState(theme, uikit.IconYouTube, "YouTube", tr(store, "settings.onlineSources.youtubeDescription"))
				return
			}
			if store.AudienceOpen.Get() == audience && youtubeWebViews.Get() != nil {
				ui.WebView(youtubeWebViews.Get()).Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1))
				return
			}
			if store.AudienceOpen.Get() == audience {
				uikit.EmptyState(theme, uikit.IconYouTube, "YouTube", tr(store, "youtube.invalidUrl"))
			}
		})
	})
	return root
}

func validYoutubeInput(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "youtu.be" {
		return len(strings.Trim(strings.TrimPrefix(u.EscapedPath(), "/"), "/")) >= 6
	}
	if !slices.Contains([]string{"youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtube-nocookie.com", "www.youtube-nocookie.com"}, host) {
		return false
	}
	path := strings.ToLower(u.Path)
	if path == "/watch" {
		return u.Query().Get("v") != ""
	}
	if path == "/playlist" {
		return u.Query().Get("list") != ""
	}
	for _, prefix := range []string{"/shorts/", "/live/"} {
		if strings.HasPrefix(path, prefix) {
			return len(strings.Trim(strings.TrimPrefix(path, prefix), "/")) >= 6
		}
	}
	return false
}

func youtubeInputIsPlaylist(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (strings.EqualFold(u.Path, "/playlist") || u.Query().Get("list") != "")
}

func youtubeQueueItem(item model.VideoQueueItem, index int) model.QueueItem {
	source := "YouTube"
	title, artist := item.Title, item.Channel
	return model.QueueItem{ID: fmt.Sprintf("youtube-%s-%d", strings.TrimPrefix(item.ID, "yt:"), index), SongID: item.ID, Title: &title, Artist: &artist, Source: &source}
}

func queueYoutubeItems(store *appstate.Store, items []model.VideoQueueItem, playFirst bool) {
	if len(items) == 0 || store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	queueItems := make([]model.QueueItem, len(items))
	for i, item := range items {
		queueItems[i] = youtubeQueueItem(item, i)
	}
	if !playFirst {
		store.Run("Add YouTube videos to queue", func(ctx context.Context) error {
			_, err := engine.EnqueueItems(ctx, queueItems, "")
			return err
		})
		return
	}
	first, rest := queueItems[0], queueItems[1:]
	store.ActiveYoutubeURL.Set(items[0].WatchURL)
	store.ActiveView.Set(appstate.ViewYouTube)
	store.RunPlayback("Play YouTube video", func(ctx context.Context) (snapshot model.PlaybackSnapshot, err error) {
		if len(rest) > 0 {
			_, err = engine.EnqueueItems(ctx, rest, "")
		}
		if err == nil {
			snapshot, err = engine.LoadVideo(ctx, first)
		}
		if err != nil {
			// Leave the video stage for what the engine still has loaded, if anything.
			if current, snapshotErr := engine.Snapshot(ctx); snapshotErr == nil {
				store.Post(func() { store.ApplyPlaybackSnapshot(current) })
			}
		}
		return snapshot, err
	})
}

func youtubeUnavailableKey(reason *model.VideoUnavailableReason) string {
	if reason == nil {
		return "youtube.invalidUrl"
	}
	switch *reason {
	case model.VideoAgeRestricted:
		return "youtube.ageRestricted"
	case model.VideoPrivate:
		return "youtube.private"
	case model.VideoUnavailable:
		return "youtube.unavailable"
	default:
		return "youtube.invalidUrl"
	}
}

// YoutubeLinkModal resolves a pasted watch/playlist URL and starts or queues its videos.
func YoutubeLinkModal(store *appstate.Store) ui.Element {
	theme := uikit.AdaptiveTheme()
	open := ui.NewSignal(false)
	input := ui.NewSignal("")
	errorText := ui.NewSignal("")
	loading := ui.NewSignal(false)
	ui.Watch(store.YoutubeLinkOpen.Get, func(isOpen, _ bool) {
		open.Set(isOpen)
		if isOpen {
			errorText.Set("")
			if input.Peek() == "" {
				input.Set(store.ActiveYoutubeURL.Peek())
			}
		}
	})
	ui.Watch(open.Get, func(isOpen, _ bool) {
		if !isOpen && store.YoutubeLinkOpen.Peek() {
			store.YoutubeLinkOpen.Set(false)
		}
	})
	launch := func(playFirst bool) {
		if loading.Peek() {
			return
		}
		raw := strings.TrimSpace(input.Peek())
		if !validYoutubeInput(raw) {
			errorText.Set(tr(store, "youtube.invalidUrl"))
			return
		}
		if store.Services == nil || store.Services.Catalog == nil {
			errorText.Set(tr(store, "youtube.invalidUrl"))
			return
		}
		loading.Set(true)
		errorText.Set("")
		runValue(store, "Resolve YouTube link", func(ctx context.Context) (model.YoutubeResolution, error) {
			resolution, err := store.Services.Catalog.ResolveYouTube(ctx, raw)
			if err != nil {
				store.Post(func() { loading.Set(false) })
			}
			return resolution, err
		}, func(resolution model.YoutubeResolution) {
			loading.Set(false)
			if len(resolution.Items) == 0 {
				errorText.Set(tr(store, youtubeUnavailableKey(resolution.Unavailable)))
				return
			}
			queueYoutubeItems(store, resolution.Items, playFirst)
			input.Set("")
			store.YoutubeLinkOpen.Set(false)
		})
	}
	ui.Dialog(open, func(panel ui.Element) {
		title := tr(store, "youtube.popoverTitle")
		panel.Label(title).Style(style.Width(430), style.MaxWidth(430), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Text(tr(store, "youtube.popoverHint")).Style(style.TextColor(theme.TextMuted), style.FontSize(12), style.Wrap(true))
		ui.TextInput(input).Placeholder(tr(store, "youtube.pastePlaceholder")).Label(tr(store, "youtube.pasteLink")).Style(style.Width(style.Fill))
		ui.Show(func() bool { return errorText.Get() != "" }, func() {
			ui.Text(errorText.Get).Style(style.TextColor(theme.Danger), style.FontSize(11))
		})
		ui.Show(loading, func() {
			ui.Text(tr(store, "a11y.resolvingLink")).Style(style.TextColor(theme.TextMuted), style.FontSize(11))
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			uikit.PlainButton(tr(store, "common.cancel")).OnClick(func() { store.YoutubeLinkOpen.Set(false) })
			uikit.PlainButton(func() string {
				if youtubeInputIsPlaylist(input.Get()) {
					return tr(store, "youtube.addToQueue")
				}
				return tr(store, "library.addToQueue")
			}).OnClick(func() { launch(false) })
			uikit.PrimaryButton(tr(store, "library.playNow")).OnClick(func() { launch(true) })
		})
	})
	return ui.Box()
}
