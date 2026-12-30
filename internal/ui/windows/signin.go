package windows

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/sourcehost"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type webSignInCompleter interface {
	CompleteWebSignIn(ctx context.Context, sourceID, challengeID string, cookieCredentials map[string]string) (model.StreamingSession, error)
}

type webSignInBeginner interface {
	BeginSignIn(ctx context.Context, sourceID string) (model.SignInChallenge, error)
}

// SignInManager owns isolated web sign-in windows. QR/text challenges render
// once in the source page and are only polled here.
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
	beginner   webSignInBeginner
}

func NewSignInManager(store *appstate.Store) *SignInManager {
	return &SignInManager{store: store, newSession: mygo.NewEphemeralSession, newWindow: func(o mygo.WindowOptions) *mygo.Window { return mygo.NewWindow(o) }, interval: 400 * time.Millisecond}
}
func (m *SignInManager) Begin(sourceID string) {
	if m.store.Services != nil && m.store.Services.SourceHost != nil {
		runValue(m.store, "Begin sign-in", func(ctx context.Context) (model.SignInChallenge, error) {
			return m.store.Services.SourceHost.BeginSignIn(ctx, sourceID)
		}, func(challenge model.SignInChallenge) { m.store.ActiveSignInChallenge.Set(&challenge) })
	}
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

func (m *SignInManager) Relocalize() {
	m.mu.Lock()
	win := m.window
	m.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.SetTitle(tr(m.store, "catalog.streaming.connect"))
	}
}

// OpenWebSignIn opens the official page in an ephemeral window, restricts
// navigation to declared origins, and watches only declared cookies.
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
	win := m.newWindow(mygo.WindowOptions{Title: tr(m.store, "catalog.streaming.connect"), URL: spec.signInURL, Width: 1100, Height: 780, Page: mygo.PageOptions{Session: session, Untrusted: true}})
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
		m.mu.Lock()
		if m.active == nil || m.window != win {
			m.mu.Unlock()
			return
		}
		current := *m.active
		m.active, m.window, m.cancel = nil, nil, nil
		m.mu.Unlock()
		cancel()
		cancelStreamingSignIn(m.store, current)
		postClearSignInChallenge(post, m.store, current)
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
func (m *SignInManager) signInBeginner() webSignInBeginner {
	if configured := lockedValue(&m.mu, func() webSignInBeginner { return m.beginner }); configured != nil {
		return configured
	}
	if m.store.Services == nil {
		return nil
	}
	return m.store.Services.SourceHost
}

