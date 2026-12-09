package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/airplay"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/separator"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

// RuntimeOptions are the composition seams needed to run the same services in
// production and in deterministic end-to-end tests.
type RuntimeOptions struct {
	AppDataDir            string
	LibraryRoot           string
	Credentials           credentials.Store
	PlayerFactory         audio.PlayerFactory
	RemoteProviderFactory remote.ProviderFactoryFunc
	AllowLoopbackHTTP     bool
}

// Runtime owns the wired backend services and their shared lifecycle.
type Runtime struct {
	Services *contracts.RuntimeServices

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once

	library  *library.Service
	audio    *audio.Engine
	cdg      *cdg.Service
	airplay  *airplay.Service
	hls      *airplay.HLSServer
	lyrics   *dynamicLyricsService
	deferred *deferredRuntimeServices
	events   *events.Bus
}

func NewRuntime(ctx context.Context, opts RuntimeOptions) (*Runtime, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	appDataDir := opts.AppDataDir
	if appDataDir == "" {
		var err error
		appDataDir, err = config.AppDataDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(appDataDir, 0o755); err != nil {
		return nil, err
	}
	TraceStartup("app data directory ready")

	cfg, err := config.Open(appDataDir)
	if err != nil {
		return nil, err
	}
	TraceStartup("config opened")
	bus := events.NewBus()
	runtimeCtx, cancel := context.WithCancel(ctx)
	runtime := &Runtime{ctx: runtimeCtx, cancel: cancel, events: bus}
	cleanup := func() {
		cancel()
		bus.Close()
	}

	librarySvc, err := library.NewService(cfg, bus)
	if err != nil {
		cleanup()
		return nil, err
	}
	runtime.library = librarySvc
	if opts.LibraryRoot != "" {
		if _, err := librarySvc.AddLocalLibrary(ctx, opts.LibraryRoot); err != nil {
			_ = librarySvc.Close()
			cleanup()
			return nil, err
		}
	}
	_ = librarySvc.OpenActive()
	TraceStartup("library service opened")

	language := "en"
	if configured := cfg.Config().Language; configured != nil && *configured != "" {
		language = *configured
	}
	translator, err := i18n.New(language)
	if err != nil {
		_ = librarySvc.Close()
		cleanup()
		return nil, err
	}
	TraceStartup("i18n initialized")

	store := opts.Credentials
	if store == nil {
		store = credentials.NewSystemStore()
	}

	remoteOptions := []remote.ServiceOption{}
	if opts.RemoteProviderFactory != nil {
		remoteOptions = append(remoteOptions, remote.WithProviderFactory(opts.RemoteProviderFactory))
	}
	deferred := newDeferredRuntimeServices(func() (contracts.SourceHostService, contracts.CatalogService, contracts.RemoteService, error) {
		TraceStartup("deferred services init start")
		remoteSvc, err := remote.NewService(appDataDir, cfg, bus, store, remoteOptions...)
		if err != nil {
			return nil, nil, nil, err
		}
		TraceStartup("remote service initialized")
		host, err := sourcehost.New(sourcehost.Options{
			DataRoot:          filepath.Join(appDataDir, config.StreamingSourcesDirName),
			Credentials:       store,
			Events:            bus,
			AllowLoopbackHTTP: opts.AllowLoopbackHTTP,
		})
		if err != nil {
			_ = remoteSvc.Close()
			return nil, nil, nil, err
		}
		TraceStartup("source host initialized")
		catalogSvc, err := catalog.New(catalog.Options{
			DataRoot:    filepath.Join(appDataDir, "catalog"),
			ArtworkRoot: filepath.Join(appDataDir, config.SourceArtworkDirName),
			Source:      host,
			Host:        host,
			Library:     librarySvc,
			Config:      cfg,
			Events:      bus,
		})
		if err != nil {
			_ = remoteSvc.Close()
			return nil, nil, nil, err
		}
		TraceStartup("catalog service initialized")
		remoteSvc.TriggerSync()
		go func() {
			// Recovery is deliberately off the startup path. Cancellation during
			// shutdown is expected and is not an application error.
			_ = remoteSvc.RecoverOperations(runtimeCtx)
		}()
		TraceStartup("deferred services init done")
		return host, catalogSvc, remoteSvc, nil
	})
	runtime.deferred = deferred
	TraceStartup("deferred services prepared")

	resolver := &librarySongResolver{library: librarySvc, config: cfg}
	cdgSvc := cdg.NewService(bus, cdg.WithResolver(cdg.ResolverFunc(func(ctx context.Context, songID string) (string, error) {
		song, err := resolver.ResolveSong(ctx, songID)
		if err != nil {
			return "", err
		}
		if song.IsMediaGZip() && song.FilePath != nil {
			return *song.FilePath, nil
		}
		if song.CdgPath != nil && *song.CdgPath != "" {
			return *song.CdgPath, nil
		}
		return "", os.ErrNotExist
	})))
	runtime.cdg = cdgSvc
	TraceStartup("cdg service initialized")

	tap := airplay.NewAudioTap(32)
	hls, hlsErr := airplay.BindHLSServer(filepath.Join(appDataDir, config.AirPlayDirName))
	if hlsErr == nil {
		runtime.hls = hls
	}
	airplaySvc := airplay.NewService(bus, airplay.WithHLSServer(runtime.hls), airplay.WithAudioTap(tap))
	runtime.airplay = airplaySvc
	TraceStartup("airplay service initialized")

	var playerOptions []audio.EngineOption
	if opts.PlayerFactory != nil {
		playerOptions = append(playerOptions, audio.WithPlayerFactory(opts.PlayerFactory))
	}
	playerOptions = append(playerOptions,
		audio.WithPCMTap(tap.PushInterleaved),
		audio.WithRemoteRangeResolver(lazyRemoteService{deferred: deferred}),
		audio.WithStemResolver(audio.StemResolverFunc(func(ctx context.Context, songID string) (model.StemPaths, bool, error) {
			entry, err := librarySvc.GetStemsCache(ctx, songID)
			if err != nil || entry == nil {
				return model.StemPaths{}, false, err
			}
			paths := stemPathsFromCacheEntry(entry, activeLibraryRoot(cfg.Config()))
			if !usableStemPaths(paths) {
				return model.StemPaths{}, false, nil
			}
			return paths, true, nil
		})),
		audio.WithWaveformCache(
			func(ctx context.Context, songID string, buckets int) (model.WaveformData, bool, error) {
				peaks, err := librarySvc.GetWaveformCache(ctx, songID, buckets)
				if err != nil || len(peaks) != buckets {
					return model.WaveformData{}, false, err
				}
				return model.WaveformData{Peaks: peaks, Buckets: buckets}, true, nil
			},
			func(ctx context.Context, songID string, buckets int, waveform model.WaveformData) error {
				return librarySvc.SaveWaveformCache(ctx, songID, buckets, waveform.Peaks)
			},
		),
	)
	audioEngine := audio.NewEngine(resolver, bus, playerOptions...)
	runtime.audio = audioEngine
	TraceStartup("audio engine initialized")

	appCfg := cfg.Config()
	_, _ = audioEngine.SetEqEnabled(runtimeCtx, appCfg.EffectiveEqEnabled())
	_, _ = audioEngine.SetEqGains(runtimeCtx, appCfg.EffectiveEqGainsDB())
	_ = audioEngine.SetCrossfade(runtimeCtx, model.CrossfadeSettings{Enabled: appCfg.EffectiveCrossfadeEnabled(), DurationMS: appCfg.EffectiveCrossfadeDurationMS()})
	TraceStartup("audio settings applied")
	separatorSvc := separator.NewService(separator.ServiceOptions{
		AppDataDir:        appDataDir,
		Bus:               bus,
		LoadPCM:           pcmLoader(resolver),
		StemMode:          appCfg.EffectiveStemMode(),
		ModelVariant:      appCfg.EffectiveModelVariant(),
		ExecutionProvider: appCfg.EffectiveExecutionProvider(),
		StemStore:         librarySvc.SeparatorStemStore(),
	})

	lyricsSvc := newDynamicLyricsService(cfg, bus)
	runtime.lyrics = lyricsSvc
	TraceStartup("lyrics service initialized")

	runtime.Services = &contracts.RuntimeServices{
		Library:     librarySvc,
		Audio:       audioEngine,
		CDG:         cdgSvc,
		Separator:   separatorSvc,
		Lyrics:      lyricsSvc,
		SourceHost:  lazySourceHostService{deferred: deferred},
		Catalog:     lazyCatalogService{deferred: deferred},
		Remote:      lazyRemoteService{deferred: deferred},
		AirPlay:     airplaySvc,
		Config:      cfg,
		Events:      bus,
		I18n:        translator,
		Credentials: store,
	}
	events.Subscribe(bus, events.SeparationComplete, func(status model.SeparationStatus) {
		if status.State != model.SeparationCompleted || !usableStemPaths(status.StemPaths) {
			return
		}
		snapshot, err := audioEngine.Snapshot(runtimeCtx)
		if err != nil || snapshot.SongID == nil || *snapshot.SongID != status.SongID {
			return
		}
		go func() {
			_, _ = audioEngine.AttachStems(runtimeCtx, status.SongID, status.StemPaths)
		}()
	})
	return runtime, nil
}

func (r *Runtime) StartDeferredServices() {
	if r != nil && r.deferred != nil {
		r.deferred.Start()
	}
}

func (r *Runtime) Close() error {
	var result error
	r.once.Do(func() {
		if r.cancel != nil {
			r.cancel()
		}
		if r.audio != nil {
			r.audio.Close()
		}
		if r.airplay != nil {
			r.airplay.Close()
		}
		if r.hls != nil {
			result = errors.Join(result, r.hls.Close())
		}
		if r.cdg != nil {
			r.cdg.Close()
		}
		if r.lyrics != nil {
			result = errors.Join(result, r.lyrics.Close())
		}
		if r.deferred != nil {
			result = errors.Join(result, r.deferred.Close())
		}
		if r.library != nil {
			result = errors.Join(result, r.library.Close())
		}
		if r.events != nil {
			r.events.Close()
		}
	})
	return result
}

func cacheStemPath(root, path string) *string {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		if root == "" {
			return nil
		}
		path = filepath.Join(root, filepath.FromSlash(path))
	}
	return &path
}

