// Package video drives an embedded video watch page as a playback transport.
// It ports the Tauri control_youtube_watch command: validated public watch
// URLs only, never /player stream URLs, never Google sign-in or cookies.
package video

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

// ErrVideoUnavailable marks user-facing video source failures.
var ErrVideoUnavailable = errors.New("video source unavailable")

func unavailable(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrVideoUnavailable, fmt.Sprintf(format, args...))
}

var videoIDChars = func() func(rune) bool {
	return func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
	}
}

func validVideoID(id string) bool {
	if id == "" {
		return false
	}
	check := videoIDChars()
	for _, r := range id {
		if !check(r) {
			return false
		}
	}
	return true
}

func youtubeHost(host string) bool {
	switch strings.ToLower(host) {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		return true
	}
	return false
}

// NormalizeWatchURL validates a public YouTube video URL in any of the input
// forms the catalog accepts (watch, shorts, live, youtu.be) and canonicalizes
// it to the https watch page the transport drives. /player stream URLs are
// never accepted.
func NormalizeWatchURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "/player") {
		return "", unavailable("YouTube /player stream URLs are not used")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return "", unavailable("YouTube watch URL must be a public https watch page")
	}
	host := strings.ToLower(u.Hostname())
	id := ""
	if host == "youtu.be" {
		id = strings.Trim(strings.TrimPrefix(u.Path, "/"), "/")
		if strings.Contains(id, "/") {
			id = ""
		}
	} else if youtubeHost(host) {
		path := strings.ToLower(u.Path)
		switch {
		case path == "/watch":
			id = u.Query().Get("v")
		case strings.HasPrefix(path, "/shorts/"):
			id = strings.Trim(u.Path[len("/shorts/"):], "/")
		case strings.HasPrefix(path, "/live/"):
			id = strings.Trim(u.Path[len("/live/"):], "/")
		}
	}
	if !validVideoID(id) {
		return "", unavailable("YouTube watch URL is missing a public video id")
	}
	return "https://www.youtube.com/watch?v=" + id, nil
}

// WatchURLForQueueID canonicalizes a yt: queue id to its public watch page.
func WatchURLForQueueID(queueID string) (string, error) {
	id, ok := strings.CutPrefix(queueID, "yt:")
	if !ok || !validVideoID(id) {
		return "", unavailable("YouTube watch URL is missing a public video id")
	}
	return "https://www.youtube.com/watch?v=" + id, nil
}

type watchAction int

const (
	watchActionPlay watchAction = iota
	watchActionPause
	watchActionSeek
	watchActionVolume
	watchActionQuery
)

const watchHelpers = `
  function moviePlayer() { return document.getElementById('movie_player'); }
  function videoEl() {
    return document.querySelector('#movie_player video') || document.querySelector('video');
  }
  function disableAutonav() {
    const toggle = document.querySelector('.ytp-autonav-toggle-button');
    if (toggle && toggle.getAttribute('aria-checked') === 'true') { toggle.click(); }
  }
  function mediaState(video) {
    if (!video) {
      return { ended: false, paused: true, current_time_ms: 0, duration_ms: null };
    }
    const durationMs = Number.isFinite(video.duration) ? Math.round(video.duration * 1000) : null;
    return {
      ended: !!video.ended,
      paused: !!video.paused,
      current_time_ms: Math.round((video.currentTime || 0) * 1000),
      duration_ms: durationMs
    };
  }
`

func formatSeconds(ms uint64) string {
	return strconv.FormatFloat(float64(ms)/1000, 'f', -1, 64)
}

func formatLevel(level float32) string {
	return strconv.FormatFloat(float64(level), 'f', -1, 32)
}

