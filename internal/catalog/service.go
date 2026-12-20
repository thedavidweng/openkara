package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

type Hooks struct {
	ImportProgress func(model.StreamingImportEvent)
	ImportComplete func(model.StreamingImportProgress)
	LibraryChanged func(string)
}

func (s *Service) SetHooks(hooks Hooks) { s.hooks = hooks }

type SourceLister interface {
	ListSources(context.Context) ([]model.StreamingSource, error)
}

type SourceCaller interface {
	CallSource(ctx context.Context, sourceID, method string, params any, out any) error
}

type MediaClientProvider interface {
	MediaClient(sourceID string) (*http.Client, error)
}

type MediaRequestValidator interface {
	ValidateMediaRequest(sourceID, rawURL string, headers map[string]string) error
}

type sourceSessioner interface {
	Session(context.Context, string) (model.StreamingSession, error)
}
type TrackImporter interface {
	ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error)
	ListSongs(ctx context.Context) ([]model.Song, error)
}

type Options struct {
	DataRoot          string
	ArtworkRoot       string
	Source            SourceCaller
	Host              SourceLister
	MediaClient       MediaClientProvider
	Library           TrackImporter
	Config            *config.Manager
	HTTP              *http.Client
	AllowLoopbackHTTP bool
	YouTubeFetch      func(ctx context.Context, url string) (string, error)
}

const (
	trackMetadataCapacity        = 20000
	defaultImportDownloadTimeout = 30 * time.Second
)

type Service struct {
	mu                 sync.Mutex
	libraryDBMu        sync.Mutex
	libraryDBs         map[string]libraryDatabaseHandle
	source             SourceCaller
	host               SourceLister
	mediaClient        MediaClientProvider
	mediaValidator     MediaRequestValidator
	defaultMediaClient *http.Client
	allowLoopbackHTTP  bool
	library            TrackImporter
	config             *config.Manager
	hooks              Hooks
	http               *http.Client
	youtubeFetch       func(ctx context.Context, url string) (string, error)
	artwork            *ArtworkCache
	identities         map[string]streamIdentity
	trackCache         map[string]model.StreamingTrack
	trackOrder         []string
	jobs               map[string]*importJob
	jobSeq             uint64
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
	artworkClient := opts.HTTP
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{Timeout: defaultImportDownloadTimeout}
	}
	if opts.ArtworkRoot == "" {
		opts.ArtworkRoot = filepath.Join(opts.DataRoot, "artwork")
	}
	if err := os.MkdirAll(opts.DataRoot, 0o755); err != nil {
		return nil, err
	}
	mediaClient := opts.MediaClient
	if mediaClient == nil {
		if provider, ok := opts.Host.(MediaClientProvider); ok {
			mediaClient = provider
		} else if provider, ok := opts.Source.(MediaClientProvider); ok {
			mediaClient = provider
		}
	}
	var mediaValidator MediaRequestValidator
	if validator, ok := mediaClient.(MediaRequestValidator); ok {
		mediaValidator = validator
	} else if validator, ok := opts.Host.(MediaRequestValidator); ok {
		mediaValidator = validator
	} else if validator, ok := opts.Source.(MediaRequestValidator); ok {
		mediaValidator = validator
	}
	s := &Service{
		source: opts.Source, host: opts.Host, mediaClient: mediaClient, mediaValidator: mediaValidator,
		defaultMediaClient: sourcehost.NewMediaHTTPClient(nil, false, opts.AllowLoopbackHTTP),
		allowLoopbackHTTP:  opts.AllowLoopbackHTTP,
		library:            opts.Library,
		config:             opts.Config, http: opts.HTTP, youtubeFetch: opts.YouTubeFetch,
		libraryDBs: map[string]libraryDatabaseHandle{},
		identities: map[string]streamIdentity{}, trackCache: map[string]model.StreamingTrack{}, jobs: map[string]*importJob{},
	}
	s.artwork = NewArtworkCache(opts.ArtworkRoot, 20000, artworkClient)
	return s, nil
}

func (s *Service) importDownloadTimeout() time.Duration {
	if s.http != nil && s.http.Timeout > 0 {
		return s.http.Timeout
	}
	return defaultImportDownloadTimeout
}

func (s *Service) mediaClientFor(sourceID string) (*http.Client, error) {
	if s.mediaClient != nil {
		return s.mediaClient.MediaClient(sourceID)
	}
	return s.defaultMediaClient, nil
}

