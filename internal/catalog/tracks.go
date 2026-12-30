package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

type pluginTrack struct {
	ID         string              `json:"id"`
	AccountID  *string             `json:"account_id"`
	Title      string              `json:"title"`
	Artists    []string            `json:"artists"`
	Album      *string             `json:"album"`
	DurationMS *uint64             `json:"duration_ms"`
	Artwork    *resourceDescriptor `json:"artwork"`
	Refusal    *struct {
		Reason string `json:"reason"`
	} `json:"refusal"`
	ISRC        *string                    `json:"isrc"`
	Identities  []model.TrackIdentity      `json:"identities"`
	Extensions  map[string]json.RawMessage `json:"extensions"`
	Key         *string                    `json:"key"`
	ReleaseYear *uint32                    `json:"release_year"`
	Singers     *uint32                    `json:"singers"`
	Liked       *bool                      `json:"liked"`
	// Languages holds BCP 47 codes. Older packages omit it.
	Languages []string `json:"languages"`
}

type resourceDescriptor struct {
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt *string           `json:"expires_at"`
}

type pluginPage[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

type pluginPlaylist struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description *string             `json:"description"`
	Creator     *string             `json:"creator"`
	UpdatedAtMS *uint64             `json:"updated_at_ms"`
	Artwork     *resourceDescriptor `json:"artwork"`
	TrackCount  *uint32             `json:"track_count"`
	Section     string              `json:"section"`
}

func cloneExtensions(in map[string]json.RawMessage) map[string]json.RawMessage {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

func normalizeISRC(raw string) *string {
	raw = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(raw)))
	if len(raw) != 12 {
		return nil
	}
	for i, r := range raw {
		if !(i < 2 && r >= 'A' && r <= 'Z' || i >= 2 && i < 5 && (r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') || i >= 5 && r >= '0' && r <= '9') {
			return nil
		}
	}
	return &raw
}

func refusalReason(reason string) (model.ImportRefusalReason, error) {
	switch reason {
	case "no_play_rights":
		return model.ImportRefusalNoPlayRights, nil
	case "trial_clip":
		return model.ImportRefusalTrialClip, nil
	case "no_media", "empty_url":
		return model.ImportRefusalEmptyURL, nil
	case "unavailable":
		return model.ImportRefusalUnavailable, nil
	case "sign_in_required":
		return model.ImportRefusalSignInRequired, nil
	case "unsupported_codec":
		return model.ImportRefusalUnsupportedCodec, nil
	case "region_unavailable":
		return model.ImportRefusalRegionUnavailable, nil
	case "entitlement_unavailable":
		return model.ImportRefusalEntitlementUnavailable, nil
	}
	return "", fmt.Errorf("unknown source refusal %q", reason)
}

func (s *Service) artworkURL(sourceID string, artwork *resourceDescriptor) *string {
	if artwork == nil || artwork.URL == "" {
		return nil
	}
	if err := s.validateResourceRequest(sourceID, artwork.URL, artwork.Headers); err != nil {
		return nil
	}
	url := s.artwork.Register(sourceID, artwork.URL, artwork.Headers)
	return &url
}

func (s *Service) convertTrack(sourceID string, track pluginTrack) (model.StreamingTrack, error) {
	if track.ID == "" || track.Title == "" {
		return model.StreamingTrack{}, errors.New("source returned empty track identity")
	}
	artist := ""
	if len(track.Artists) == 1 {
		artist = track.Artists[0]
	} else {
		artist = strings.Join(track.Artists, ", ")
	}
	if err := sourcehost.ValidateTrackIdentities(track.Identities); err != nil {
		return model.StreamingTrack{}, err
	}
	if err := sourcehost.ValidateExtensions(track.Extensions); err != nil {
		return model.StreamingTrack{}, err
	}
	out := model.StreamingTrack{
		SourceID:      sourceID,
		RemoteTrackID: track.ID,
		AccountID:     track.AccountID,
		Title:         track.Title,
		Artist:        artist,
		Album:         track.Album,
		DurationMS:    track.DurationMS,
		CoverURL:      s.artworkURL(sourceID, track.Artwork),
		Identities:    append([]model.TrackIdentity(nil), track.Identities...),
		Extensions:    cloneExtensions(track.Extensions),
		Key:           track.Key,
		ReleaseYear:   track.ReleaseYear,
		Singers:       track.Singers,
		Liked:         track.Liked,
		Languages:     songlang.Parse(strings.Join(track.Languages, ",")),
	}
	if track.ISRC != nil {
		out.ISRC = normalizeISRC(*track.ISRC)
	}
	if out.ISRC == nil {
		for _, id := range track.Identities {
			if id.Kind == "isrc" {
				if norm := normalizeISRC(id.Value); norm != nil {
					out.ISRC = norm
					break
				}
			}
		}
	}
	if track.Refusal != nil {
		reason, err := refusalReason(track.Refusal.Reason)
		if err != nil {
			return model.StreamingTrack{}, err
		}
		out.Refusal = &model.ImportRefusal{Reason: reason, Title: out.Title, Artist: artist}
	}
	return out, nil
}