func stemPathsFromCacheEntry(entry *cache.StemCacheEntry, root string) model.StemPaths {
	return model.StemPaths{
		Vocals: cacheStemPath(root, entry.VocalsPath),
		Accomp: cacheStemPath(root, entry.AccompPath),
		Drums:  cacheStemPath(root, strv(entry.DrumsPath)),
		Bass:   cacheStemPath(root, strv(entry.BassPath)),
		Other:  cacheStemPath(root, strv(entry.OtherPath)),
	}
}

func strv(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func existingRegularFile(path *string) bool {
	if path == nil || *path == "" {
		return false
	}
	info, err := os.Stat(*path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func usableStemPaths(paths model.StemPaths) bool {
	if existingRegularFile(paths.Vocals) && existingRegularFile(paths.Accomp) {
		return true
	}
	return existingRegularFile(paths.Vocals) && existingRegularFile(paths.Drums) && existingRegularFile(paths.Bass) && existingRegularFile(paths.Other)
}

type librarySongResolver struct {
	library *library.Service
	config  *config.Manager
}

func (r *librarySongResolver) ResolveSong(ctx context.Context, songID string) (model.Song, error) {
	songs, err := r.library.ListSongs(ctx)
	if err != nil {
		return model.Song{}, err
	}
	for _, song := range songs {
		if song.Hash != songID {
			continue
		}
		cfg := r.config.Config()
		root := activeLibraryRoot(cfg)
		song.FilePath = absolutizeMediaPath(root, song.FilePath)
		song.CdgPath = absolutizeMediaPath(root, song.CdgPath)
		return song, nil
	}
	return model.Song{}, fmt.Errorf("song %s not found", songID)
}

func activeLibraryRoot(cfg config.AppConfig) string {
	active := cfg.ActiveLibrary()
	if active == nil {
		return ""
	}
	if active.Kind == model.LibraryKindLocal {
		return active.RootPath
	}
	if active.CachedDBPath != nil {
		return filepath.Dir(*active.CachedDBPath)
	}
	return ""
}

func absolutizeMediaPath(root string, path *string) *string {
	if path == nil || *path == "" || root == "" || filepath.IsAbs(*path) {
		return path
	}
	if parsed, err := url.Parse(*path); err == nil && parsed.Scheme != "" {
		return path
	}
	resolved := filepath.Join(root, filepath.FromSlash(*path))
	return &resolved
}

func pcmLoader(resolver audio.SongResolver) separator.LoadPCMFunc {
	return func(ctx context.Context, songID string) (separator.PCM, error) {
		song, err := resolver.ResolveSong(ctx, songID)
		if err != nil {
			return separator.PCM{}, err
		}
		pcm, err := decodeSongPCM(ctx, song)
		if err != nil {
			return separator.PCM{}, err
		}
		return separator.PCM{SampleRateHz: pcm.SampleRate, Channels: pcm.Channels, Samples: pcm.Samples}, nil
	}
}

func decodeSongPCM(ctx context.Context, song model.Song) (audio.PCM, error) {
	if song.FilePath == nil || *song.FilePath == "" {
		return audio.PCM{}, fmt.Errorf("song %s has no audio path", song.Hash)
	}
	select {
	case <-ctx.Done():
		return audio.PCM{}, ctx.Err()
	default:
	}
	path := *song.FilePath
	if !song.IsMediaGZip() {
		return audio.DecodeFile(path)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return audio.PCM{}, err
	}
	defer archive.Close()
	for _, member := range archive.File {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(member.Name), "."))
		switch ext {
		case "mp3", "flac", "wav", "ogg", "m4a", "aac", "opus", "aiff", "aif":
			reader, err := member.Open()
			if err != nil {
				return audio.PCM{}, err
			}
			data, readErr := io.ReadAll(reader)
			closeErr := reader.Close()
			if readErr != nil {
				return audio.PCM{}, readErr
			}
			if closeErr != nil {
				return audio.PCM{}, closeErr
			}
			pcm, _, err := audio.DecodeReadSeeker(bytes.NewReader(data))
			return pcm, err
		}
	}
	return audio.PCM{}, fmt.Errorf("zip %s contains no supported audio member", path)
}

// dynamicLyricsService points the single lyrics implementation at the active
// library database. The active library can be created or repaired after the
// process starts, so a fixed path chosen at startup would strand lyrics on
// first-run and missing-library recovery.
type dynamicLyricsService struct {
	config *config.Manager
	bus    *events.Bus
	mu     sync.Mutex
	key    string
	svc    *lyrics.Service
	closed bool
}

func newDynamicLyricsService(cfg *config.Manager, bus *events.Bus) *dynamicLyricsService {
	return &dynamicLyricsService{config: cfg, bus: bus}
}

func (d *dynamicLyricsService) active() (*lyrics.Service, error) {
	root := activeLibraryRoot(d.config.Config())
	if root == "" {
		return nil, &model.CommandError{Code: model.ErrLibraryUnavailable, Message: "no active library", Fallback: model.FallbackShowEmptyState}
	}
	key := filepath.Join(root, "openkara.db")
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errors.New("lyrics service is closed")
	}
	if d.svc != nil && d.key == key {
		return d.svc, nil
	}
	if d.svc != nil {
		_ = d.svc.Close()
	}
	svc, err := lyrics.New(lyrics.Options{DBPath: key, LibraryRoot: root, Events: d.bus})
	if err != nil {
		return nil, err
	}
	d.key = key
	d.svc = svc
	return svc, nil
}

