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
)

var youtubeWebViews = ui.NewSignal[ui.NativeWebView](nil)

var youtubeRuntime struct {
	mu        sync.Mutex
	owner     *mygo.Window
	view      *mygo.WebView
	loadedRaw string
}

// AttachYoutubeWindow creates the YouTube webview for a native-UI window. A
// MyGo webview belongs to its creating window, so moving playback destroys the
// old view and carries the position in the replacement URL.
func AttachYoutubeWindow(store *appstate.Store, win *mygo.Window) error {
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
	view, err := win.NewWebView(mygo.WebViewOptions{URL: loadURL, BackgroundColor: "#000000", Page: mygo.PageOptions{Untrusted: true, Autoplay: mygo.AutoplayAllow, BackgroundThrottling: mygo.ThrottlingOff}})
	if err != nil {
		return err
	}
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

func queueYoutubeItems(store *appstate.Store, items []model.VideoQueueItem, playFirst bool) {
	if len(items) == 0 {
		return
	}
	if playFirst {
		if store.Services != nil && store.Services.Audio != nil {
			store.Run("Pause local playback", func(ctx context.Context) error {
				_, err := store.Services.Audio.Pause(ctx)
				return err
			})
		}
		store.ActiveYoutubeURL.Set(items[0].WatchURL)
		store.ActiveView.Set(appstate.ViewYouTube)
		items = items[1:]
	}
	queue := append([]model.QueueItem(nil), store.Queue.Peek()...)
	for i, item := range items {
		source := "YouTube"
		queue = append(queue, model.QueueItem{ID: fmt.Sprintf("youtube-%s-%d", strings.TrimPrefix(item.ID, "yt:"), i), SongID: item.ID, Title: &item.Title, Artist: &item.Channel, Source: &source})
	}
	store.Queue.Set(queue)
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
	case model.VideoUnlisted:
		return "youtube.unlisted"
	default:
		return "youtube.invalidUrl"
	}
}

// YoutubeLinkModal resolves a pasted watch/playlist URL and starts or queues its videos.
func YoutubeLinkModal(store *appstate.Store) ui.Element {
	theme := uikit.DarkTheme()
	open := ui.NewSignal(false)
	input := ui.NewSignal("")
	errorText := ui.NewSignal("")
	loading := ui.NewSignal(false)
	ui.WatchFunc(store.ActiveDialog.Get, func(state, _ appstate.ActiveDialogState) {
		isOpen := state.Kind == appstate.DialogYoutubeLink
		open.Set(isOpen)
		if isOpen {
			errorText.Set("")
			if state.YoutubeLink != nil && input.Peek() == "" {
				input.Set(state.YoutubeLink.URL)
			}
		}
	}, nil)
	ui.Watch(open.Get, func(isOpen, _ bool) {
		if !isOpen && store.ActiveDialog.Peek().Kind == appstate.DialogYoutubeLink {
			store.CloseDialog()
		}
	})
	launch := func(playFirst bool) {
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
			return store.Services.Catalog.ResolveYouTube(ctx, raw)
		}, func(resolution model.YoutubeResolution) {
			loading.Set(false)
			if len(resolution.Items) == 0 {
				errorText.Set(tr(store, youtubeUnavailableKey(resolution.Unavailable)))
				return
			}
			queueYoutubeItems(store, resolution.Items, playFirst)
			input.Set("")
			store.CloseDialog()
		})
	}
	uikit.ModalShell(theme, open, tr(store, "youtube.popoverTitle"), func(panel ui.Element) {
		ui.Text(tr(store, "youtube.popoverHint")).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Body), style.Wrap(true))
		uikit.TextField(theme, input, tr(store, "youtube.pastePlaceholder")).Style(style.Width(style.Fill)).Label(tr(store, "youtube.pasteLink"))
		ui.Show(func() bool { return errorText.Get() != "" }, func() {
			ui.Text(errorText.Get()).Style(style.TextColor(theme.Danger), style.FontSize(theme.Type.Small))
		})
		ui.Show(loading, func() {
			uikit.Row(8, func() {
				uikit.Spinner(theme)
				ui.Text(tr(store, "a11y.resolvingLink")).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			}).Style(style.Align(style.Center))
		})
	}, func(row ui.Element) {
		uikit.Button(theme, tr(store, "common.cancel"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, OnClick: store.CloseDialog})
		uikit.Button(theme, func() string {
			if youtubeInputIsPlaylist(input.Get()) {
				return tr(store, "youtube.addToQueue")
			}
			return tr(store, "library.addToQueue")
		}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { launch(false) }})
		uikit.Button(theme, tr(store, "library.playNow"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() { launch(true) }})
	})
	return ui.Box()
}