func (s *Service) validateMediaRequest(sourceID, rawURL string, headers map[string]string) error {
	if s.mediaValidator != nil {
		return s.mediaValidator.ValidateMediaRequest(sourceID, rawURL, headers)
	}
	return sourcehost.ValidateMediaRequest(rawURL, headers, nil, false, s.allowLoopbackHTTP)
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
	}
	return "", fmt.Errorf("unknown source refusal %q", reason)
}

func (s *Service) artworkURL(sourceID string, artwork *resourceDescriptor) *string {
	if artwork == nil || artwork.URL == "" {
		return nil
	}
	url := s.artwork.Register(sourceID, artwork.URL, artwork.Headers)
	return &url
}

func (s *Service) convertTrack(ctx context.Context, sourceID string, track pluginTrack) (model.StreamingTrack, error) {
	if track.ID == "" || track.Title == "" {
		return model.StreamingTrack{}, errors.New("source returned empty track identity")
	}
	artist := strings.Join(track.Artists, ", ")
	out := model.StreamingTrack{SourceID: sourceID, RemoteTrackID: track.ID, Title: track.Title, Artist: artist, Album: track.Album, DurationMS: track.DurationMS, CoverURL: s.artworkURL(sourceID, track.Artwork)}
	if track.ISRC != nil {
		out.ISRC = normalizeISRC(*track.ISRC)
	}
	if track.Refusal != nil {
		reason, err := refusalReason(track.Refusal.Reason)
		if err != nil {
			return model.StreamingTrack{}, err
		}
		out.Refusal = &model.ImportRefusal{Reason: reason, Title: out.Title, Artist: artist}
	}
	if songID, ok := s.lookupImportedSongID(ctx, sourceID, track.ID); ok {
		out.LibrarySongID = &songID
	}
	return out, nil
}

func (s *Service) tracksFrom(ctx context.Context, sourceID string, raw []pluginTrack) ([]model.StreamingTrack, error) {
	out := make([]model.StreamingTrack, len(raw))
	for i, item := range raw {
		track, err := s.convertTrack(ctx, sourceID, item)
		if err != nil {
			return nil, err
		}
		out[i] = track
	}
	s.cacheTrackMetadata(sourceID, out)
	return out, nil
}

func (s *Service) cacheTrackMetadata(sourceID string, tracks []model.StreamingTrack) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, track := range tracks {
		trackKey := key(sourceID, track.RemoteTrackID)
		if _, exists := s.trackCache[trackKey]; !exists {
			s.trackOrder = append(s.trackOrder, trackKey)
		}
		s.trackCache[trackKey] = track
	}
	for len(s.trackCache) > trackMetadataCapacity && len(s.trackOrder) > 0 {
		oldest := s.trackOrder[0]
		s.trackOrder = s.trackOrder[1:]
		delete(s.trackCache, oldest)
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

func (s *Service) storeImportedSongID(ctx context.Context, sourceID, remoteTrackID, songID, sha256 string) {
	if db, _, err := s.openLibraryDatabase(); err == nil {
		_ = storeIdentity(ctx, db, sourceID, remoteTrackID, songID)
	}
	s.mu.Lock()
	s.identities[key(sourceID, remoteTrackID)] = streamIdentity{SongID: songID, SHA256: sha256}
	s.mu.Unlock()
}

func (s *Service) Browse(ctx context.Context, sourceID string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "liked_tracks", map[string]any{"cursor": cursor})
}
func (s *Service) Search(ctx context.Context, sourceID, query string, cursor *string) (model.StreamingTrackListing, error) {
	return s.trackPage(ctx, sourceID, "search", map[string]any{"query": query, "cursor": cursor})
}

func (s *Service) playlistModel(sourceID string, item pluginPlaylist) model.StreamingPlaylist {
	return model.StreamingPlaylist{SourceID: sourceID, RemoteID: item.ID, Name: item.Name, TrackCount: item.TrackCount, CoverURL: s.artworkURL(sourceID, item.Artwork)}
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
	return model.StreamingPlaylistDetail{SourceID: sourceID, RemoteID: item.ID, Name: item.Name, Tracks: tracks, Description: item.Description, Creator: item.Creator, UpdatedAtMS: item.UpdatedAtMS, TrackCount: item.TrackCount, NextCursor: page.NextCursor, CoverURL: s.artworkURL(sourceID, item.Artwork)}, nil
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
	switch {
	case answer.Lyrics.Format == "ttml" && markup, answer.Lyrics.Format == "lrc" && !markup:
		return answer.Lyrics.Text, nil
	case answer.Lyrics.Format == "ttml" || answer.Lyrics.Format == "lrc":
		return "", errors.New("source returned invalid " + answer.Lyrics.Format + " lyrics")
	default:
		return "", errors.New("source returned unknown lyrics format")
	}
}

