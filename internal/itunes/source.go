package itunes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

const (
	SourceID          = "itunes"
	BackendName       = "itunes"
	credentialService = "openkara-itunes"
	credentialAccount = "default"
	localCacheTTL     = 15 * time.Second
	pageLimit         = 100
)

type Options struct {
	Config        *config.Manager
	Credentials   credentials.Store
	HTTPClient    *http.Client
	AllowLoopback bool
	WebBaseURL    string
	APIBaseURL    string
	AMPBaseURL    string
	PlaybackURL   string
}

// Source implements both sourcehost.BuiltinSource and nativemedia.Backend for
// unencrypted local iTunes/Music.app libraries and optional unencrypted iCloud
// Music Library assets.
type Source struct {
	cfg           *config.Manager
	creds         credentials.Store
	httpClient    *http.Client
	allowLoopback bool
	webBase       string
	apiBase       string
	ampBase       string
	playbackURL   string

	mu          sync.Mutex
	enabled     bool
	local       *LocalLibrary
	localLoaded time.Time
	localIndex  map[string]LocalTrack
	cloud       *cloudSession
	challenges  map[string]time.Time
	devToken    string
	devTokenExp int64
}

func New(opts Options) *Source {
	client := opts.HTTPClient
	if client == nil {
		client = sourcehost.NewMediaHTTPClient(nil, false, opts.AllowLoopback)
	}
	if opts.Credentials == nil {
		opts.Credentials = credentials.NewMemoryStore()
	}
	webBase := opts.WebBaseURL
	if webBase == "" {
		webBase = defaultWebBase
	}
	apiBase := opts.APIBaseURL
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	ampBase := opts.AMPBaseURL
	if ampBase == "" {
		ampBase = defaultAMPBase
	}
	playbackURL := opts.PlaybackURL
	if playbackURL == "" {
		playbackURL = defaultPlaybackURL
	}
	enabled := false
	if opts.Config != nil {
		c := opts.Config.Config()
		enabled = c.EffectiveITunesSourceEnabled()
	}
	s := &Source{
		cfg:           opts.Config,
		creds:         opts.Credentials,
		httpClient:    client,
		allowLoopback: opts.AllowLoopback,
		webBase:       webBase,
		apiBase:       apiBase,
		ampBase:       ampBase,
		playbackURL:   playbackURL,
		enabled:       enabled,
		localIndex:    map[string]LocalTrack{},
		challenges:    map[string]time.Time{},
	}
	s.restoreStoredCloudSession()
	return s
}

func (s *Source) SourceID() string { return SourceID }
func (s *Source) Name() string     { return BackendName }

