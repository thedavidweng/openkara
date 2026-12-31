package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/airplay"
	"github.com/thedavidweng/openkara/internal/align"
	"github.com/thedavidweng/openkara/internal/apple"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/itunes"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
	"github.com/thedavidweng/openkara/internal/phone"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/romanize"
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

// Services is the concrete dependency root wired once at startup.
type Services struct {
	Library    *library.Service
	Audio      *audio.Engine
	CDG        *cdg.Service
	Separator  *separator.Service
	Lyrics     *LyricsService
	SourceHost *sourcehost.Host
	Catalog    *catalog.Service
	Remote     *remote.Service
	AirPlay    *airplay.Service
	Microphone *audio.MicMonitor
	Romanizer  *romanize.Engine
	// WordTiming is nil where no engine can run.
	WordTiming *align.Service
	Phone      *phone.Service
	Apple      *apple.Provider

	Config      *config.Manager
	I18n        *i18n.Translator
	Credentials credentials.Store
}

// Runtime owns the wired backend services and their shared lifecycle.
type Runtime struct {
	Services *Services

	appDataDir string
	ctx        context.Context
	cancel     context.CancelFunc
	once       sync.Once
	bgOnce     sync.Once
	bg         sync.WaitGroup
	library    *library.Service
	audio      *audio.Engine
	cdg        *cdg.Service
	airplay    *airplay.Service
	microphone *audio.MicMonitor
	phone      *phone.Service
	hls        *airplay.HLSServer
	lyrics     *LyricsService
	remote     *remote.Service
	apple      *apple.Provider
}

