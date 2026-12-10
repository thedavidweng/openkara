package windows

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"image"
	"image/color"
	"image/draw"
	"maps"
	"net/url"
	"rsc.io/qr"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type webSignInCompleter interface {
	CompleteWebSignIn(ctx context.Context, sourceID, challengeID string, cookieCredentials map[string]string) (model.StreamingSession, error)
}

// SignInManager owns native web sign-in windows. QR/text challenges are shown
// in-process by SignInChallengeView and only polled through SourceHost.
type SignInManager struct {
	store      *appstate.Store
	mu         sync.Mutex
	active     *model.SignInChallenge
	window     *mygo.Window
	cancel     context.CancelFunc
	newSession func() *mygo.Session
	newWindow  func(mygo.WindowOptions) *mygo.Window
	interval   time.Duration
	completer  webSignInCompleter
}

func NewSignInManager(store *appstate.Store) *SignInManager {
	return &SignInManager{
		store: store, newSession: mygo.NewEphemeralSession, newWindow: func(o mygo.WindowOptions) *mygo.Window { return mygo.NewWindow(o) }, interval: 400 * time.Millisecond}
}

// SetCompleter overrides the narrow completion hook in tests and composition roots.
func (m *SignInManager) SetCompleter(completer webSignInCompleter) {
	m.mu.Lock()
	m.completer = completer
	m.mu.Unlock()
}
func (m *SignInManager) Begin(sourceID string) {
	store := m.store
	if store.Services == nil || store.Services.SourceHost == nil {
		return
	}
	runValue(store, "Begin sign-in", func(ctx context.Context) (model.SignInChallenge, error) {
		return store.Services.SourceHost.BeginSignIn(ctx, sourceID)
	}, func(challenge model.SignInChallenge) { store.ActiveSignInChallenge.Set(&challenge) })
}
func (m *SignInManager) CancelActive() {
	m.mu.Lock()
	challenge, cancel, win := m.active, m.cancel, m.window
	m.active, m.cancel, m.window = nil, nil, nil
	m.mu.Unlock()
	closeSignInWindow(cancel, win)
	if challenge != nil {
		cancelStreamingSignIn(m.store, *challenge)
		if active := m.store.ActiveSignInChallenge.Peek(); active != nil && active.Challenge == challenge.Challenge {
			m.store.ActiveSignInChallenge.Set(nil)
		}
	}
}