func (s *Source) isEnabled() bool {
	if s.cfg != nil {
		c := s.cfg.Config()
		return c.EffectiveITunesSourceEnabled()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *Source) SetEnabled(_ context.Context, enabled bool) error {
	if s.cfg != nil {
		if err := s.cfg.Update(func(c *config.AppConfig) {
			c.ITunesSourceEnabled = &enabled
		}); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.enabled = enabled
	s.local = nil
	s.mu.Unlock()
	return nil
}

func (s *Source) manifest() model.SourceManifest {
	return model.SourceManifest{
		ManifestVersion:    1,
		SourceID:           SourceID,
		PackageID:          "org.openkara.builtin.itunes",
		Publisher:          "org.openkara",
		Version:            "1.0.0",
		MinimumHostVersion: "0.34.0",
		Protocol:           model.ProtocolDeclaration{Majors: []uint32{2}, Minor: 5},
		Runtime:            model.RuntimeRequirement{Kind: "builtin", Major: 1},
		Name:               "iTunes Library",
		Description:        "Browse, play, and import unencrypted songs from your local iTunes / Music library and iCloud Music Library.",
		License:            "AGPL-3.0-only",
		Capabilities: []string{
			"search",
			"liked_tracks",
			"playlists",
			"playlist_tracks",
			"track_details",
			"preview",
			"import",
			"lyrics",
			"native_media:itunes",
		},
		Authentication: map[string]any{
			"flow":        "web",
			"sign_in_url": s.webBase + "/",
			"navigation_origins": []string{
				"https://music.apple.com",
				"https://authorize.music.apple.com",
				"https://appleid.apple.com",
				"https://account.apple.com",
				"https://idmsa.apple.com",
			},
			"cookie_names": []string{"media-user-token"},
		},
		RequiresAuthentication: []string{},
		ResourceOrigins: []string{
			"https://is1-ssl.mzstatic.com",
			"https://is2-ssl.mzstatic.com",
			"https://is3-ssl.mzstatic.com",
			"https://is4-ssl.mzstatic.com",
			"https://is5-ssl.mzstatic.com",
		},
		MediaOrigins: []string{},
	}
}

func (s *Source) Descriptor(_ context.Context) model.StreamingSource {
	enabled := s.isEnabled()
	manifest := s.manifest()
	ver := manifest.Version
	state := model.SourceDisabled
	if enabled {
		state = model.SourceReady
	}
	return model.StreamingSource{
		SourceID:         SourceID,
		OwnerBinding:     "builtin:itunes",
		Name:             manifest.Name,
		Description:      manifest.Description,
		License:          manifest.License,
		InstalledVersion: &ver,
		Enabled:          enabled,
		Loaded:           enabled,
		Running:          enabled,
		State:            state,
		Manifest:         &manifest,
		Capabilities: model.SourceCapabilities{
			SignIn: true,
			Browse: true,
			Import: true,
		},
		BuiltIn: true,
	}
}

func (s *Source) restoreStoredCloudSession() {
	if s.creds == nil {
		return
	}
	raw, err := s.creds.Get(credentialService, credentialAccount)
	if err != nil || raw == "" {
		return
	}
	var saved cloudSession
	if err := json.Unmarshal([]byte(raw), &saved); err == nil && saved.Token != "" {
		s.mu.Lock()
		s.cloud = &saved
		s.mu.Unlock()
	}
}

func (s *Source) currentCloudSession() *cloudSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cloud == nil {
		return nil
	}
	cp := *s.cloud
	return &cp
}

func (s *Source) Session(ctx context.Context) (model.StreamingSession, error) {
	if !s.isEnabled() {
		return model.StreamingSession{SourceID: SourceID}, nil
	}
	cred := s.currentCloudSession()
	if cred == nil || cred.Token == "" {
		return model.StreamingSession{SourceID: SourceID}, nil
	}
	name := cred.DisplayName
	if name == "" {
		name = "iCloud Music Library"
	}
	return model.StreamingSession{
		SourceID:    SourceID,
		SignedIn:    true,
		AccountID:   cred.AccountID,
		DisplayName: &name,
	}, nil
}

func (s *Source) BeginSignIn(_ context.Context) (model.SignInChallenge, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return model.SignInChallenge{}, err
	}
	id := hex.EncodeToString(raw[:])
	expires := time.Now().Add(10 * time.Minute)
	s.mu.Lock()
	s.challenges[id] = expires
	s.mu.Unlock()
	return model.SignInChallenge{
		SourceID:  SourceID,
		Challenge: id,
		ExpiresAt: expires.UTC().Format(time.RFC3339),
		Kind:      model.SignInChallengeWebview,
	}, nil
}

func (s *Source) CompleteWebSignIn(ctx context.Context, challengeID string, cookies map[string]string) (model.StreamingSession, error) {
	s.mu.Lock()
	exp, ok := s.challenges[challengeID]
	if ok {
		delete(s.challenges, challengeID)
	}
	s.mu.Unlock()
	if !ok || time.Now().After(exp) {
		return model.StreamingSession{}, sourcehost.ErrSignInChallengeExpired
	}
	token := cookies["media-user-token"]
	if token == "" {
		token = cookies["music-user-token"]
	}
	verified, err := s.verifyAppleToken(ctx, token)
	if err != nil {
		return model.StreamingSession{}, err
	}
	encoded, err := json.Marshal(verified)
	if err != nil {
		return model.StreamingSession{}, err
	}
	if err := s.creds.Set(credentialService, credentialAccount, string(encoded)); err != nil {
		return model.StreamingSession{}, err
	}
	s.mu.Lock()
	s.cloud = verified
	s.mu.Unlock()
	name := verified.DisplayName
	return model.StreamingSession{
		SourceID:    SourceID,
		SignedIn:    true,
		AccountID:   verified.AccountID,
		DisplayName: &name,
	}, nil
}

func (s *Source) CancelSignIn(_ context.Context, challengeID string) error {
	s.mu.Lock()
	delete(s.challenges, challengeID)
	s.mu.Unlock()
	return nil
}

func (s *Source) SignOut(_ context.Context) error {
	s.mu.Lock()
	s.cloud = nil
	s.mu.Unlock()
	if s.creds != nil {
		_ = s.creds.Delete(credentialService, credentialAccount)
	}
	return nil
}