func NewRuntime(ctx context.Context, opts RuntimeOptions) (*Runtime, error) {
	configureDatalessFileMaterialization()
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
	runtimeCtx, cancel := context.WithCancel(ctx)
	rt := &Runtime{appDataDir: appDataDir, ctx: runtimeCtx, cancel: cancel}
	fail := func(err error) (*Runtime, error) {
		_ = rt.Close()
		return nil, err
	}

	librarySvc, err := library.NewService(cfg)
	if err != nil {
		return fail(err)
	}
	rt.library = librarySvc
	if opts.LibraryRoot != "" {
		if _, err := librarySvc.AddLocalLibrary(ctx, opts.LibraryRoot); err != nil {
			return fail(err)
		}
	}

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
		systemStore := credentials.NewSystemStore()
		if runtime.GOOS != "js" && appDataDir != "" {
			store = credentials.NewVaultStore(filepath.Join(appDataDir, "credentials.vault"), systemStore)
		} else {
			store = systemStore
		}
	}
	var remoteOpts []remote.ServiceOption
	if opts.RemoteProviderFactory != nil {
		remoteOpts = append(remoteOpts, remote.WithProviderFactory(opts.RemoteProviderFactory))
	}
	remoteSvc, err := remote.NewService(appDataDir, cfg, store, remoteOpts...)
	if err != nil {
		return fail(err)
	}
	rt.remote = remoteSvc
	remoteSvc.SetLibraryHooks(remote.LibraryHooks{
		CloseActive:        librarySvc.CloseActive,
		OpenActive:         librarySvc.OpenActive,
		SongMediaPath:      librarySvc.SongMediaPath,
		ActiveSongsChanged: librarySvc.InvalidateSongsCache,
	})
	librarySvc.SetRemoteObjectExistsHook(remoteSvc.ManagedObjectExists)
	librarySvc.SetRemoteObjectReader(remoteSvc.ReadArtwork)
	librarySvc.SetRemoteObjectDeletionQueue(remoteSvc.QueueRemoteObjectDeletion)
	_ = librarySvc.OpenActive()

	sourcesRoot := filepath.Join(appDataDir, config.StreamingSourcesDirName)
	if cfg.Config().StreamingSourcesICloud {
		if iCloudRoot := remote.ICloudDriveRoot(); iCloudRoot != "" {
			sourcesRoot = filepath.Join(iCloudRoot, "OpenKara", "Sources")
		}
	}
	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:          sourcesRoot,
		Credentials:       store,
		AllowLoopbackHTTP: opts.AllowLoopbackHTTP,
	})
	if err != nil {
		return fail(err)
	}
	appleProvider, appleErr := apple.New(apple.Options{
		StateDir:    filepath.Join(appDataDir, "apple"),
		CacheDir:    filepath.Join(appDataDir, "apple-cache"),
		Credentials: store,
	})
	if appleErr != nil {
		log.Printf("openkara: native Apple backend unavailable: %v", appleErr)
	} else {
		if err := host.RegisterNativeMedia(appleProvider); err != nil {
			_ = appleProvider.Close()
			return fail(err)
		}
		rt.apple = appleProvider
	}
	var itunesTokenProvider func(context.Context) (*itunes.NativeToken, error)
	var itunesCloudTracksProvider func(context.Context, bool) ([]itunes.NativeCloudTrack, error)
	var itunesCloudPlaylistsProvider func(context.Context, bool) ([]itunes.NativeCloudPlaylist, error)
	var itunesCloudPlaylistTracksProvider func(context.Context, string, uint32) ([]uint32, error)
	var itunesCloudTrackOpener func(context.Context, string, uint32, string) (nativemedia.Object, error)
	if appleProvider != nil {
		itunesTokenProvider = func(ctx context.Context) (*itunes.NativeToken, error) {
			if mk, err := appleProvider.MusicKitToken(ctx); err == nil && mk != nil && mk.Token != "" {
				return &itunes.NativeToken{
					Token:          mk.Token,
					DeveloperToken: mk.DeveloperToken,
					Region:         mk.Region,
					AccountID:      mk.AccountID,
					AccountName:    mk.AccountName,
				}, nil
			}
			if len(appleProvider.Accounts()) == 0 {
				return nil, nil
			}
			tok, err := appleProvider.MediaUserToken(ctx, "")
			if err != nil || tok.Token == "" {
				return nil, err
			}
			return &itunes.NativeToken{
				Token:       tok.Token,
				Region:      tok.Region,
				AccountID:   tok.AccountID,
				AccountName: tok.AccountName,
			}, nil
		}
		itunesCloudTracksProvider = func(ctx context.Context, forceRefresh bool) ([]itunes.NativeCloudTrack, error) {
			accounts := appleProvider.Accounts()
			if len(accounts) == 0 {
				return nil, nil
			}
			ordered := make([]apple.Account, 0, len(accounts))
			for _, a := range accounts {
				if a.Default {
					ordered = append(ordered, a)
				}
			}
			for _, a := range accounts {
				if !a.Default {
					ordered = append(ordered, a)
				}
			}
			perAccount := make([][]itunes.NativeCloudTrack, len(ordered))
			errs := make([]error, len(ordered))
			var wg sync.WaitGroup
			for i, a := range ordered {
				wg.Add(1)
				go func(pos int, acc apple.Account) {
					defer wg.Done()
					tracks, err := appleProvider.CloudLibraryTracks(ctx, acc.ID, forceRefresh)
					if err != nil {
						errs[pos] = err
						return
					}
					if len(tracks) == 0 {
						return
					}
					batch := make([]itunes.NativeCloudTrack, 0, len(tracks))
					for _, tr := range tracks {
						batch = append(batch, itunes.NativeCloudTrack{
							AccountID:   tr.AccountID,
							AccountName: tr.AccountName,
							Region:      tr.Region,
							CloudID:     tr.CloudID,
							UniversalID: tr.UniversalID,
							Title:       tr.Title,
							Artist:      tr.Artist,
							Album:       tr.Album,
							Year:        tr.Year,
							DurationMS:  tr.DurationMS,
							FileSize:    tr.FileSize,
							Format:      tr.Format,
							BitRateKbps: tr.BitRateKbps,
							MatchStatus: tr.MatchStatus,
							Available:   tr.Available,
						})
					}
					perAccount[pos] = batch
				}(i, a)
			}
			wg.Wait()
			var combined []itunes.NativeCloudTrack
			for _, batch := range perAccount {
				combined = append(combined, batch...)
			}
			if len(combined) == 0 {
				if err := errors.Join(errs...); err != nil {
					return nil, err
				}
			}
			return combined, nil
		}
		itunesCloudPlaylistsProvider = func(ctx context.Context, forceRefresh bool) ([]itunes.NativeCloudPlaylist, error) {
			accounts := appleProvider.Accounts()
			if len(accounts) == 0 {
				return nil, nil
			}
			ordered := make([]apple.Account, 0, len(accounts))
			for _, a := range accounts {
				if a.Default {
					ordered = append(ordered, a)
				}
			}
			for _, a := range accounts {
				if !a.Default {
					ordered = append(ordered, a)
				}
			}
			perAccount := make([][]itunes.NativeCloudPlaylist, len(ordered))
			errs := make([]error, len(ordered))
			var wg sync.WaitGroup
			for i, a := range ordered {
				wg.Add(1)
				go func(pos int, acc apple.Account) {
					defer wg.Done()
					pls, err := appleProvider.CloudLibraryPlaylists(ctx, acc.ID, forceRefresh)
					if err != nil {
						errs[pos] = err
						return
					}
					if len(pls) == 0 {
						return
					}
					batch := make([]itunes.NativeCloudPlaylist, 0, len(pls))
					for _, pl := range pls {
						batch = append(batch, itunes.NativeCloudPlaylist{
							AccountID:   pl.AccountID,
							AccountName: pl.AccountName,
							ContainerID: pl.ContainerID,
							Name:        pl.Name,
							TrackCount:  pl.TrackCount,
							Smart:       pl.Smart,
							SpecialKind: pl.SpecialKind,
						})
					}
					perAccount[pos] = batch
				}(i, a)
			}
			wg.Wait()
			var combined []itunes.NativeCloudPlaylist
			for _, batch := range perAccount {
				combined = append(combined, batch...)
			}
			if len(combined) == 0 {
				if err := errors.Join(errs...); err != nil {
					return nil, err
				}
			}
			return combined, nil
		}
		itunesCloudPlaylistTracksProvider = appleProvider.CloudPlaylistTrackIDs
		itunesCloudTrackOpener = appleProvider.OpenCloudTrack
	}
	itunesSrc := itunes.New(itunes.Options{
		Config:                      cfg,
		Credentials:                 store,
		AllowLoopback:               opts.AllowLoopbackHTTP,
		TokenProvider:               itunesTokenProvider,
		CloudTracksProvider:         itunesCloudTracksProvider,
		CloudPlaylistsProvider:      itunesCloudPlaylistsProvider,
		CloudPlaylistTracksProvider: itunesCloudPlaylistTracksProvider,
		CloudTrackOpener:            itunesCloudTrackOpener,
	})
	if err := host.RegisterNativeMedia(itunesSrc); err != nil {
		return fail(err)
	}
	if err := host.RegisterBuiltin(itunesSrc); err != nil {
		return fail(err)
	}
	if err := host.RemoveRetiredCredentials(); err != nil {
		log.Printf("openkara: could not remove retired streaming source credentials: %v", err)
	}
	catalogSvc, err := catalog.New(catalog.Options{
		DataRoot:          filepath.Join(appDataDir, "catalog"),
		ArtworkRoot:       filepath.Join(appDataDir, config.SourceArtworkDirName),
		Source:            host,
		Host:              host,
		MediaClient:       host,
		Library:           librarySvc,
		Config:            cfg,
		OfflineRoot:       filepath.Join(appDataDir, config.OfflineSongsDirName),
		Credentials:       store,
		AllowLoopbackHTTP: opts.AllowLoopbackHTTP,
	})
	if err != nil {
		return fail(err)
	}
	host.SetAccountObserver(catalogSvc)

	resolver := &librarySongResolver{library: librarySvc, config: cfg}
	cdgSvc := cdg.NewService(cdg.WithResolver(cdg.ResolverFunc(func(ctx context.Context, songID string) (string, error) {
		song, err := resolver.ResolveSong(ctx, songID)
		if err != nil {
			return "", err
		}
		appCfg := cfg.Config()
		active := appCfg.ActiveLibrary()
		cloudRemote := active != nil && active.Kind == model.LibraryKindRemote
		return resolveCDGPath(ctx, song, activeLibraryRoot(appCfg), cloudRemote, func(ctx context.Context, objectPath string) (remoteCDGObject, error) {
			object, err := remoteSvc.OpenObject(ctx, objectPath)
			if errors.Is(err, remote.ErrNotFound) {
				err = os.ErrNotExist
			}
			return object, err
		}, filepath.Join(appDataDir, "cdg-cache"))
	})))
	rt.cdg = cdgSvc

	tap := airplay.NewAudioTap(32)
	if hls, err := airplay.BindHLSServer(filepath.Join(appDataDir, config.AirPlayDirName)); err == nil {
		rt.hls = hls
	}
	rt.airplay = airplay.NewService(airplay.WithHLSServer(rt.hls), airplay.WithAudioTap(tap))

	playerOpts := []audio.EngineOption{
		audio.WithPCMTap(tap.PushInterleaved),
		audio.WithRemoteRangeResolver(remoteSvc),
		audio.WithStreamingPreviewResolver(catalogSvc),
		audio.WithStreamingMediaClientProvider(host),
		audio.WithNativeMediaOpener(host),
		audio.WithStemResolver(audio.StemResolverFunc(func(ctx context.Context, songID string) (model.StemPaths, bool, error) {
			entry, err := librarySvc.GetStemsCache(ctx, songID)
			if err != nil || entry == nil {
				return model.StemPaths{}, false, err
			}
			appCfg := cfg.Config()
			paths := stemPathsFromCacheEntry(entry, activeLibraryRoot(appCfg))
			if usableStemPaths(paths) {
				return paths, true, nil
			}
			if active := appCfg.ActiveLibrary(); active == nil || active.Kind != model.LibraryKindRemote {
				return paths, false, nil
			}
			// Stems of a cloud library stay on the remote; the opener streams them.
			paths = stemPathsFromCacheEntry(entry, "")
			return paths, paths.Vocals != nil && (paths.Accomp != nil || paths.Drums != nil && paths.Bass != nil && paths.Other != nil), nil
		})),
		audio.WithParallelStemOpener(func(ctx context.Context, path string) (io.ReadSeekCloser, error) {
			if filepath.IsAbs(path) {
				return os.Open(path)
			}
			return remoteSvc.OpenObject(ctx, path)
		}),
		audio.WithWaveformCache(audio.WaveformFileCache(filepath.Join(appDataDir, "waveforms"))),
	}
	if opts.PlayerFactory != nil {
		playerOpts = append(playerOpts, audio.WithPlayerFactory(opts.PlayerFactory))
	}
	audioEngine := audio.NewEngine(resolver, playerOpts...)
	rt.audio = audioEngine

	appCfg := cfg.Config()
	_, _ = audioEngine.SetEqEnabled(runtimeCtx, appCfg.EffectiveEqEnabled())
	_, _ = audioEngine.SetEqGains(runtimeCtx, appCfg.EffectiveEqGainsDB())
	_ = audioEngine.SetCrossfade(runtimeCtx, model.CrossfadeSettings{Enabled: appCfg.EffectiveCrossfadeEnabled(), DurationMS: appCfg.EffectiveCrossfadeDurationMS()})

	microphone := audio.NewMicMonitor()
	rt.microphone = microphone
	if appCfg.MicrophoneDeviceID != nil {
		_, _ = microphone.SetDevice(*appCfg.MicrophoneDeviceID)
	}
	microphone.SetGain(appCfg.EffectiveMicrophoneGain())
	microphone.SetReverb(appCfg.EffectiveMicrophoneReverb())
	microphone.SetPopFilter(appCfg.EffectiveMicrophonePopFilter())
	_, _ = microphone.SetExclusive(appCfg.EffectiveMicrophoneExclusive())
	if appCfg.EffectiveMicrophoneEnabled() {
		permission := microphone.State().Permission
		if permission == model.MicrophonePermissionGranted || permission == model.MicrophonePermissionNotRequired {
			_, _ = microphone.SetEnabled(runtimeCtx, true)
		}
	}

	separatorSvc := separator.NewService(separator.ServiceOptions{
		AppDataDir:        appDataDir,
		LoadPCM:           pcmLoader(resolver, remoteSvc),
		StemMode:          appCfg.EffectiveStemMode(),
		ModelVariant:      appCfg.EffectiveModelVariant(),
		ExecutionProvider: appCfg.EffectiveExecutionProvider(),
		StemStore:         librarySvc.SeparatorStemStore(),
		MaterializeStem:   remoteSvc.MaterializeStem,
		QueueStemDelete:   remoteSvc.QueueStemObjectDeletion,
	})
	rt.lyrics = &LyricsService{config: cfg, catalog: catalogSvc, credentials: store, onMutation: func(libraryID *string) {
		if libraryID != nil {
			remoteSvc.MarkDirty(*libraryID)
		}
	}}
	librarySvc.SetMutationHook(func(libraryID string) {
		remoteSvc.MarkDirty(libraryID)
		rt.lyrics.NoteLibraryMutation()
	})
	romanizer := romanize.New()
	rt.phone = phone.NewService(phone.Options{
		Config:     cfg,
		CertPath:   filepath.Join(appDataDir, "phone-remote", "certificate.json"),
		Backend:    phone.NewBackend(librarySvc, audioEngine, rt.lyrics, microphone, romanizer),
		Translator: translator,
		Catalog:    catalogSvc,
		Sources:    host,
		Separator:  separatorSvc,
	})
	_, _ = rt.phone.RestoreGuestQR()

	rt.Services = &Services{
		Library: librarySvc, Audio: audioEngine, CDG: cdgSvc, Separator: separatorSvc,
		Lyrics: rt.lyrics, SourceHost: host, Catalog: catalogSvc, Remote: remoteSvc,
		AirPlay: rt.airplay, Microphone: microphone, Phone: rt.phone, Romanizer: romanizer, Apple: appleProvider, Config: cfg, I18n: translator, Credentials: store,
	}
	if runtime.GOOS != "js" {
		rt.Services.WordTiming = newWordTiming(appDataDir, separatorSvc, rt.lyrics, romanizer, resolver)
	}
	TraceStartup("runtime created")
	return rt, nil
}

