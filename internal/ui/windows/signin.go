package windows

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
	"rsc.io/qr"
)

type webSignInCompleter interface {
	CompleteWebSignIn(ctx context.Context, sourceID, challengeID string, cookieCredentials map[string]string) (model.StreamingSession, error)
}

// SignInManager owns native web sign-in windows. QR/text challenges are shown
// in-process by SignInChallengeView and only polled through SourceHost.
type SignInManager struct {
	store *uistate.AppStore

	mu         sync.Mutex
	active     *model.SignInChallenge
	window     *mygo.Window
	cancel     context.CancelFunc
	newSession func() *mygo.Session
	newWindow  func(mygo.WindowOptions) *mygo.Window
	interval   time.Duration
	completer  webSignInCompleter
}

func NewSignInManager(store *uistate.AppStore) *SignInManager {
	return &SignInManager{
		store:      store,
		newSession: mygo.NewEphemeralSession,
		newWindow:  func(o mygo.WindowOptions) *mygo.Window { return mygo.NewWindow(o) },
		interval:   400 * time.Millisecond,
	}
}

// SetCompleter overrides the narrow completion hook in tests and composition
// roots. By default the concrete SourceHost implementation is used when it
// exposes CompleteWebSignIn; Catalog is accepted too for older wiring.
func (m *SignInManager) SetCompleter(completer webSignInCompleter) {
	m.mu.Lock()
	m.completer = completer
	m.mu.Unlock()
}

func (m *SignInManager) Begin(sourceID string) {
	m.store.BeginStreamingSignIn(sourceID)
}

func (m *SignInManager) CancelActive() {
	m.mu.Lock()
	challenge := m.active
	cancel := m.cancel
	win := m.window
	m.active = nil
	m.cancel = nil
	m.window = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
	if challenge != nil && m.store.Services != nil && m.store.Services.SourceHost != nil {
		m.store.Run("Cancel streaming sign-in", func(ctx context.Context) error {
			return m.store.Services.SourceHost.CancelSignIn(ctx, challenge.SourceID, challenge.Challenge)
		})
	}
	if m.store.ActiveSignInChallenge.Peek() != nil && challenge != nil && m.store.ActiveSignInChallenge.Peek().Challenge == challenge.Challenge {
		m.store.ActiveSignInChallenge.Set(nil)
	}
}

// OpenWebSignIn opens the official service page in an isolated ephemeral
// webview and watches only the manifest-declared cookies. It is safe to call
// repeatedly for the same challenge; it must be called on the UI thread.
func (m *SignInManager) OpenWebSignIn(challenge model.SignInChallenge) error {
	if challenge.Kind != model.SignInChallengeWebview {
		return fmt.Errorf("not a web sign-in challenge")
	}
	m.mu.Lock()
	if m.active != nil && m.active.Challenge == challenge.Challenge {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()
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
		Title:  "Sign in",
		URL:    spec.signInURL,
		Width:  1100,
		Height: 780,
		Page: mygo.PageOptions{
			Session:   session,
			Untrusted: true,
		},
	})
	win.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if !originAllowed(e.URL, spec.origins) {
			e.PreventDefault()
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.active = &challenge
	m.window = win
	m.cancel = cancel
	m.mu.Unlock()

	post := ui.Current().Post
	win.OnClose(func(*mygo.CloseEvent) {
		m.mu.Lock()
		current := m.active != nil && m.active.Challenge == challenge.Challenge
		if current {
			m.active = nil
			m.window = nil
			m.cancel = nil
		}
		m.mu.Unlock()
		if current {
			cancel()
			if m.store.Services != nil && m.store.Services.SourceHost != nil {
				m.store.Run("Cancel streaming sign-in", func(ctx context.Context) error {
					return m.store.Services.SourceHost.CancelSignIn(ctx, challenge.SourceID, challenge.Challenge)
				})
			}
			post(func() {
				if active := m.store.ActiveSignInChallenge.Peek(); active != nil && active.Challenge == challenge.Challenge {
					m.store.ActiveSignInChallenge.Set(nil)
				}
			})
		}
	})
	win.Show()

	go m.watchCookies(ctx, post, session, win, challenge, spec, completer)
	return nil
}

func (m *SignInManager) findSource(sourceID string) *model.StreamingSource {
	for _, source := range m.store.StreamingSources.Peek() {
		if source.SourceID == sourceID {
			copy := source
			return &copy
		}
	}
	return nil
}

