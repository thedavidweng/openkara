package phone

import (
	"context"
	"errors"
	"net/http"
	"net/url"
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
	ListPlaylists(ctx context.Context, sourceID string, cursor *string) (model.StreamingPlaylistListing, error)
	Playlist(ctx context.Context, sourceID, playlistID string, cursor *string) (model.StreamingPlaylistDetail, error)
	ResolveYouTube(ctx context.Context, link string) (model.YoutubeResolution, error)
	Artwork(ctx context.Context, artworkURL string) ([]byte, error)
}

// validRemoteID bounds an identifier or cursor a source made up. Their
// characters are the source's own business.
func validRemoteID(id string, maximum int) bool {
	return id != "" && len(id) <= maximum && utf8.ValidString(id) && !strings.ContainsFunc(id, unicode.IsControl)
}

// trackCover is the path, below the server root, of a catalog cover.
func trackCover(coverURL *string) string {
	if coverURL == nil {
		return ""
	}
	key, ok := catalog.ParseArtworkURL(*coverURL)
	if !ok {
		return ""
	}
	return "/" + sourceArtPath + key
}

// coverFor is that path under the root of the asking phone's pairing.
func (s *phoneServer) coverFor(r *http.Request, coverURL *string) string {
	cover := trackCover(coverURL)
	if cover == "" {
		return ""
	}
	_, _, root := s.pairingFor(r)
	return strings.TrimSuffix(root, "/") + cover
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

// handleSources lists where this phone may request songs from.
func (s *phoneServer) handleSources(w http.ResponseWriter, r *http.Request) {
	sources, err := s.sources.ListSources(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	s.mu.Lock()
	opened := s.policy.sources
	s.mu.Unlock()
	allowed := func(id string) bool { return !isGuestRequest(r) || slices.Contains(opened, id) }
	type result struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	results := []result{}
	for _, source := range sources {
		if allowed(source.SourceID) && source.Allows("search", s.session(r.Context(), source.SourceID)) {
			results = append(results, result{ID: source.SourceID, Name: source.Name})
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Library bool     `json:"library"`
		YouTube bool     `json:"youtube"`
		Sources []result `json:"sources"`
	}{allowed(model.GuestSourceLibrary), s.youTube() && allowed(model.GuestSourceYouTube), results})
}

// sourceRequest reads the source and cursor of a catalog call and checks that
// this phone may use the capability now. It answers the request when it may not.
func (s *phoneServer) sourceRequest(w http.ResponseWriter, r *http.Request, capability string) (source model.StreamingSource, session *model.StreamingSession, cursor *string, ok bool) {
	values := r.URL.Query()
	id, next := values.Get("source"), values.Get("cursor")
	if !validID(id, maxSongIDBytes) || next != "" && !validRemoteID(next, maxCursorBytes) {
		writeError(w, http.StatusBadRequest, "format", nil)
		return
	}
	if !s.authorize(w, r, id, false) {
		return
	}
	source, session, ok = s.usableSource(r.Context(), id)
	if !ok || !source.Allows(capability, session) {
		writeError(w, http.StatusNotFound, "source", nil)
		return source, session, nil, false
	}
	if next != "" {
		cursor = &next
	}
	return source, session, cursor, true
}

type trackResult struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Artist        string `json:"artist"`
	Album         string `json:"album"`
	DurationMS    uint64 `json:"durationMs"`
	Cover         string `json:"cover,omitempty"`
	LibrarySongID string `json:"librarySongId,omitempty"`
	Available     bool   `json:"available"`
}

func (s *phoneServer) writeTracks(w http.ResponseWriter, r *http.Request, source model.StreamingSource, session *model.StreamingSession, tracks []model.StreamingTrack, next *string) {
	results := make([]trackResult, 0, len(tracks))
	for _, track := range tracks {
		item := trackResult{ID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Album: optionalString(track.Album), LibrarySongID: optionalString(track.LibrarySongID), Cover: s.coverFor(r, track.CoverURL), Available: requestable(source, session, track)}
		if track.DurationMS != nil {
			item.DurationMS = *track.DurationMS
		}
		results = append(results, item)
	}
	writeJSON(w, http.StatusOK, struct {
		Tracks     []trackResult `json:"tracks"`
		NextCursor string        `json:"nextCursor,omitempty"`
	}{results, optionalString(next)})
}

func (s *phoneServer) handleSourceSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || len([]rune(query)) > maxSearchRunes {
		writeError(w, http.StatusBadRequest, "format", nil)
		return
	}
	source, session, cursor, ok := s.sourceRequest(w, r, "search")
	if !ok {
		return
	}
	page, err := s.catalog.Search(r.Context(), source.SourceID, query, cursor)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	s.writeTracks(w, r, source, session, page.Tracks, page.NextCursor)
}

// guestPlaylistAllowed reports whether a playlist section may be exposed to
// paired guests. Playlists of the host's own account and unlabeled playlists
// stay off guest phones.
func guestPlaylistAllowed(section string) bool {
	return section != "" && section != "personal"
}