// OpenWebSignIn opens the official service page in an isolated ephemeral
// webview and watches only the manifest-declared cookies. It must be called on
// the UI thread.
func (m *SignInManager) OpenWebSignIn(challenge model.SignInChallenge) error {
	if challenge.Kind != model.SignInChallengeWebview {
		return fmt.Errorf("not a web sign-in challenge")
	}
	if lockedValue(&m.mu, func() bool { return m.active != nil && m.active.Challenge == challenge.Challenge }) {
		return nil
	}
	m.CancelActive()
	spec, err := parseWebAuthSpec(m.findSource(challenge.SourceID), challenge)
	if err != nil {
		return err
	}
	completer := m.signInCompleter()
	if completer == nil {
		return fmt.Errorf("streaming source host cannot complete web sign-in")
	}
	session := m.newSession()
	win := m.newWindow(mygo.WindowOptions{
		Title: "Sign in", URL: spec.signInURL, Width: 1100, Height: 780, Page: mygo.PageOptions{Session: session, Untrusted: true}})
	win.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if !originAllowed(e.URL, spec.origins) {
			e.PreventDefault()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.active, m.window, m.cancel = &challenge, win, cancel
	m.mu.Unlock()
	post := ui.Current().Post
	win.OnClose(func(*mygo.CloseEvent) {
		current := lockedValue(&m.mu, func() bool {
			current := m.active != nil && m.active.Challenge == challenge.Challenge
			if current {
				m.active, m.window, m.cancel = nil, nil, nil
			}
			return current
		})
		if current {
			cancel()
			cancelStreamingSignIn(m.store, challenge)
			postClearSignInChallenge(post, m.store, challenge)
		}
	})
	win.Show()
	go m.watchCookies(ctx, post, session, win, challenge, spec, completer)
	return nil
}
func (m *SignInManager) findSource(sourceID string) *model.StreamingSource {
	sources := m.store.StreamingSources.Peek()
	if i := slices.IndexFunc(sources, func(source model.StreamingSource) bool { return source.SourceID == sourceID }); i >= 0 {
		copy := sources[i]
		return &copy
	}
	return nil
}
func (m *SignInManager) signInCompleter() webSignInCompleter {
	if configured := lockedValue(&m.mu, func() webSignInCompleter { return m.completer }); configured != nil {
		return configured
	}
	if m.store.Services == nil {
		return nil
	}
	return m.store.Services.SourceHost
}
func closeSignInWindow(cancel context.CancelFunc, win *mygo.Window) {
	if cancel != nil {
		cancel()
	}
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
}
func cancelStreamingSignIn(store *appstate.Store, challenge model.SignInChallenge) {
	if store.Services != nil && store.Services.SourceHost != nil {
		store.Run("Cancel streaming sign-in", func(ctx context.Context) error {
			return store.Services.SourceHost.CancelSignIn(ctx, challenge.SourceID, challenge.Challenge)
		})
	}
}
func postClearSignInChallenge(post func(func()), store *appstate.Store, challenge model.SignInChallenge) {
	post(func() {
		if active := store.ActiveSignInChallenge.Peek(); active != nil && active.Challenge == challenge.Challenge {
			store.ActiveSignInChallenge.Set(nil)
		}
	})
}
func setStreamingSession(store *appstate.Store, session model.StreamingSession) {
	sessions := maps.Clone(store.StreamingSessions.Peek())
	if sessions == nil {
		sessions = make(map[string]model.StreamingSession, 1)
	}
	sessions[session.SourceID] = session
	store.StreamingSessions.Set(sessions)
}
func (m *SignInManager) watchCookies(ctx context.Context, post func(func()), session *mygo.Session, win *mygo.Window, challenge model.SignInChallenge, spec webAuthSpec, completer webSignInCompleter) {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	expires, _ := strconv.ParseInt(challenge.ExpiresAt, 10, 64)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if expires > 0 && time.Now().Unix() >= expires {
			post(func() { m.store.ReportError("Streaming sign-in", fmt.Errorf("source sign-in challenge expired")) })
			m.finishWebSignIn(post, win, challenge, false)
			return
		}
		values := map[string]string{}
		for _, origin := range spec.origins {
			cookies, err := session.Cookies.List(mygo.CookieFilter{URL: origin})
			if err != nil {
				continue
			}
			for _, cookie := range cookies {
				if cookie.Value != "" && cookieNameListed(cookie.Name, spec.cookieGroups) {
					values[cookie.Name] = cookie.Value
				}
			}
		}
		credentials, complete := completeCookieCredentials(values, spec.cookieGroups)
		if !complete {
			continue
		}
		result, err := completer.CompleteWebSignIn(ctx, challenge.SourceID, challenge.Challenge, credentials)
		if err == nil {
			post(func() {
				setStreamingSession(m.store, result)
				if active := m.store.ActiveSignInChallenge.Peek(); active != nil && active.Challenge == challenge.Challenge {
					m.store.ActiveSignInChallenge.Set(nil)
				}
			})
			m.finishWebSignIn(post, win, challenge, true)
			return
		}
		if ctx.Err() != nil {
			return
		}
		post(func() { m.store.ReportError("Complete streaming sign-in", err) })
		m.finishWebSignIn(post, win, challenge, false)
		return
	}
}
func (m *SignInManager) finishWebSignIn(post func(func()), win *mygo.Window, challenge model.SignInChallenge, success bool) {
	m.mu.Lock()
	if m.active == nil || m.active.Challenge != challenge.Challenge {
		m.mu.Unlock()
		return
	}
	cancel := m.cancel
	m.active, m.cancel, m.window = nil, nil, nil
	m.mu.Unlock()
	closeSignInWindow(cancel, win)
	if !success {
		postClearSignInChallenge(post, m.store, challenge)
	}
}