func (s *Service) tracksFrom(ctx context.Context, sourceID string, raw []pluginTrack) ([]model.StreamingTrack, error) {
	out := make([]model.StreamingTrack, len(raw))
	for i, item := range raw {
		track, err := s.convertTrack(sourceID, item)
		if err != nil {
			return nil, err
		}
		out[i] = track
	}
	s.hydrateImportedSongIDs(ctx, sourceID, out)
	s.cacheTrackMetadata(sourceID, out)
	return out, nil
}

func (s *Service) cacheTrackMetadata(sourceID string, tracks []model.StreamingTrack) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, track := range tracks {
		trackKey := key(sourceID, track.RemoteTrackID)
		if _, exists := s.trackCache[trackKey]; !exists {
			if evicted, ok := s.trackOrder.push(trackKey); ok {
				delete(s.trackCache, evicted)
			}
		}
		s.trackCache[trackKey] = track
	}
}

func (s *Service) trackPage(ctx context.Context, sourceID, method string, params map[string]any) (model.StreamingTrackListing, error) {
	var page pluginPage[pluginTrack]
	if err := s.source.CallSource(ctx, sourceID, method, params, &page); err != nil {
		return model.StreamingTrackListing{}, err
	}
	tracks, err := s.tracksFrom(ctx, sourceID, page.Items)
	return model.StreamingTrackListing{Tracks: tracks, NextCursor: page.NextCursor}, err
}

func sqlPlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func lookupIdentities(ctx context.Context, q sqlExecutor, sourceID string, remoteTrackIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(remoteTrackIDs))
	if len(remoteTrackIDs) == 0 {
		return out, nil
	}
	const chunkSize = 200
	for start := 0; start < len(remoteTrackIDs); start += chunkSize {
		chunk := remoteTrackIDs[start:min(start+chunkSize, len(remoteTrackIDs))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, sourceID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := q.QueryContext(ctx, `SELECT remote_track_id,song_hash FROM streaming_track_identities WHERE source=? AND remote_track_id IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var remoteID, songID string
			if err := rows.Scan(&remoteID, &songID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[remoteID] = songID
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func lookupExistingSongIDs(ctx context.Context, q sqlExecutor, songIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(songIDs))
	if len(songIDs) == 0 {
		return out, nil
	}
	const chunkSize = 200
	for start := 0; start < len(songIDs); start += chunkSize {
		chunk := songIDs[start:min(start+chunkSize, len(songIDs))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := q.QueryContext(ctx, `SELECT hash FROM songs WHERE hash IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var songID string
			if err := rows.Scan(&songID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[songID] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) hydrateImportedSongIDs(ctx context.Context, sourceID string, tracks []model.StreamingTrack) {
	if len(tracks) == 0 {
		return
	}
	ids := make([]string, len(tracks))
	for i, track := range tracks {
		ids[i] = track.RemoteTrackID
	}
	found := map[string]string{}
	db, _, dbErr := s.openLibraryDatabase()
	if dbErr == nil {
		if identities, lookupErr := lookupIdentities(ctx, db, sourceID, ids); lookupErr == nil {
			found = identities
		}
	}
	memory := map[string]string{}
	s.mu.Lock()
	for _, id := range ids {
		if identity, ok := s.identities[key(sourceID, id)]; ok && identity.SongID != "" {
			memory[id] = identity.SongID
		}
	}
	s.mu.Unlock()
	if len(memory) > 0 {
		songIDs := make([]string, 0, len(memory))
		seenSongIDs := make(map[string]bool, len(memory))
		for _, songID := range memory {
			if !seenSongIDs[songID] {
				seenSongIDs[songID] = true
				songIDs = append(songIDs, songID)
			}
		}
		existing := map[string]bool{}
		validated := false
		if dbErr == nil {
			if foundSongs, lookupErr := lookupExistingSongIDs(ctx, db, songIDs); lookupErr == nil {
				existing = foundSongs
				validated = true
			}
		}
		for id, songID := range memory {
			if !validated || existing[songID] {
				found[id] = songID
			}
		}
	}
	hydratedSongIDs := make([]string, len(tracks))
	for i := range tracks {
		if songID := found[tracks[i].RemoteTrackID]; songID != "" {
			hydratedSongIDs[i] = songID
			tracks[i].LibrarySongID = &hydratedSongIDs[i]
		}
	}
}

func (s *Service) lookupImportedSongID(ctx context.Context, sourceID, remoteTrackID string) (string, bool) {
	if db, _, err := s.openLibraryDatabase(); err == nil {
		if songID, ok, lookupErr := lookupIdentity(ctx, db, sourceID, remoteTrackID); lookupErr == nil {
			return songID, ok
		}
	}
	s.mu.Lock()
	identity, ok := s.identities[key(sourceID, remoteTrackID)]
	s.mu.Unlock()
	return identity.SongID, ok
}

func (s *Service) Browse(ctx context.Context, sourceID string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "liked_tracks", map[string]any{"cursor": cursor})
}

func (s *Service) Search(ctx context.Context, sourceID, query string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "search", map[string]any{"query": query, "cursor": cursor})
}

// SimilarTracks lists songs the source considers close to one track.
func (s *Service) SimilarTracks(ctx context.Context, sourceID, remoteTrackID string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "similar_tracks", map[string]any{"track_id": remoteTrackID, "cursor": cursor})
}

