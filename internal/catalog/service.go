package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.CatalogService = (*Service)(nil)

type SourceCaller interface {
	CallSource(ctx context.Context, sourceID, method string, params any, out any) error
}

type SourceLister interface {
	ListSources(ctx context.Context) ([]model.StreamingSource, error)
}

type TrackImporter interface {
	ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error)
	ListSongs(ctx context.Context) ([]model.Song, error)
}

type Options struct {
	DataRoot     string
	ArtworkRoot  string
	Source       SourceCaller
	Host         SourceLister
	Library      TrackImporter
	Config       *config.Manager
	Events       *events.Bus
	HTTP         *http.Client
	YouTubeFetch func(ctx context.Context, url string) (string, error)
}

type Service struct {
	mu           sync.Mutex
	libraryDBMu  sync.Mutex
	libraryDBs   map[string]libraryDatabaseHandle
	dataRoot     string
	source       SourceCaller
	host         SourceLister
	library      TrackImporter
	config       *config.Manager
	bus          *events.Bus
	http         *http.Client
	youtubeFetch func(ctx context.Context, url string) (string, error)
	tracks       *trackCache
	artwork      *ArtworkCache
	matches      map[string]model.PlayableMatchTarget
	identities   map[string]streamIdentity
	jobs         map[string]*importJob
}

type streamIdentity struct {
	SongID string `json:"song_id"`
	SHA256 string `json:"sha256"`
}

func New(opts Options) (*Service, error) {
	if opts.DataRoot == "" {
		return nil, errors.New("catalog: DataRoot is required")
	}
	if opts.Source == nil {
		return nil, errors.New("catalog: Source is required")
	}
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	if err := os.MkdirAll(opts.DataRoot, 0o755); err != nil {
		return nil, err
	}
	artworkRoot := opts.ArtworkRoot
	if artworkRoot == "" {
		artworkRoot = filepath.Join(opts.DataRoot, "artwork")
	}
	s := &Service{dataRoot: opts.DataRoot, source: opts.Source, host: opts.Host, library: opts.Library, config: opts.Config, bus: opts.Events, http: opts.HTTP, youtubeFetch: opts.YouTubeFetch, tracks: newTrackCache(20000), libraryDBs: map[string]libraryDatabaseHandle{}, matches: map[string]model.PlayableMatchTarget{}, identities: map[string]streamIdentity{}, jobs: map[string]*importJob{}}
	s.artwork = NewArtworkCache(artworkRoot, 20000, opts.HTTP)
	_ = s.loadJSON("playable-matches.json", &s.matches)
	_ = s.loadJSON("stream-identities.json", &s.identities)
	return s, nil
}

