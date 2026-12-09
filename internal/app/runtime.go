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

	ctx     context.Context
	cancel  context.CancelFunc
	once    sync.Once
	bgOnce  sync.Once
	library *library.Service
	audio   *audio.Engine
	cdg     *cdg.Service
	airplay *airplay.Service
	hls     *airplay.HLSServer
	lyrics  *dynamicLyricsService
	remote  *remote.Service
	events  *events.Bus
}

func NewRuntime(ctx context.Context, opts RuntimeOptions) (*Runtime, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	appDataDir := opts.AppDataDir
	if appDataDir == "" {
		var err error
		if appDataDir, err = config.AppDataDir(); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(appDataDir, 0o755); err != nil {
		return nil, err
	}
	cfg, err := config.Open(appDataDir)
	if err != nil {
		return nil, err
	}
	bus := events.NewBus()
	runtimeCtx, cancel := context.WithCancel(ctx)
	rt := &Runtime{ctx: runtimeCtx, cancel: cancel, events: bus}
	fail := func(err error) (*Runtime, error) {
		_ = rt.Close()
		return nil, err
	}

	librarySvc, err := library.NewService(cfg, bus)
	if err != nil {
		return fail(err)
	}
	rt.library = librarySvc
	if opts.LibraryRoot != "" {
		if _, err := librarySvc.AddLocalLibrary(ctx, opts.LibraryRoot); err != nil {
			return fail(err)
		}
	}
	_ = librarySvc.OpenActive()

	language := "en"
	if configured := cfg.Config().Language; configured != nil && *configured != "" {
		language = *configured
	}
	translator, err := i18n.New(language)
	if err != nil {
		return fail(err)
	}

	store := opts.Credentials
	if store == nil {
		store = credentials.NewSystemStore()
	}
	var remoteOpts []remote.ServiceOption
	if opts.RemoteProviderFactory != nil {
		remoteOpts = append(remoteOpts, remote.WithProviderFactory(opts.RemoteProviderFactory))
	}
	remoteSvc, err := remote.NewService(appDataDir, cfg, bus, store, remoteOpts...)
	if err != nil {
		return fail(err)
	}
	rt.remote = remoteSvc

	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:          filepath.Join(appDataDir, config.StreamingSourcesDirName),
		Credentials:       store,
		Events:            bus,
		AllowLoopbackHTTP: opts.AllowLoopbackHTTP,
	})
	if err != nil {
		return fail(err)
	}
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
		return fail(err)
	}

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
	rt.cdg = cdgSvc

	tap := airplay.NewAudioTap(32)
	if hls, err := airplay.BindHLSServer(filepath.Join(appDataDir, config.AirPlayDirName)); err == nil {
		rt.hls = hls
	}
	rt.airplay = airplay.NewService(bus, airplay.WithHLSServer(rt.hls), airplay.WithAudioTap(tap))

	playerOpts := []audio.EngineOption{
		audio.WithPCMTap(tap.PushInterleaved),
		audio.WithRemoteRangeResolver(remoteSvc),
		audio.WithStemResolver(audio.StemResolverFunc(func(ctx context.Context, songID string) (model.StemPaths, bool, error) {
			entry, err := librarySvc.GetStemsCache(ctx, songID)
			if err != nil || entry == nil {
				return model.StemPaths{}, false, err
			}
			paths := stemPathsFromCacheEntry(entry, activeLibraryRoot(cfg.Config()))
			return paths, usableStemPaths(paths), nil
		})),
		audio.WithWaveformCache(
			func(ctx context.Context, songID string, buckets int) (model.WaveformData, bool, error) {
				peaks, err := librarySvc.GetWaveformCache(ctx, songID, buckets)
				if err != nil || len(peaks) != buckets {
					return model.WaveformData{}, false, err
				}
				return model.WaveformData{Peaks: peaks, Buckets: buckets}, true, nil
			},
			func(ctx context.Context, songID string, buckets int, wf model.WaveformData) error {
				return librarySvc.SaveWaveformCache(ctx, songID, buckets, wf.Peaks)
			},
		),
	}
	if opts.PlayerFactory != nil {
		playerOpts = append(playerOpts, audio.WithPlayerFactory(opts.PlayerFactory))
	}
	audioEngine := audio.NewEngine(resolver, bus, playerOpts...)
	rt.audio = audioEngine

	appCfg := cfg.Config()
	_, _ = audioEngine.SetEqEnabled(runtimeCtx, appCfg.EffectiveEqEnabled())
	_, _ = audioEngine.SetEqGains(runtimeCtx, appCfg.EffectiveEqGainsDB())
	_ = audioEngine.SetCrossfade(runtimeCtx, model.CrossfadeSettings{Enabled: appCfg.EffectiveCrossfadeEnabled(), DurationMS: appCfg.EffectiveCrossfadeDurationMS()})

	separatorSvc := separator.NewService(separator.ServiceOptions{
		AppDataDir:        appDataDir,
		Bus:               bus,
		LoadPCM:           pcmLoader(resolver),
		StemMode:          appCfg.EffectiveStemMode(),
		ModelVariant:      appCfg.EffectiveModelVariant(),
		ExecutionProvider: appCfg.EffectiveExecutionProvider(),
		StemStore:         librarySvc.SeparatorStemStore(),
	})
	rt.lyrics = &dynamicLyricsService{config: cfg, bus: bus}

	rt.Services = &contracts.RuntimeServices{
		Library: librarySvc, Audio: audioEngine, CDG: cdgSvc, Separator: separatorSvc,
		Lyrics: rt.lyrics, SourceHost: host, Catalog: catalogSvc, Remote: remoteSvc,
		AirPlay: rt.airplay, Config: cfg, Events: bus, I18n: translator, Credentials: store,
	}
	events.Subscribe(bus, events.SeparationComplete, func(status model.SeparationStatus) {
		if status.State != model.SeparationCompleted || !usableStemPaths(status.StemPaths) {
			return
		}
		if snap, err := audioEngine.Snapshot(runtimeCtx); err == nil && snap.SongID != nil && *snap.SongID == status.SongID {
			go func() { _, _ = audioEngine.AttachStems(runtimeCtx, status.SongID, status.StemPaths) }()
		}
	})
	TraceStartup("runtime created")
	return rt, nil
}

