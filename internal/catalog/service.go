package catalog

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

type Hooks struct {
	ImportProgress func(model.StreamingImportEvent)
	ImportComplete func(model.StreamingImportProgress)
	LibraryChanged func(string)
	OfflineChanged func(model.OfflineStatus)
	// OfflineFailed ends a run of downloads that left songs out.
	OfflineFailed func()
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

type ResourceClientProvider interface {
	ResourceClient(sourceID string) (*http.Client, error)
}

type ResourceRequestValidator interface {
	ValidateResourceRequest(sourceID, rawURL string, headers map[string]string) error
}

type NativeMediaOpener interface {
	SourceAllowsNativeBackend(sourceID, backend string) bool
	OpenNativeMedia(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error)
}

type sourceSessioner interface {
	Session(context.Context, string) (model.StreamingSession, error)
}

type TrackImporter interface {
	ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error)
	ListSongs(ctx context.Context) ([]model.Song, error)
}

type Options struct {
	DataRoot       string
	ArtworkRoot    string
	Source         SourceCaller
	Host           SourceLister
	MediaClient    MediaClientProvider
	ResourceClient ResourceClientProvider
	NativeMedia    NativeMediaOpener
	Library        TrackImporter
	Config         *config.Manager
	// OfflineRoot holds the downloaded songs and Credentials their keys.
	OfflineRoot       string
	Credentials       credentials.Store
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
	resourceClient     ResourceClientProvider
	resourceValidator  ResourceRequestValidator
	nativeMedia        NativeMediaOpener
	defaultMediaClient *http.Client
	allowLoopbackHTTP  bool
	library            TrackImporter
	config             *config.Manager
	hooks              Hooks
	http               *http.Client
	youtubeFetch       func(ctx context.Context, url string) (string, error)
	artwork            *ArtworkCache
	identities         map[catalogKey]streamIdentity
	trackCache         map[catalogKey]model.StreamingTrack
	trackOrder         *insertionOrderRing
	jobs               map[string]*importJob
	jobSeq             uint64
	offline            offlineStore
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
	if opts.OfflineRoot == "" {
		opts.OfflineRoot = filepath.Join(opts.DataRoot, config.OfflineSongsDirName)
	}
	if opts.Credentials == nil {
		opts.Credentials = credentials.NewMemoryStore()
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
	resourceClient := opts.ResourceClient
	if resourceClient == nil {
		if provider, ok := opts.MediaClient.(ResourceClientProvider); ok {
			resourceClient = provider
		} else if provider, ok := opts.Host.(ResourceClientProvider); ok {
			resourceClient = provider
		} else if provider, ok := opts.Source.(ResourceClientProvider); ok {
			resourceClient = provider
		}
	}
	var resourceValidator ResourceRequestValidator
	if validator, ok := resourceClient.(ResourceRequestValidator); ok {
		resourceValidator = validator
	} else if validator, ok := opts.Host.(ResourceRequestValidator); ok {
		resourceValidator = validator
	} else if validator, ok := opts.Source.(ResourceRequestValidator); ok {
		resourceValidator = validator
	}
	nativeMedia := opts.NativeMedia
	if nativeMedia == nil {
		if opener, ok := opts.Host.(NativeMediaOpener); ok {
			nativeMedia = opener
		} else if opener, ok := opts.Source.(NativeMediaOpener); ok {
			nativeMedia = opener
		}
	}
	s := &Service{
		source: opts.Source, host: opts.Host, mediaClient: mediaClient, mediaValidator: mediaValidator,
		resourceClient: resourceClient, resourceValidator: resourceValidator, nativeMedia: nativeMedia,
		defaultMediaClient: sourcehost.NewMediaHTTPClient(nil, false, opts.AllowLoopbackHTTP),
		allowLoopbackHTTP:  opts.AllowLoopbackHTTP,
		library:            opts.Library,
		config:             opts.Config, http: opts.HTTP, youtubeFetch: opts.YouTubeFetch,
		libraryDBs: map[string]libraryDatabaseHandle{},
		identities: map[catalogKey]streamIdentity{}, trackCache: map[catalogKey]model.StreamingTrack{}, trackOrder: newInsertionOrderRing(trackMetadataCapacity), jobs: map[string]*importJob{},
	}
	s.offline = offlineStore{
		root:      opts.OfflineRoot,
		secrets:   opts.Credentials,
		libraries: map[string]*offlineLibrary{},
		opening:   map[string]*offlineOpenCall{},
	}
	s.artwork = NewArtworkCache(opts.ArtworkRoot, 20000, artworkClient)
	s.artwork.allowLoopback = opts.AllowLoopbackHTTP
	s.artwork.resourceClient = resourceClient
	s.artwork.resourceValidator = resourceValidator
	if provider, ok := opts.Host.(BuiltinArtworkProvider); ok {
		s.artwork.builtinArtwork = provider
	}
	return s, nil
}

func (s *Service) importStallTimeout() time.Duration {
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

func (s *Service) validateResourceRequest(sourceID, rawURL string, headers map[string]string) error {
	if s.resourceValidator != nil {
		return s.resourceValidator.ValidateResourceRequest(sourceID, rawURL, headers)
	}
	return sourcehost.ValidateMediaRequest(rawURL, headers, nil, false, s.allowLoopbackHTTP)
}

type catalogKey struct {
	sourceID string
	remoteID string
}

func key(sourceID, remoteID string) catalogKey {
	return catalogKey{sourceID: sourceID, remoteID: remoteID}
}

type LyricsPreferences struct {
	Language string
	Script   string
}

func (s *Service) Lyrics(ctx context.Context, sourceID, remoteTrackID string) (string, error) {
	var prefs LyricsPreferences
	if s.config != nil {
		if lang := s.config.Config().Language; lang != nil && strings.TrimSpace(*lang) != "" {
			prefs.Language = strings.TrimSpace(*lang)
		}
	}
	return s.LyricsWithPreferences(ctx, sourceID, remoteTrackID, prefs)
}

func (s *Service) LyricsWithPreferences(ctx context.Context, sourceID, remoteTrackID string, prefs LyricsPreferences) (string, error) {
	if lyrics, ok, err := s.offlineLyrics(sourceID, remoteTrackID); ok {
		return lyrics, err
	}
	var answer struct {
		Lyrics *struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		} `json:"lyrics"`
	}
	params := map[string]any{"track_id": remoteTrackID}
	if prefs.Language != "" {
		params["language"] = prefs.Language
	}
	if prefs.Script != "" {
		params["script"] = prefs.Script
	}
	if err := s.source.CallSource(ctx, sourceID, "lyrics.get", params, &answer); err != nil {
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