const ArtworkScheme = "openkara-artwork"

type artworkEntry struct {
	URL     string
	Headers map[string]string
	MIME    string
	Path    string
}

type ArtworkCache struct {
	mu            sync.Mutex
	dir           string
	capacity      int
	client        *http.Client
	entries       map[string]*artworkEntry
	order         []string
	allowLoopback bool
}

func NewArtworkCache(dir string, capacity int, client *http.Client) *ArtworkCache {
	if capacity <= 0 {
		capacity = 20000
	}
	_ = os.MkdirAll(dir, 0o755)
	cache := &ArtworkCache{dir: dir, capacity: capacity, entries: map[string]*artworkEntry{}}
	if client == nil {
		client = &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				Proxy:                 nil,
				DialContext:           sourcehost.SecureDialContextFunc(cache.allowsLoopback),
				TLSHandshakeTimeout:   15 * time.Second,
				ExpectContinueTimeout: 5 * time.Second,
			},
		}
	}
	cache.client = client
	return cache
}

func (c *ArtworkCache) allowsLoopback() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allowLoopback
}

func artworkKey(sourceID, rawurl string, headers map[string]string) string {
	if headers == nil {
		headers = map[string]string{}
	}
	var identity bytes.Buffer
	encoder := json.NewEncoder(&identity)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode([]any{sourceID, rawurl, headers})
	sum := sha256.Sum256(bytes.TrimSuffix(identity.Bytes(), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

func (c *ArtworkCache) Register(sourceID, rawurl string, headers map[string]string) string {
	k := artworkKey(sourceID, rawurl, headers)
	copied := make(map[string]string, len(headers))
	for name, value := range headers {
		copied[name] = value
	}
	c.mu.Lock()
	if _, ok := c.entries[k]; !ok {
		c.entries[k] = &artworkEntry{URL: rawurl, Headers: copied, Path: filepath.Join(c.dir, k+".img")}
		c.order = append(c.order, k)
		for len(c.order) > c.capacity {
			old := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, old)
			_ = os.Remove(filepath.Join(c.dir, old+".img"))
		}
	}
	c.mu.Unlock()
	return ArtworkScheme + "://" + k
}

func ParseArtworkURL(rawurl string) (string, bool) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Scheme != ArtworkScheme || u.Host == "" {
		return "", false
	}
	return u.Host, true
}

func (c *ArtworkCache) validateArtworkURL(u *url.URL) error {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("invalid artwork resource URL")
	}
	if u.User != nil {
		return errors.New("artwork URL userinfo is not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("artwork URL has no host")
	}
	allowLoopback := c.allowsLoopback()
	blocked := func(ip net.IP) bool {
		return !sourcehost.PublicIP(ip) && !(allowLoopback && ip.IsLoopback())
	}
	var addresses []net.IP
	if ip := net.ParseIP(host); ip != nil {
		addresses = []net.IP{ip}
	} else {
		resolved, err := net.LookupIP(host)
		if err != nil {
			return err
		}
		addresses = resolved
	}
	if len(addresses) == 0 {
		return errors.New("artwork host did not resolve")
	}
	for _, ip := range addresses {
		if blocked(ip) {
			return errors.New("private artwork addresses are not allowed")
		}
	}
	return nil
}

func (c *ArtworkCache) Load(ctx context.Context, artworkURL string) ([]byte, string, error) {
	k, ok := ParseArtworkURL(artworkURL)
	if !ok {
		return nil, "", errors.New("invalid artwork URL")
	}
	c.mu.Lock()
	entry := c.entries[k]
	c.mu.Unlock()
	if entry == nil {
		return nil, "", errors.New("artwork descriptor not found")
	}
	if data, err := os.ReadFile(entry.Path); err == nil {
		if entry.MIME != "" {
			return data, entry.MIME, nil
		}
		return data, http.DetectContentType(data), nil
	}
	u, err := url.Parse(entry.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, "", errors.New("invalid artwork resource URL")
	}
	if err := c.validateArtworkURL(u); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return nil, "", err
	}
	for name, value := range entry.Headers {
		req.Header.Set(name, value)
	}
	client := *c.client
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many artwork redirects")
		}
		if err := c.validateArtworkURL(req.URL); err != nil {
			return err
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, "", errors.New("artwork upstream returned " + res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, "", err
	}
	mime := res.Header.Get("content-type")
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	_ = os.WriteFile(entry.Path, data, 0o600)
	c.mu.Lock()
	if current := c.entries[k]; current != nil {
		current.MIME = mime
	}
	c.mu.Unlock()
	return data, mime, nil
}

