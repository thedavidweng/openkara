package phone

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songsearch"
	"golang.org/x/net/websocket"
)

const (
	sessionCookie     = "openkara_phone"
	guestCookie       = "openkara_guest"
	guestPath         = "/guest/"
	maxJSONBytes      = 16 * 1024
	maxSearchRunes    = 200
	maxSongIDBytes    = 128
	maxSingerRunes    = 64
	sseInterval       = 500 * time.Millisecond
	helloTimeout      = 5 * time.Second
	micSilenceTimeout = 5 * time.Second
	controlHeader     = "X-OpenKara-Phone"
	controlHeaderIn   = "1"
)

// A pairing owns its own credential, browser sessions, and state streams.
// Both pairings share one HTTPS server, the same backend, and one SSE
// broadcaster.
type pairing struct {
	token    string
	sessions map[string]struct{}
	clients  map[*sseClient]struct{}

	// The guest pairing also has a code shown on the stage, and counts wrong
	// codes from every client to limit guessing.
	code        string
	wrongCodes  int
	firstWrong  time.Time
	lockedUntil time.Time

	// Guests asking for the microphone, and the host's answers by session.
	micRequests []micRequest
	micAnswers  map[string]bool
}

func (p *pairing) reset(token string) {
	for client := range p.clients {
		client.close()
	}
	*p = pairing{token: token, sessions: make(map[string]struct{}), clients: make(map[*sseClient]struct{})}
}

// A wrong code costs a guesser one of 10,000 equally likely codes. Five wrong
// codes within a minute lock code pairing for 30 seconds and draw a new code,
// so guessing as fast as allowed gets 10 tries a minute, each against a fresh
// code: about 10,000 tries, or 17 hours, to succeed on average. Staying under
// the limit allows 4 tries a minute against a fixed code: 5,000 tries, or 21
// hours, on average.
const (
	maxWrongCodes   = 5
	wrongCodeWindow = time.Minute
	codeLockout     = 30 * time.Second
)

type phoneServer struct {
	backend  Backend
	language func() string
	notify   func()

	mu              sync.Mutex
	trusted         pairing
	guest           pairing
	policy          guestPolicy
	micRevision     int
	broadcasterStop chan struct{}
	broadcasterWG   sync.WaitGroup
	refresh         chan struct{}
	micConns        []*websocket.Conn

	sseInterval time.Duration
	lyricsCache *derivedLyricsCache
	closed      chan struct{}
	closeOnce   sync.Once
	limiter     *rateLimiter

	requests *requestQueue
	sources  sourceLister
	catalog  onlineCatalog
	// youTube reports whether the host turned on YouTube links.
	youTube func() bool
}

func newPhoneServer(backend Backend, token string, language func() string, notify func()) *phoneServer {
	s := &phoneServer{
		backend: backend, language: language, notify: notify,
		refresh: make(chan struct{}, 1), sseInterval: sseInterval, lyricsCache: &derivedLyricsCache{},
		closed: make(chan struct{}), limiter: newRateLimiter(),
		// The service replaces this with the queue that outlives the server.
		requests: newRequestQueue(backend, nil, nil, func() bool { return false }),
		youTube:  func() bool { return false },
		policy:   guestPolicy{sources: []string{model.GuestSourceLibrary}, mic: model.GuestMicrophoneAsk},
	}
	s.trusted.reset(token)
	s.guest.reset("")
	return s
}

func (s *phoneServer) token(p *pairing) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return p.token
}

func (s *phoneServer) setToken(p *pairing, token string) {
	s.mu.Lock()
	p.reset(token)
	if p == &s.guest && token != "" {
		p.code = randomCode()
	}
	s.stopBroadcasterIfIdleLocked()
	revoked := s.revokedMicsLocked()
	s.mu.Unlock()
	for _, conn := range revoked {
		_ = conn.Close()
	}
}

func (s *phoneServer) guestCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guest.code
}

func (s *phoneServer) clientCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.trusted.clients)
}

func (s *phoneServer) micConnected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.micConns) > 0
}

func (s *phoneServer) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.mu.Lock()
		s.stopBroadcasterLocked()
		s.trusted.reset("")
		s.guest.reset("")
		conns := slices.Clone(s.micConns)
		s.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
		s.broadcasterWG.Wait()
	})
}