func (s *Source) ensureLocalLibrary(ctx context.Context) (*LocalLibrary, error) {
	s.mu.Lock()
	if s.local != nil && time.Since(s.localLoaded) < localCacheTTL {
		lib := s.local
		s.mu.Unlock()
		return lib, nil
	}
	s.mu.Unlock()

	customPath := ""
	if s.cfg != nil {
		c := s.cfg.Config()
		if c.ITunesLibraryPath != nil {
			customPath = *c.ITunesLibraryPath
		}
	}
	lib, err := loadLocalLibrary(ctx, customPath)
	if err != nil {
		return nil, err
	}
	if lib == nil {
		lib = &LocalLibrary{}
	}
	idx := make(map[string]LocalTrack, len(lib.Tracks))
	for _, tr := range lib.Tracks {
		idx[tr.ID] = tr
	}
	s.mu.Lock()
	s.local = lib
	s.localIndex = idx
	s.localLoaded = time.Now()
	s.mu.Unlock()
	return lib, nil
}

func localTrackToWire(tr LocalTrack) map[string]any {
	artists := []string{}
	if tr.Artist != "" {
		artists = []string{tr.Artist}
	}
	var album any
	if tr.Album != "" {
		album = tr.Album
	}
	var duration any
	if tr.DurationMS > 0 {
		duration = tr.DurationMS
	}
	item := map[string]any{
		"id":          "local:" + tr.ID,
		"title":       tr.Title,
		"artists":     artists,
		"album":       album,
		"duration_ms": duration,
		"artwork":     nil,
		"refusal":     nil,
		"identities": []map[string]any{
			{"kind": "library", "value": tr.ID},
		},
		"extensions": map[string]any{
			"org.openkara.itunes": map[string]any{
				"origin":    "local",
				"extension": tr.Extension,
			},
		},
	}
	if tr.Year > 0 {
		item["release_year"] = tr.Year
	}
	return item
}

func appleArtworkResource(urlTemplate string) map[string]any {
	if urlTemplate == "" {
		return nil
	}
	resolved := strings.NewReplacer("{w}", "600", "{h}", "600", "{c}", "bb", "{f}", "jpg").Replace(urlTemplate)
	if !strings.HasPrefix(resolved, "https://") {
		return nil
	}
	return map[string]any{"url": resolved, "headers": map[string]string{}, "expires_at": nil}
}

func catalogIDForAppleObject(obj appleMediaObject) string {
	if obj.Attributes.PlayParams != nil {
		if obj.Attributes.PlayParams.CatalogID != "" {
			return obj.Attributes.PlayParams.CatalogID
		}
		if obj.Attributes.PlayParams.GlobalID != "" {
			return obj.Attributes.PlayParams.GlobalID
		}
	}
	for _, rel := range obj.Relationships.Catalog.Data {
		if rel.Type == "songs" && rel.ID != "" {
			return rel.ID
		}
	}
	return ""
}

func cloudTrackToWire(obj appleMediaObject, cred *cloudSession) map[string]any {
	artists := []string{}
	if obj.Attributes.ArtistName != "" {
		artists = []string{obj.Attributes.ArtistName}
	}
	var album any
	if obj.Attributes.AlbumName != "" {
		album = obj.Attributes.AlbumName
	}
	var duration any
	if obj.Attributes.DurationInMillis > 0 {
		duration = obj.Attributes.DurationInMillis
	}
	var artwork any
	if obj.Attributes.Artwork != nil {
		artwork = appleArtworkResource(obj.Attributes.Artwork.URL)
	}
	identities := []map[string]any{
		{"kind": "library", "value": obj.ID, "account_id": cred.AccountID},
	}
	ext := map[string]any{"origin": "icloud", "library_id": obj.ID}
	if catID := catalogIDForAppleObject(obj); catID != "" {
		identities = append(identities, map[string]any{"kind": "catalog", "value": catID, "storefront": cred.Storefront})
		ext["catalog_id"] = catID
	}
	if obj.Attributes.ISRC != "" {
		identities = append(identities, map[string]any{"kind": "isrc", "value": obj.Attributes.ISRC})
	}
	item := map[string]any{
		"id":          "cloud:" + cred.Storefront + "-" + obj.ID,
		"account_id":  cred.AccountID,
		"title":       obj.Attributes.Name,
		"artists":     artists,
		"album":       album,
		"duration_ms": duration,
		"artwork":     artwork,
		"refusal":     nil,
		"identities":  identities,
		"extensions":  map[string]any{"org.openkara.itunes": ext},
	}
	if obj.Attributes.ISRC != "" {
		item["isrc"] = obj.Attributes.ISRC
	}
	if len(obj.Attributes.ReleaseDate) >= 4 {
		if year, err := strconv.Atoi(obj.Attributes.ReleaseDate[:4]); err == nil && year > 0 {
			item["release_year"] = year
		}
	}
	if obj.Attributes.InFavorites != nil {
		item["liked"] = *obj.Attributes.InFavorites
	}
	return item
}