// SetTrackLiked adds a track to the user's liked songs at the source, or
// removes it.
func (s *Service) SetTrackLiked(ctx context.Context, sourceID, remoteTrackID string, liked bool) error {
	var result struct{}
	return s.source.CallSource(ctx, sourceID, "tracks.like", map[string]any{"track_id": remoteTrackID, "liked": liked}, &result)
}

// Artwork returns the image behind a cover URL this service gave out.
func (s *Service) Artwork(ctx context.Context, artworkURL string) ([]byte, error) {
	data, _, err := s.artwork.Load(ctx, artworkURL)
	return data, err
}

// CachedArtwork returns the image behind a cover URL when it is on disk.
func (s *Service) CachedArtwork(artworkURL string) []byte {
	return s.artwork.cached(artworkURL)
}

func (s *Service) playlistModel(sourceID string, item pluginPlaylist) model.StreamingPlaylist {
	return model.StreamingPlaylist{SourceID: sourceID, RemoteID: item.ID, Name: item.Name, Description: item.Description, TrackCount: item.TrackCount, CoverURL: s.artworkURL(sourceID, item.Artwork), Section: item.Section}
}

func (s *Service) ListPlaylists(ctx context.Context, sourceID string, cursor *string) (model.StreamingPlaylistListing, error) {
	var page pluginPage[pluginPlaylist]
	if err := s.source.CallSource(ctx, sourceID, "playlists", map[string]any{"cursor": cursor}, &page); err != nil {
		return model.StreamingPlaylistListing{}, err
	}
	out := model.StreamingPlaylistListing{NextCursor: page.NextCursor}
	for _, item := range page.Items {
		out.Items = append(out.Items, s.playlistModel(sourceID, item))
	}
	return out, nil
}

func (s *Service) Playlist(ctx context.Context, sourceID, playlistID string, cursor *string) (model.StreamingPlaylistDetail, error) {
	var page struct {
		Playlist   pluginPlaylist `json:"playlist"`
		Items      []pluginTrack  `json:"items"`
		NextCursor *string        `json:"next_cursor"`
	}
	if err := s.source.CallSource(ctx, sourceID, "playlist.tracks", map[string]any{"playlist_id": playlistID, "cursor": cursor}, &page); err != nil {
		return model.StreamingPlaylistDetail{}, err
	}
	if page.Playlist.ID != playlistID {
		return model.StreamingPlaylistDetail{}, errors.New("source returned another playlist")
	}
	tracks, err := s.tracksFrom(ctx, sourceID, page.Items)
	if err != nil {
		return model.StreamingPlaylistDetail{}, err
	}
	item := page.Playlist
	return model.StreamingPlaylistDetail{SourceID: sourceID, RemoteID: item.ID, Name: item.Name, Tracks: tracks, Description: item.Description, Creator: item.Creator, UpdatedAtMS: item.UpdatedAtMS, TrackCount: item.TrackCount, NextCursor: page.NextCursor, CoverURL: s.artworkURL(sourceID, item.Artwork), Section: item.Section}, nil
}

func (s *Service) findSong(ctx context.Context, songID string) (model.Song, error) {
	if db, _, err := s.openLibraryDatabase(); err == nil {
		if song, lookupErr := db.GetSong(ctx, songID); lookupErr == nil && song != nil {
			return *song, nil
		}
	}
	if s.library == nil {
		return model.Song{}, errors.New("library service is not configured")
	}
	if getter, ok := s.library.(interface {
		GetSong(context.Context, string) (*model.Song, error)
	}); ok {
		if song, err := getter.GetSong(ctx, songID); err == nil && song != nil {
			return *song, nil
		}
	}
	songs, err := s.library.ListSongs(ctx)
	if err != nil {
		return model.Song{}, err
	}
	for _, song := range songs {
		if song.Hash == songID {
			return song, nil
		}
	}
	return model.Song{}, errors.New("song not found")
}
