package windows

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

var youtubeWebViews = ui.NewSignal[ui.NativeWebView](nil)

type youtubeRuntimeState struct {
	mu        sync.Mutex
	owner     *mygo.Window
	view      *mygo.WebView
	loadedRaw string
}

var youtubeRuntime youtubeRuntimeState

// AttachYoutubeWindow creates the YouTube webview for a native-UI window. A
// MyGo webview belongs to the window that created it, so switching between the
// main and audience windows destroys the old one and recreates it here; the
// current playback position is carried in the watch URL.
func AttachYoutubeWindow(store *uistate.AppStore, win *mygo.Window) error {
	if win == nil {
		return fmt.Errorf("youtube window is nil")
	}
	youtubeRuntime.mu.Lock()
	if youtubeRuntime.owner == win && youtubeRuntime.view != nil && !youtubeRuntime.view.IsDestroyed() {
		youtubeRuntime.mu.Unlock()
		return nil
	}
	old := youtubeRuntime.view
	youtubeRuntime.owner = nil
	youtubeRuntime.view = nil
	youtubeRuntime.loadedRaw = ""
	youtubeRuntime.mu.Unlock()
	if old != nil && !old.IsDestroyed() {
		old.Destroy()
	}

	rawURL := store.ActiveYoutubeURL.Peek()
	loadURL := youtubeURLWithPosition(rawURL, store.Playback.Peek().PositionMS)
	if loadURL == "" {
		loadURL = "about:blank"
	}
	view, err := win.NewWebView(mygo.WebViewOptions{
		URL:             loadURL,
		BackgroundColor: "#000000",
		Page: mygo.PageOptions{
			Untrusted:            true,
			Autoplay:             mygo.AutoplayAllow,
			BackgroundThrottling: mygo.ThrottlingOff,
		},
	})
	if err != nil {
		return err
	}
	youtubeRuntime.mu.Lock()
	youtubeRuntime.owner = win
	youtubeRuntime.view = view
	youtubeRuntime.loadedRaw = rawURL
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
	youtubeRuntime.owner = nil
	youtubeRuntime.view = nil
	youtubeRuntime.loadedRaw = ""
	youtubeRuntime.mu.Unlock()
	youtubeWebViews.Set(nil)
	if view != nil && !view.IsDestroyed() {
		view.Destroy()
	}
}

func syncYouTubeRuntime(rawURL string, positionMS uint64) {
	youtubeRuntime.mu.Lock()
	view := youtubeRuntime.view
	loaded := youtubeRuntime.loadedRaw
	youtubeRuntime.mu.Unlock()
	if view == nil || view.IsDestroyed() || rawURL == loaded {
		return
	}
	load := youtubeURLWithPosition(rawURL, positionMS)
	if load == "" {
		load = "about:blank"
	}
	if err := view.Page().LoadURL(load); err == nil {
		youtubeRuntime.mu.Lock()
		if youtubeRuntime.view == view {
			youtubeRuntime.loadedRaw = rawURL
		}
		youtubeRuntime.mu.Unlock()
	}
}

// youtubeURLWithPosition carries the current transport position across a
// webview recreation. Positions under three seconds keep the user's original
// URL (including an intentional t parameter).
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
func YoutubeStageView(store *uistate.AppStore) ui.Element { return youtubeStageView(store, false) }

// AudienceYoutubeStageView embeds the same window-owned webview after ownership
// moves to the audience window.
func AudienceYoutubeStageView(store *uistate.AppStore) ui.Element {
	return youtubeStageView(store, true)
}