func (s *Source) Call(ctx context.Context, method string, params any, out any) error {
	if !s.isEnabled() {
		return errors.New("iTunes Library is disabled")
	}
	var req map[string]any
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		_ = json.Unmarshal(raw, &req)
	}
	if req == nil {
		req = map[string]any{}
	}

	var result any
	var err error
	switch method {
	case "liked_tracks":
		result, err = s.handleBrowse(ctx, strVal(req["cursor"]))
	case "search":
		result, err = s.handleSearch(ctx, strVal(req["query"]), strVal(req["cursor"]))
	case "playlists":
		result, err = s.handlePlaylists(ctx, strVal(req["cursor"]))
	case "playlist.tracks":
		result, err = s.handlePlaylistTracks(ctx, strVal(req["playlist_id"]), strVal(req["cursor"]))
	case "tracks.get":
		var ids []string
		if rawIDs, ok := req["track_ids"].([]any); ok {
			for _, id := range rawIDs {
				if text := strVal(id); text != "" {
					ids = append(ids, text)
				}
			}
		}
		result, err = s.handleTracksGet(ctx, ids)
	case "media.resolve":
		result, err = s.handleMediaResolve(ctx, strVal(req["track_id"]), strVal(req["purpose"]), strVal(req["quality"]))
	case "lyrics.get":
		result, err = s.handleLyricsGet(ctx, strVal(req["track_id"]), strVal(req["language"]))
	default:
		return fmt.Errorf("itunes: unsupported operation %q", method)
	}
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}

func paginateLocal(tracks []LocalTrack, offset int) ([]map[string]any, *string) {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(tracks) {
		return []map[string]any{}, nil
	}
	end := min(offset+pageLimit, len(tracks))
	items := make([]map[string]any, 0, end-offset)
	for _, tr := range tracks[offset:end] {
		items = append(items, localTrackToWire(tr))
	}
	var nextCursor *string
	if end < len(tracks) {
		c := "local:" + strconv.Itoa(end)
		nextCursor = &c
	}
	return items, nextCursor
}

func (s *Source) fetchCloudLibrarySongs(ctx context.Context, cred *cloudSession, offset int) ([]map[string]any, *string, error) {
	q := url.Values{"limit": {"50"}, "include": {"catalog"}}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var page struct {
		Data []appleMediaObject `json:"data"`
		Next string             `json:"next"`
	}
	if err := s.appleAPI(ctx, s.apiBase, "me/library/songs", q, cred, false, &page); err != nil {
		return nil, nil, err
	}
	items := make([]map[string]any, 0, len(page.Data))
	for _, obj := range page.Data {
		if obj.Attributes.Name == "" {
			continue
		}
		items = append(items, cloudTrackToWire(obj, cred))
	}
	var nextCursor *string
	if page.Next != "" {
		next := "cloud:" + strconv.Itoa(offset+len(page.Data))
		nextCursor = &next
	}
	return items, nextCursor, nil
}

func (s *Source) handleBrowse(ctx context.Context, cursor string) (map[string]any, error) {
	cred := s.currentCloudSession()
	if strings.HasPrefix(cursor, "cloud:") {
		if cred == nil {
			return map[string]any{"items": []any{}, "next_cursor": nil}, nil
		}
		off, _ := strconv.Atoi(strings.TrimPrefix(cursor, "cloud:"))
		items, next, err := s.fetchCloudLibrarySongs(ctx, cred, off)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": items, "next_cursor": next}, nil
	}
	lib, err := s.ensureLocalLibrary(ctx)
	if err != nil {
		return nil, err
	}
	off := 0
	if strings.HasPrefix(cursor, "local:") {
		off, _ = strconv.Atoi(strings.TrimPrefix(cursor, "local:"))
	}
	items, next := paginateLocal(lib.Tracks, off)
	if next == nil && cred != nil {
		if len(items) == 0 {
			cloudItems, cloudNext, cloudErr := s.fetchCloudLibrarySongs(ctx, cred, 0)
			if cloudErr == nil {
				return map[string]any{"items": cloudItems, "next_cursor": cloudNext}, nil
			}
		} else {
			c := "cloud:0"
			next = &c
		}
	}
	return map[string]any{"items": items, "next_cursor": next}, nil
}