func (s *phoneServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !allowedPeer(r.RemoteAddr) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if r.TLS == nil && !isGuestRequest(r) {
		// Only guests may use plain HTTP; the trusted phone's microphone
		// needs a secure context.
		http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusPermanentRedirect)
		return
	}
	path := r.URL.Path
	if strings.HasPrefix(path, guestPath) {
		path = strings.TrimPrefix(path, "/guest")
	}
	if path == "/ws/mic" {
		s.handleMicSocket(w, r)
		return
	}
	setSecurityHeaders(w)
	switch {
	case r.Method == http.MethodGet && (path == "/" || path == "/index.html"):
		s.serveStatic(w, "web/index.html", "text/html; charset=utf-8")
	case r.Method == http.MethodGet && path == "/app.css":
		s.serveStatic(w, "web/app.css", "text/css; charset=utf-8")
	case r.Method == http.MethodGet && path == "/app.js":
		s.serveStatic(w, "web/app.js", "text/javascript; charset=utf-8")
	case r.Method == http.MethodGet && path == "/worklet.js":
		s.serveStatic(w, "web/worklet.js", "text/javascript; charset=utf-8")
	case r.Method == http.MethodGet && path == "/manifest.webmanifest":
		s.serveStatic(w, "web/manifest.webmanifest", "application/manifest+json")
	case r.Method == http.MethodGet && homeScreenIcons[path]:
		s.serveIcon(w, "web"+path)
	case r.Method == http.MethodGet && path == "/api/i18n":
		s.handleI18n(w, r)
	case r.Method == http.MethodPost && path == "/api/pair":
		s.handlePair(w, r)
	case r.Method == http.MethodGet && path == "/api/state":
		s.withAuth(w, r, false, s.handleState)
	case r.Method == http.MethodGet && path == "/api/events":
		s.withAuth(w, r, false, s.handleEvents)
	case r.Method == http.MethodGet && path == "/api/search":
		s.withAuth(w, r, false, s.handleSearch)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/art/"):
		s.withAuth(w, r, false, s.handleArt)
	case r.Method == http.MethodGet && path == "/api/sources":
		s.withAuth(w, r, false, s.handleSources)
	case r.Method == http.MethodGet && path == "/api/sources/playlists":
		s.withAuth(w, r, false, s.handleSourcePlaylists)
	case r.Method == http.MethodGet && path == "/api/sources/playlist":
		s.withAuth(w, r, false, s.handleSourcePlaylist)
	case r.Method == http.MethodGet && path == "/api/youtube":
		s.withAuth(w, r, false, s.handleYouTube)
	case r.Method == http.MethodGet && path == "/api/mic":
		s.withAuth(w, r, false, s.handleMicStatus)
	case r.Method == http.MethodPost && path == "/api/mic/request" && isGuestRequest(r):
		s.withAuth(w, r, true, s.handleMicRequest)
	case r.Method == http.MethodGet && path == "/api/sources/search":
		s.withAuth(w, r, false, s.handleSourceSearch)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/"+sourceArtPath):
		s.withAuth(w, r, false, s.handleSourceArt)
	case r.Method == http.MethodPost && path == "/api/requests":
		s.withAuth(w, r, true, s.handleRequests)
	case r.Method == http.MethodPost && path == "/api/request":
		s.withAuth(w, r, true, s.handleRequest)
	case r.Method == http.MethodPost && path == "/api/queue":
		s.withAuth(w, r, true, s.handleQueue)
	case r.Method == http.MethodPost && path == "/api/player":
		s.withAuth(w, r, true, s.handlePlayer)
	case r.Method == http.MethodPost && path == "/api/lyrics/offset":
		s.withAuth(w, r, true, s.handleLyricsOffset)
	case r.Method == http.MethodPost && path == "/api/mic/control":
		s.withAuth(w, r, true, s.handleMicControl)
	default:
		http.NotFound(w, r)
	}
}

func setSecurityHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; connect-src 'self' wss:; media-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
}