func (r *Runtime) StartDeferredServices() {
	if r == nil || r.remote == nil {
		return
	}
	r.bgOnce.Do(func() {
		// The website preview has no network-installed engine or models and
		// must not reach GitHub from visitors' browsers.
		if runtime.GOOS == "js" {
			if r.Services != nil && r.Services.Separator != nil {
				r.Services.Separator.PublishLocalBootstrapStatus()
			}
			return
		}
		if r.Services != nil && r.Services.Separator != nil {
			separatorSvc := r.Services.Separator
			go func() {
				if err := separatorSvc.BootstrapStartup(r.ctx); err != nil && r.ctx.Err() == nil {
					log.Printf("openkara: model download failed: %v", err)
				}
			}()
			go func() {
				timer := time.NewTimer(15 * time.Second)
				defer timer.Stop()
				select {
				case <-timer.C:
					cfg := r.Services.Config.Config()
					if err := separatorSvc.CheckRuntimeUpdatePolicy(r.ctx, cfg.EffectiveUpdatePolicy()); err != nil && r.ctx.Err() == nil {
						log.Printf("openkara: separation engine update failed: %v", err)
					}
				case <-r.ctx.Done():
				}
			}()
		}
		if r.Services != nil && r.Services.SourceHost != nil {
			r.bg.Go(func() { r.Services.SourceHost.Maintain(r.ctx) })
		}
		r.remote.TriggerSync()
	})
}