type webAuthSpec struct {
	signInURL    string
	origins      []string
	cookieGroups [][]string
}

func parseWebAuthSpec(source *model.StreamingSource, challenge model.SignInChallenge) (webAuthSpec, error) {
	if source == nil || source.Manifest == nil {
		return webAuthSpec{}, fmt.Errorf("streaming source manifest unavailable")
	}
	auth := source.Manifest.Authentication
	if flow, _ := auth["flow"].(string); flow != "web" {
		return webAuthSpec{}, fmt.Errorf("streaming source does not use web sign-in")
	}
	signInURL, _ := auth["sign_in_url"].(string)
	signInURL = firstNonEmpty(signInURL, challenge.Content)
	if !validHTTPSURL(signInURL) {
		return webAuthSpec{}, fmt.Errorf("official sign-in URL missing or invalid")
	}
	originsRaw, ok := auth["navigation_origins"].([]any)
	if !ok || len(originsRaw) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in origins missing")
	}
	origins := make([]string, 0, len(originsRaw))
	for _, raw := range originsRaw {
		if origin, _ := raw.(string); validOrigin(origin) {
			origins = append(origins, strings.ToLower(origin))
		}
	}
	if len(origins) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in origins invalid")
	}
	if !originAllowed(signInURL, origins) {
		return webAuthSpec{}, fmt.Errorf("official sign-in URL is outside its declared origins")
	}
	groups := cookieGroups(auth["cookie_names"])
	if len(groups) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in cookie names missing")
	}
	return webAuthSpec{signInURL: signInURL, origins: origins, cookieGroups: groups}, nil
}
func validHTTPSURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}
func originAllowed(raw string, origins []string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	origin := strings.ToLower(u.Scheme + "://" + u.Host)
	return slices.ContainsFunc(origins, func(allowed string) bool { return origin == strings.ToLower(allowed) })
}
func validCookieName(name string) bool { return name != "" && !strings.ContainsAny(name, "\r\n;= ") }

// cookieGroups accepts a cookie name or a list of alternative names for each
// required entry, matching the streaming-source protocol.
func cookieGroups(value any) [][]string {
	entries, ok := value.([]any)
	if !ok || len(entries) == 0 {
		return nil
	}
	groups := make([][]string, 0, len(entries))
	for _, entry := range entries {
		var group []string
		switch names := entry.(type) {
		case string:
			group = []string{names}
		case []any:
			group = make([]string, 0, len(names))
			for _, raw := range names {
				name, ok := raw.(string)
				if !ok {
					return nil
				}
				group = append(group, name)
			}
		default:
			return nil
		}
		if len(group) == 0 || slices.ContainsFunc(group, func(name string) bool { return !validCookieName(name) }) {
			return nil
		}
		groups = append(groups, group)
	}
	return groups
}
func cookieNameListed(name string, groups [][]string) bool {
	return slices.ContainsFunc(groups, func(group []string) bool { return slices.Contains(group, name) })
}
func completeCookieCredentials(values map[string]string, groups [][]string) (map[string]string, bool) {
	if len(groups) == 0 {
		return nil, false
	}
	out := map[string]string{}
	for _, group := range groups {
		found := slices.ContainsFunc(group, func(name string) bool {
			if values[name] == "" {
				return false
			}
			out[name] = values[name]
			return true
		})
		if !found {
			return nil, false
		}
	}
	return out, true
}
func qrBitmap(content string) (*ui.Bitmap, error) {
	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return nil, err
	}
	scale, border := 6, 4
	size := (code.Size + border*2) * scale
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	black := &image.Uniform{C: color.RGBA{0, 0, 0, 255}}
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				draw.Draw(img, image.Rect((x+border)*scale, (y+border)*scale, (x+border+1)*scale, (y+border+1)*scale), black, image.Point{}, draw.Src)
			}
		}
	}
	return ui.NewBitmap(img), nil
}