// handleSourcePlaylists lists what a source opens with. Playlists of the
// host's own account stay off guest phones, including those a source does not
// mark as anything else.
func (s *phoneServer) handleSourcePlaylists(w http.ResponseWriter, r *http.Request) {
	source, _, cursor, ok := s.sourceRequest(w, r, "playlists")
	if !ok {
		return
	}
	page, err := s.catalog.ListPlaylists(r.Context(), source.SourceID, cursor)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	type result struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Section string `json:"section,omitempty"`
		Cover   string `json:"cover,omitempty"`
	}
	results := []result{}
	for _, playlist := range page.Items {
		if isGuestRequest(r) && !guestPlaylistAllowed(playlist.Section) {
			continue
		}
		results = append(results, result{ID: playlist.RemoteID, Name: playlist.Name, Section: playlist.Section, Cover: s.coverFor(r, playlist.CoverURL)})
	}
	writeJSON(w, http.StatusOK, struct {
		Playlists  []result `json:"playlists"`
		NextCursor string   `json:"nextCursor,omitempty"`
	}{results, optionalString(page.NextCursor)})
}

func (s *phoneServer) handleSourcePlaylist(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !validRemoteID(id, maxTrackIDBytes) {
		writeError(w, http.StatusBadRequest, "format", nil)
		return
	}
	source, session, cursor, ok := s.sourceRequest(w, r, "playlist_tracks")
	if !ok {
		return
	}
	page, err := s.catalog.Playlist(r.Context(), source.SourceID, id, cursor)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return
	}
	if isGuestRequest(r) && !guestPlaylistAllowed(page.Section) {
		writeError(w, http.StatusForbidden, "forbidden", nil)
		return
	}
	s.writeTracks(w, r, source, session, page.Tracks, page.NextCursor)
}

// youTubeVideo looks up the single video a link names. It answers the request
// when there is none.
func (s *phoneServer) youTubeVideo(w http.ResponseWriter, r *http.Request, link string) (model.VideoQueueItem, bool) {
	if !s.youTube() {
		writeError(w, http.StatusNotFound, "source", nil)
		return model.VideoQueueItem{}, false
	}
	target, err := catalog.ParseYouTubeURL(link)
	if err != nil || !validID(target.VideoID, maxSongIDBytes) {
		writeError(w, http.StatusBadRequest, "youtubeLink", nil)
		return model.VideoQueueItem{}, false
	}
	resolution, err := s.catalog.ResolveYouTube(r.Context(), link)
	if err != nil {
		writeError(w, http.StatusBadGateway, "action", err)
		return model.VideoQueueItem{}, false
	}
	if len(resolution.Items) == 0 {
		writeError(w, http.StatusConflict, "unavailable", nil)
		return model.VideoQueueItem{}, false
	}
	return resolution.Items[0], true
}

// handleYouTube turns a pasted link into one result.
func (s *phoneServer) handleYouTube(w http.ResponseWriter, r *http.Request) {
	link := r.URL.Query().Get("url")
	if len(link) > maxCursorBytes {
		writeError(w, http.StatusBadRequest, "youtubeLink", nil)
		return
	}
	if !s.authorize(w, r, model.GuestSourceYouTube, false) {
		return
	}
	if video, ok := s.youTubeVideo(w, r, link); ok {
		id := strings.TrimPrefix(video.ID, "yt:")
		writeJSON(w, http.StatusOK, map[string]any{"tracks": []trackResult{{ID: id, Title: video.Title, Artist: video.Channel, Available: true}}})
	}
}

func (s *phoneServer) requestYouTube(w http.ResponseWriter, r *http.Request, videoID, singer string, playNext bool) {
	video, ok := s.youTubeVideo(w, r, "https://www.youtube.com/watch?v="+url.QueryEscape(videoID))
	// The lookup can be slow; the host may have changed the permission.
	if !ok || !s.authorize(w, r, model.GuestSourceYouTube, playNext) {
		return
	}
	source := "YouTube"
	writeRequestResult(w, false, s.queueEntry(r.Context(), model.QueueItem{SongID: video.ID, Title: &video.Title, Artist: &video.Channel, Source: &source}, singer, playNext))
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
	if !s.authorize(w, r, sourceID, playNext) {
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
		err = s.requests.addImport(track, singer, trackCover(track.CoverURL), playNext)
	} else {
		// A source without import is never downloaded into the library or separated.
		err = s.queueEntry(r.Context(), model.QueueItem{SongID: model.StreamingQueueID(track.SourceID, track.RemoteTrackID), Title: &track.Title, Artist: &track.Artist, Source: &source.Name}, singer, playNext)
	}
	writeRequestResult(w, preparing, err)
}

// queueEntry adds an entry that plays without a library song.
func (s *phoneServer) queueEntry(ctx context.Context, item model.QueueItem, singer string, playNext bool) error {
	// Play next moves a queued entry; adding again would repeat it.
	if !playNext && s.requests.queued(ctx, item.SongID) {
		return nil
	}
	return s.backend.RequestEntry(ctx, item, singer, playNext)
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