func (s *Source) handleSearch(ctx context.Context, query, _ string) (map[string]any, error) {
	term := strings.ToLower(strings.TrimSpace(query))
	if term == "" {
		return map[string]any{"items": []any{}, "next_cursor": nil}, nil
	}
	lib, err := s.ensureLocalLibrary(ctx)
	if err != nil {
		return nil, err
	}
	var items []map[string]any
	for _, tr := range lib.Tracks {
		hay := strings.ToLower(tr.Title + "\n" + tr.Artist + "\n" + tr.Album)
		if strings.Contains(hay, term) {
			items = append(items, localTrackToWire(tr))
			if len(items) >= pageLimit {
				break
			}
		}
	}
	if cred := s.currentCloudSession(); cred != nil && len(items) < pageLimit {
		q := url.Values{"term": {query}, "types": {"library-songs"}, "limit": {"25"}}
		var resp struct {
			Results struct {
				LibrarySongs struct {
					Data []appleMediaObject `json:"data"`
				} `json:"library-songs"`
			} `json:"results"`
		}
		if err := s.appleAPI(ctx, s.apiBase, "me/library/search", q, cred, false, &resp); err == nil {
			for _, obj := range resp.Results.LibrarySongs.Data {
				if obj.Attributes.Name != "" {
					items = append(items, cloudTrackToWire(obj, cred))
				}
			}
		}
	}
	return map[string]any{"items": items, "next_cursor": nil}, nil
}

func (s *Source) handlePlaylists(ctx context.Context, _ string) (map[string]any, error) {
	lib, err := s.ensureLocalLibrary(ctx)
	if err != nil {
		return nil, err
	}
	var items []map[string]any
	if len(lib.Tracks) > 0 {
		items = append(items, map[string]any{
			"id":          "local:all",
			"name":        "Local iTunes Library",
			"description": "Unencrypted local audio files",
			"artwork":     nil,
			"track_count": len(lib.Tracks),
			"section":     "personal",
		})
	}
	for _, pl := range lib.Playlists {
		items = append(items, map[string]any{
			"id":          "local:pl:" + pl.ID,
			"name":        pl.Name,
			"description": nil,
			"artwork":     nil,
			"track_count": len(pl.TrackIDs),
			"section":     "personal",
		})
	}
	if cred := s.currentCloudSession(); cred != nil {
		items = append(items, map[string]any{
			"id":          "icloud:all",
			"name":        "iCloud Music Library",
			"description": "Unencrypted uploads and DRM-free matches",
			"artwork":     nil,
			"track_count": nil,
			"section":     "personal",
		})
		var resp struct {
			Data []appleMediaObject `json:"data"`
		}
		if err := s.appleAPI(ctx, s.apiBase, "me/library/playlists", url.Values{"limit": {"50"}}, cred, false, &resp); err == nil {
			for _, pl := range resp.Data {
				if pl.Attributes.Name == "" {
					continue
				}
				var art any
				if pl.Attributes.Artwork != nil {
					art = appleArtworkResource(pl.Attributes.Artwork.URL)
				}
				items = append(items, map[string]any{
					"id":          "icloud:pl:" + pl.ID,
					"name":        pl.Attributes.Name,
					"description": nil,
					"artwork":     art,
					"track_count": pl.Attributes.TrackCount,
					"section":     "personal",
				})
			}
		}
	}
	return map[string]any{"items": items, "next_cursor": nil}, nil
}

