package phone

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/songsearch"
	"golang.org/x/net/websocket"
)

const (
	sessionCookie   = "openkara_phone"
	maxJSONBytes    = 16 * 1024
	maxSearchRunes  = 200
	maxSongIDBytes  = 128
	maxSingerRunes  = 64
	sseInterval     = 500 * time.Millisecond
	helloTimeout    = 5 * time.Second
	controlHeader   = "X-OpenKara-Phone"
	controlHeaderIn = "1"
)

type phoneServer struct {
	backend  Backend
	language func() string
	notify   func()

	mu              sync.Mutex
	tokenValue      string
	generation      uint64
	sessions        map[string]uint64
	sseClients      map[*sseClient]struct{}
	broadcasterStop chan struct{}
	broadcasterWG   sync.WaitGroup
	micConn         *websocket.Conn

	sseInterval time.Duration
	lyricsCache *derivedLyricsCache
	clients     atomic.Int32
	micActive   atomic.Bool
	closed      chan struct{}
	closeOnce   sync.Once
	limiter     *rateLimiter
}

func newPhoneServer(backend Backend, token string, language func() string, notify func()) *phoneServer {
	return &phoneServer{
		backend: backend, tokenValue: token, language: language, notify: notify,
		sessions: map[string]uint64{}, sseClients: map[*sseClient]struct{}{}, generation: 1,
		sseInterval: sseInterval, lyricsCache: &derivedLyricsCache{},
		closed: make(chan struct{}), limiter: newRateLimiter(),
	}
}

func (s *phoneServer) token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenValue
}

func (s *phoneServer) clientCount() int { return int(s.clients.Load()) }
func (s *phoneServer) micConnected() bool {
	return s.micActive.Load()
}

func (s *phoneServer) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.mu.Lock()
		s.stopBroadcasterLocked()
		for client := range s.sseClients {
			client.close()
		}
		s.sseClients = map[*sseClient]struct{}{}
		conn := s.micConn
		s.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
		s.broadcasterWG.Wait()
	})
}

func (s *phoneServer) renewToken() (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.tokenValue = token
	s.generation++
	s.sessions = map[string]uint64{}
	s.stopBroadcasterLocked()
	for client := range s.sseClients {
		client.close()
	}
	s.sseClients = map[*sseClient]struct{}{}
	conn := s.micConn
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	if s.notify != nil {
		s.notify()
	}
	return token, nil
}