func (s *phoneServer) serveStatic(w http.ResponseWriter, name, contentType string) {
	data, err := webFiles.ReadFile(name)
	if err != nil {
		http.NotFound(w, nil)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// homeScreenIcons are the page's favicon and home-screen icons.
var homeScreenIcons = map[string]bool{
	"/favicon-32.png": true, "/apple-touch-icon.png": true, "/icon-192.png": true, "/icon-512.png": true,
}

func (s *phoneServer) serveIcon(w http.ResponseWriter, name string) {
	data, err := webFiles.ReadFile(name)
	if err != nil {
		http.NotFound(w, nil)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=604800")
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code string, err error) {
	response := map[string]string{"error": code}
	if err != nil {
		message := err.Error()
		if len(message) > 300 {
			message = message[:300]
		}
		response["message"] = message
	}
	writeJSON(w, status, response)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must be one JSON object")
	}
	return nil
}

func (s *phoneServer) withAuth(w http.ResponseWriter, r *http.Request, mutation bool, handler func(http.ResponseWriter, *http.Request)) {
	if !s.limiter.allow("api:"+remoteIP(r.RemoteAddr), 30, 60) {
		writeError(w, http.StatusTooManyRequests, "rate", nil)
		return
	}
	if !s.sessionValid(r) || (mutation && r.Header.Get(controlHeader) != controlHeaderIn) {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	if mutation && isGuestRequest(r) {
		switch r.URL.Path {
		case guestPath + "api/request", guestPath + "api/requests", guestPath + "api/player", guestPath + "api/queue", guestPath + "api/mic/request":
			// These endpoints also check the decoded action against live policy.
		default:
			writeError(w, http.StatusForbidden, "forbidden", nil)
			return
		}
	}
	handler(w, r)
}

// Recheck the session and permission at the point of use. The host can
// change either while this phone is still uploading its request body.
func (s *phoneServer) authorizeAction(w http.ResponseWriter, r *http.Request, needsControl bool) bool {
	return s.authorize(w, r, "", needsControl)
}

// authorize also checks that the host opened source to guests, unless source
// is empty.
func (s *phoneServer) authorize(w http.ResponseWriter, r *http.Request, source string, needsControl bool) bool {
	s.mu.Lock()
	valid := s.sessionValidLocked(r)
	allowed := !isGuestRequest(r) || (!needsControl || s.policy.full) && (source == "" || slices.Contains(s.policy.sources, source))
	s.mu.Unlock()
	if !valid {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return false
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return false
	}
	return true
}

func isGuestRequest(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, guestPath)
}

func (s *phoneServer) pairingFor(r *http.Request) (*pairing, string, string) {
	if isGuestRequest(r) {
		return &s.guest, guestCookie, guestPath
	}
	return &s.trusted, sessionCookie, "/"
}

// sessionFor returns the request's pairing and its session cookie value.
func (s *phoneServer) sessionFor(r *http.Request) (*pairing, string) {
	p, name, _ := s.pairingFor(r)
	cookie, err := r.Cookie(name)
	if err != nil {
		return p, ""
	}
	return p, cookie.Value
}

func (s *phoneServer) sessionValid(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionValidLocked(r)
}

func (s *phoneServer) sessionValidLocked(r *http.Request) bool {
	p, session := s.sessionFor(r)
	return p.hasSession(session)
}

func (p *pairing) hasSession(session string) bool {
	_, ok := p.sessions[session]
	return session != "" && ok
}

func (s *phoneServer) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(controlHeader) != controlHeaderIn {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return
	}
	var payload struct {
		Token string `json:"token"`
		Code  string `json:"code"`
	}
	if err := decodeJSON(w, r, &payload); err != nil || len(payload.Token) > 128 {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	byCode := payload.Code != ""
	if byCode && (payload.Token != "" || !isGuestRequest(r) || !validCode(payload.Code)) {
		writeError(w, http.StatusBadRequest, "format", nil)
		return
	}
	// Code pairing has its own limit across all clients.
	if !byCode && !s.limiter.allow("pair:"+remoteIP(r.RemoteAddr), 0.2, 5) {
		writeError(w, http.StatusTooManyRequests, "rate", nil)
		return
	}
	session, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "action", err)
		return
	}
	p, name, path := s.pairingFor(r)
	s.mu.Lock()
	if byCode {
		shown := p.code
		status, code, wait := s.checkCodeLocked(p, payload.Code)
		rotated := p.code != shown
		if status != http.StatusOK {
			s.mu.Unlock()
			if rotated && s.notify != nil {
				// Put the new code on the stage.
				s.notify()
			}
			if wait > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			}
			writeError(w, status, code, nil)
			return
		}
	} else if p.token == "" || subtle.ConstantTimeCompare([]byte(payload.Token), []byte(p.token)) != 1 {
		s.mu.Unlock()
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	p.sessions[session] = struct{}{}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: name, Value: session, Path: path, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// checkCodeLocked compares a guest code and applies the wrong-code limit. On
// failure it returns the HTTP status, the error code, and how long to wait.
func (s *phoneServer) checkCodeLocked(p *pairing, code string) (int, string, time.Duration) {
	now := time.Now()
	if wait := p.lockedUntil.Sub(now); wait > 0 {
		return http.StatusTooManyRequests, "tooManyTries", wait
	}
	if p.code == "" {
		return http.StatusForbidden, "wrongCode", 0
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) == 1 {
		p.wrongCodes = 0
		return http.StatusOK, "", 0
	}
	if p.wrongCodes == 0 || now.Sub(p.firstWrong) > wrongCodeWindow {
		p.wrongCodes, p.firstWrong = 0, now
	}
	p.wrongCodes++
	if p.wrongCodes < maxWrongCodes {
		return http.StatusForbidden, "wrongCode", 0
	}
	p.wrongCodes = 0
	p.lockedUntil = now.Add(codeLockout)
	for guessed := p.code; p.code == guessed; {
		p.code = randomCode()
	}
	return http.StatusTooManyRequests, "tooManyTries", codeLockout
}

func validCode(code string) bool {
	if len(code) != 4 {
		return false
	}
	for _, c := range []byte(code) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (s *phoneServer) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.snapshot(r))
}