func (m *SignInManager) signInCompleter() webSignInCompleter {
	m.mu.Lock()
	configured := m.completer
	m.mu.Unlock()
	if configured != nil {
		return configured
	}
	if m.store.Services == nil {
		return nil
	}
	if host, ok := m.store.Services.SourceHost.(webSignInCompleter); ok {
		return host
	}
	if catalog, ok := m.store.Services.Catalog.(webSignInCompleter); ok {
		return catalog
	}
	return nil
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
				sessions := make(map[string]model.StreamingSession, len(m.store.StreamingSessions.Peek())+1)
				for id, session := range m.store.StreamingSessions.Peek() {
					sessions[id] = session
				}
				sessions[result.SourceID] = result
				m.store.StreamingSessions.Set(sessions)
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
	m.active = nil
	m.cancel = nil
	m.window = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
	if !success {
		post(func() {
			if active := m.store.ActiveSignInChallenge.Peek(); active != nil && active.Challenge == challenge.Challenge {
				m.store.ActiveSignInChallenge.Set(nil)
			}
		})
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
	if signInURL == "" {
		signInURL = challenge.Content
	}
	if !validHTTPSURL(signInURL) {
		return webAuthSpec{}, fmt.Errorf("official sign-in URL missing or invalid")
	}
	originsRaw, ok := auth["navigation_origins"].([]any)
	if !ok || len(originsRaw) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in origins missing")
	}
	origins := make([]string, 0, len(originsRaw))
	for _, raw := range originsRaw {
		origin, _ := raw.(string)
		if validOrigin(origin) {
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
	for _, allowed := range origins {
		if origin == strings.ToLower(allowed) {
			return true
		}
	}
	return false
}

func validCookieName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "\r\n;= ")
}

// cookieGroups accepts a cookie name or a list of alternative names for each
// required entry, matching the streaming-source protocol.
func cookieGroups(value any) [][]string {
	entries, ok := value.([]any)
	if !ok || len(entries) == 0 {
		return nil
	}
	groups := make([][]string, 0, len(entries))
	for _, entry := range entries {
		switch names := entry.(type) {
		case string:
			if !validCookieName(names) {
				return nil
			}
			groups = append(groups, []string{names})
		case []any:
			if len(names) == 0 {
				return nil
			}
			group := make([]string, 0, len(names))
			for _, raw := range names {
				name, ok := raw.(string)
				if !ok || !validCookieName(name) {
					return nil
				}
				group = append(group, name)
			}
			groups = append(groups, group)
		default:
			return nil
		}
	}
	return groups
}

func cookieNameListed(name string, groups [][]string) bool {
	for _, group := range groups {
		for _, listed := range group {
			if name == listed {
				return true
			}
		}
	}
	return false
}

func completeCookieCredentials(values map[string]string, groups [][]string) (map[string]string, bool) {
	if len(groups) == 0 {
		return nil, false
	}
	for _, group := range groups {
		found := false
		for _, name := range group {
			if values[name] != "" {
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	out := map[string]string{}
	for _, group := range groups {
		for _, name := range group {
			if values[name] != "" {
				out[name] = values[name]
			}
		}
	}
	return out, true
}

func qrBitmap(content string) (*ui.Bitmap, error) {
	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return nil, err
	}
	scale := 6
	border := 4
	size := (code.Size + border*2) * scale
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	black := color.RGBA{0, 0, 0, 255}
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if !code.Black(x, y) {
				continue
			}
			for yy := 0; yy < scale; yy++ {
				for xx := 0; xx < scale; xx++ {
					img.SetRGBA((x+border)*scale+xx, (y+border)*scale+yy, black)
				}
			}
		}
	}
	return ui.NewBitmap(img), nil
}