func (s *phoneServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !allowedPeer(r.RemoteAddr) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if r.URL.Path == "/ws/mic" {
		s.handleMicSocket(w, r)
		return
	}
	setSecurityHeaders(w)
	switch {
	case r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html"):
		s.serveStatic(w, "web/index.html", "text/html; charset=utf-8")
	case r.Method == http.MethodGet && r.URL.Path == "/app.css":
		s.serveStatic(w, "web/app.css", "text/css; charset=utf-8")
	case r.Method == http.MethodGet && r.URL.Path == "/app.js":
		s.serveStatic(w, "web/app.js", "text/javascript; charset=utf-8")
	case r.Method == http.MethodGet && r.URL.Path == "/worklet.js":
		s.serveStatic(w, "web/worklet.js", "text/javascript; charset=utf-8")
	case r.Method == http.MethodGet && r.URL.Path == "/api/i18n":
		s.handleI18n(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/pair":
		s.handlePair(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/state":
		s.withAuth(w, r, false, s.handleState)
	case r.Method == http.MethodGet && r.URL.Path == "/api/events":
		s.withAuth(w, r, false, s.handleEvents)
	case r.Method == http.MethodGet && r.URL.Path == "/api/search":
		s.withAuth(w, r, false, s.handleSearch)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/art/"):
		s.withAuth(w, r, false, s.handleArt)
	case r.Method == http.MethodPost && r.URL.Path == "/api/request":
		s.withAuth(w, r, true, s.handleRequest)
	case r.Method == http.MethodPost && r.URL.Path == "/api/queue":
		s.withAuth(w, r, true, s.handleQueue)
	case r.Method == http.MethodPost && r.URL.Path == "/api/player":
		s.withAuth(w, r, true, s.handlePlayer)
	case r.Method == http.MethodPost && r.URL.Path == "/api/lyrics/offset":
		s.withAuth(w, r, true, s.handleLyricsOffset)
	case r.Method == http.MethodPost && r.URL.Path == "/api/mic/control":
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
	handler(w, r)
}

func (s *phoneServer) sessionValid(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionValidLocked(cookie.Value)
}

func (s *phoneServer) sessionValidLocked(sessionToken string) bool {
	generation, ok := s.sessions[sessionToken]
	return sessionToken != "" && ok && generation == s.generation
}

func (s *phoneServer) handlePair(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow("pair:"+remoteIP(r.RemoteAddr), 0.2, 5) {
		writeError(w, http.StatusTooManyRequests, "rate", nil)
		return
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &payload); err != nil || len(payload.Token) > 128 {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	s.mu.Lock()
	token := s.tokenValue
	generation := s.generation
	s.mu.Unlock()
	if len(payload.Token) != len(token) || subtle.ConstantTimeCompare([]byte(payload.Token), []byte(token)) != 1 {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	session, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "action", err)
		return
	}
	s.mu.Lock()
	s.sessions[session] = generation
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: session, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *phoneServer) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.snapshot(r))
}

func (s *phoneServer) snapshot(r *http.Request) stateSnapshot {
	return s.buildSnapshot(r.Context())
}

func (s *phoneServer) buildSnapshot(ctx context.Context) stateSnapshot {
	language := "en"
	if s.language != nil {
		language = s.language()
	}
	return buildStateWithCache(ctx, s.backend, language, s.micConnected(), s.lyricsCache)
}

func (s *phoneServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "action", errors.New("streaming is unavailable"))
		return
	}

	initial := s.buildSnapshot(r.Context())
	initialFrame, err := formatStateFrame(initial)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "action", err)
		return
	}
	sessionToken := ""
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		sessionToken = cookie.Value
	}
	client, ok := s.registerSSEClient(initial, sessionToken)
	if !ok {
		writeError(w, http.StatusUnauthorized, "token", nil)
		return
	}
	defer s.unregisterSSEClient(client)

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
			item.Cover = "/api/art/" + song.Hash
		}
		results = append(results, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *phoneServer) handleArt(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/art/")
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
		Singer   string `json:"singer"`
		PlayNext bool   `json:"playNext"`
	}
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	if !validID(payload.SongID, maxSongIDBytes) {
		writeError(w, http.StatusBadRequest, "format", errMissing("songId"))
		return
	}
	if len([]rune(payload.Singer)) > maxSingerRunes {
		writeError(w, http.StatusBadRequest, "format", errors.New("singer is too long"))
		return
	}
	if err := s.backend.RequestSong(r.Context(), payload.SongID, payload.Singer, payload.PlayNext); err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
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
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
	s.lyricsCache.invalidate()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *phoneServer) handleMicControl(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Enabled   *bool    `json:"enabled"`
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
	if payload.Enabled != nil {
		if err := s.backend.SetMicrophoneEnabled(r.Context(), *payload.Enabled); err != nil {
			writeError(w, http.StatusBadGateway, "action", err)
			return
		}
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

func (s *phoneServer) claimMic(conn *websocket.Conn) bool {
	if !s.micActive.CompareAndSwap(false, true) {
		return false
	}
	s.mu.Lock()
	s.micConn = conn
	s.mu.Unlock()
	if s.notify != nil {
		s.notify()
	}
	return true
}

func (s *phoneServer) releaseMic(conn *websocket.Conn) {
	s.mu.Lock()
	if s.micConn == conn {
		s.micConn = nil
	}
	s.mu.Unlock()
	s.micActive.Store(false)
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
	}
	if err := json.Unmarshal(first.data, &hello); err != nil || hello.Type != "hello" {
		sendSocketError(conn, "format")
		return
	}
	if hello.Version != micProtocolVersion {
		sendSocketError(conn, "version")
		return
	}
	if hello.SampleRate < minSampleRate || hello.SampleRate > maxSampleRate {
		sendSocketError(conn, "format")
		return
	}
	if !s.claimMic(conn) {
		sendSocketError(conn, "busy")
		return
	}
	defer s.releaseMic(conn)
	_ = conn.SetReadDeadline(time.Time{})
	if err := websocket.Message.Send(conn, `{"type":"ready"}`); err != nil {
		return
	}
	for {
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
		s.backend.FeedMicrophonePCM(hello.SampleRate, decodePCM16LE(frame.data))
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
	"phone.language", "phone.followComputer", "phone.tabs", "phone.tab.now", "phone.tab.browse", "phone.tab.queue", "phone.tab.mic",
	"phone.noToken", "phone.lost", "phone.failed", "phone.nothingPlaying", "phone.lyrics", "phone.sound", "phone.searchLibrary", "phone.libraryEmpty",
	"phone.requested", "phone.playNext", "phone.remove", "phone.lyricsOffset",
	"phone.mic.sing", "phone.mic.stop", "phone.mic.ready", "phone.mic.start", "phone.mic.singing", "phone.mic.tapStop", "phone.mic.keepOpen",
	"phone.mic.message.connecting", "phone.mic.message.live", "phone.mic.message.stopped", "phone.mic.message.noToken", "phone.mic.message.noMic", "phone.mic.message.denied",
	"phone.mic.message.token", "phone.mic.message.busy", "phone.mic.message.version", "phone.mic.message.format", "phone.mic.message.off", "phone.mic.message.lost",
	"common.loading", "common.unknownArtist", "library.addToQueue",
	"queue.upNext", "queue.empty", "queue.moveUp", "queue.moveDown",
	"player.play", "player.pause", "player.next", "player.seek", "player.volume", "player.key", "player.tempo",
	"player.lowerKey", "player.raiseKey", "player.resetKey", "player.decreaseTempo", "player.increaseTempo", "player.resetTempo",
	"lyrics.noLyrics", "lyrics.offsetDecrease", "lyrics.offsetIncrease", "lyrics.offsetReset", "rotation.singerName",
	"settings.microphone.volume", "settings.microphone.reverb", "settings.microphone.popFilter", "settings.microphone.popFilterHint",
	"stems.vocals", "stems.accompaniment",
}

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
	writeJSON(w, http.StatusOK, map[string]any{
		"language":  language,
		"languages": translator.SupportedLocales(),
		"strings":   strings,
	})
}
