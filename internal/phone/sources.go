package phone

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	maxTrackIDBytes = 512
	maxCursorBytes  = 4096
	sourceArtPath   = "api/sources/art/"
)

type sourceLister interface {
	ListSources(context.Context) ([]model.StreamingSource, error)
	Session(context.Context, string) (model.StreamingSession, error)
}

type onlineCatalog interface {
	requestImporter
	Search(ctx context.Context, sourceID, query string, cursor *string) (model.StreamingTrackListing, error)
	Track(ctx context.Context, sourceID, trackID string) (model.StreamingTrack, error)
	Artwork(ctx context.Context, artworkURL string) ([]byte, error)
}

// validRemoteID bounds an identifier or cursor a source made up. Their
// characters are the source's own business.
func validRemoteID(id string, maximum int) bool {
	return id != "" && len(id) <= maximum && utf8.ValidString(id) && !strings.ContainsFunc(id, unicode.IsControl)
}

// trackCover is the path, below the server root, of a catalog cover.
func trackCover(track model.StreamingTrack) string {
	if track.CoverURL == nil {
		return ""
	}
	key, ok := catalog.ParseArtworkURL(*track.CoverURL)
	if !ok {
		return ""
	}
	return "/" + sourceArtPath + key
}

// usableSource finds a ready source and its sign-in.
func (s *phoneServer) usableSource(ctx context.Context, id string) (model.StreamingSource, *model.StreamingSession, bool) {
	sources, err := s.sources.ListSources(ctx)
	if err != nil {
		return model.StreamingSource{}, nil, false
	}
	i := slices.IndexFunc(sources, func(source model.StreamingSource) bool { return source.SourceID == id })
	if i < 0 || !sources[i].Ready() {
		return model.StreamingSource{}, nil, false
	}
	return sources[i], s.session(ctx, id), true
}

// session is nil when the source cannot say who is signed in.
func (s *phoneServer) session(ctx context.Context, sourceID string) *model.StreamingSession {
	session, err := s.sources.Session(ctx, sourceID)
	if err != nil {
		return nil
	}
	return &session
}

// requestable follows the desktop: a source with import downloads the track,
// and a source without it can only play it.
func requestable(source model.StreamingSource, session *model.StreamingSession, track model.StreamingTrack) bool {
	if track.LibrarySongID != nil {
		return true
	}
	capability := "preview"
	if source.Declares("import") {
		capability = "import"
	}
	return track.Refusal == nil && source.Allows(capability, session)
}

func (s *phoneServer) handleSources(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeAction(w, r, true) {
		return
	}
	sources, err := s.sources.ListSources(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	type result struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	results := []result{}
	for _, source := range sources {
		if source.Ready() && source.Declares("search") && source.Allows("search", s.session(r.Context(), source.SourceID)) {
			results = append(results, result{ID: source.SourceID, Name: source.Name})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": results})
}

func (s *phoneServer) handleSourceSearch(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	sourceID, query, cursor := values.Get("source"), strings.TrimSpace(values.Get("q")), values.Get("cursor")
	if !validID(sourceID, maxSongIDBytes) || query == "" || len([]rune(query)) > maxSearchRunes || cursor != "" && !validRemoteID(cursor, maxCursorBytes) {
		writeError(w, http.StatusBadRequest, "format", nil)
		return
	}
	if !s.authorizeAction(w, r, true) {
		return
	}
	source, session, ok := s.usableSource(r.Context(), sourceID)
	if !ok || !source.Allows("search", session) {
		writeError(w, http.StatusNotFound, "source", nil)
		return
	}
	var next *string
	if cursor != "" {
		next = &cursor
	}
	page, err := s.catalog.Search(r.Context(), sourceID, query, next)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	type result struct {
		ID            string `json:"id"`
		Title         string `json:"title"`
		Artist        string `json:"artist"`
		Album         string `json:"album"`
		DurationMS    uint64 `json:"durationMs"`
		Cover         string `json:"cover,omitempty"`
		LibrarySongID string `json:"librarySongId,omitempty"`
		Available     bool   `json:"available"`
	}
	_, _, root := s.pairingFor(r)
	results := make([]result, 0, len(page.Tracks))
	for _, track := range page.Tracks {
		item := result{ID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Album: optionalString(track.Album), LibrarySongID: optionalString(track.LibrarySongID), Available: requestable(source, session, track)}
		if track.DurationMS != nil {
			item.DurationMS = *track.DurationMS
		}
		if cover := trackCover(track); cover != "" {
			item.Cover = strings.TrimSuffix(root, "/") + cover
		}
		results = append(results, item)
	}
	writeJSON(w, http.StatusOK, struct {
		Tracks     []result `json:"tracks"`
		NextCursor string   `json:"nextCursor,omitempty"`
	}{results, optionalString(page.NextCursor)})
}

// handleSourceArt serves only images the catalog registered, named by their
// key, so a phone cannot make the server fetch a URL.
func (s *phoneServer) handleSourceArt(w http.ResponseWriter, r *http.Request) {
	_, _, root := s.pairingFor(r)
	key := strings.TrimPrefix(r.URL.Path, root+sourceArtPath)
	if len(key) != 64 || strings.Trim(key, "0123456789abcdef") != "" {
		http.NotFound(w, r)
		return
	}
	data, err := s.catalog.Artwork(r.Context(), catalog.ArtworkScheme+"://"+key)
	contentType := http.DetectContentType(data)
	if err != nil || !strings.HasPrefix(contentType, "image/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(data)
}

// requestOnlineTrack prepares a track the phone picked from a source.
func (s *phoneServer) requestOnlineTrack(w http.ResponseWriter, r *http.Request, sourceID, trackID, singer string, playNext bool) {
	source, session, ok := s.usableSource(r.Context(), sourceID)
	if !ok {
		writeError(w, http.StatusNotFound, "source", nil)
		return
	}
	track, err := s.catalog.Track(r.Context(), sourceID, trackID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	// The lookups above can be slow; the host may have changed the permission.
	if !s.authorizeAction(w, r, true) {
		return
	}
	if track.LibrarySongID != nil {
		s.requestLibrarySong(w, r, *track.LibrarySongID, singer, playNext)
		return
	}
	if !requestable(source, session, track) {
		writeError(w, http.StatusConflict, "unavailable", nil)
		return
	}
	preparing := source.Declares("import")
	if preparing {
		err = s.requests.addImport(track, singer, trackCover(track), playNext)
	} else {
		err = s.queueStream(r.Context(), source, track, singer, playNext)
	}
	writeRequestResult(w, preparing, err)
}

// queueStream adds a streaming entry. A source without import is never
// downloaded into the library or separated.
func (s *phoneServer) queueStream(ctx context.Context, source model.StreamingSource, track model.StreamingTrack, singer string, playNext bool) error {
	id := model.StreamingQueueID(track.SourceID, track.RemoteTrackID)
	// Play next moves a queued entry; adding again would repeat it.
	if !playNext && s.requests.queued(ctx, id) {
		return nil
	}
	return s.backend.RequestEntry(ctx, model.QueueItem{SongID: id, Title: &track.Title, Artist: &track.Artist, Source: &source.Name}, singer, playNext)
}

// writeRequestResult tells the phone whether the song still has to be prepared
// before it joins the queue.
func writeRequestResult(w http.ResponseWriter, preparing bool, err error) {
	switch {
	case errors.Is(err, errRequestsFull):
		writeError(w, http.StatusConflict, "requestsFull", nil)
	case err != nil:
		writeError(w, http.StatusBadGateway, "action", err)
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "preparing": preparing})
	}
}
