package phone

import (
	"net/http"
	"slices"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/net/websocket"
)

const maxMicRequests = 20

// guestPolicy is what the host lets every guest phone do.
type guestPolicy struct {
	full    bool
	sources []string // library, youtube and online source ids
	mic     model.GuestMicrophone
}

// What a guest page shows on its microphone tab.
const (
	micOff     = "off"
	micAsk     = "ask"
	micWaiting = "waiting"
	micAllowed = "allowed"
	micDenied  = "denied"
)

// micRequest is a guest waiting for the host to allow its microphone.
type micRequest struct {
	id, name, session string
}

func (s *phoneServer) setGuestPolicy(policy guestPolicy) {
	s.mu.Lock()
	if policy.mic != s.policy.mic {
		s.guest.micRequests, s.guest.micAnswers = nil, nil
		s.micRevision++
	}
	s.policy = policy
	revoked := s.revokedMicsLocked()
	s.mu.Unlock()
	s.guestsChanged(revoked)
}

// guestsChanged pushes the change to guests now instead of on the next tick.
// Delivery never blocks, so a slow phone cannot hold up the host.
func (s *phoneServer) guestsChanged(revoked []*websocket.Conn) {
	for _, conn := range revoked {
		_ = conn.Close()
	}
	select {
	case s.refresh <- struct{}{}:
	default:
	}
}

// revokedMicsLocked returns the live microphones whose phones may no longer
// use them.
func (s *phoneServer) revokedMicsLocked() []*websocket.Conn {
	return slices.DeleteFunc(slices.Clone(s.micConns), func(conn *websocket.Conn) bool { return s.micAllowedLocked(conn.Request()) })
}

func (s *phoneServer) micAllowedLocked(r *http.Request) bool {
	if !s.sessionValidLocked(r) {
		return false
	}
	_, session := s.sessionFor(r)
	return !isGuestRequest(r) || s.micStatusLocked(session) == micAllowed
}

func (s *phoneServer) micStatusLocked(session string) string {
	switch s.policy.mic {
	case model.GuestMicrophoneOff:
		return micOff
	case model.GuestMicrophoneAllow:
		return micAllowed
	}
	if slices.ContainsFunc(s.guest.micRequests, func(r micRequest) bool { return r.session == session }) {
		return micWaiting
	}
	allowed, answered := s.guest.micAnswers[session]
	switch {
	case !answered:
		return micAsk
	case allowed:
		return micAllowed
	default:
		return micDenied
	}
}

func (s *phoneServer) handleMicStatus(w http.ResponseWriter, r *http.Request) {
	_, session := s.sessionFor(r)
	s.mu.Lock()
	status := micAllowed
	if isGuestRequest(r) {
		status = s.micStatusLocked(session)
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

// handleMicRequest asks the host to let this guest sing.
func (s *phoneServer) handleMicRequest(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &payload); err != nil || len([]rune(payload.Name)) > maxSingerRunes {
		writeError(w, http.StatusBadRequest, "format", err)
		return
	}
	id, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "action", err)
		return
	}
	if !s.authorizeAction(w, r, false) {
		return
	}
	_, session := s.sessionFor(r)
	s.mu.Lock()
	status := s.micStatusLocked(session)
	if (status == micAsk || status == micDenied) && s.guest.hasSession(session) && len(s.guest.micRequests) < maxMicRequests {
		delete(s.guest.micAnswers, session)
		s.guest.micRequests = append(s.guest.micRequests, micRequest{id: id, name: strings.TrimSpace(payload.Name), session: session})
		status = micWaiting
	}
	s.mu.Unlock()
	if s.notify != nil {
		s.notify()
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

func (s *phoneServer) answerMicRequest(id string, allow bool) {
	s.mu.Lock()
	i := slices.IndexFunc(s.guest.micRequests, func(r micRequest) bool { return r.id == id })
	if i < 0 {
		s.mu.Unlock()
		return
	}
	if s.guest.micAnswers == nil {
		s.guest.micAnswers = map[string]bool{}
	}
	s.guest.micAnswers[s.guest.micRequests[i].session] = allow
	s.guest.micRequests = slices.Delete(s.guest.micRequests, i, i+1)
	s.micRevision++
	s.mu.Unlock()
	s.guestsChanged(nil)
}

func (s *phoneServer) pendingMicRequests() []model.GuestMicRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []model.GuestMicRequest
	for _, r := range s.guest.micRequests {
		out = append(out, model.GuestMicRequest{ID: r.id, Name: r.name})
	}
	return out
}

// guestView is the shared state as guests see it: without the host's
// microphone, and with what the host lets them do. Whether one guest may sing
// differs by phone, so micRevision tells them all to ask again.
func (s *phoneServer) guestView(state stateSnapshot) stateSnapshot {
	s.mu.Lock()
	policy, revision := s.policy, s.micRevision
	s.mu.Unlock()
	state.Guest = true
	state.GuestFullControl = policy.full
	state.GuestSources = policy.sources
	state.GuestMic = policy.mic
	state.MicRevision = revision
	state.Microphone = nil
	state.MicActive = false
	if state.Now != nil && state.Now.Cover != "" {
		now := *state.Now
		now.Cover = strings.TrimSuffix(guestPath, "/") + now.Cover
		state.Now = &now
	}
	state.Requests = slices.Clone(state.Requests)
	for i := range state.Requests {
		if state.Requests[i].Cover != "" {
			state.Requests[i].Cover = strings.TrimSuffix(guestPath, "/") + state.Requests[i].Cover
		}
	}
	return state
}