func (r *Runtime) Close() error {
	var result error
	r.once.Do(func() {
		if r.cancel != nil {
			r.cancel()
		}
		// Maintenance may still be writing to the data folder.
		r.bg.Wait()
		if r.phone != nil {
			r.phone.Close()
		}
		if r.audio != nil {
			r.audio.Close()
		}
		if r.microphone != nil {
			r.microphone.Close()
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
		if r.Services != nil && r.Services.Catalog != nil {
			result = errors.Join(result, r.Services.Catalog.Close())
		}
		if r.apple != nil {
			result = errors.Join(result, r.apple.Close())
		}
	})
	return result
}

// cacheStemPath resolves a stored stem path against root; with no root it
// keeps the portable library path.
func cacheStemPath(root, path string) *string {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) && root != "" {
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
	appCfg := r.config.Config()
	root := activeLibraryRoot(appCfg)
	song.FilePath = absolutizeMediaPath(root, song.FilePath)
	song.CdgPath = absolutizeMediaPath(root, song.CdgPath)
	if active := appCfg.ActiveLibrary(); active != nil && active.Kind == model.LibraryKindRemote {
		streamMissingCloudMedia(song)
	}
	return *song, nil
}

// streamMissingCloudMedia marks a cloud library song whose media is not on
// this computer, so playback and separation stream it from the remote.
func streamMissingCloudMedia(song *model.Song) {
	if song.AudioSourceKind != model.AudioSourceOriginal || song.FilePath == nil {
		return
	}
	if !existingRegularFile(song.FilePath) {
		song.AudioSourceKind = model.AudioSourceOriginalRemote
	}
}

func activeLibraryRoot(cfg config.AppConfig) string {
	active := cfg.ActiveLibrary()
	if active == nil {
		return ""
	}
	if active.Kind == model.LibraryKindLocal || active.Kind == model.LibraryKindSyncedFolder {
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

func pcmLoader(resolver audio.SongResolver, remote audio.RemoteRangeResolver) separator.LoadPCMFunc {
	return func(ctx context.Context, songID string) (separator.PCM, error) {
		song, err := resolver.ResolveSong(ctx, songID)
		if err != nil {
			return separator.PCM{}, err
		}
		pcm, err := decodeSongPCM(ctx, song, remote)
		if err != nil {
			return separator.PCM{}, err
		}
		return separator.PCM{SampleRateHz: pcm.SampleRate, Channels: pcm.Channels, Samples: pcm.Samples}, nil
	}
}

func decodeSongPCM(ctx context.Context, song model.Song, remote audio.RemoteRangeResolver) (audio.PCM, error) {
	if song.FilePath == nil || *song.FilePath == "" {
		return audio.PCM{}, fmt.Errorf("song %s has no audio path", song.Hash)
	}
	if err := ctx.Err(); err != nil {
		return audio.PCM{}, err
	}
	if song.IsRemote() {
		reader, size, err := remote.OpenRangeReader(ctx, song.Hash)
		if err != nil {
			return audio.PCM{}, err
		}
		defer reader.Close()
		if !song.IsMediaGZip() {
			pcm, _, err := audio.DecodeReadSeeker(reader)
			return pcm, err
		}
		at, ok := reader.(io.ReaderAt)
		if !ok {
			return audio.PCM{}, errors.New("remote reader cannot read a zip archive")
		}
		archive, err := zip.NewReader(at, size)
		if err != nil {
			return audio.PCM{}, err
		}
		return decodeZipPCM(archive, song)
	}
	if !song.IsMediaGZip() {
		return audio.DecodeFile(*song.FilePath)
	}
	archive, err := zip.OpenReader(*song.FilePath)
	if err != nil {
		return audio.PCM{}, err
	}
	defer archive.Close()
	return decodeZipPCM(&archive.Reader, song)
}

func decodeZipPCM(archive *zip.Reader, song model.Song) (audio.PCM, error) {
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

type LyricsService struct {
	config      *config.Manager
	catalog     *catalog.Service
	credentials credentials.Store
	onUpdate    func(lyrics.Update)
	onMutation  func(libraryID *string)
	mu          sync.Mutex
	key         string
	versionKey  string
	svc         *lyrics.Service
	generation  uint64
	closed      bool
}

type streamingLyricsFetcher struct {
	catalog       *catalog.Service
	sourceID      string
	remoteTrackID string
}

func (f streamingLyricsFetcher) SourceID() string { return f.sourceID }
func (f streamingLyricsFetcher) Fetch(ctx context.Context) (string, bool, error) {
	raw, err := f.catalog.Lyrics(ctx, f.sourceID, f.remoteTrackID)
	return raw, strings.TrimSpace(raw) != "", err
}

func emptyLyricsDocument(songID string) model.LyricsDocument {
	return model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{}, Timing: model.LyricsTimingPlain}
}

func (d *LyricsService) previewLyricsDocument(ctx context.Context, songID string) (model.LyricsDocument, bool) {
	catalogSvc := d.catalog
	sourceID, remoteTrackID, ok := model.ParseStreamingQueueID(songID)
	if !ok || catalogSvc == nil {
		return model.LyricsDocument{}, ok
	}
	track, err := catalogSvc.Track(ctx, sourceID, remoteTrackID)
	if err != nil || track.Title == "" || track.Artist == "" {
		return emptyLyricsDocument(songID), true
	}
	query := lyrics.LookupQuery{TrackName: track.Title, ArtistName: track.Artist}
	if track.Album != nil {
		query.AlbumName = *track.Album
	}
	if track.DurationMS != nil && *track.DurationMS >= 1000 {
		seconds := *track.DurationMS / 1000
		query.DurationSeconds = &seconds
	}
	opts := d.sourceOptions()
	opts.TrackFetcher = streamingLyricsFetcher{catalog: catalogSvc, sourceID: sourceID, remoteTrackID: remoteTrackID}
	return lyrics.FetchPreviewDocument(ctx, songID, query, opts), true
}

const (
	musixmatchCredentialService = "openkara-musixmatch"
	musixmatchCredentialAccount = "api-key"
)

// sourceOptions reads the settings and the key on each lookup, so a change
// applies without reopening the library.
func (d *LyricsService) sourceOptions() lyrics.Options {
	return lyrics.Options{
		Sources: func() []string {
			if d.config == nil {
				return lyrics.DefaultSourceOrder
			}
			cfg := d.config.Config()
			return cfg.EnabledLyricsSources()
		},
		MusixmatchKey: func() string {
			key, _ := d.MusixmatchKey()
			return key
		},
	}
}

// MusixmatchKey returns "" without an error when no key is stored.
func (d *LyricsService) MusixmatchKey() (string, error) {
	if d.credentials == nil {
		return "", nil
	}
	key, err := d.credentials.Get(musixmatchCredentialService, musixmatchCredentialAccount)
	if errors.Is(err, credentials.ErrNotFound) {
		return "", nil
	}
	return strings.TrimSpace(key), err
}

func (d *LyricsService) SetMusixmatchKey(key string) error {
	if d.credentials == nil {
		return errors.New("credential storage is unavailable")
	}
	if key = strings.TrimSpace(key); key != "" {
		return d.credentials.Set(musixmatchCredentialService, musixmatchCredentialAccount, key)
	}
	if err := d.credentials.Delete(musixmatchCredentialService, musixmatchCredentialAccount); err != nil && !errors.Is(err, credentials.ErrNotFound) {
		return err
	}
	return nil
}

func (d *LyricsService) configuredKey() string {
	if d.config == nil {
		return ""
	}
	root := activeLibraryRoot(d.config.Config())
	if root == "" {
		return ""
	}
	return filepath.Join(root, "openkara.db")
}

func (d *LyricsService) active() (*lyrics.Service, error) {
	if d.config == nil {
		return nil, &model.CommandError{Code: model.ErrLibraryUnavailable, Message: "no active library", Fallback: model.FallbackShowEmptyState}
	}
	cfgSnapshot := d.config.Config()
	root := activeLibraryRoot(cfgSnapshot)
	if root == "" {
		return nil, &model.CommandError{Code: model.ErrLibraryUnavailable, Message: "no active library", Fallback: model.FallbackShowEmptyState}
	}
	key := filepath.Join(root, "openkara.db")
	// Capture the owning library alongside the database path so background
	// writes to this database mark its own library dirty even after the user
	// switches to another library mid-upgrade.
	var libraryID *string
	if id := cfgSnapshot.ActiveLibraryID; id != nil {
		idCopy := *id
		libraryID = &idCopy
	}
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
	opts := d.sourceOptions()
	opts.DBPath, opts.LibraryRoot, opts.OnUpdate = key, root, d.onUpdate
	opts.OnMutation = func() {
		if d.onMutation != nil {
			d.onMutation(libraryID)
		}
	}
	svc, err := lyrics.New(opts)
	if err != nil {
		return nil, err
	}
	d.key, d.svc = key, svc
	d.generation++
	return svc, nil
}

// Version returns a monotonic token that changes whenever the active lyrics
// database switches or any lyrics mutation occurs.
func (d *LyricsService) Version() uint64 {
	configuredKey := d.configuredKey()
	d.mu.Lock()
	if configuredKey != d.versionKey {
		d.versionKey = configuredKey
		d.generation++
	}
	gen := d.generation
	svc := d.svc
	d.mu.Unlock()
	var svcVer uint64
	if svc != nil {
		svcVer = svc.Version()
	}
	return (gen << 32) | (svcVer & 0xffffffff)
}

// NoteLibraryMutation invalidates lyrics cached from library writes that do
// not flow through this service, including bulk lyric imports and metadata
// edits that can change online lookup eligibility.
func (d *LyricsService) NoteLibraryMutation() {
	d.mu.Lock()
	svc := d.svc
	d.generation++
	d.mu.Unlock()
	if svc != nil {
		svc.InvalidateMemory()
	}
}

func (d *LyricsService) SetUpdateHook(hook func(lyrics.Update)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onUpdate = hook
	if d.svc != nil {
		d.svc.SetUpdateHook(hook)
	}
}

func (d *LyricsService) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.svc == nil {
		return nil
	}
	err := d.svc.Close()
	d.svc = nil
	d.generation++
	return err
}

func withLyrics[T any](d *LyricsService, fn func(*lyrics.Service) (T, error)) (T, error) {
	var zero T
	svc, err := d.active()
	if err != nil {
		return zero, err
	}
	return fn(svc)
}

func (d *LyricsService) withErr(fn func(*lyrics.Service) error) error {
	svc, err := d.active()
	if err != nil {
		return err
	}
	return fn(svc)
}

func (d *LyricsService) Lyrics(ctx context.Context, songID string, pos *uint64) (model.LyricsDocument, error) {
	if doc, preview := d.previewLyricsDocument(ctx, songID); preview {
		return doc, nil
	}
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsDocument, error) { return svc.Lyrics(ctx, songID, pos) })
}
func (d *LyricsService) FetchOnline(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsFetchResult, error) { return svc.FetchOnline(ctx, songID) })
}
func (d *LyricsService) RetryWordTimed(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsFetchResult, error) { return svc.RetryWordTimed(ctx, songID) })
}
func (d *LyricsService) Save(ctx context.Context, songID, rawLRC string) error {
	return d.withErr(func(svc *lyrics.Service) error { return svc.Save(ctx, songID, rawLRC) })
}
func (d *LyricsService) Import(ctx context.Context, songID, sourcePath string) error {
	return d.withErr(func(svc *lyrics.Service) error { return svc.Import(ctx, songID, sourcePath) })
}
func (d *LyricsService) ExtractEmbedded(ctx context.Context, songID string) (model.LyricsDocument, error) {
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsDocument, error) { return svc.ExtractEmbedded(ctx, songID) })
}
func (d *LyricsService) SourceOptions(ctx context.Context, songID string) (model.LyricsOptions, error) {
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsOptions, error) { return svc.SourceOptions(ctx, songID) })
}
func (d *LyricsService) RefreshSourceOptions(ctx context.Context, songID string) (model.LyricsOptions, error) {
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsOptions, error) { return svc.RefreshSourceOptions(ctx, songID) })
}
func (d *LyricsService) UseSource(ctx context.Context, songID string, source model.LyricsSource) (model.LyricsDocument, error) {
	return withLyrics(d, func(svc *lyrics.Service) (model.LyricsDocument, error) { return svc.UseSource(ctx, songID, source) })
}
func (d *LyricsService) SourcesChanged(ctx context.Context) error {
	return d.withErr(func(svc *lyrics.Service) error { return svc.SourcesChanged(ctx) })
}
func (d *LyricsService) Delete(ctx context.Context, songID string) error {
	return d.withErr(func(svc *lyrics.Service) error { return svc.Delete(ctx, songID) })
}
func (d *LyricsService) DeleteAll(ctx context.Context) (int, error) {
	return withLyrics(d, func(svc *lyrics.Service) (int, error) { return svc.DeleteAll(ctx) })
}
func (d *LyricsService) SetOffset(ctx context.Context, songID string, offsetMS int64) error {
	return d.withErr(func(svc *lyrics.Service) error { return svc.SetOffset(ctx, songID, offsetMS) })
}
func (d *LyricsService) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	_, err := withLyrics(d, func(svc *lyrics.Service) (struct{}, error) {
		return struct{}{}, svc.InvalidateDeletedSongs(ctx, songIDs)
	})
	return err
}