func (s *Service) loadJSON(name string, out any) error {
	data, err := os.ReadFile(filepath.Join(s.dataRoot, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func (s *Service) saveJSONLocked(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.dataRoot, name), data, 0o600)
}

func key(sourceID, remoteID string) string { return sourceID + "\x00" + remoteID }

type pluginTrack struct {
	ID         string              `json:"id"`
	Title      string              `json:"title"`
	Artists    []string            `json:"artists"`
	Album      *string             `json:"album"`
	DurationMS *uint64             `json:"duration_ms"`
	Artwork    *resourceDescriptor `json:"artwork"`
	Refusal    *struct {
		Reason string `json:"reason"`
	} `json:"refusal"`
	ISRC *string `json:"isrc"`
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
}

func normalizeISRC(raw string) *string {
	raw = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(raw)))
	if len(raw) != 12 {
		return nil
	}
	for i, r := range raw {
		switch {
		case i < 2 && (r < 'A' || r > 'Z'):
			return nil
		case i >= 2 && i < 5 && !((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')):
			return nil
		case i >= 5 && (r < '0' || r > '9'):
			return nil
		}
	}
	return &raw
}

func (s *Service) convertTrack(ctx context.Context, sourceID string, track pluginTrack) (model.StreamingTrack, error) {
	if track.ID == "" || track.Title == "" {
		return model.StreamingTrack{}, errors.New("source returned empty track identity")
	}
	artist := strings.Join(track.Artists, ", ")
	out := model.StreamingTrack{SourceID: sourceID, RemoteTrackID: track.ID, Title: track.Title, Artist: artist, Album: track.Album, DurationMS: track.DurationMS, ISRC: nil}
	if track.ISRC != nil {
		out.ISRC = normalizeISRC(*track.ISRC)
	}
	if track.Refusal != nil {
		reason := model.ImportRefusalUnavailable
		switch track.Refusal.Reason {
		case "no_play_rights":
			reason = model.ImportRefusalNoPlayRights
		case "trial_clip":
			reason = model.ImportRefusalTrialClip
		case "no_media", "empty_url":
			reason = model.ImportRefusalEmptyURL
		case "unavailable":
			reason = model.ImportRefusalUnavailable
		default:
			return model.StreamingTrack{}, fmt.Errorf("unknown source refusal %q", track.Refusal.Reason)
		}
		out.Refusal = &model.ImportRefusal{Reason: reason, Title: out.Title, Artist: artist}
	}
	if track.Artwork != nil && track.Artwork.URL != "" {
		out.CoverURL = new(string)
		*out.CoverURL = s.artwork.Register(sourceID, track.Artwork.URL, track.Artwork.Headers)
	}
	if songID, ok := s.lookupImportedSongID(ctx, sourceID, track.ID); ok {
		out.LibrarySongID = &songID
	}
	s.tracks.Insert(out)
	return out, nil
}

func (s *Service) tracksFrom(ctx context.Context, sourceID string, raw []pluginTrack) ([]model.StreamingTrack, error) {
	out := make([]model.StreamingTrack, 0, len(raw))
	for _, item := range raw {
		track, err := s.convertTrack(ctx, sourceID, item)
		if err != nil {
			return nil, err
		}
		out = append(out, track)
	}
	return out, nil
}

func (s *Service) trackPage(ctx context.Context, sourceID, method string, params map[string]any) (model.StreamingTrackListing, error) {
	var page pluginPage[pluginTrack]
	if err := s.source.CallSource(ctx, sourceID, method, params, &page); err != nil {
		return model.StreamingTrackListing{}, err
	}
	tracks, err := s.tracksFrom(ctx, sourceID, page.Items)
	if err != nil {
		return model.StreamingTrackListing{}, err
	}
	return model.StreamingTrackListing{Tracks: tracks, NextCursor: page.NextCursor}, nil
}

func (s *Service) lookupImportedSongID(ctx context.Context, sourceID, remoteTrackID string) (string, bool) {
	if db, _, err := s.openLibraryDatabase(); err == nil {
		songID, ok, lookupErr := lookupIdentity(ctx, db, sourceID, remoteTrackID)
		if lookupErr == nil {
			return songID, ok
		}
	}
	s.mu.Lock()
	identity, ok := s.identities[key(sourceID, remoteTrackID)]
	s.mu.Unlock()
	return identity.SongID, ok
}

func (s *Service) storeImportedSongID(ctx context.Context, sourceID, remoteTrackID, songID, sha256 string) {
	if db, _, err := s.openLibraryDatabase(); err == nil {
		_ = storeIdentity(ctx, db, sourceID, remoteTrackID, songID)
	}
	s.mu.Lock()
	s.identities[key(sourceID, remoteTrackID)] = streamIdentity{SongID: songID, SHA256: sha256}
	_ = s.saveJSONLocked("stream-identities.json", s.identities)
	s.mu.Unlock()
}

func (s *Service) Browse(ctx context.Context, sourceID string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "liked_tracks", map[string]any{"cursor": cursor})
}

func (s *Service) Search(ctx context.Context, sourceID, query string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "search", map[string]any{"query": query, "cursor": cursor})
}

func (s *Service) ListPlaylists(ctx context.Context, sourceID string, cursor *string) (model.StreamingPlaylistListing, error) {
	var page pluginPage[pluginPlaylist]
	if err := s.source.CallSource(ctx, sourceID, "playlists", map[string]any{"cursor": cursor}, &page); err != nil {
		return model.StreamingPlaylistListing{}, err
	}
	out := model.StreamingPlaylistListing{NextCursor: page.NextCursor}
	for _, item := range page.Items {
		playlist := model.StreamingPlaylist{SourceID: sourceID, RemoteID: item.ID, Name: item.Name, TrackCount: item.TrackCount}
		if item.Artwork != nil && item.Artwork.URL != "" {
			playlist.CoverURL = new(string)
			*playlist.CoverURL = s.artwork.Register(sourceID, item.Artwork.URL, item.Artwork.Headers)
		}
		out.Items = append(out.Items, playlist)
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
	out := model.StreamingPlaylistDetail{SourceID: sourceID, RemoteID: page.Playlist.ID, Name: page.Playlist.Name, Tracks: tracks, Description: page.Playlist.Description, Creator: page.Playlist.Creator, UpdatedAtMS: page.Playlist.UpdatedAtMS, TrackCount: page.Playlist.TrackCount, NextCursor: page.NextCursor}
	if page.Playlist.Artwork != nil && page.Playlist.Artwork.URL != "" {
		out.CoverURL = new(string)
		*out.CoverURL = s.artwork.Register(sourceID, page.Playlist.Artwork.URL, page.Playlist.Artwork.Headers)
	}
	return out, nil
}

func (s *Service) Lyrics(ctx context.Context, sourceID, remoteTrackID string) (string, error) {
	var answer struct {
		Lyrics *struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		} `json:"lyrics"`
	}
	if err := s.source.CallSource(ctx, sourceID, "lyrics.get", map[string]any{"track_id": remoteTrackID}, &answer); err != nil {
		return "", err
	}
	if answer.Lyrics == nil {
		return "", nil
	}
	markup := strings.HasPrefix(strings.TrimSpace(answer.Lyrics.Text), "<")
	switch answer.Lyrics.Format {
	case "ttml":
		if !markup {
			return "", errors.New("source returned invalid TTML lyrics")
		}
	case "lrc":
		if markup {
			return "", errors.New("source returned invalid LRC lyrics")
		}
	default:
		return "", errors.New("source returned unknown lyrics format")
	}
	return answer.Lyrics.Text, nil
}