func (s *phoneServer) snapshot(r *http.Request) stateSnapshot {
	state := s.buildSnapshot(r.Context())
	if isGuestRequest(r) {
		state = s.guestView(state)
	}
	return state
}

func (s *phoneServer) buildSnapshot(ctx context.Context) stateSnapshot {
	language := "en"
	if s.language != nil {
		language = s.language()
	}
	state := buildStateWithCache(ctx, s.backend, language, s.micConnected(), s.lyricsCache)
	state.Requests = s.requests.list()
	return state
}

func (s *phoneServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "action", errors.New("streaming is unavailable"))
		return
	}

	initial := s.snapshot(r)
	initialFrame, err := formatStateFrame(initial)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "action", err)
		return
	}
	p, session := s.sessionFor(r)
	client, ok := s.registerSSEClient(p, initial, session)
	if !ok {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	defer s.unregisterSSEClient(p, client)

	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Connection", "keep-alive")
	if _, err := fmt.Fprint(w, "retry: 1500\n\n"); err != nil {
		return
	}
	if _, err := w.Write(initialFrame); err != nil {
		return
	}
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-client.closeCh:
			return
		case <-s.closed:
			return
		case <-client.notify:
			stateFrame, tickFrame := client.takePending()
			if stateFrame != nil {
				if _, err := w.Write(stateFrame); err != nil {
					return
				}
				flusher.Flush()
			}
			if tickFrame != nil {
				if _, err := w.Write(tickFrame); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}

func (s *phoneServer) handleSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if len([]rune(query)) > maxSearchRunes {
		writeError(w, http.StatusBadRequest, "format", errors.New("search is too long"))
		return
	}
	if !s.authorize(w, r, model.GuestSourceLibrary, false) {
		return
	}
	songs, err := s.backend.SearchLibrary(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	if len(songs) > 100 {
		songs = songs[:100]
	}
	type result struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Artist     string `json:"artist"`
		Album      string `json:"album"`
		DurationMS int64  `json:"durationMs"`
		Cover      string `json:"cover,omitempty"`
	}
	results := make([]result, 0, len(songs))
	for _, song := range songs {
		item := result{ID: song.Hash, Title: songsearch.DisplayTitle(song), Artist: songsearch.DisplayArtist(song), Album: optionalString(song.Album), DurationMS: song.DurationMS}
		if song.HasCoverArt {
			_, _, path := s.pairingFor(r)
			item.Cover = path + "api/art/" + song.Hash
		}
		results = append(results, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *phoneServer) handleArt(w http.ResponseWriter, r *http.Request) {
	_, _, path := s.pairingFor(r)
	id := strings.TrimPrefix(r.URL.Path, path+"api/art/")
	if !validID(id, maxSongIDBytes) {
		http.NotFound(w, r)
		return
	}
	data, err := s.backend.CoverArt(r.Context(), id)
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(data)
}

func (s *phoneServer) handleRequest(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		SongID   string `json:"songId"`
		SourceID string `json:"sourceId"`
		TrackID  string `json:"trackId"`
		Singer   string `json:"singer"`
		PlayNext bool   `json:"playNext"`
	}
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	source := model.GuestSourceLibrary
	if payload.SourceID != "" || payload.TrackID != "" {
		source = payload.SourceID
		if payload.SongID != "" || !validID(payload.SourceID, maxSongIDBytes) || !validRemoteID(payload.TrackID, maxTrackIDBytes) {
			writeError(w, http.StatusBadRequest, "format", errors.New("sourceId and trackId are invalid"))
			return
		}
	} else if !validID(payload.SongID, maxSongIDBytes) {
		writeError(w, http.StatusBadRequest, "format", errMissing("songId"))
		return
	}
	if len([]rune(payload.Singer)) > maxSingerRunes {
		writeError(w, http.StatusBadRequest, "format", errors.New("singer is too long"))
		return
	}
	if !s.authorize(w, r, source, payload.PlayNext) {
		return
	}
	switch {
	case payload.SongID != "":
		s.requestLibrarySong(w, r, payload.SongID, payload.Singer, payload.PlayNext)
	case source == model.GuestSourceYouTube:
		s.requestYouTube(w, r, payload.TrackID, payload.Singer, payload.PlayNext)
	default:
		s.requestOnlineTrack(w, r, source, payload.TrackID, payload.Singer, payload.PlayNext)
	}
}

func (s *phoneServer) requestLibrarySong(w http.ResponseWriter, r *http.Request, songID, singer string, playNext bool) {
	song, err := s.backend.Song(r.Context(), songID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	if song == nil {
		writeError(w, http.StatusNotFound, "song", nil)
		return
	}
	cover := ""
	if song.HasCoverArt {
		cover = "/api/art/" + song.Hash
	}
	preparing, err := s.requests.addLibrary(r.Context(), *song, singer, cover, playNext)
	writeRequestResult(w, preparing, err)
}

func (s *phoneServer) handleRequests(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Action string `json:"action"`
		ID     string `json:"id"`
	}
	if err := decodeJSON(w, r, &payload); err != nil || payload.Action != "dismiss" || !validID(payload.ID, maxSongIDBytes) {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	if !s.authorizeAction(w, r, true) {
		return
	}
	s.requests.dismiss(payload.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *phoneServer) handleQueue(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Action string `json:"action"`
		ID     string `json:"id"`
		Delta  int    `json:"delta"`
	}
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	if !validID(payload.ID, maxSongIDBytes) {
		writeError(w, http.StatusBadRequest, "format", errMissing("id"))
		return
	}
	if payload.Delta < -1000 || payload.Delta > 1000 {
		writeError(w, http.StatusBadRequest, "format", errors.New("delta is out of range"))
		return
	}
	if isGuestRequest(r) && payload.Action != "play" && payload.Action != "remove" && payload.Action != "move" {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return
	}
	if !s.authorizeAction(w, r, true) {
		return
	}
	var err error
	switch payload.Action {
	case "play":
		err = s.backend.PlayQueueEntry(r.Context(), payload.ID)
	case "remove":
		err = s.backend.RemoveQueueEntry(r.Context(), payload.ID)
	case "move":
		err = s.backend.MoveQueueEntry(r.Context(), payload.ID, payload.Delta)
	default:
		writeError(w, http.StatusBadRequest, "format", errors.New("unknown queue action"))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func clampUnit(value float32) float32 { return min(1, max(0, value)) }

func (s *phoneServer) handlePlayer(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Action        string   `json:"action"`
		MS            *uint64  `json:"ms"`
		Level         *float32 `json:"level"`
		Semitones     *int8    `json:"semitones"`
		Rate          *float32 `json:"rate"`
		Vocals        *float32 `json:"vocals"`
		Accompaniment *float32 `json:"accompaniment"`
	}
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	if isGuestRequest(r) && payload.Action != "toggle" && payload.Action != "next" && payload.Action != "seek" {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return
	}
	if !s.authorizeAction(w, r, true) {
		return
	}
	var err error
	var validationErr error
	switch payload.Action {
	case "toggle":
		err = s.backend.TogglePlayback(r.Context())
	case "next":
		err = s.backend.Next(r.Context())
	case "seek":
		if payload.MS == nil || *payload.MS > 24*3600_000 {
			validationErr = errors.New("ms is out of range")
		} else {
			err = s.backend.Seek(r.Context(), *payload.MS)
		}
	case "volume":
		if payload.Level == nil || *payload.Level < 0 || *payload.Level > 1 {
			validationErr = errors.New("level is out of range")
		} else {
			err = s.backend.SetVolume(r.Context(), *payload.Level)
		}
	case "pitch":
		if payload.Semitones == nil || *payload.Semitones < audio.MinPitchSemitones || *payload.Semitones > audio.MaxPitchSemitones {
			validationErr = errors.New("semitones is out of range")
		} else {
			err = s.backend.SetPitch(r.Context(), *payload.Semitones)
		}
	case "tempo":
		if payload.Rate == nil || *payload.Rate < audio.MinTempoRate || *payload.Rate > audio.MaxTempoRate {
			validationErr = errors.New("rate is out of range")
		} else {
			err = s.backend.SetTempo(r.Context(), *payload.Rate)
		}
	case "stems":
		if payload.Vocals == nil || payload.Accompaniment == nil || *payload.Vocals < 0 || *payload.Vocals > 1 || *payload.Accompaniment < 0 || *payload.Accompaniment > 1 {
			validationErr = errors.New("stem levels are out of range")
			break
		}
		snapshot, snapshotErr := s.backend.PlayerSnapshot(r.Context())
		if snapshotErr != nil {
			err = snapshotErr
			break
		}
		if stems := snapshot.PreviewStems; len(stems) > 0 {
			for i, level := range previewStemTargets(stems, *payload.Vocals, *payload.Accompaniment) {
				if err = s.backend.SetPreviewStemLevel(r.Context(), stems[i].ID, level); err != nil {
					break
				}
			}
			break
		}
		levels := snapshot.StemVolumes
		levels.Vocals = clampUnit(*payload.Vocals)
		setAccompanimentValue(&levels, playbackStemMode(snapshot), clampUnit(*payload.Accompaniment))
		err = s.backend.SetStemLevels(r.Context(), levels)
	default:
		writeError(w, http.StatusBadRequest, "format", errors.New("unknown player action"))
		return
	}
	if validationErr != nil {
		writeError(w, http.StatusBadRequest, "format", validationErr)
		return
	}
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// writeActionError gives the phone a code it can show in its own words for
// player states a host reaches in normal use.
func writeActionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, audio.ErrQueueEmpty):
		writeError(w, http.StatusConflict, "queueEmpty", nil)
	case errors.Is(err, audio.ErrNoTrack):
		writeError(w, http.StatusConflict, "noTrack", nil)
	default:
		writeError(w, http.StatusBadGateway, "action", err)
	}
}

func (s *phoneServer) handleLyricsOffset(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		SongID  string `json:"songId"`
		DeltaMS int64  `json:"deltaMs"`
		Reset   bool   `json:"reset"`
	}
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	if payload.DeltaMS < -10_000 || payload.DeltaMS > 10_000 {
		writeError(w, http.StatusBadRequest, "format", errors.New("deltaMs is out of range"))
		return
	}
	if !s.authorizeAction(w, r, true) {
		return
	}
	songID := payload.SongID
	if songID == "" {
		if snapshot, err := s.backend.PlayerSnapshot(r.Context()); err == nil && snapshot.SongID != nil {
			songID = *snapshot.SongID
		}
	}
	if !validID(songID, maxSongIDBytes) {
		writeError(w, http.StatusBadRequest, "format", errMissing("songId"))
		return
	}
	if err := s.backend.AdjustLyricsOffset(r.Context(), songID, payload.DeltaMS, payload.Reset); err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *phoneServer) handleMicControl(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Gain      *float32 `json:"gain"`
		Reverb    *float32 `json:"reverb"`
		PopFilter *bool    `json:"popFilter"`
	}
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	if payload.Gain != nil && (*payload.Gain < 0 || *payload.Gain > audio.MaxMicGain) || payload.Reverb != nil && (*payload.Reverb < 0 || *payload.Reverb > 1) {
		writeError(w, http.StatusBadRequest, "format", errors.New("microphone levels are out of range"))
		return
	}
	if !s.authorizeAction(w, r, true) {
		return
	}
	if payload.Gain != nil || payload.Reverb != nil {
		state := s.backend.MicrophoneState(r.Context())
		gain, reverb := state.Gain, state.Reverb
		if payload.Gain != nil {
			gain = *payload.Gain
		}
		if payload.Reverb != nil {
			reverb = *payload.Reverb
		}
		if err := s.backend.SetMicrophoneLevels(r.Context(), gain, reverb); err != nil {
			writeError(w, http.StatusBadGateway, "action", err)
			return
		}
	}
	if payload.PopFilter != nil {
		if err := s.backend.SetMicrophonePopFilter(r.Context(), *payload.PopFilter); err != nil {
			writeError(w, http.StatusBadGateway, "action", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type socketFrame struct {
	data        []byte
	payloadType byte
}

var frameCodec = websocket.Codec{
	Marshal: func(v interface{}) ([]byte, byte, error) {
		return nil, websocket.UnknownFrame, errors.New("send unsupported")
	},
	Unmarshal: func(data []byte, payloadType byte, v interface{}) error {
		frame, ok := v.(*socketFrame)
		if !ok {
			return errors.New("bad frame target")
		}
		frame.data, frame.payloadType = data, payloadType
		return nil
	},
}

func sendSocketError(conn *websocket.Conn, reason string) {
	_ = websocket.Message.Send(conn, fmt.Sprintf(`{"type":"error","reason":%q}`, reason))
}

func (s *phoneServer) handleMicSocket(w http.ResponseWriter, r *http.Request) {
	if !s.sessionValid(r) {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	s.mu.Lock()
	allowed := s.micAllowedLocked(r)
	s.mu.Unlock()
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return
	}
	server := websocket.Server{
		Handler: websocket.Handler(func(conn *websocket.Conn) { s.runMicSocket(conn) }),
		Handshake: func(config *websocket.Config, req *http.Request) error {
			origin, err := websocket.Origin(config, req)
			if err != nil {
				return err
			}
			if origin != nil && !strings.EqualFold(origin.Host, req.Host) {
				return errors.New("bad websocket origin")
			}
			return nil
		},
	}
	server.ServeHTTP(w, r)
}

// claimMic makes conn one of the microphones, or returns why it cannot. The session is
// checked again under the lock that setToken holds, so a phone revoked while
// still saying hello cannot take the microphone.
func (s *phoneServer) claimMic(conn *websocket.Conn) string {
	s.mu.Lock()
	if !s.sessionValidLocked(conn.Request()) {
		s.mu.Unlock()
		return "token"
	}
	if !s.micAllowedLocked(conn.Request()) {
		s.mu.Unlock()
		return "forbidden"
	}
	if len(s.micConns) >= audio.MaxPhoneVoices {
		s.mu.Unlock()
		return "busy"
	}
	s.micConns = append(s.micConns, conn)
	s.mu.Unlock()
	if s.notify != nil {
		s.notify()
	}
	return ""
}

func (s *phoneServer) releaseMic(conn *websocket.Conn) {
	s.mu.Lock()
	s.micConns = slices.DeleteFunc(s.micConns, func(c *websocket.Conn) bool { return c == conn })
	s.mu.Unlock()
	if s.notify != nil {
		s.notify()
	}
}

func (s *phoneServer) runMicSocket(conn *websocket.Conn) {
	conn.MaxPayloadBytes = maxPCMFrameBytes
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	var first socketFrame
	if err := frameCodec.Receive(conn, &first); err != nil || first.payloadType != websocket.TextFrame {
		sendSocketError(conn, "format")
		return
	}
	var hello struct {
		Type       string `json:"type"`
		Version    uint32 `json:"version"`
		SampleRate uint32 `json:"sampleRate"`
		Name       string `json:"name"`
	}
	if err := json.Unmarshal(first.data, &hello); err != nil || hello.Type != "hello" {
		sendSocketError(conn, "format")
		return
	}
	if hello.Version != micProtocolVersion {
		sendSocketError(conn, "version")
		return
	}
	if hello.SampleRate < minSampleRate || hello.SampleRate > maxSampleRate || len([]rune(hello.Name)) > maxSingerRunes {
		sendSocketError(conn, "format")
		return
	}
	if reason := s.claimMic(conn); reason != "" {
		sendSocketError(conn, reason)
		return
	}
	defer s.releaseMic(conn)
	_, session := s.sessionFor(conn.Request())
	voice, err := s.backend.OpenMicrophone(session, strings.TrimSpace(hello.Name), hello.SampleRate)
	if err != nil {
		sendSocketError(conn, "off")
		return
	}
	defer voice.Close()
	if err := websocket.Message.Send(conn, `{"type":"ready"}`); err != nil {
		return
	}
	for {
		// A singing phone never pauses. One that left the network must not keep
		// a microphone.
		_ = conn.SetReadDeadline(time.Now().Add(micSilenceTimeout))
		var frame socketFrame
		if err := frameCodec.Receive(conn, &frame); err != nil {
			return
		}
		select {
		case <-s.closed:
			return
		default:
		}
		if frame.payloadType != websocket.BinaryFrame || len(frame.data) == 0 || len(frame.data) > maxPCMFrameBytes {
			continue
		}
		if !voice.Feed(decodePCM16LE(frame.data)) {
			sendSocketError(conn, "off")
			return
		}
	}
}

type rateBucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: map[string]*rateBucket{}}
}

func (l *rateLimiter) allow(key string, perSecond float64, burst float64) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	bucket := l.buckets[key]
	if bucket == nil {
		bucket = &rateBucket{tokens: burst, last: now}
		l.buckets[key] = bucket
	}
	bucket.tokens += now.Sub(bucket.last).Seconds() * perSecond
	if bucket.tokens > burst {
		bucket.tokens = burst
	}
	bucket.last = now
	if bucket.tokens < 1 {
		return false
	}
	bucket.tokens--
	return true
}

func remoteIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

func allowedPeer(remoteAddr string) bool {
	ip := net.ParseIP(remoteIP(remoteAddr))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	return false
}

var phoneI18nKeys = []string{
	"phone.tabs", "phone.tab.browse", "phone.tab.queue", "phone.tab.mic",
	"phone.noToken", "phone.lost", "phone.failed", "phone.nothingPlaying", "phone.lastSong", "phone.lyrics", "phone.sound", "phone.libraryEmpty",
	"phone.requested", "phone.playNext", "phone.lyricsOffset", "phone.focus", "phone.exitFocus", "phone.requestSong", "phone.requestNamed",
	"phone.upNextIn", "phone.yourName", "phone.nameHint", "phone.yourTurn", "phone.position", "phone.wait", "phone.queued", "phone.nowPlaying", "phone.done",
	"phone.mic.sing", "phone.mic.stop", "phone.mic.ready", "phone.mic.start", "phone.mic.singing", "phone.mic.tapStop", "phone.mic.keepOpen",
	"phone.mic.message.connecting", "phone.mic.message.live", "phone.mic.message.stopped", "phone.mic.message.noToken", "phone.mic.message.noMic", "phone.mic.message.denied",
	"phone.mic.message.token", "phone.mic.message.busy", "phone.mic.message.version", "phone.mic.message.format", "phone.mic.message.off", "phone.mic.message.lost",
	"common.loading", "common.unknownArtist", "common.search", "common.cancel", "library.addToQueue", "library.playNow",
	"queue.upNext", "queue.empty", "queue.moveUp", "queue.moveDown", "queue.remove", "settings.library.moreActions",
	"player.play", "player.pause", "player.next", "player.seek", "player.volume", "player.key", "player.tempo",
	"player.lowerKey", "player.raiseKey", "player.resetKey", "player.decreaseTempo", "player.increaseTempo", "player.resetTempo",
	"lyrics.noLyrics", "lyrics.romanizeTooltip", "lyrics.instrumentalBreak", "lyrics.offsetDecrease", "lyrics.offsetIncrease", "lyrics.offsetReset",
	"settings.microphone.volume", "settings.microphone.reverb", "settings.microphone.popFilter", "settings.microphone.popFilterHint",
	"stems.vocals", "stems.accompaniment",
	"phone.connect.title", "phone.connect.body", "phone.connect.endedTitle", "phone.connect.endedBody", "phone.connect.code",
	"phone.connect.wrongCode", "phone.connect.scanHint", "phone.connect.submit", "phone.connect.incomplete", "phone.connect.connected",
	"phone.preparing", "phone.preparingNamed", "phone.request.waiting", "phone.request.waitingSeparation", "phone.request.separating",
	"phone.searchIn", "phone.loadMore", "phone.sourceUnavailable", "phone.requestsFull",
	"phone.linkHint", "phone.linkVideo", "phone.noSources", "phone.browseEmpty", "phone.mic.ask", "phone.mic.askHint", "phone.mic.waiting", "phone.mic.waitingHint",
	"phone.mic.deniedTitle", "phone.mic.secure", "phone.mic.secureHint", "phone.mic.message.forbidden",
	"catalog.streaming.back", "catalog.streaming.sections.personal", "catalog.streaming.sections.charts", "catalog.streaming.sections.featured",
	"catalog.streaming.sections.genres", "catalog.streaming.sections.other", "catalog.streaming.playlists", "catalog.streaming.playlistTracksEmpty",
	"a11y.dismiss", "globalSearch.library",
	"catalog.streaming.searchSource", "catalog.streaming.resultsEmpty", "catalog.streaming.loadFailed",
	"catalog.streaming.statusDownloading", "catalog.streaming.statusDownloadingUnknown", "catalog.streaming.statusFailed",
	"catalog.streaming.statusImported", "catalog.streaming.refusalReason.unavailable",
}

// phonePluralKeys are sent with every plural suffix the catalog has. The page
// picks one with Intl.PluralRules.
var phonePluralKeys = []string{"phone.connect.tooManyTries"}

func (s *phoneServer) handleI18n(w http.ResponseWriter, r *http.Request) {
	language := r.URL.Query().Get("lang")
	if language == "" {
		language = "en"
		if s.language != nil {
			language = s.language()
		}
	}
	translator, err := i18n.New(language)
	if err != nil {
		translator = i18n.Must("en")
		language = "en"
	}
	strings := map[string]string{}
	for _, key := range phoneI18nKeys {
		strings[key] = translator.T(key)
	}
	for _, key := range phonePluralKeys {
		for _, category := range []string{"zero", "one", "two", "few", "many", "other"} {
			if value := translator.T(key + "_" + category); value != key+"_"+category {
				strings[key+"_"+category] = value
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"language":  language,
		"languages": translator.SupportedLocales(),
		"strings":   strings,
	})
}