func (s *Source) handlePlaylistTracks(ctx context.Context, playlistID, cursor string) (map[string]any, error) {
	if playlistID == "local:all" {
		lib, err := s.ensureLocalLibrary(ctx)
		if err != nil {
			return nil, err
		}
		off := 0
		if strings.HasPrefix(cursor, "local:") {
			off, _ = strconv.Atoi(strings.TrimPrefix(cursor, "local:"))
		}
		items, next := paginateLocal(lib.Tracks, off)
		return map[string]any{
			"playlist": map[string]any{
				"id":          "local:all",
				"name":        "Local iTunes Library",
				"track_count": len(lib.Tracks),
				"section":     "personal",
			},
			"items":       items,
			"next_cursor": next,
		}, nil
	}
	if strings.HasPrefix(playlistID, "local:pl:") {
		lib, err := s.ensureLocalLibrary(ctx)
		if err != nil {
			return nil, err
		}
		targetID := strings.TrimPrefix(playlistID, "local:pl:")
		var found *LocalPlaylist
		for i := range lib.Playlists {
			if lib.Playlists[i].ID == targetID {
				found = &lib.Playlists[i]
				break
			}
		}
		if found == nil {
			return nil, errors.New("itunes: playlist not found")
		}
		s.mu.Lock()
		idx := s.localIndex
		s.mu.Unlock()
		tracks := make([]LocalTrack, 0, len(found.TrackIDs))
		for _, id := range found.TrackIDs {
			if tr, ok := idx[id]; ok {
				tracks = append(tracks, tr)
			}
		}
		off := 0
		if strings.HasPrefix(cursor, "local:") {
			off, _ = strconv.Atoi(strings.TrimPrefix(cursor, "local:"))
		}
		items, next := paginateLocal(tracks, off)
		return map[string]any{
			"playlist": map[string]any{
				"id":          playlistID,
				"name":        found.Name,
				"track_count": len(tracks),
				"section":     "personal",
			},
			"items":       items,
			"next_cursor": next,
		}, nil
	}
	if playlistID == "icloud:all" {
		cred := s.currentCloudSession()
		if cred == nil {
			return nil, errors.New("itunes: sign in required")
		}
		off := 0
		if strings.HasPrefix(cursor, "cloud:") {
			off, _ = strconv.Atoi(strings.TrimPrefix(cursor, "cloud:"))
		}
		items, next, err := s.fetchCloudLibrarySongs(ctx, cred, off)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"playlist":    map[string]any{"id": "icloud:all", "name": "iCloud Music Library", "section": "personal"},
			"items":       items,
			"next_cursor": next,
		}, nil
	}
	if strings.HasPrefix(playlistID, "icloud:pl:") {
		cred := s.currentCloudSession()
		if cred == nil {
			return nil, errors.New("itunes: sign in required")
		}
		plID := strings.TrimPrefix(playlistID, "icloud:pl:")
		q := url.Values{"limit": {"100"}, "include[library-songs]": {"catalog"}}
		if cursor != "" {
			q.Set("offset", cursor)
		}
		var page struct {
			Data []appleMediaObject `json:"data"`
			Next string             `json:"next"`
		}
		if err := s.appleAPI(ctx, s.apiBase, "me/library/playlists/"+url.PathEscape(plID)+"/tracks", q, cred, false, &page); err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(page.Data))
		for _, obj := range page.Data {
			if obj.Attributes.Name != "" {
				items = append(items, cloudTrackToWire(obj, cred))
			}
		}
		var nextCursor *string
		if page.Next != "" {
			off, _ := strconv.Atoi(cursor)
			n := strconv.Itoa(off + len(page.Data))
			nextCursor = &n
		}
		return map[string]any{
			"playlist":    map[string]any{"id": playlistID, "name": "iCloud Playlist", "section": "personal"},
			"items":       items,
			"next_cursor": nextCursor,
		}, nil
	}
	return nil, errors.New("itunes: unknown playlist")
}

func (s *Source) handleTracksGet(ctx context.Context, ids []string) (map[string]any, error) {
	lib, err := s.ensureLocalLibrary(ctx)
	if err != nil {
		return nil, err
	}
	_ = lib
	s.mu.Lock()
	idx := s.localIndex
	s.mu.Unlock()

	var items []map[string]any
	var missing []string
	var cloudIDs []string
	cloudReqByLibID := map[string]string{}

	for _, id := range ids {
		if strings.HasPrefix(id, "local:") {
			if tr, ok := idx[strings.TrimPrefix(id, "local:")]; ok {
				items = append(items, localTrackToWire(tr))
			} else {
				missing = append(missing, id)
			}
			continue
		}
		if strings.HasPrefix(id, "cloud:") {
			rest := strings.TrimPrefix(id, "cloud:")
			if _, libID, ok := strings.Cut(rest, "-"); ok && libID != "" {
				cloudIDs = append(cloudIDs, libID)
				cloudReqByLibID[libID] = id
				continue
			}
		}
		missing = append(missing, id)
	}

	if len(cloudIDs) > 0 {
		cred := s.currentCloudSession()
		if cred != nil {
			q := url.Values{"ids": {strings.Join(cloudIDs, ",")}, "include": {"catalog"}}
			var resp struct {
				Data []appleMediaObject `json:"data"`
			}
			foundCloud := map[string]bool{}
			if err := s.appleAPI(ctx, s.apiBase, "me/library/songs", q, cred, false, &resp); err == nil {
				for _, obj := range resp.Data {
					items = append(items, cloudTrackToWire(obj, cred))
					foundCloud[obj.ID] = true
				}
			}
			for _, libID := range cloudIDs {
				if !foundCloud[libID] {
					missing = append(missing, cloudReqByLibID[libID])
				}
			}
		} else {
			for _, libID := range cloudIDs {
				missing = append(missing, cloudReqByLibID[libID])
			}
		}
	}
	return map[string]any{"items": items, "missing_ids": missing}, nil
}