// youtubeWatchScript builds the page control script for one transport action,
// mirroring the Rust youtube_watch_script output.
func youtubeWatchScript(action watchAction, _ string, ms uint64, level float32) string {
	var body string
	switch action {
	case watchActionPlay:
		body = "disableAutonav(); const video = videoEl(); if (video && video.paused) { video.play(); } return JSON.stringify(mediaState(videoEl()));"
	case watchActionPause:
		body = "const video = videoEl(); if (video && !video.paused) { video.pause(); } return JSON.stringify(mediaState(videoEl()));"
	case watchActionSeek:
		body = "const video = videoEl(); if (video) { video.currentTime = " + formatSeconds(ms) + "; } return JSON.stringify(mediaState(videoEl()));"
	case watchActionVolume:
		clamped := max(0, min(1, level))
		body = `
  const video = videoEl();
  if (video) {
    if (` + formatLevel(clamped) + ` <= 0) { video.muted = true; video.volume = 0; }
    else { video.volume = ` + formatLevel(clamped) + `; video.muted = false; }
  }
  const player = moviePlayer();
  if (player && player.setVolume) { player.setVolume(` + strconv.Itoa(int(clamped*100+0.5)) + `); }
  return JSON.stringify(mediaState(videoEl()));
`
	case watchActionQuery:
		body = "disableAutonav(); return JSON.stringify(mediaState(videoEl()));"
	}
	return "(function() { " + watchHelpers + " " + body + " })()"
}

// navigateScript builds the validated location.assign script. The URL is
// canonicalized first so shorts/youtu.be inputs land on the watch page.
func navigateScript(rawURL string) (string, error) {
	canonical, err := NormalizeWatchURL(rawURL)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("failed to encode watch URL: %w", err)
	}
	return "(function() { location.assign(" + string(encoded) + "); return JSON.stringify({ ended: false, paused: true, current_time_ms: 0, duration_ms: null }); })()", nil
}

func resetMediaState() model.VideoMediaState {
	return model.VideoMediaState{Ended: false, Paused: true, CurrentTimeMS: 0, DurationMS: nil}
}

// decodeWatchMediaState parses the JSON string the page script returns.
// Unparsable payloads fall back to the safe reset state, as on main.
func decodeWatchMediaState(payload string) model.VideoMediaState {
	var raw struct {
		Ended        bool    `json:"ended"`
		Paused       bool    `json:"paused"`
		CurrentTimeM float64 `json:"current_time_ms"`
		DurationMS   *uint64 `json:"duration_ms"`
	}
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		return resetMediaState()
	}
	return model.VideoMediaState{Ended: raw.Ended, Paused: raw.Paused, CurrentTimeMS: uint64(raw.CurrentTimeM), DurationMS: raw.DurationMS}
}

// Page is the slice of a webview page the transport drives.
type Page interface {
	EvalContext(ctx context.Context, code string) (any, error)
	LoadURL(rawURL string) error
	URL() string
}

// YouTubeTransport is the audio.VideoTransport driving the single window-owned
// YouTube watch webview. Navigation goes through the injected callback so the
// window layer keeps its loaded-URL bookkeeping coherent.
type YouTubeTransport struct {
	mu        sync.Mutex
	page      func() Page
	navigate  func(rawURL string) error
	loadedURL string
	volume    float32
}

func NewYouTubeTransport(page func() Page, navigate func(rawURL string) error) *YouTubeTransport {
	return &YouTubeTransport{page: page, navigate: navigate, volume: 1}
}

func (t *YouTubeTransport) currentPage() Page {
	if t.page == nil {
		return nil
	}
	return t.page()
}

func (t *YouTubeTransport) evalState(ctx context.Context, script string) (model.VideoMediaState, error) {
	page := t.currentPage()
	if page == nil {
		return resetMediaState(), nil
	}
	value, err := page.EvalContext(ctx, script)
	if err != nil {
		return model.VideoMediaState{}, err
	}
	payload, ok := value.(string)
	if !ok {
		return resetMediaState(), nil
	}
	return decodeWatchMediaState(payload), nil
}

