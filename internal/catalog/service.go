package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type Hooks struct {
	ImportProgress func(model.StreamingImportEvent)
	ImportComplete func(model.StreamingImportProgress)
	LibraryChanged func(string)
}

func (s *Service) SetHooks(hooks Hooks) { s.hooks = hooks }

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
	hooks        Hooks
	http         *http.Client
	youtubeFetch func(ctx context.Context, url string) (string, error)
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
	if opts.ArtworkRoot == "" {
		opts.ArtworkRoot = filepath.Join(opts.DataRoot, "artwork")
	}
	if err := os.MkdirAll(opts.DataRoot, 0o755); err != nil {
		return nil, err
	}
	s := &Service{
		dataRoot: opts.DataRoot, source: opts.Source, host: opts.Host, library: opts.Library,
		config: opts.Config, http: opts.HTTP, youtubeFetch: opts.YouTubeFetch,
		libraryDBs: map[string]libraryDatabaseHandle{},
		matches:    map[string]model.PlayableMatchTarget{}, identities: map[string]streamIdentity{}, jobs: map[string]*importJob{},
	}
	s.artwork = NewArtworkCache(opts.ArtworkRoot, 20000, opts.HTTP)
	return s, nil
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
	return out, nil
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
	SourceID string
	URL      string
	Headers  map[string]string
	Loaded   bool
	MIME     string
	Path     string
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
	if client == nil {
		client = http.DefaultClient
	}
	_ = os.MkdirAll(dir, 0o755)
	return &ArtworkCache{dir: dir, capacity: capacity, client: client, entries: map[string]*artworkEntry{}}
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

func (c *ArtworkCache) SetAllowLoopbackForTesting(allow bool) {
	c.mu.Lock()
	c.allowLoopback = allow
	c.mu.Unlock()
}