func (s *Source) handleMediaResolve(ctx context.Context, trackID, purpose, quality string) (map[string]any, error) {
	if purpose != "preview" && purpose != "import" && purpose != "offline" {
		return nil, errors.New("itunes: unsupported purpose")
	}
	if strings.HasPrefix(trackID, "local:") {
		if _, err := s.ensureLocalLibrary(ctx); err != nil {
			return nil, err
		}
		localID := strings.TrimPrefix(trackID, "local:")
		s.mu.Lock()
		tr, ok := s.localIndex[localID]
		s.mu.Unlock()
		if !ok {
			return map[string]any{"kind": "refusal", "refusal": map[string]any{"reason": "unavailable", "message": "This local iTunes track is no longer available."}}, nil
		}
		if _, statErr := os.Stat(tr.FilePath); statErr != nil {
			return map[string]any{"kind": "refusal", "refusal": map[string]any{"reason": "unavailable", "message": "The local audio file for this iTunes track could not be found."}}, nil
		}
		info := supportedLocalExtensions[tr.Extension]
		media := map[string]any{
			"backend":        BackendName,
			"ref":            "local:" + localID,
			"content_type":   info.contentType,
			"file_extension": tr.Extension,
			"codec":          info.codec,
		}
		if tr.DurationMS > 0 {
			media["duration_ms"] = tr.DurationMS
		}
		if tr.SizeBytes > 0 {
			media["size_bytes"] = tr.SizeBytes
		}
		if quality != "" {
			media["quality"] = quality
		}
		return map[string]any{"kind": "media", "media": media}, nil
	}
	if strings.HasPrefix(trackID, "cloud:") {
		cred := s.currentCloudSession()
		if cred == nil {
			return map[string]any{"kind": "refusal", "refusal": map[string]any{"reason": "sign_in_required", "message": "Sign in to iCloud Music Library to play this track."}}, nil
		}
		rest := strings.TrimPrefix(trackID, "cloud:")
		_, libID, ok := strings.Cut(rest, "-")
		if !ok || libID == "" {
			return map[string]any{"kind": "refusal", "refusal": map[string]any{"reason": "unavailable", "message": "Invalid iCloud track ID."}}, nil
		}
		media := map[string]any{
			"backend":        BackendName,
			"ref":            "cloud:" + libID,
			"account_id":     cred.AccountID,
			"content_type":   "audio/mp4",
			"file_extension": "m4a",
			"codec":          "aac",
		}
		if quality != "" {
			media["quality"] = quality
		}
		return map[string]any{"kind": "media", "media": media}, nil
	}
	return map[string]any{"kind": "refusal", "refusal": map[string]any{"reason": "unavailable", "message": "Unsupported iTunes track ID."}}, nil
}