func previewExpiry(raw *string) int64 {
	if raw == nil || *raw == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if at, err := time.Parse(layout, *raw); err == nil {
			return at.UnixMilli()
		}
	}
	return 0
}

func (s *Service) Track(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingTrack, error) {
	tracks, err := s.importTracksDetails(ctx, sourceID, []string{remoteTrackID})
	if err != nil {
		return model.StreamingTrack{}, err
	}
	if len(tracks) == 0 {
		return model.StreamingTrack{}, errors.New("source did not return the requested track")
	}
	return tracks[0], nil
}

func (s *Service) Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	if sourceID == "" || remoteTrackID == "" {
		return model.StreamingPreview{}, errors.New("source and remote track are required")
	}
	tracks, err := s.importTracksDetails(ctx, sourceID, []string{remoteTrackID})
	if err != nil {
		return model.StreamingPreview{}, err
	}
	if len(tracks) == 0 {
		return model.StreamingPreview{}, errors.New("source did not return the requested track")
	}
	track := tracks[0]
	resolution, err := s.resolveMediaPurpose(ctx, sourceID, remoteTrackID, "preview")
	if err != nil {
		return model.StreamingPreview{}, err
	}
	if resolution.Kind == "refusal" {
		message := "preview refused"
		if resolution.Refusal != nil && resolution.Refusal.Message != "" {
			message = resolution.Refusal.Message
		}
		return model.StreamingPreview{}, errors.New(message)
	}
	var media *resolvedMedia
	var multitrack *model.ResolvedMultitrack
	if resolution.Kind == "multitrack" {
		if resolution.Container == nil {
			return model.StreamingPreview{}, errInvalidMultitrack
		}
		multitrack = &model.ResolvedMultitrack{Container: *resolution.Container, Stems: append([]model.PreviewStemSpec(nil), resolution.StemSpecs...)}
		if err := validateMultitrack(multitrack, func(rawURL string, headers map[string]string) error {
			return s.validateMediaRequest(sourceID, rawURL, headers)
		}); err != nil {
			return model.StreamingPreview{}, err
		}
	} else {
		if resolution.Kind != "media" || resolution.Media == nil || resolution.Media.URL == "" {
			return model.StreamingPreview{}, fmt.Errorf("source returned unsupported preview resolution %q", resolution.Kind)
		}
		if err := s.validateMediaRequest(sourceID, resolution.Media.URL, resolution.Media.Headers); err != nil {
			return model.StreamingPreview{}, err
		}
		media = resolution.Media
	}
	preview := model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: track.Title, Artist: track.Artist, Headers: map[string]string{}, Multitrack: multitrack}
	if media != nil {
		preview.StreamURL = media.URL
		preview.ExpiresAtMs = previewExpiry(media.ExpiresAt)
	} else {
		preview.ExpiresAtMs = previewExpiry(multitrack.Container.ExpiresAt)
	}
	if track.Album != nil {
		preview.Album = *track.Album
	}
	if track.CoverURL != nil {
		preview.ArtworkURL = *track.CoverURL
	}
	if media != nil {
		for name, value := range media.Headers {
			preview.Headers[name] = value
		}
		if media.DurationMS != nil {
			preview.DurationMs = int64(*media.DurationMS)
		}
	}
	if preview.DurationMs == 0 && multitrack != nil && multitrack.Container.DurationMS != nil {
		preview.DurationMs = int64(*multitrack.Container.DurationMS)
	}
	if preview.DurationMs == 0 && track.DurationMS != nil {
		preview.DurationMs = int64(*track.DurationMS)
	}
	if songID, ok := s.lookupImportedSongID(ctx, sourceID, remoteTrackID); ok {
		preview.LibrarySongID = songID
	}
	return preview, nil
}