func (d *dynamicLyricsService) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.svc == nil {
		return nil
	}
	err := d.svc.Close()
	d.svc = nil
	return err
}

func (d *dynamicLyricsService) Lyrics(ctx context.Context, songID string, positionMS *uint64) (model.LyricsDocument, error) {
	svc, err := d.active()
	if err != nil {
		return model.LyricsDocument{}, err
	}
	return svc.Lyrics(ctx, songID, positionMS)
}
func (d *dynamicLyricsService) FetchOnline(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	svc, err := d.active()
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	return svc.FetchOnline(ctx, songID)
}
func (d *dynamicLyricsService) RetryWordTimed(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	svc, err := d.active()
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	return svc.RetryWordTimed(ctx, songID)
}
func (d *dynamicLyricsService) Save(ctx context.Context, songID string, rawLRC string) error {
	svc, err := d.active()
	if err != nil {
		return err
	}
	return svc.Save(ctx, songID, rawLRC)
}
func (d *dynamicLyricsService) Import(ctx context.Context, songID, sourcePath string) error {
	svc, err := d.active()
	if err != nil {
		return err
	}
	return svc.Import(ctx, songID, sourcePath)
}
func (d *dynamicLyricsService) Delete(ctx context.Context, songID string) error {
	svc, err := d.active()
	if err != nil {
		return err
	}
	return svc.Delete(ctx, songID)
}
func (d *dynamicLyricsService) SetOffset(ctx context.Context, songID string, offsetMS int64) error {
	svc, err := d.active()
	if err != nil {
		return err
	}
	return svc.SetOffset(ctx, songID, offsetMS)
}
func (d *dynamicLyricsService) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	svc, err := d.active()
	if err != nil {
		return err
	}
	return svc.InvalidateDeletedSongs(ctx, songIDs)
}

var _ contracts.LyricsService = (*dynamicLyricsService)(nil)