func (c *ArtworkCache) Register(sourceID, rawurl string, headers map[string]string) string {
	k := artworkKey(sourceID, rawurl, headers)
	copied := map[string]string{}
	for name, value := range headers {
		copied[name] = value
	}
	c.mu.Lock()
	if _, ok := c.entries[k]; !ok {
		c.entries[k] = &artworkEntry{SourceID: sourceID, URL: rawurl, Headers: copied, Path: filepath.Join(c.dir, k+".img")}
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
	host := u.Hostname()
	if host == "" {
		return errors.New("artwork URL has no host")
	}
	c.mu.Lock()
	allowLoopback := c.allowLoopback
	c.mu.Unlock()
	blocked := func(ip net.IP) bool {
		private := ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
		return private && !(allowLoopback && ip.IsLoopback())
	}
	if ip := net.ParseIP(host); ip != nil {
		if blocked(ip) {
			return errors.New("private artwork addresses are not allowed")
		}
		return nil
	}
	addresses, err := net.LookupIP(host)
	if err != nil {
		return err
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
		mime := entry.MIME
		if mime == "" {
			mime = http.DetectContentType(data)
		}
		return data, mime, nil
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
		current.Loaded, current.MIME = true, mime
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
	if resolution.Kind != "media" || resolution.Media == nil || resolution.Media.URL == "" {
		return model.StreamingPreview{}, fmt.Errorf("source returned unsupported preview resolution %q", resolution.Kind)
	}
	media := resolution.Media
	preview := model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: track.Title, Artist: track.Artist, StreamURL: media.URL, Headers: map[string]string{}, ExpiresAtMs: previewExpiry(media.ExpiresAt)}
	if track.Album != nil {
		preview.Album = *track.Album
	}
	if track.CoverURL != nil {
		preview.ArtworkURL = *track.CoverURL
	}
	for name, value := range media.Headers {
		preview.Headers[name] = value
	}
	if media.DurationMS != nil {
		preview.DurationMs = int64(*media.DurationMS)
	} else if track.DurationMS != nil {
		preview.DurationMs = int64(*track.DurationMS)
	}
	if songID, ok := s.lookupImportedSongID(ctx, sourceID, remoteTrackID); ok {
		preview.LibrarySongID = songID
	}
	return preview, nil
}

func normalized(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func matchScore(song model.Song, track model.StreamingTrack) int {
	score := 0
	title, artist := "", ""
	if song.Title != nil {
		title = *song.Title
	}
	if song.Artist != nil {
		artist = *song.Artist
	}
	nt, nc := normalized(title), normalized(track.Title)
	if nt != "" && nt == nc {
		score += 70
	} else if nt != "" && (strings.Contains(nc, nt) || strings.Contains(nt, nc)) {
		score += 35
	}
	na, ta := normalized(artist), normalized(track.Artist)
	if na != "" && na == ta {
		score += 30
	} else if na != "" && ta != "" && (strings.Contains(ta, na) || strings.Contains(na, ta)) {
		score += 15
	}
	if song.DurationMS > 0 && track.DurationMS != nil {
		diff := song.DurationMS - int64(*track.DurationMS)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 1500 {
			score += 10
		} else if diff <= 5000 {
			score += 4
		}
	}
	return score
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

func (s *Service) ResolveMatch(ctx context.Context, songID string) (model.PlayableMatch, error) {
	song, err := s.findSong(ctx, songID)
	if err != nil {
		return model.PlayableMatch{}, err
	}
	result := model.PlayableMatch{Candidates: []model.StreamingTrack{}}
	if remembered, ok := s.lookupRememberedPlayableMatch(ctx, songID); ok {
		copy := remembered
		result.Remembered = &copy
	}
	if s.host == nil {
		return result, nil
	}
	sources, err := s.host.ListSources(ctx)
	if err != nil {
		return result, err
	}
	query := ""
	if song.Title != nil {
		query = *song.Title
	}
	if song.Artist != nil && *song.Artist != "" {
		query += " " + *song.Artist
	}
	for _, source := range sources {
		if !source.Enabled || source.State == model.SourceDisabled {
			continue
		}
		listing, err := s.Search(ctx, source.SourceID, query, nil)
		if err != nil {
			continue
		}
		for _, track := range listing.Tracks {
			if track.Refusal == nil && matchScore(song, track) >= 70 {
				result.Candidates = append(result.Candidates, track)
			}
		}
	}
	sort.SliceStable(result.Candidates, func(i, j int) bool {
		return matchScore(song, result.Candidates[i]) > matchScore(song, result.Candidates[j])
	})
	if len(result.Candidates) > 8 {
		result.Candidates = result.Candidates[:8]
	}
	return result, nil
}

func playableMatchKey(sourceID, remoteTrackID string) string {
	if sourceID == "" || sourceID == "library" {
		return remoteTrackID
	}
	return key(sourceID, remoteTrackID)
}

func matchSubjectParts(key string) (string, string) {
	if parts := strings.SplitN(key, "\x00", 2); len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "library", key
}

func (s *Service) lookupRememberedPlayableMatch(ctx context.Context, subjectKey string) (model.PlayableMatchTarget, bool) {
	sourceID, remoteID := matchSubjectParts(subjectKey)
	if db, _, err := s.openLibraryDatabase(); err == nil {
		if target, ok, lookupErr := lookupPlayableMatch(ctx, db, sourceID, remoteID); lookupErr == nil {
			return target, ok
		}
	}
	s.mu.Lock()
	target, ok := s.matches[subjectKey]
	s.mu.Unlock()
	return target, ok
}

func (s *Service) storeRememberedPlayableMatch(ctx context.Context, subjectKey string, target model.PlayableMatchTarget) {
	sourceID, remoteID := matchSubjectParts(subjectKey)
	if db, _, err := s.openLibraryDatabase(); err == nil {
		_ = storePlayableMatch(ctx, db, sourceID, remoteID, target)
	}
	s.mu.Lock()
	s.matches[subjectKey] = target
	s.mu.Unlock()
}

func (s *Service) RememberPlayableMatch(ctx context.Context, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if remoteTrackID == "" || matchSourceID == "" || matchRemoteTrackID == "" {
		return errors.New("match subject and target are required")
	}
	s.storeRememberedPlayableMatch(ctx, playableMatchKey(sourceID, remoteTrackID), model.PlayableMatchTarget{SourceID: matchSourceID, RemoteTrackID: matchRemoteTrackID})
	return nil
}

func (s *Service) RememberPlayableMatchForSong(ctx context.Context, songID, sourceID, remoteTrackID string) error {
	return s.RememberPlayableMatch(ctx, "library", songID, sourceID, remoteTrackID)
}