// SignInChallengeView renders QR/text sign-in instructions and starts native
// web sign-in windows when the active challenge asks for one.
func SignInChallengeView(store *uistate.AppStore, manager *SignInManager) ui.Element {
	theme := streamingTheme(store)
	box := ui.Column().Style(style.Width(style.Fill), style.Align(style.Center))
	box.Children(func() {
		ui.Dynamic(func() {
			challenge := store.ActiveSignInChallenge.Get()
			card := ui.Column().Style(
				style.Width(style.Fill), style.MaxWidth(364), style.Margin(19.5, style.AutoMargin),
				style.Padding(26), style.Gap(13), style.Radius(13), style.BorderWidth(1), style.BorderColor(theme.Border),
				style.Background(theme.SurfaceMuted), style.Align(style.Center),
			).Label("Connect your account")
			card.Children(func() {
				ui.Text("Connect your account").Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.TextAlign(style.Center))
				if challenge == nil {
					signInPillButton(theme, "Sign in", func() {
						if manager != nil {
							if source := activeStreamingSource(store); source != nil {
								manager.Begin(source.SourceID)
							}
						}
					})
					return
				}
				if challenge.Kind == model.SignInChallengeWebview {
					ui.Effect(func() {
						if err := manager.OpenWebSignIn(*challenge); err != nil {
							store.ReportError("Open sign-in", err)
						}
					})
					ui.Text("Complete sign-in in the source window.").Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
					return
				}

				challengeBody := ui.Column().Style(style.Align(style.Center), style.Gap(9.75))
				challengeBody.Children(func() {
					switch challenge.Kind {
					case model.SignInChallengeQR:
						content := challenge.Content
						if content == "" {
							content = challenge.Text
						}
						bitmap, err := qrBitmap(content)
						if err == nil && bitmap != nil {
							ui.Image(bitmap).Fit(ui.Contain).Style(style.Width(192), style.Height(192), style.NoShrink(true)).Label("Scan to sign in")
						}
						if challenge.Text != "" {
							ui.Text(challenge.Text).Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
						}
						startSignInPolling(store, *challenge)
					default:
						text := challenge.Text
						if text == "" {
							text = challenge.Content
						}
						ui.Text(text).Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
						startSignInPolling(store, *challenge)
					}
					signInPillButton(theme, "Cancel", func() {
						if store.Services != nil && store.Services.SourceHost != nil {
							ch := *challenge
							store.Run("Cancel streaming sign-in", func(ctx context.Context) error {
								return store.Services.SourceHost.CancelSignIn(ctx, ch.SourceID, ch.Challenge)
							})
						}
						store.ActiveSignInChallenge.Set(nil)
					})
				})
			})
		})
	})
	return box
}

func signInPillButton(theme uikit.Theme, label string, onClick func()) ui.Element {
	button := ui.ButtonBase().Label(label).Style(
		style.MinHeight(29.25), style.Padding(0, 13), style.Radius(9999), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Background(style.Transparent), style.TextColor(theme.Text), style.FontSize(13), style.FontWeight(style.Medium),
		style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(theme.GhostHover)), style.Pressed(style.Background(theme.GhostHover)),
	).OnClick(onClick)
	button.Children(func() { ui.Text(label) })
	return button
}

func startSignInPolling(store *uistate.AppStore, challenge model.SignInChallenge) {
	ctx := ui.Current()
	cancelled := false
	var cancelAfter func()
	var schedule func(time.Duration)
	schedule = func(delay time.Duration) {
		cancelAfter = ctx.After(delay, func() {
			if cancelled || store.Services == nil || store.Services.SourceHost == nil {
				return
			}
			type polled struct {
				result model.AuthPollResult
				err    error
			}
			store.RunValue("Poll streaming sign-in", func(ctx context.Context) (any, error) {
				result, err := store.Services.SourceHost.PollSignIn(ctx, challenge.SourceID, challenge.Challenge)
				return polled{result: result, err: err}, nil
			}, func(value any) {
				if cancelled {
					return
				}
				out := value.(polled)
				if out.err != nil {
					store.ReportError("Poll streaming sign-in", out.err)
					return
				}
				result := out.result
				if result.State == model.AuthPollComplete && result.Session != nil {
					sessions := make(map[string]model.StreamingSession, len(store.StreamingSessions.Peek())+1)
					for id, session := range store.StreamingSessions.Peek() {
						sessions[id] = session
					}
					sessions[result.Session.SourceID] = *result.Session
					store.StreamingSessions.Set(sessions)
					store.ActiveSignInChallenge.Set(nil)
					return
				}
				if result.State != model.AuthPollPending {
					store.ActiveSignInChallenge.Set(nil)
					return
				}
				delay := 1000 * time.Millisecond
				if result.PollAfterMS != nil && *result.PollAfterMS > 0 {
					delay = time.Duration(*result.PollAfterMS) * time.Millisecond
				} else if challenge.PollAfterMS != nil && *challenge.PollAfterMS > 0 {
					delay = time.Duration(*challenge.PollAfterMS) * time.Millisecond
				}
				schedule(delay)
			})
		})
	}
	delay := 1000 * time.Millisecond
	if challenge.PollAfterMS != nil && *challenge.PollAfterMS > 0 {
		delay = time.Duration(*challenge.PollAfterMS) * time.Millisecond
	}
	schedule(delay)
	ui.OnCleanup(func() {
		cancelled = true
		if cancelAfter != nil {
			cancelAfter()
		}
	})
}