func (s *Source) handleLyricsGet(ctx context.Context, trackID, language string) (map[string]any, error) {
	if strings.HasPrefix(trackID, "local:") {
		if _, err := s.ensureLocalLibrary(ctx); err != nil {
			return nil, err
		}
		s.mu.Lock()
		tr, ok := s.localIndex[strings.TrimPrefix(trackID, "local:")]
		s.mu.Unlock()
		if !ok {
			return map[string]any{"lyrics": nil}, nil
		}
		if lyr := readLocalLyrics(tr); lyr != nil {
			return map[string]any{"lyrics": lyr}, nil
		}
		return map[string]any{"lyrics": nil}, nil
	}
	if strings.HasPrefix(trackID, "cloud:") {
		cred := s.currentCloudSession()
		if cred == nil {
			return map[string]any{"lyrics": nil}, nil
		}
		rest := strings.TrimPrefix(trackID, "cloud:")
		storefront, libID, ok := strings.Cut(rest, "-")
		if !ok || libID == "" {
			return map[string]any{"lyrics": nil}, nil
		}
		var songResp struct {
			Data []appleMediaObject `json:"data"`
		}
		if err := s.appleAPI(ctx, s.apiBase, "me/library/songs/"+url.PathEscape(libID), url.Values{"include": {"catalog"}}, cred, false, &songResp); err != nil || len(songResp.Data) == 0 {
			return map[string]any{"lyrics": nil}, nil
		}
		catID := catalogIDForAppleObject(songResp.Data[0])
		if catID == "" {
			return map[string]any{"lyrics": nil}, nil
		}
		lang := language
		if lang == "" {
			lang = cred.Language
		}
		if lang == "" {
			lang = "en"
		}
		var plain string
		for _, kind := range []string{"syllable-lyrics", "lyrics"} {
			var resp struct {
				Data []struct {
					Attributes struct {
						TTMLLocalizations string `json:"ttmlLocalizations"`
						TTML              string `json:"ttml"`
						Text              string `json:"text"`
					} `json:"attributes"`
				} `json:"data"`
			}
			q := url.Values{"extend": {"ttmlLocalizations"}, "l[lyrics]": {lang}}
			if err := s.appleAPI(ctx, s.ampBase, fmt.Sprintf("catalog/%s/songs/%s/%s", storefront, catID, kind), q, cred, true, &resp); err != nil || len(resp.Data) == 0 {
				continue
			}
			attr := resp.Data[0].Attributes
			for _, candidate := range []string{attr.TTMLLocalizations, attr.TTML} {
				if strings.Contains(candidate, "<tt") && strings.Contains(candidate, "begin=") {
					return map[string]any{"lyrics": map[string]any{"format": "ttml", "text": candidate}}, nil
				}
			}
			if plain == "" && strings.TrimSpace(attr.Text) != "" {
				plain = attr.Text
			}
		}
		if plain != "" {
			return map[string]any{"lyrics": map[string]any{"format": "lrc", "text": plain}}, nil
		}
	}
	return map[string]any{"lyrics": nil}, nil
}

func readLocalLyrics(tr LocalTrack) map[string]any {
	if tr.FilePath != "" {
		dir := filepath.Dir(tr.FilePath)
		base := strings.TrimSuffix(filepath.Base(tr.FilePath), filepath.Ext(tr.FilePath))
		for _, ext := range []string{".ttml", ".lys", ".lrc"} {
			if data, err := os.ReadFile(filepath.Join(dir, base+ext)); err == nil {
				text := strings.TrimSpace(string(data))
				if text == "" {
					continue
				}
				format := "lrc"
				if strings.HasPrefix(text, "<") {
					format = "ttml"
				}
				return map[string]any{"format": format, "text": text}
			}
		}
	}
	if text := strings.TrimSpace(tr.Lyrics); text != "" {
		format := "lrc"
		if strings.HasPrefix(text, "<") {
			format = "ttml"
		}
		return map[string]any{"format": format, "text": text}
	}
	if text := readEmbeddedTagLyrics(tr.FilePath); text != "" {
		format := "lrc"
		if strings.HasPrefix(text, "<") {
			format = "ttml"
		}
		return map[string]any{"format": format, "text": text}
	}
	return nil
}

// Open implements nativemedia.Backend for "itunes".
func (s *Source) Open(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error) {
	if runtime.GOOS == "js" {
		return nil, nativemedia.ErrUnsupported
	}
	switch {
	case strings.HasPrefix(req.Ref, "local:"):
		if _, err := s.ensureLocalLibrary(ctx); err != nil {
			return nil, err
		}
		localID := strings.TrimPrefix(req.Ref, "local:")
		s.mu.Lock()
		tr, ok := s.localIndex[localID]
		s.mu.Unlock()
		if !ok {
			return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "Local iTunes track was not found.")
		}
		file, err := os.Open(tr.FilePath)
		if err != nil {
			return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "Local iTunes audio file could not be opened.")
		}
		info := supportedLocalExtensions[tr.Extension]
		return nativemedia.NewFileObject(file, nativemedia.Meta{
			ContentType:   info.contentType,
			FileExtension: tr.Extension,
			Codec:         info.codec,
			Quality:       req.Quality,
			DurationMS:    tr.DurationMS,
			SizeBytes:     int64(tr.SizeBytes),
		})
	case strings.HasPrefix(req.Ref, "cloud:"):
		libID := strings.TrimPrefix(req.Ref, "cloud:")
		return s.openUnencryptedCloudAsset(ctx, libID, true, req.Quality)
	case strings.HasPrefix(req.Ref, "catalog:"):
		adamID := strings.TrimPrefix(req.Ref, "catalog:")
		return s.openUnencryptedCloudAsset(ctx, adamID, false, req.Quality)
	default:
		return nil, nativemedia.ErrInvalidRef
	}
}

var _ sourcehost.BuiltinSource = (*Source)(nil)
var _ nativemedia.Backend = (*Source)(nil)
var _ = slices.Contains[[]string, string]