func youtubeStageView(store *uistate.AppStore, audience bool) ui.Element {
	theme := uikit.DarkTheme()
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#000000")))
	root.Label("YouTube stage")
	root.Children(func() {
		ui.Effect(func() {
			rawURL := store.ActiveYoutubeURL.Get()
			position := store.Playback.Get().PositionMS
			syncYouTubeRuntime(rawURL, position)
		})
		ui.Show(func() bool { return store.ActiveYoutubeURL.Get() != "" }, func() {
			ui.Show(func() bool { return store.AudienceOpen.Get() == audience && youtubeWebViews.Get() != nil }, func() {
				ui.WebView(youtubeWebViews.Get()).Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1))
			}, func() {
				if store.AudienceOpen.Get() != audience {
					uikit.EmptyState(theme, uikit.IconYouTube, "YouTube on audience display", "The video is attached to the other playback window.")
				} else {
					uikit.EmptyState(theme, uikit.IconYouTube, "YouTube player unavailable", "Attach the YouTube player to this window before opening playback.")
				}
			})
		}, func() {
			uikit.EmptyState(theme, uikit.IconYouTube, "No YouTube video", "Paste a YouTube karaoke link to start playback.")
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
	switch host {
	case "youtu.be":
		return len(strings.Trim(strings.TrimPrefix(u.EscapedPath(), "/"), "/")) >= 6
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtube-nocookie.com", "www.youtube-nocookie.com":
	default:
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

func queueYoutubeItems(store *uistate.AppStore, items []model.VideoQueueItem, playFirst bool) {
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
		store.ActiveView.Set(uistate.ViewYouTube)
		items = items[1:]
	}
	queue := append([]model.QueueItem(nil), store.Queue.Peek()...)
	for i, item := range items {
		title := item.Title
		artist := item.Channel
		source := "YouTube"
		queue = append(queue, model.QueueItem{
			ID:     fmt.Sprintf("youtube-%s-%d", strings.TrimPrefix(item.ID, "yt:"), i),
			SongID: item.ID,
			Title:  &title,
			Artist: &artist,
			Source: &source,
		})
	}
	store.Queue.Set(queue)
}

// YoutubeLinkModal resolves a pasted watch/playlist URL and starts or queues
// the videos it contains.
func YoutubeLinkModal(store *uistate.AppStore) ui.Element {
	theme := uikit.DarkTheme()
	open := ui.NewSignal(false)
	input := ui.NewSignal("")
	errorText := ui.NewSignal("")
	loading := ui.NewSignal(false)
	ui.WatchFunc(store.ActiveDialog.Get, func(state, _ uistate.ActiveDialogState) {
		isOpen := state.Kind == uistate.DialogYoutubeLink
		open.Set(isOpen)
		if isOpen {
			errorText.Set("")
		}
	}, nil)
	ui.Watch(open.Get, func(isOpen, _ bool) {
		if !isOpen && store.ActiveDialog.Peek().Kind == uistate.DialogYoutubeLink {
			store.CloseDialog()
		}
	})

	launch := func(playFirst bool) {
		raw := strings.TrimSpace(input.Peek())
		if !validYoutubeInput(raw) {
			errorText.Set("Enter a valid http(s) YouTube link.")
			return
		}
		if store.Services == nil || store.Services.Catalog == nil {
			errorText.Set("YouTube resolution is unavailable.")
			return
		}
		loading.Set(true)
		errorText.Set("")
		store.RunValue("Resolve YouTube link", func(ctx context.Context) (any, error) {
			return store.Services.Catalog.ResolveYouTube(ctx, raw)
		}, func(value any) {
			loading.Set(false)
			resolution, ok := value.(model.YoutubeResolution)
			if !ok || len(resolution.Items) == 0 {
				if ok && resolution.Unavailable != nil {
					errorText.Set("This YouTube video is unavailable.")
				} else {
					errorText.Set("No playable YouTube videos found.")
				}
				return
			}
			queueYoutubeItems(store, resolution.Items, playFirst)
			if !playFirst {
				store.ActiveYoutubeURL.Set(resolution.Items[0].WatchURL)
			}
			input.Set("")
			store.CloseDialog()
		})
	}

	uikit.ModalShell(theme, open, "Add YouTube karaoke", func(panel ui.Element) {
		ui.Text("Paste a YouTube video or playlist link.").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Body))
		uikit.TextField(theme, input, "https://www.youtube.com/watch?v=…").Style(style.Width(style.Fill))
		ui.Show(func() bool { return errorText.Get() != "" }, func() {
			ui.Text(errorText.Get()).Style(style.TextColor(theme.Danger), style.FontSize(theme.Type.Small))
		})
		ui.Show(loading, func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				uikit.Spinner(theme)
				ui.Text("Resolving link…").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			})
		})
	}, func(row ui.Element) {
		uikit.Button(theme, "Cancel", uikit.ButtonOptions{Variant: uikit.ButtonGhost, OnClick: store.CloseDialog})
		uikit.Button(theme, "Queue all", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { launch(false) }})
		uikit.Button(theme, "Play now", uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() { launch(true) }})
	})
	return ui.Box()
}