func (m *SignInManager) renewWebSignIn(ctx context.Context, challenge model.SignInChallenge) (model.SignInChallenge, webAuthSpec, error) {
	beginner := m.signInBeginner()
	if beginner == nil {
		return model.SignInChallenge{}, webAuthSpec{}, fmt.Errorf("streaming source host cannot start sign-in")
	}
	next, err := beginner.BeginSignIn(ctx, challenge.SourceID)
	if err != nil {
		return model.SignInChallenge{}, webAuthSpec{}, err
	}
	spec, err := parseWebAuthSpec(m.findSource(challenge.SourceID), next)
	if err != nil {
		return model.SignInChallenge{}, webAuthSpec{}, err
	}
	return next, spec, nil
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
func signInChallengeExpiry(raw string) (time.Time, bool) {
	expires, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return expires, true
}

func (m *SignInManager) watchCookies(ctx context.Context, post func(func()), session *mygo.Session, win *mygo.Window, challenge model.SignInChallenge, spec webAuthSpec, completer webSignInCompleter) {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	expires, hasExpiry := signInChallengeExpiry(challenge.ExpiresAt)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if hasExpiry && !time.Now().Before(expires) {
			next, nextSpec, err := m.renewWebSignIn(ctx, challenge)
			if err != nil {
				post(func() { m.store.ReportError("Streaming sign-in", err) })
				m.finishWebSignIn(post, win, challenge, false)
				return
			}
			m.mu.Lock()
			if m.active == nil || m.active.Challenge != challenge.Challenge {
				m.mu.Unlock()
				return
			}
			m.active = &next
			m.mu.Unlock()
			challenge, spec = next, nextSpec
			expires, hasExpiry = signInChallengeExpiry(challenge.ExpiresAt)
			post(func() { m.store.ActiveSignInChallenge.Set(&next) })
			if err := win.Page().LoadURL(spec.signInURL); err != nil {
				post(func() { m.store.ReportError("Streaming sign-in", err) })
				m.finishWebSignIn(post, win, challenge, false)
				return
			}
			continue
		}
		values := map[string]string{}
		for _, origin := range spec.origins {
			if cookies, err := session.Cookies.List(mygo.CookieFilter{URL: origin}); err == nil {
				for _, cookie := range cookies {
					if cookie.Value != "" && cookieNameListed(cookie.Name, spec.cookieGroups) {
						values[cookie.Name] = cookie.Value
					}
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
	if signInURL = firstNonEmpty(signInURL, challenge.Content); !validHTTPSURL(signInURL) {
		return webAuthSpec{}, fmt.Errorf("official sign-in URL missing or invalid")
	}
	origins := stringSliceField(auth["navigation_origins"])
	if len(origins) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in origins missing")
	}
	validOrigins := make([]string, 0, len(origins))
	for _, origin := range origins {
		if validOrigin(origin) {
			validOrigins = append(validOrigins, strings.ToLower(origin))
		}
	}
	if len(validOrigins) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in origins invalid")
	}
	if !originAllowed(signInURL, validOrigins) {
		return webAuthSpec{}, fmt.Errorf("official sign-in URL is outside its declared origins")
	}
	groups := cookieGroups(auth["cookie_names"])
	if len(groups) == 0 {
		return webAuthSpec{}, fmt.Errorf("official sign-in cookie names missing")
	}
	return webAuthSpec{signInURL, validOrigins, groups}, nil
}

func stringSliceField(value any) []string {
	switch raw := value.(type) {
	case []string:
		return raw
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
func canonicalHTTPSOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && port != "443" {
		host += ":" + port
	}
	return strings.ToLower(u.Scheme) + "://" + host
}
func isPublicHTTPSHost(host string) bool {
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return sourcehost.PublicIP(ip)
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || !strings.Contains(lower, ".") {
		return false
	}
	for _, suffix := range []string{".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	return true
}
func validHTTPSURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Host != "" && isPublicHTTPSHost(u.Hostname())
}
func validOrigin(raw string) bool {
	if !validHTTPSURL(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}
func originAllowed(raw string, origins []string) bool {
	if !validHTTPSURL(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	origin := canonicalHTTPSOrigin(u)
	return slices.ContainsFunc(origins, func(allowed string) bool {
		if !validOrigin(allowed) {
			return false
		}
		allowedURL, err := url.Parse(allowed)
		return err == nil && origin == canonicalHTTPSOrigin(allowedURL)
	})
}
func manifestSignInOrigins(manifest *model.SourceManifest) []string {
	if manifest == nil {
		return nil
	}
	var origins []string
	add := func(origin string) {
		if !validOrigin(origin) {
			return
		}
		if !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	for _, origin := range manifest.ResourceOrigins {
		add(origin)
	}
	for _, origin := range manifest.MediaOrigins {
		add(origin)
	}
	if manifest.Authentication != nil {
		switch raw := manifest.Authentication["navigation_origins"].(type) {
		case []any:
			for _, item := range raw {
				if origin, ok := item.(string); ok {
					add(origin)
				}
			}
		case []string:
			for _, origin := range raw {
				add(origin)
			}
		}
	}
	return origins
}
func canOpenSignInInBrowser(source *model.StreamingSource, challenge model.SignInChallenge) bool {
	if challenge.Kind != model.SignInChallengeQR || challenge.VerificationURI == "" || source == nil || source.Manifest == nil {
		return false
	}
	origins := manifestSignInOrigins(source.Manifest)
	if len(origins) == 0 {
		return false
	}
	return originAllowed(challenge.VerificationURI, origins) && originAllowed(challenge.Content, origins)
}
func validCookieName(name string) bool { return name != "" && !strings.ContainsAny(name, "\r\n;= ") }

// cookieGroups accepts a cookie name or a list of alternative names for each required entry.
func cookieGroups(value any) [][]string {
	var entries []any
	switch raw := value.(type) {
	case []any:
		entries = raw
	case []string:
		entries = make([]any, len(raw))
		for i, name := range raw {
			entries[i] = name
		}
	default:
		return nil
	}
	if len(entries) == 0 {
		return nil
	}
	groups := make([][]string, 0, len(entries))
	for _, entry := range entries {
		var group []string
		switch names := entry.(type) {
		case string:
			group = []string{names}
		case []string:
			group = names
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

// SignInChallengeView renders one centered QR/text card and opens web challenges in their isolated window.
func SignInChallengeView(store *appstate.Store, manager *SignInManager) ui.Element {
	theme := streamingTheme(store)
	ui.Watch(func() string {
		challenge := store.ActiveSignInChallenge.Get()
		if challenge == nil || challenge.Kind != model.SignInChallengeWebview {
			return ""
		}
		return challenge.SourceID + "\x00" + challenge.Challenge
	}, func(key, _ string) {
		if key == "" {
			return
		}
		challenge := store.ActiveSignInChallenge.Peek()
		if challenge == nil || challenge.Kind != model.SignInChallengeWebview {
			return
		}
		if manager == nil {
			store.ReportError("Open sign-in", fmt.Errorf("sign-in manager unavailable"))
		} else if err := manager.OpenWebSignIn(*challenge); err != nil {
			store.ReportError("Open sign-in", err)
		}
	})
	box := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center))
	box.Children(func() {
		ui.Dynamic(func() {
			challenge := store.ActiveSignInChallenge.Get()
			ui.Column().Style(style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(theme.Radius.LG), style.Padding(theme.Spacing.LG), style.Gap(theme.Spacing.MD)).Children(func() {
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
					ui.Text(tr(store, "a11y.signInInSourceWindow")).Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
					return
				}
				if challenge.Kind == model.SignInChallengeQR {
					if bitmap, err := uikit.QRBitmap(firstNonEmpty(challenge.Content, challenge.Text)); err == nil && bitmap != nil {
						ui.Image(bitmap).Fit(ui.Contain).Style(style.Width(160), style.Height(160), style.NoShrink(true)).Label(tr(store, "a11y.scanToSignIn"))
					}
				}
				if text := firstNonEmpty(challenge.Text, challenge.Content); text != "" {
					ui.Text(text).Style(style.TextColor(theme.Text), style.FontSize(13), style.TextAlign(style.Center), style.Wrap(true))
				}
				if canOpenSignInInBrowser(streamingSourceByID(store, challenge.SourceID), *challenge) {
					ui.Link(tr(store, "catalog.streaming.signInInBrowser"), challenge.Content).Style(style.FontSize(13), style.TextColor(theme.Accent))
				}
				if store.Services != nil && store.Services.SourceHost != nil {
					startSignInPolling(store, store.Services.SourceHost, *challenge)
				}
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

// signInPollRetryable reports a poll that failed on the way to the service. The
// challenge still stands and ends with its own expiry.
func signInPollRetryable(err error) bool {
	var protocolErr *sourcehost.ProtocolError
	return errors.As(err, &protocolErr) && (protocolErr.Retryable || protocolErr.Code == "rate_limited")
}

type signInPoller interface {
	PollSignIn(ctx context.Context, sourceID, challengeID string) (model.AuthPollResult, error)
}

func startSignInPolling(store *appstate.Store, poller signInPoller, challenge model.SignInChallenge) {
	ctx := ui.Current()
	cancelled := false
	var cancelAfter func()
	var schedule func(time.Duration)
	schedule = func(delay time.Duration) {
		cancelAfter = ctx.After(delay, func() {
			if cancelled {
				return
			}
			type poll struct {
				result model.AuthPollResult
				err    error
			}
			runValue(store, "Poll streaming sign-in", func(ctx context.Context) (poll, error) {
				result, err := poller.PollSignIn(ctx, challenge.SourceID, challenge.Challenge)
				return poll{result, err}, nil
			}, func(polled poll) {
				if cancelled {
					return
				}
				result := polled.result
				if signInPollRetryable(polled.err) {
					schedule(signInPollDelay(challenge, nil))
					return
				}
				if polled.err != nil {
					store.ReportError("Streaming sign-in", polled.err)
					store.ActiveSignInChallenge.Set(nil)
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