// SignInChallengeView renders QR/text sign-in instructions and starts native
// web sign-in windows when the active challenge asks for one.
func SignInChallengeView(store *appstate.Store, manager *SignInManager) ui.Element {
	theme := streamingTheme(store)
	box := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center))
	box.Children(func() {
		ui.Dynamic(func() {
			challenge := store.ActiveSignInChallenge.Get()
			uikit.Card(theme, func() {
				ui.Text(tr(store, "a11y.connectAccount")).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.TextAlign(style.Center))
				if challenge == nil {
					uikit.Button(theme, tr(store, "catalog.streaming.connect"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
						if manager != nil {
							if source := activeStreamingSource(store); source != nil {
								manager.Begin(source.SourceID)
							}
						}
					}})
					return
				}
				if challenge.Kind == model.SignInChallengeWebview {
					ui.Effect(func() {
						if manager == nil {
							store.ReportError("Open sign-in", fmt.Errorf("sign-in manager unavailable"))
						} else if err := manager.OpenWebSignIn(*challenge); err != nil {
							store.ReportError("Open sign-in", err)
						}
					})
					ui.Text(tr(store, "a11y.signInInSourceWindow")).Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
					return
				}
				if challenge.Kind == model.SignInChallengeQR {
					if bitmap, err := qrBitmap(firstNonEmpty(challenge.Content, challenge.Text)); err == nil && bitmap != nil {
						ui.Image(bitmap).Fit(ui.Contain).Style(style.Width(160), style.Height(160), style.NoShrink(true)).Label(tr(store, "a11y.scanToSignIn"))
					}
				}
				if text := firstNonEmpty(challenge.Text, challenge.Content); text != "" {
					ui.Text(text).Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
				}
				startSignInPolling(store, *challenge)
				uikit.Button(theme, tr(store, "common.cancel"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
					cancelStreamingSignIn(store, *challenge)
					store.ActiveSignInChallenge.Set(nil)
				}})
			}).Style(style.Width(style.Fill), style.MaxWidth(340), style.Align(style.Center)).Label(tr(store, "a11y.connectAccount"))
		})
	})
	return box
}
func signInPollDelay(challenge model.SignInChallenge, result *model.AuthPollResult) time.Duration {
	if result != nil && result.PollAfterMS != nil && *result.PollAfterMS > 0 {
		return time.Duration(*result.PollAfterMS) * time.Millisecond
	}
	if challenge.PollAfterMS != nil && *challenge.PollAfterMS > 0 {
		return time.Duration(*challenge.PollAfterMS) * time.Millisecond
	}
	return time.Second
}
func startSignInPolling(store *appstate.Store, challenge model.SignInChallenge) {
	ctx := ui.Current()
	cancelled := false
	var cancelAfter func()
	var schedule func(time.Duration)
	schedule = func(delay time.Duration) {
		cancelAfter = ctx.After(delay, func() {
			if cancelled || store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			runValue(store, "Poll streaming sign-in", func(ctx context.Context) (model.AuthPollResult, error) {
				return store.Services.SourceHost.PollSignIn(ctx, challenge.SourceID, challenge.Challenge)
			}, func(result model.AuthPollResult) {
				if cancelled {
					return
				}
				if result.State == model.AuthPollComplete && result.Session != nil {
					setStreamingSession(store, *result.Session)
					store.ActiveSignInChallenge.Set(nil)
					return
				}
				if result.State != model.AuthPollPending {
					store.ActiveSignInChallenge.Set(nil)
					return
				}
				schedule(signInPollDelay(challenge, &result))
			})
		})
	}
	schedule(signInPollDelay(challenge, nil))
	ui.OnCleanup(func() {
		cancelled = true
		if cancelAfter != nil {
			cancelAfter()
		}
	})
}