func (s *Service) findSong(ctx context.Context, songID string) (model.Song, error) {
	if s.library == nil {
		return model.Song{}, errors.New("library service is not configured")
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

func sourceCapabilityAllows(ctx context.Context, caller any, source model.StreamingSource, capability string) bool {
	if !source.Enabled || source.Manifest == nil || !slices.Contains(source.Manifest.Capabilities, capability) {
		return false
	}
	operation := capability
	if capability == "import" {
		operation = "media.resolve"
	}
	if !slices.Contains(source.Manifest.RequiresAuthentication, operation) {
		return true
	}
	sessions, ok := caller.(sourceSessioner)
	if !ok {
		return false
	}
	session, err := sessions.Session(ctx, source.SourceID)
	return err == nil && session.SignedIn && !session.Expired
}

func lookupPlayableMatch(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string) (model.PlayableMatchTarget, bool, error) {
	var matchSource, matchRemote string
	err := q.QueryRowContext(ctx, `SELECT match_source,match_remote_track_id FROM playable_matches WHERE source=? AND remote_track_id=?`, sourceID, remoteTrackID).Scan(&matchSource, &matchRemote)
	if errors.Is(err, sql.ErrNoRows) {
		return model.PlayableMatchTarget{}, false, nil
	}
	if err != nil {
		return model.PlayableMatchTarget{}, false, err
	}
	return model.PlayableMatchTarget{SourceID: matchSource, RemoteTrackID: matchRemote}, true, nil
}

func (s *Service) FindPlayableMatches(ctx context.Context, sourceID, remoteTrackID string) (model.PlayableMatch, error) {
	if err := ctx.Err(); err != nil {
		return model.PlayableMatch{}, err
	}
	if s.host == nil {
		return model.PlayableMatch{}, errors.New("source host is not configured")
	}
	s.mu.Lock()
	original, ok := s.trackCache[key(sourceID, remoteTrackID)]
	s.mu.Unlock()
	if !ok {
		return model.PlayableMatch{}, errors.New("not_found: the track is no longer available; reload the source listing")
	}
	sources, err := s.host.ListSources(ctx)
	if err != nil {
		return model.PlayableMatch{}, err
	}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return model.PlayableMatch{}, err
	}
	if remembered, ok, err := lookupPlayableMatch(ctx, db, sourceID, remoteTrackID); err != nil {
		return model.PlayableMatch{}, err
	} else if ok {
		for _, source := range sources {
			if source.SourceID == remembered.SourceID && sourceCapabilityAllows(ctx, s.host, source, "import") {
				return model.PlayableMatch{Remembered: &remembered, Candidates: []model.StreamingTrack{}}, nil
			}
		}
	}
	firstArtist, _, _ := strings.Cut(original.Artist, ", ")
	query := strings.TrimSpace(original.Title + " " + firstArtist)
	searchable := []model.StreamingSource{}
	for _, source := range sources {
		if source.SourceID != sourceID && sourceCapabilityAllows(ctx, s.host, source, "search") {
			searchable = append(searchable, source)
		}
	}
	type result struct {
		tracks []model.StreamingTrack
	}
	results := make(chan result, len(searchable))
	var wg sync.WaitGroup
	for _, source := range searchable {
		wg.Add(1)
		go func(sourceID string) {
			defer wg.Done()
			listing, err := s.Search(ctx, sourceID, query, nil)
			if err == nil {
				results <- result{tracks: listing.Tracks}
			}
		}(source.SourceID)
	}
	wg.Wait()
	close(results)
	candidates := []model.StreamingTrack{}
	for result := range results {
		candidates = append(candidates, result.tracks...)
	}
	return model.PlayableMatch{Candidates: rankPlayableCandidates(original, candidates)}, nil
}

func (s *Service) RememberPlayableMatch(ctx context.Context, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if remoteTrackID == "" || matchSourceID == "" || matchRemoteTrackID == "" {
		return errors.New("match subject and target are required")
	}
	if sourceID == matchSourceID {
		return errors.New("a playable match must come from another source")
	}
	target := model.PlayableMatchTarget{SourceID: matchSourceID, RemoteTrackID: matchRemoteTrackID}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return err
	}
	return storePlayableMatch(ctx, db, sourceID, remoteTrackID, target)
}