// Play navigates the webview to the item's canonical watch page when needed,
// then retries play while the page and its video element load, mirroring the
// 20 × 250 ms readiness loop of the main app.
func (t *YouTubeTransport) Play(ctx context.Context, songID string) (model.VideoMediaState, error) {
	watchURL, err := WatchURLForQueueID(songID)
	if err != nil {
		return model.VideoMediaState{}, err
	}
	t.mu.Lock()
	loaded := t.loadedURL
	t.mu.Unlock()
	page := t.currentPage()
	if page == nil {
		// Like main, a missing native surface still reports playback instead of hard-failing.
		return resetMediaState(), nil
	}
	// The window layer may already have loaded this video — when recreating
	// the webview for audience ownership it carries the position in a t
	// parameter — so compare canonical forms rather than raw strings.
	pageLoaded := ""
	if normalized, err := NormalizeWatchURL(page.URL()); err == nil {
		pageLoaded = normalized
	}
	if loaded != watchURL && pageLoaded != watchURL {
		if t.navigate != nil {
			if err := t.navigate(watchURL); err != nil {
				return model.VideoMediaState{}, err
			}
		} else if err := page.LoadURL(watchURL); err != nil {
			return model.VideoMediaState{}, err
		}
		t.mu.Lock()
		t.loadedURL = watchURL
		t.mu.Unlock()
	}
	volume := func() float32 { t.mu.Lock(); defer t.mu.Unlock(); return t.volume }()
	state := resetMediaState()
	for attempt := 0; attempt < 20; attempt++ {
		if err := ctx.Err(); err != nil {
			return model.VideoMediaState{}, err
		}
		if _, err := t.evalState(ctx, youtubeWatchScript(watchActionVolume, "", 0, volume)); err == nil {
			// Re-apply the session volume once the page can answer; failures mean the page is still loading.
		}
		playState, err := t.evalState(ctx, youtubeWatchScript(watchActionPlay, "", 0, 0))
		if err == nil {
			state = playState
			if !state.Paused || state.DurationMS != nil || state.Ended {
				return state, nil
			}
		}
		select {
		case <-ctx.Done():
			return model.VideoMediaState{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return state, nil
}

func (t *YouTubeTransport) Resume(ctx context.Context) (model.VideoMediaState, error) {
	return t.evalState(ctx, youtubeWatchScript(watchActionPlay, "", 0, 0))
}

func (t *YouTubeTransport) Pause(ctx context.Context) (model.VideoMediaState, error) {
	return t.evalState(ctx, youtubeWatchScript(watchActionPause, "", 0, 0))
}

func (t *YouTubeTransport) Seek(ctx context.Context, positionMS uint64) (model.VideoMediaState, error) {
	return t.evalState(ctx, youtubeWatchScript(watchActionSeek, "", positionMS, 0))
}

func (t *YouTubeTransport) SetVolume(ctx context.Context, volume float32) (model.VideoMediaState, error) {
	t.mu.Lock()
	t.volume = max(0, min(1, volume))
	t.mu.Unlock()
	return t.evalState(ctx, youtubeWatchScript(watchActionVolume, "", 0, volume))
}

func (t *YouTubeTransport) Query(ctx context.Context) (model.VideoMediaState, error) {
	return t.evalState(ctx, youtubeWatchScript(watchActionQuery, "", 0, 0))
}

// Teardown unloads the watch page. The webview itself is window-owned and
// survives for the next video, so this navigates to a blank page, which stops
// the video and its audio.
func (t *YouTubeTransport) Teardown(ctx context.Context) error {
	t.mu.Lock()
	t.loadedURL = ""
	t.mu.Unlock()
	page := t.currentPage()
	if page == nil {
		return nil
	}
	return page.LoadURL("about:blank")
}

// NavigatedURL reports the watch URL the transport last loaded.
func (t *YouTubeTransport) NavigatedURL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.loadedURL
}