func (r *Runtime) StartDeferredServices() {
	if r == nil || r.remote == nil {
		return
	}
	r.bgOnce.Do(func() {
		r.remote.TriggerSync()
		go func() { _ = r.remote.RecoverOperations(r.ctx) }()
	})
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
		if r.remote != nil {
			result = errors.Join(result, r.remote.Close())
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

func stemPathsFromCacheEntry(e *cache.StemCacheEntry, root string) model.StemPaths {
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	return model.StemPaths{
		Vocals: cacheStemPath(root, e.VocalsPath), Accomp: cacheStemPath(root, e.AccompPath),
		Drums: cacheStemPath(root, str(e.DrumsPath)), Bass: cacheStemPath(root, str(e.BassPath)), Other: cacheStemPath(root, str(e.OtherPath)),
	}
}

func existingRegularFile(p *string) bool {
	if p == nil || *p == "" {
		return false
	}
	info, err := os.Stat(*p)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func usableStemPaths(p model.StemPaths) bool {
	return (existingRegularFile(p.Vocals) && existingRegularFile(p.Accomp)) ||
		(existingRegularFile(p.Vocals) && existingRegularFile(p.Drums) && existingRegularFile(p.Bass) && existingRegularFile(p.Other))
}

type librarySongResolver struct {
	library *library.Service
	config  *config.Manager
}

func (r *librarySongResolver) ResolveSong(ctx context.Context, songID string) (model.Song, error) {
	song, err := r.library.GetSong(ctx, songID)
	if err != nil {
		return model.Song{}, err
	}
	if song == nil {
		return model.Song{}, fmt.Errorf("song %s not found", songID)
	}
	root := activeLibraryRoot(r.config.Config())
	song.FilePath = absolutizeMediaPath(root, song.FilePath)
	song.CdgPath = absolutizeMediaPath(root, song.CdgPath)
	return *song, nil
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
	if err := ctx.Err(); err != nil {
		return audio.PCM{}, err
	}
	if !song.IsMediaGZip() {
		return audio.DecodeFile(*song.FilePath)
	}
	archive, err := zip.OpenReader(*song.FilePath)
	if err != nil {
		return audio.PCM{}, err
	}
	defer archive.Close()
	for _, member := range archive.File {
		switch strings.ToLower(strings.TrimPrefix(filepath.Ext(member.Name), ".")) {
		case "mp3", "flac", "wav", "ogg", "m4a", "aac", "opus", "aiff", "aif":
			r, err := member.Open()
			if err != nil {
				return audio.PCM{}, err
			}
			data, readErr := io.ReadAll(r)
			if err := errors.Join(readErr, r.Close()); err != nil {
				return audio.PCM{}, err
			}
			pcm, _, err := audio.DecodeReadSeeker(bytes.NewReader(data))
			return pcm, err
		}
	}
	return audio.PCM{}, fmt.Errorf("zip %s contains no supported audio member", *song.FilePath)
}

type dynamicLyricsService struct {
	config *config.Manager
	bus    *events.Bus
	mu     sync.Mutex
	key    string
	svc    *lyrics.Service
	closed bool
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
	d.key, d.svc = key, svc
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

func (d *dynamicLyricsService) Lyrics(ctx context.Context, songID string, pos *uint64) (model.LyricsDocument, error) {
	svc, err := d.active()
	if err != nil {
		return model.LyricsDocument{}, err
	}
	return svc.Lyrics(ctx, songID, pos)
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
func (d *dynamicLyricsService) Save(ctx context.Context, songID, rawLRC string) error {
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
