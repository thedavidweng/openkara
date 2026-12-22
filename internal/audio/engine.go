package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type QueueUpdate struct {
	Queue             []model.QueueItem
	History           []string
	Rotation          model.RotationState
	RotationLibraryID string
}

type Hooks struct {
	Position                func(model.PlaybackPositionEvent)
	State                   func(model.PlaybackSnapshot)
	Peaks                   func(model.PeakLevels)
	Error                   func(model.PlaybackErrorEvent)
	TrackTransition         func(model.TrackTransitionedEvent)
	Queue                   func(QueueUpdate)
	RemotePlaybackReconnect func(model.RemotePlaybackReconnectEvent)
	RemotePlaybackResync    func(model.RemotePlaybackResyncEvent)
	RemotePlaybackFailed    func(model.RemotePlaybackFailedEvent)
}

type SongResolver interface {
	ResolveSong(ctx context.Context, songID string) (model.Song, error)
}

type RemoteRangeResolver interface {
	OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error)
}

type remoteSongWarmer interface {
	WarmMedia(ctx context.Context, songID string, stemPaths []string, bytes uint64)
}

type StreamingPreviewResolver interface {
	Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error)
}

type MapSongResolver map[string]model.Song

func (m MapSongResolver) ResolveSong(_ context.Context, songID string) (model.Song, error) {
	song, ok := m[songID]
	if !ok {
		return model.Song{}, fmt.Errorf("song %s not found", songID)
	}
	return song, nil
}

type WaveformCacheLoadFunc func(ctx context.Context, songID string, buckets int) (model.WaveformData, bool, error)
type WaveformCacheSaveFunc func(ctx context.Context, songID string, buckets int, waveform model.WaveformData) error

// VideoTransport drives an external video page for video-source queue items.
type VideoTransport interface {
	Play(ctx context.Context, songID string) (model.VideoMediaState, error)
	Resume(ctx context.Context) (model.VideoMediaState, error)
	Pause(ctx context.Context) (model.VideoMediaState, error)
	Seek(ctx context.Context, positionMS uint64) (model.VideoMediaState, error)
	SetVolume(ctx context.Context, volume float32) (model.VideoMediaState, error)
	Query(ctx context.Context) (model.VideoMediaState, error)
	Teardown(ctx context.Context) error
}

type EngineOption func(*Engine)

func WithWaveformCache(load WaveformCacheLoadFunc, save WaveformCacheSaveFunc) EngineOption {
	return func(e *Engine) { e.waveformCacheLoad, e.waveformCacheSave = load, save }
}
func WithPlayerFactory(factory PlayerFactory) EngineOption {
	return func(e *Engine) { e.playerFactory = factory }
}
func WithRemoteRangeResolver(resolver RemoteRangeResolver) EngineOption {
	return func(e *Engine) { e.remoteRangeResolver = resolver }
}
func WithStreamingPreviewResolver(resolver StreamingPreviewResolver) EngineOption {
	return func(e *Engine) { e.streamingPreviewResolver = resolver }
}
func WithStreamingMediaClientProvider(provider StreamingMediaClientProvider) EngineOption {
	return func(e *Engine) { e.streamingMediaClientProvider = provider }
}
func WithVideoTransport(transport VideoTransport) EngineOption {
	return func(e *Engine) { e.videoTransport = transport }
}

// SetVideoTransport installs the video transport after construction. The
// composition root uses this because the window-owned webview is created after
// the engine.
func (e *Engine) SetVideoTransport(transport VideoTransport) {
	e.mu.Lock()
	e.videoTransport = transport
	e.mu.Unlock()
}
func WithPCMTap(callback func(uint32, uint16, []float32)) EngineOption {
	return func(e *Engine) { e.pcmTap = callback }
}

type loadedMedia struct {
	song          model.Song
	original      PCM
	originalTrack StemTrack
	stemTracks    []StemTrack
	stemMode      *model.StemMode
	artworkURL    *string
	key           *string
	playbackCtx   context.Context
	cleanup       func()
}

func (m *loadedMedia) Close() {
	if m == nil {
		return
	}
	// Cancel playback-lifetime remote readers before waiting on buffered stream
	// producers; a producer may be blocked inside one of those readers.
	if m.cleanup != nil {
		m.cleanup()
	}
	closeStemTrack(m.originalTrack)
	if m.stemMode != nil {
		closeStemTracks(m.stemTracks)
	}
}

type preparedMedia struct {
	media        *loadedMedia
	requestSong  string
	queueEntryID string
}

// Engine serializes decode/control state; Mixer is the real-time decoder boundary.
type Engine struct {
	*QueueCoordinator
	mu                           sync.Mutex
	resolver                     SongResolver
	remoteRangeResolver          RemoteRangeResolver
	streamingPreviewResolver     StreamingPreviewResolver
	streamingMediaClientProvider StreamingMediaClientProvider
	defaultStreamingMediaOnce    sync.Once
	defaultStreamingMediaClient  *http.Client
	mediaStallTimeout            time.Duration
	videoTransport               VideoTransport
	videoState                   model.VideoMediaState
	videoItem                    model.QueueItem
	videoMonitorRunning          bool
	stemResolver                 StemResolver
	stemOpener                   StemOpener
	parallelStemOpen             bool
	hooks                        atomic.Value
	latestPeaks                  atomic.Value
	peakSeq                      atomic.Uint64
	peakForwardOnce              sync.Once
	playerFactory                PlayerFactory
	pcmTap                       func(uint32, uint16, []float32)
	player                       PlayerHandle
	mixer                        *Mixer
	media                        *loadedMedia
	songID                       *string
	isPlaying                    bool
	levels                       model.StemLevels
	leadVocal                    leadVocalMix
	pitchSemitones               int8
	tempoRate                    float32
	eqEnabled                    bool
	eqGains                      [5]float32
	crossfade                    model.CrossfadeSettings
	generation                   uint64
	transitionSerial             uint64
	prepared                     *preparedMedia
	monitorStop                  chan struct{}
	transitioning                bool
	clockSourceMS                float64
	clockOutputMS                float64
	clockValid                   bool
	closeCtx                     context.Context
	closeCancel                  context.CancelFunc
	preloadToken                 uint64
	preloadPendingEntry          string
	preloadCancel                context.CancelFunc
	preloadDone                  chan struct{}
	// preloadFailure keeps a failed stream preload's error so advancing to
	// that entry skips it without fetching the dead stream a second time.
	preloadFailure struct {
		entryID string
		err     error
	}
	prefetchTimer     *time.Timer
	prefetchCancel    context.CancelFunc
	prefetchDone      chan struct{}
	prefetchSeq       uint64
	waveformCacheLoad WaveformCacheLoadFunc
	waveformCacheSave WaveformCacheSaveFunc
	waveformFlightMu  sync.Mutex
	waveformFlights   map[waveformKey]*waveformFlight
}

func NewEngine(resolver SongResolver, options ...EngineOption) *Engine {
	closeCtx, closeCancel := context.WithCancel(context.Background())
	e := &Engine{QueueCoordinator: NewQueueCoordinator(), resolver: resolver, playerFactory: MyGoPlayerFactory, levels: model.DefaultStemLevels(), leadVocal: leadVocalMix{volume: 1, muted: true}, tempoRate: 1, mediaStallTimeout: defaultMediaStallTimeout, closeCtx: closeCtx, closeCancel: closeCancel}
	for _, option := range options {
		option(e)
	}
	e.QueueCoordinator.SetOnChange(func(update QueueUpdate) {
		if hook := e.currentHooks().Queue; hook != nil {
			hook(update)
		}
		e.kickPreload()
	})
	return e
}

func (e *Engine) SetHooks(hooks Hooks) {
	e.hooks.Store(hooks)
	if hooks.Peaks != nil {
		e.peakForwardOnce.Do(func() { go e.forwardPeaks() })
	}
}

func (e *Engine) currentHooks() Hooks {
	if hooks := e.hooks.Load(); hooks != nil {
		return hooks.(Hooks)
	}
	return Hooks{}
}

func (e *Engine) playbackRequestID() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.generation
}

func (e *Engine) CurrentPeaks() model.PeakLevels {
	if peaks, ok := e.latestPeaks.Load().(model.PeakLevels); ok {
		return peaks
	}
	return model.PeakLevels{}
}

func (e *Engine) forwardPeaks() {
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()
	var delivered uint64
	for {
		select {
		case <-e.closeCtx.Done():
			return
		case <-ticker.C:
		}
		seq := e.peakSeq.Load()
		if seq == delivered {
			continue
		}
		peaks, ok := e.latestPeaks.Load().(model.PeakLevels)
		if !ok {
			continue
		}
		delivered = seq
		if hook := e.currentHooks().Peaks; hook != nil {
			hook(peaks)
		}
	}
}

func (e *Engine) Close() {
	e.closeCancel()
	e.mu.Lock()
	if e.preloadCancel != nil {
		e.preloadCancel()
		e.preloadCancel = nil
	}
	preloadDone := e.preloadDone
	e.preloadPendingEntry, e.preloadDone = "", nil
	if e.prefetchTimer != nil {
		e.prefetchTimer.Stop()
		e.prefetchTimer = nil
	}
	if e.prefetchCancel != nil {
		e.prefetchCancel()
		e.prefetchCancel = nil
	}
	prefetchDone := e.prefetchDone
	e.prefetchDone = nil
	e.stopMonitorLocked()
	if e.player != nil {
		e.player.Close()
	}
	e.preloadToken++
	if e.prepared != nil {
		e.prepared.media.Close()
		e.prepared = nil
	}
	if e.media != nil {
		e.media.Close()
		e.media = nil
	}
	e.mu.Unlock()
	if preloadDone != nil {
		<-preloadDone
	}
	if prefetchDone != nil {
		<-prefetchDone
	}
}

func (e *Engine) resolveSong(ctx context.Context, songID string) (model.Song, error) {
	if e.resolver == nil {
		return model.Song{}, errors.New("audio: no song resolver configured")
	}
	return e.resolver.ResolveSong(ctx, songID)
}

func (e *Engine) openSongReader(ctx context.Context, song model.Song) (io.ReadSeeker, io.Closer, error) {
	if song.IsRemote() && e.remoteRangeResolver != nil {
		reader, _, err := e.remoteRangeResolver.OpenRangeReader(ctx, song.Hash)
		return reader, reader, err
	}
	if song.FilePath == nil || *song.FilePath == "" {
		return nil, nil, fmt.Errorf("song %s has no audio path", song.Hash)
	}
	path := *song.FilePath
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		reader, err := NewHTTPRangeReader(ctx, path, HTTPRangeOptions{Client: http.DefaultClient})
		return reader, nil, err
	}
	file, err := os.Open(path)
	return file, file, err
}

func (e *Engine) decodeOriginalTrack(ctx, playbackCtx context.Context, song model.Song, songID string) (PCM, StemTrack, bool, error) {
	reader, closer, err := e.openSongReader(playbackCtx, song)
	if err != nil {
		return PCM{}, StemTrack{}, false, err
	}
	owned := true
	defer func() {
		if owned && closer != nil {
			_ = closer.Close()
		}
	}()
	isZip := song.IsMediaGZip()
	if isZip {
		if reader, err = extractMediaGZipAudio(reader); err != nil {
			return PCM{}, StemTrack{}, false, fmt.Errorf("decode song %s: %w", songID, err)
		}
	}
	select {
	case <-ctx.Done():
		return PCM{}, StemTrack{}, false, ctx.Err()
	default:
	}
	remote := isRemoteReader(reader)
	hintDurationMS := uint64(0)
	if song.DurationMS > 0 {
		hintDurationMS = uint64(song.DurationMS)
	}
	decoder, _, err := openAudioDecoder(reader, remote, hintDurationMS)
	if err != nil {
		return PCM{}, StemTrack{}, false, fmt.Errorf("decode song %s: %w", songID, err)
	}
	trackCloser := io.Closer(nil)
	if decoder.Len() > 0 && !isZip {
		trackCloser = closer
		owned = closer == nil
	}
	pcm, originalTrack, err := stemTrackFromDecoder(StemRoleOriginal, decoder, trackCloser)
	if err != nil {
		if closer != nil {
			_ = closer.Close()
			owned = false
		}
		if streamCloser, closeOK := decoder.(interface{ Close() error }); closeOK {
			_ = streamCloser.Close()
		}
		return PCM{}, StemTrack{}, false, fmt.Errorf("decode song %s: %w", songID, err)
	}
	return pcm, originalTrack, remote, nil
}

func (e *Engine) decodeSong(ctx context.Context, songID string) (*loadedMedia, error) {
	song, err := e.resolveSong(ctx, songID)
	if err != nil {
		return nil, err
	}
	// Cached stem metadata is a fast local lookup. Resolve it before touching
	// the original so stem media can be opened in parallel with it.
	var stemPaths model.StemPaths
	stemsAvailable := false
	if e.stemResolver != nil {
		if stems, ok, resolveErr := e.stemResolver.ResolveStems(ctx, songID); resolveErr == nil && ok {
			stemPaths, stemsAvailable = stems, true
		}
	}
	// Remote readers can remain installed in the player after this command
	// returns. Give them a playback-lifetime context that still follows request
	// cancellation throughout decoder setup, then detach it only once the media
	// is ready; loadedMedia.Close releases it.
	playbackCtx, playbackCancel := context.WithCancel(context.Background())
	stopWatching := context.AfterFunc(ctx, playbackCancel)
	playbackReady := false
	defer func() {
		if !playbackReady {
			stopWatching()
			playbackCancel()
		}
	}()

	type stemDecodeResult struct {
		tracks []StemTrack
		mode   model.StemMode
		err    error
	}
	var stemResults chan stemDecodeResult
	stemCancel := context.CancelFunc(nil)
	if stemsAvailable {
		stemCtx, cancel := context.WithCancel(ctx)
		stemCancel = cancel
		stemResults = make(chan stemDecodeResult, 1)
		go func() {
			tracks, mode, err := decodePlaybackStemTracks(stemCtx, e.stemOpener, stemPaths, e.parallelStemOpen)
			stemResults <- stemDecodeResult{tracks: tracks, mode: mode, err: err}
		}()
	}
	finishStems := func(cancelFirst bool) stemDecodeResult {
		if stemResults == nil {
			return stemDecodeResult{}
		}
		if cancelFirst {
			stemCancel()
		}
		result := <-stemResults
		stemCancel()
		return result
	}

	decodeOriginal := func() (*loadedMedia, bool, error) {
		pcm, originalTrack, remote, err := e.decodeOriginalTrack(ctx, playbackCtx, song, songID)
		if err != nil {
			return nil, false, err
		}
		return &loadedMedia{song: song, original: pcm, originalTrack: originalTrack, stemTracks: []StemTrack{originalTrack}}, remote, nil
	}

	if song.IsRemote() && stemsAvailable && song.DurationMS > 0 {
		stemResult := finishStems(false)
		stemResults = nil
		if stemResult.err == nil {
			if aligned, alignErr := alignStemTracksToDuration(stemResult.tracks, song.DurationMS); alignErr == nil {
				mode := stemResult.mode
				original := PCM{SampleRate: aligned[0].PCM.SampleRate, Channels: 2, DeclaredFrames: int64(aligned[0].PCM.Frames())}
				media := &loadedMedia{song: song, original: original, originalTrack: StemTrack{}, stemTracks: aligned, stemMode: &mode}
				if err := ctx.Err(); err != nil {
					media.Close()
					return nil, err
				}
				if !stopWatching() || playbackCtx.Err() != nil {
					media.Close()
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					return nil, context.Canceled
				}
				media.cleanup = playbackCancel
				media.playbackCtx = playbackCtx
				playbackReady = true
				return media, nil
			}
		}
	}

	media, originalRemote, err := decodeOriginal()
	stemResult := finishStems(err != nil)
	if err != nil {
		closeStemTracks(stemResult.tracks)
		return nil, err
	}
	if stemsAvailable && stemResult.err == nil {
		if aligned, alignErr := alignStemTracksToOriginal(stemResult.tracks, media.original); alignErr == nil {
			media.stemTracks, media.stemMode = aligned, &stemResult.mode
		}
	}
	// Only start an async PCM lookahead producer for originalTrack when the
	// original track is actually the active playback stream; when cached stems
	// are active, avoid wasting remote bandwidth buffering the unused original.
	if media.stemMode == nil && originalRemote && media.originalTrack.Stream != nil {
		media.originalTrack.Stream = newBufferedDecoder(media.originalTrack.Stream)
		media.stemTracks = []StemTrack{media.originalTrack}
	}
	if err := ctx.Err(); err != nil {
		media.Close()
		return nil, err
	}
	if !stopWatching() || playbackCtx.Err() != nil {
		media.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, context.Canceled
	}
	media.cleanup = playbackCancel
	media.playbackCtx = playbackCtx
	playbackReady = true
	return media, nil
}

func (e *Engine) decodePlaybackSong(ctx context.Context, songID string) (*loadedMedia, error) {
	if sourceID, remoteTrackID, ok := model.ParseStreamingQueueID(songID); ok {
		if e.streamingPreviewResolver == nil {
			return nil, errors.New("audio: no streaming preview resolver configured")
		}
		preview, err := e.streamingPreviewResolver.Preview(ctx, sourceID, remoteTrackID)
		if err != nil {
			return nil, err
		}
		return e.mediaForPreview(ctx, preview)
	}
	return e.decodeSong(ctx, songID)
}

func (e *Engine) installMediaLocked(media *loadedMedia, startMS uint64, autoplay bool, useCrossfade bool) (model.PlaybackSnapshot, error) {
	e.leadVocal.apply(media.stemTracks)
	mixer, err := NewMixer(media.stemTracks)
	if err != nil {
		media.Close()
		return model.PlaybackSnapshot{}, err
	}
	e.pitchSemitones, e.tempoRate = 0, 1
	mixer.SetStemLevels(e.levels)
	mixer.SetPitchSemitones(0)
	mixer.SetTempoRate(1)
	_ = mixer.SetEQGains(e.eqGains)
	mixer.SetEQEnabled(e.eqEnabled)
	mixer.SetMeterCallback(func(metering Metering) {
		e.latestPeaks.Store(metering.Peaks)
		e.peakSeq.Add(1)
	})
	if e.pcmTap != nil {
		mixer.SetPCMTap(e.pcmTap)
	}
	player := e.playerFactory(mixer)
	e.generation++
	generation := e.generation
	player.OnEnd(func() { go e.handlePlayerEnd(generation) })
	if startMS > 0 {
		player.Seek(time.Duration(startMS) * time.Millisecond)
	}
	e.clockSourceMS, e.clockOutputMS, e.clockValid = float64(startMS), durationMilliseconds(player.Position()), true
	e.stopMonitorLocked()
	outgoing, outgoingMedia := e.player, e.media
	if outgoing != nil {
		if useCrossfade && e.crossfade.Enabled && e.crossfade.DurationMS > 0 {
			e.crossfadePlayers(outgoing, player, time.Duration(e.crossfade.DurationMS)*time.Millisecond, outgoingMedia.Close)
		} else {
			outgoing.Close()
			outgoingMedia.Close()
		}
	} else if outgoingMedia != nil {
		outgoingMedia.Close()
	}
	e.player, e.mixer, e.media = player, mixer, media
	e.songID = ptrOf(media.song.Hash)
	e.isPlaying = autoplay
	if autoplay {
		player.Play()
	}
	e.startMonitorLocked(generation)
	return e.snapshotLocked(), nil
}

func (e *Engine) crossfadePlayers(outgoing, incoming PlayerHandle, duration time.Duration, cleanup func()) {
	incoming.SetVolume(0)
	steps := max(1, int(duration/(20*time.Millisecond)))
	go func() {
		for step := 1; step <= steps; step++ {
			time.Sleep(duration / time.Duration(steps))
			outGain, inGain := EqualPowerGains(uint64(step), uint64(steps+1))
			incoming.SetVolume(float64(inGain))
			outgoing.SetVolume(float64(outGain))
		}
		outgoing.Close()
		cleanup()
		incoming.SetVolume(1)
	}()
}

func (e *Engine) startMonitorLocked(generation uint64) {
	stop := make(chan struct{})
	e.monitorStop = stop
	go func() {
		ticker := time.NewTicker(33 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			e.mu.Lock()
			if e.generation != generation {
				e.mu.Unlock()
				return
			}
			snapshot := e.snapshotLocked()
			shouldCrossfade := e.shouldCrossfadeLocked()
			e.mu.Unlock()
			if hook := e.currentHooks().Position; hook != nil {
				hook(model.PlaybackPositionEvent{MS: snapshot.PositionMS, TransportGeneration: generation, Snapshot: snapshot})
			}
			if shouldCrossfade {
				go func() { _ = e.advanceTrack(context.Background(), true, true) }()
			}
		}
	}()
}

func (e *Engine) stopMonitorLocked() {
	if e.monitorStop != nil {
		close(e.monitorStop)
		e.monitorStop = nil
	}
}

func (e *Engine) shouldCrossfadeLocked() bool {
	if !e.crossfade.Enabled || e.transitioning || !e.isPlaying || e.mixer == nil || e.media == nil {
		return false
	}
	if next := e.QueueCoordinator.Peek(); next != nil && model.IsYouTubeQueueID(next.SongID) {
		return false
	}
	if e.prepared == nil && (e.preloadPendingEntry != "" || e.QueueCoordinator.Peek() == nil) {
		return false
	}
	rate := uint32(e.mixer.SampleRate())
	durationFrames := uint64(e.media.original.Frames())
	durationMS := e.media.original.DurationMS()
	positionMS := e.positionMSLocked(&durationMS)
	remainingMS := uint64(0)
	if durationMS > positionMS {
		remainingMS = durationMS - positionMS
	}
	remainingFrames := remainingMS * uint64(rate) / 1000
	incomingFrames := durationFrames
	if e.prepared != nil {
		incomingFrames = uint64(e.prepared.media.original.Frames())
	}
	effective, ok := EffectiveOverlapFrames(e.crossfade.DurationMS, rate, durationFrames, incomingFrames, remainingFrames)
	return ok && remainingFrames <= effective
}

func durationMilliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}

// updateClockLocked converts the output device's presented clock back to source-media time.
func (e *Engine) updateClockLocked() {
	if e.player == nil {
		return
	}
	outputMS := durationMilliseconds(e.player.Position())
	if !e.clockValid {
		e.clockOutputMS, e.clockValid = outputMS, true
		return
	}
	if delta := outputMS - e.clockOutputMS; delta > 0 {
		e.clockSourceMS += delta * float64(ClampTempo(e.tempoRate))
	}
	e.clockOutputMS = outputMS
}

func (e *Engine) positionMSLocked(duration *uint64) uint64 {
	e.updateClockLocked()
	position := e.clockSourceMS
	if e.player == nil && e.mixer != nil {
		position = float64(e.mixer.SourcePositionMS())
	}
	if duration != nil {
		position = min(position, float64(*duration))
	}
	return uint64(max(position, 0) + 0.5)
}

func ptrOf[T any](v T) *T { return &v }

func ptrCopy[T any](v *T) *T {
	if v == nil {
		return nil
	}
	return ptrOf(*v)
}

func lockDo(mu *sync.Mutex, fn func()) { mu.Lock(); defer mu.Unlock(); fn() }

func locked[T any](mu *sync.Mutex, fn func() T) T { mu.Lock(); defer mu.Unlock(); return fn() }

func mixerDo(m *Mixer, fn func(*Mixer)) {
	if m != nil {
		fn(m)
	}
}

func playerDo(p PlayerHandle, fn func()) error {
	if p == nil {
		return ErrNoTrack
	}
	fn()
	return nil
}

func (e *Engine) setPlayingLocked(playing bool) error {
	return playerDo(e.player, func() {
		if playing {
			e.player.Play()
		} else {
			e.player.Pause()
		}
		e.isPlaying = playing
	})
}

func mixerEQGains(m *Mixer, gains [5]float32) error {
	if m == nil {
		return nil
	}
	return m.SetEQGains(gains)
}

func (e *Engine) snapshotLocked() model.PlaybackSnapshot {
	var duration *uint64
	var title, artist, artworkURL, key *string
	state := model.PlaybackIdle
	video := e.videoActiveLocked()
	if video {
		duration = ptrCopy(e.videoState.DurationMS)
		title, artist = ptrCopy(e.videoItem.Title), ptrCopy(e.videoItem.Artist)
		state = model.PlaybackPlaying
	} else if e.media != nil {
		duration = ptrOf(e.media.original.DurationMS())
		title, artist = ptrCopy(e.media.song.Title), ptrCopy(e.media.song.Artist)
		artworkURL, key = ptrCopy(e.media.artworkURL), ptrCopy(e.media.key)
		state = model.PlaybackPlaying
	}
	position := e.positionMSLocked(duration)
	if video {
		position = e.videoState.CurrentTimeMS
		if duration != nil {
			position = min(position, *duration)
		}
	}
	buffered := uint64(0)
	if duration != nil {
		buffered = *duration
	}
	stemMode := (*model.StemMode)(nil)
	if !video && e.media != nil {
		stemMode = e.media.stemMode
	}
	previewStems := []model.PreviewStemChannel{}
	if !video && e.mixer != nil {
		previewStems = e.mixer.PreviewStemStates()
	}
	stemLevels := e.levels
	pitch, tempo := e.pitchSemitones, e.tempoRate
	if video {
		stemLevels = model.DefaultStemLevels()
		stemLevels.Master = e.levels.Master
		pitch, tempo = 0, 1
	}
	return model.PlaybackSnapshot{SongID: ptrCopy(e.songID), Title: title, Artist: artist, ArtworkURL: artworkURL, Key: key, TransportGeneration: e.generation, State: state, IsPlaying: e.isPlaying, PositionMS: position, DurationMS: duration, BufferedMS: buffered, Volume: e.levels.Master, StemVolumes: stemLevels, HasStems: stemMode != nil, StemMode: ptrCopy(stemMode), PreviewStems: previewStems, PitchSemitones: pitch, TempoRate: tempo}
}

func (e *Engine) publishState(snapshot model.PlaybackSnapshot) {
	if hook := e.currentHooks().State; hook != nil {
		hook(snapshot)
	}
}

func (e *Engine) videoActiveLocked() bool {
	return e.songID != nil && model.IsYouTubeQueueID(*e.songID)
}

func (e *Engine) startVideo(ctx context.Context, item model.QueueItem) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	transport := locked(&e.mu, func() VideoTransport { return e.videoTransport })
	if transport == nil {
		return model.PlaybackSnapshot{}, errors.New("video transport is not available")
	}

	e.mu.Lock()
	e.invalidatePreloadLocked()
	e.stopMonitorLocked()
	outgoing, outgoingMedia := e.player, e.media
	e.player, e.mixer, e.media = nil, nil, nil
	e.songID = nil
	e.isPlaying = false
	e.clockSourceMS, e.clockOutputMS, e.clockValid = 0, 0, false
	e.mu.Unlock()
	if outgoing != nil {
		outgoing.Close()
	}
	if outgoingMedia != nil {
		outgoingMedia.Close()
	}

	state, err := transport.Play(ctx, item.SongID)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if volume := locked(&e.mu, func() float32 { return e.levels.Master }); volume != 1 {
		if volumeState, volumeErr := transport.SetVolume(ctx, volume); volumeErr == nil {
			state = volumeState
		}
	}
	e.mu.Lock()
	e.generation++
	generation := e.generation
	e.songID = ptrOf(item.SongID)
	e.videoItem = item
	e.videoState = state
	e.isPlaying = true
	e.pitchSemitones, e.tempoRate = 0, 1
	snapshot := e.snapshotLocked()
	e.startVideoMonitorLocked(generation)
	e.mu.Unlock()
	e.publishState(snapshot)
	e.kickPreload()
	return snapshot, nil
}

func (e *Engine) startVideoMonitorLocked(generation uint64) {
	stop := make(chan struct{})
	e.monitorStop = stop
	e.videoMonitorRunning = true
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			e.mu.Lock()
			if e.generation == generation {
				e.videoMonitorRunning = false
			}
			e.mu.Unlock()
		}()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			transport := locked(&e.mu, func() VideoTransport {
				if e.generation != generation || !e.videoActiveLocked() {
					return nil
				}
				return e.videoTransport
			})
			if transport == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			state, err := transport.Query(ctx)
			cancel()
			if err != nil {
				continue
			}
			e.mu.Lock()
			if e.generation != generation || !e.videoActiveLocked() {
				e.mu.Unlock()
				return
			}
			e.videoState = state
			if state.Ended {
				e.isPlaying = false
			}
			// A recreated webview (audience ownership switch) autoplays even when
			// the engine is paused; reassert the pause. The reverse direction is
			// left alone so page-initiated pauses and initial loading are not fought.
			correctPause := !state.Ended && !e.isPlaying && !state.Paused
			snapshot := e.snapshotLocked()
			e.mu.Unlock()
			if correctPause {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if corrected, err := transport.Pause(ctx); err == nil {
					e.mu.Lock()
					if e.generation == generation && e.videoActiveLocked() {
						e.videoState = corrected
					}
					e.mu.Unlock()
				}
				cancel()
			}
			if hook := e.currentHooks().Position; hook != nil {
				hook(model.PlaybackPositionEvent{MS: snapshot.PositionMS, TransportGeneration: generation, Snapshot: snapshot})
			}
			if state.Ended {
				_ = e.advanceTrack(context.Background(), true, false)
				return
			}
		}
	}()
}

func (e *Engine) teardownVideo(ctx context.Context) error {
	e.mu.Lock()
	transport, active := e.videoTransport, e.videoActiveLocked()
	e.mu.Unlock()
	if !active || transport == nil {
		return nil
	}
	return transport.Teardown(ctx)
}

func (e *Engine) controlVideo(ctx context.Context, control func(VideoTransport) (model.VideoMediaState, error), playing bool) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	transport, active := e.videoTransport, e.videoActiveLocked()
	e.mu.Unlock()
	if !active {
		return model.PlaybackSnapshot{}, ErrNoTrack
	}
	if transport == nil {
		return model.PlaybackSnapshot{}, errors.New("video transport is not available")
	}
	state, err := control(transport)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	var snapshot model.PlaybackSnapshot
	e.mu.Lock()
	if e.videoActiveLocked() {
		e.videoState = state
		e.isPlaying = playing
		if playing && !e.videoMonitorRunning {
			e.startVideoMonitorLocked(e.generation)
		}
		snapshot = e.snapshotLocked()
	}
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) Snapshot(ctx context.Context) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	return locked(&e.mu, func() model.PlaybackSnapshot { return e.snapshotLocked() }), nil
}

func (e *Engine) pushCurrentToHistory() {
	if current := locked(&e.mu, func() string {
		if e.songID == nil {
			return ""
		}
		return *e.songID
	}); current != "" {
		e.QueueCoordinator.PushHistory(current)
	}
}

func (e *Engine) Load(ctx context.Context, songID string, startMS uint64, autoplay bool) (model.PlaybackSnapshot, error) {
	if model.IsYouTubeQueueID(songID) {
		return e.LoadVideo(ctx, model.QueueItem{SongID: songID})
	}
	e.pushCurrentToHistory()
	if err := e.teardownVideo(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	media, err := e.decodePlaybackSong(ctx, songID)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	e.mu.Lock()
	snapshot, err := e.installMediaLocked(media, startMS, autoplay, false)
	e.mu.Unlock()
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	e.publishState(snapshot)
	e.kickPreload()
	return snapshot, nil
}

// LoadVideo starts a video-source item whose queue metadata is already known.
func (e *Engine) LoadVideo(ctx context.Context, item model.QueueItem) (model.PlaybackSnapshot, error) {
	if !model.IsYouTubeQueueID(item.SongID) {
		return model.PlaybackSnapshot{}, errors.New("audio: video queue id must use the yt: prefix")
	}
	e.pushCurrentToHistory()
	return e.startVideo(ctx, item)
}

// mutateSnapshot centralizes the lock/snapshot/publish boilerplate used by control methods.
func (e *Engine) mutateSnapshot(mutate func() error) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	err := mutate()
	var snapshot model.PlaybackSnapshot
	if err == nil {
		snapshot = e.snapshotLocked()
	}
	e.mu.Unlock()
	if err == nil {
		e.publishState(snapshot)
	}
	return snapshot, err
}

var (
	ErrNoTrack    = errors.New("audio: no track loaded")
	ErrQueueEmpty = errors.New("audio: queue is empty")
)

func (e *Engine) Play(ctx context.Context) (model.PlaybackSnapshot, error) {
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) { return transport.Resume(ctx) }, true)
	}
	e.mu.Lock()
	idle := e.media == nil
	queued := e.QueueCoordinator.Peek() != nil
	e.mu.Unlock()
	if idle && queued {
		if err := e.advanceTrack(ctx, false, false); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		return e.Snapshot(ctx)
	}
	return e.mutateSnapshot(func() error { return e.setPlayingLocked(true) })
}

func (e *Engine) Pause(ctx context.Context) (model.PlaybackSnapshot, error) {
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) { return transport.Pause(ctx) }, false)
	}
	return e.mutateSnapshot(func() error { return e.setPlayingLocked(false) })
}

func (e *Engine) Stop(ctx context.Context) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		if e.player != nil {
			e.player.Stop()
		}
		e.clockSourceMS, e.clockOutputMS, e.clockValid = 0, 0, e.player != nil
		e.isPlaying = false
		return nil
	})
}

func (e *Engine) resetClockLocked(positionMS uint64) {
	e.clockSourceMS = float64(positionMS)
	if e.player != nil {
		e.clockOutputMS = durationMilliseconds(e.player.Position())
	} else {
		e.clockOutputMS = float64(positionMS)
	}
	e.clockValid = true
}

func (e *Engine) Seek(ctx context.Context, positionMS uint64) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	playing, active := e.isPlaying, e.videoActiveLocked()
	e.mu.Unlock()
	if active {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) { return transport.Seek(ctx, positionMS) }, playing)
	}
	return e.mutateSnapshot(func() error {
		if e.mixer == nil {
			return ErrNoTrack
		}
		if e.player != nil {
			e.player.Seek(time.Duration(positionMS) * time.Millisecond)
		} else if err := e.mixer.SetPosition(int64(positionMS) * int64(e.mixer.SampleRate()) / 1000); err != nil {
			return err
		}
		e.resetClockLocked(positionMS)
		return nil
	})
}

func (e *Engine) SetVolume(ctx context.Context, volume float32) (model.PlaybackSnapshot, error) {
	volume = clampUnitVolume(volume)
	e.mu.Lock()
	playing, active := e.isPlaying, e.videoActiveLocked()
	e.mu.Unlock()
	if active {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) {
			state, err := transport.SetVolume(ctx, volume)
			if err == nil {
				e.mu.Lock()
				e.levels.Master = volume
				e.mu.Unlock()
			}
			return state, err
		}, playing)
	}
	return e.mutateSnapshot(func() error {
		e.levels.Master = volume
		mixerDo(e.mixer, func(m *Mixer) { m.SetStemLevels(e.levels) })
		return nil
	})
}

func (e *Engine) SetStemLevels(ctx context.Context, levels model.StemLevels) (model.PlaybackSnapshot, error) {
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.Snapshot(ctx)
	}
	return e.mutateSnapshot(func() error {
		e.levels = levels
		mixerDo(e.mixer, func(m *Mixer) { m.SetStemLevels(levels) })
		return nil
	})
}

func (e *Engine) SetPreviewStemState(ctx context.Context, stemID string, volume *float32, muted *bool) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.Snapshot(ctx)
	}
	return e.mutateSnapshot(func() error {
		if e.mixer == nil {
			return ErrNoTrack
		}
		if !e.mixer.SetPreviewStemState(stemID, volume, muted) {
			return fmt.Errorf("audio: preview stem %s not found", stemID)
		}
		if mix, ok := e.mixer.soloLeadVocal(stemID); ok {
			e.leadVocal = mix
		}
		return nil
	})
}

// LoadStems resolves the current song's cached separated stems and attaches
// them without restarting playback. It is the backend equivalent of the Tauri
// load_stems command after a separation job finishes.
func (e *Engine) LoadStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.Snapshot(ctx)
	}
	e.mu.Lock()
	songID := ""
	if e.songID != nil {
		songID = *e.songID
	}
	resolver := e.stemResolver
	e.mu.Unlock()
	if songID == "" {
		return model.PlaybackSnapshot{}, ErrNoTrack
	}
	if resolver == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no stem resolver configured")
	}
	stems, ok, err := resolver.ResolveStems(ctx, songID)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if !ok {
		return model.PlaybackSnapshot{}, errors.New("audio: no cached stems for the loaded song")
	}
	return e.AttachStems(ctx, songID, stems)
}

func (e *Engine) AttachStems(ctx context.Context, songID string, stems model.StemPaths) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	e.mu.Lock()
	loaded := e.media != nil && e.songID != nil && *e.songID == songID
	var original PCM
	if loaded {
		original = e.media.original
	}
	e.mu.Unlock()
	if !loaded {
		return model.PlaybackSnapshot{}, errors.New("audio: stems do not belong to the loaded song")
	}
	tracks, mode, err := decodePlaybackStemTracks(ctx, e.stemOpener, stems, e.parallelStemOpen)
	if err == nil {
		tracks, err = alignStemTracksToOriginal(tracks, original)
	}
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	attachOK := false
	defer func() {
		if !attachOK {
			closeStemTracks(tracks)
		}
	}()
	return e.mutateSnapshot(func() error {
		if e.media == nil || e.songID == nil || *e.songID != songID {
			return errors.New("audio: stems do not belong to the loaded song")
		}
		if e.mixer == nil {
			return ErrNoTrack
		}
		positionMS := e.positionMSLocked(nil)
		frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
		if err := e.mixer.SetStemTracksAtFrame(tracks, frame); err != nil {
			return err
		}
		if e.player != nil {
			e.player.Seek(time.Duration(positionMS) * time.Millisecond)
		}
		e.mixer.SetStemLevels(e.levels)
		e.resetClockLocked(positionMS)
		if e.media.stemMode != nil {
			closeStemTracks(e.media.stemTracks)
		}
		e.media.stemTracks, e.media.stemMode = tracks, &mode
		attachOK = true
		return nil
	})
}

func stemTrackIsEmpty(track StemTrack) bool {
	return track.Stream == nil && len(track.PCM.Samples) == 0
}

func (e *Engine) decodeLazyOriginal(ctx context.Context, media *loadedMedia) (PCM, StemTrack, context.CancelFunc, error) {
	parent := media.playbackCtx
	if parent == nil {
		parent = context.Background()
	}
	lazyCtx, lazyCancel := context.WithCancel(parent)
	stopWatching := context.AfterFunc(ctx, lazyCancel)
	keep := false
	defer func() {
		if !keep {
			stopWatching()
			lazyCancel()
		}
	}()
	pcm, track, remote, err := e.decodeOriginalTrack(ctx, lazyCtx, media.song, media.song.Hash)
	if err != nil {
		return PCM{}, StemTrack{}, nil, err
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			closeStemTrack(track)
		}
	}()
	if err := ctx.Err(); err != nil {
		return PCM{}, StemTrack{}, nil, err
	}
	if !stopWatching() || lazyCtx.Err() != nil {
		if err := ctx.Err(); err != nil {
			return PCM{}, StemTrack{}, nil, err
		}
		return PCM{}, StemTrack{}, nil, context.Canceled
	}
	if remote && track.Stream != nil {
		track.Stream = newBufferedDecoder(track.Stream)
	}
	closeOnError = false
	keep = true
	return pcm, track, lazyCancel, nil
}

// DisableStems switches playback back to the original mix.
func (e *Engine) DisableStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	return e.DetachStems(ctx)
}

func (e *Engine) DetachStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	media := e.media
	generation := e.generation
	lazyOriginal := media != nil && stemTrackIsEmpty(media.originalTrack)
	e.mu.Unlock()

	var pcm PCM
	var lazyTrack StemTrack
	var lazyCancel context.CancelFunc
	if lazyOriginal {
		var err error
		pcm, lazyTrack, lazyCancel, err = e.decodeLazyOriginal(ctx, media)
		if err != nil {
			return model.PlaybackSnapshot{}, err
		}
		installed := false
		defer func() {
			if !installed {
				lazyCancel()
				closeStemTrack(lazyTrack)
			}
		}()
		return e.mutateSnapshot(func() error {
			if e.media == nil {
				return ErrNoTrack
			}
			if e.media != media || e.generation != generation {
				return errors.New("audio: playback changed while loading original")
			}
			if stemTrackIsEmpty(e.media.originalTrack) {
				e.media.original, e.media.originalTrack = pcm, lazyTrack
				previousCleanup := e.media.cleanup
				e.media.cleanup = func() {
					lazyCancel()
					if previousCleanup != nil {
						previousCleanup()
					}
				}
				installed = true
			}
			originalTracks := []StemTrack{e.media.originalTrack}
			positionMS := e.positionMSLocked(nil)
			if e.mixer != nil {
				frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
				if err := e.mixer.SetStemTracksAtFrame(originalTracks, frame); err != nil {
					return err
				}
				if e.player != nil {
					e.player.Seek(time.Duration(positionMS) * time.Millisecond)
				}
				e.mixer.SetStemLevels(e.levels)
			}
			oldTracks, hadStems := e.media.stemTracks, e.media.stemMode != nil
			e.media.stemTracks, e.media.stemMode = originalTracks, nil
			if hadStems {
				closeStemTracks(oldTracks)
			}
			e.resetClockLocked(positionMS)
			return nil
		})
	}

	return e.mutateSnapshot(func() error {
		if e.media == nil {
			return ErrNoTrack
		}
		originalTracks := []StemTrack{e.media.originalTrack}
		positionMS := e.positionMSLocked(nil)
		if e.mixer != nil {
			frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
			if err := e.mixer.SetStemTracksAtFrame(originalTracks, frame); err != nil {
				return err
			}
			if e.player != nil {
				e.player.Seek(time.Duration(positionMS) * time.Millisecond)
			}
			e.mixer.SetStemLevels(e.levels)
		}
		oldTracks, hadStems := e.media.stemTracks, e.media.stemMode != nil
		e.media.stemTracks, e.media.stemMode = originalTracks, nil
		if hadStems {
			closeStemTracks(oldTracks)
		}
		e.resetClockLocked(positionMS)
		return nil
	})
}

func (e *Engine) SetPitchSemitones(ctx context.Context, semitones int8) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		e.pitchSemitones = ClampSemitones(semitones)
		mixerDo(e.mixer, func(m *Mixer) { m.SetPitchSemitones(e.pitchSemitones) })
		return nil
	})
}

func (e *Engine) SetTempoRate(ctx context.Context, rate float32) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		e.updateClockLocked()
		e.tempoRate = ClampTempo(rate)
		mixerDo(e.mixer, func(m *Mixer) { m.SetTempoRate(e.tempoRate) })
		return nil
	})
}

func (e *Engine) SetEqEnabled(ctx context.Context, enabled bool) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		e.eqEnabled = enabled
		mixerDo(e.mixer, func(m *Mixer) { m.SetEQEnabled(enabled) })
		return nil
	})
}

func (e *Engine) SetEqGains(ctx context.Context, gains [5]float32) (model.PlaybackSnapshot, error) {
	if err := ValidateGains(gains[:]); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	return e.mutateSnapshot(func() error { e.eqGains = gains; return mixerEQGains(e.mixer, gains) })
}

func (e *Engine) SetCrossfade(ctx context.Context, settings model.CrossfadeSettings) error {
	lockDo(&e.mu, func() { e.crossfade = settings })
	return nil
}

func (e *Engine) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	e.mu.Lock()
	e.invalidatePreloadLocked()
	currentDeleted := e.songID != nil && slices.Contains(songIDs, *e.songID)
	if e.prepared != nil && slices.Contains(songIDs, e.prepared.requestSong) {
		e.prepared.media.Close()
		e.prepared = nil
	}
	if currentDeleted {
		e.stopMonitorLocked()
		if e.player != nil {
			e.player.Close()
		}
		e.player, e.mixer, e.songID, e.isPlaying = nil, nil, nil, false
		if e.media != nil {
			e.media.Close()
			e.media = nil
		}
	}
	e.mu.Unlock()
	for _, songID := range songIDs {
		queue, _ := e.QueueCoordinator.Snapshot()
		for _, item := range queue {
			if item.SongID == songID {
				e.QueueCoordinator.Remove(item.ID)
			}
		}
	}
	return nil
}

func (e *Engine) Waveform(ctx context.Context, songID string, buckets int) (model.WaveformData, error) {
	return e.waveformSingleflight(ctx, songID, buckets)
}

func (e *Engine) handlePlayerEnd(generation uint64) {
	e.mu.Lock()
	if generation != e.generation {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	_ = e.advanceTrack(context.Background(), true, false)
}

func queueEntryTitle(item *model.QueueItem, fallback string) string {
	if item != nil && item.Title != nil && *item.Title != "" {
		return *item.Title
	}
	return fallback
}

func (e *Engine) advanceTrack(ctx context.Context, automatic bool, useCrossfade bool) error {
	e.mu.Lock()
	if e.transitioning {
		e.mu.Unlock()
		return nil
	}
	e.transitioning = true
	for e.prepared == nil && e.preloadDone != nil {
		next := e.QueueCoordinator.Peek()
		if next == nil || e.preloadPendingEntry != next.ID {
			break
		}
		done := e.preloadDone
		e.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return ctx.Err()
		}
		e.mu.Lock()
	}
	fromSong := ""
	if e.songID != nil {
		fromSong = *e.songID
	}
	var media *loadedMedia
	var nextItem *model.QueueItem
	if e.prepared != nil {
		media = e.prepared.media
		requestSong := e.prepared.requestSong
		queueEntryID := e.prepared.queueEntryID
		e.prepared = nil
		if queueEntryID != "" {
			nextItem = e.QueueCoordinator.PopIfEntry(queueEntryID)
		}
		if nextItem == nil {
			nextItem = &model.QueueItem{SongID: requestSong}
		}
	} else if next := e.QueueCoordinator.Pop(); next != nil {
		item := *next
		nextItem = &item
	}
	preloadFailure := e.preloadFailure
	e.invalidatePreloadLocked()
	e.mu.Unlock()

	var err error
	var videoItem *model.QueueItem
	for media == nil {
		if nextItem == nil || nextItem.SongID == "" {
			e.mu.Lock()
			e.transitioning, e.isPlaying = false, false
			e.mu.Unlock()
			return ErrQueueEmpty
		}
		nextSong := nextItem.SongID
		if model.IsYouTubeQueueID(nextSong) {
			videoItem = nextItem
			break
		}
		if err = e.teardownVideo(ctx); err != nil {
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return err
		}
		if nextItem.ID != "" && nextItem.ID == preloadFailure.entryID {
			err = preloadFailure.err
		} else {
			media, err = e.decodePlaybackSong(ctx, nextSong)
		}
		if err == nil {
			break
		}
		if _, _, stream := model.ParseStreamingQueueID(nextSong); !stream {
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return err
		}
		e.publishStreamSkipped(nextSong, queueEntryTitle(nextItem, nextSong), err)
		media = nil
		if next := e.QueueCoordinator.Pop(); next != nil {
			item := *next
			nextItem = &item
		} else {
			nextItem = nil
		}
	}
	if videoItem != nil {
		e.mu.Lock()
		e.transitioning = false
		e.mu.Unlock()
		snapshot, startErr := e.startVideo(ctx, *videoItem)
		if startErr != nil {
			return startErr
		}
		e.mu.Lock()
		if fromSong != "" {
			e.QueueCoordinator.PushHistory(fromSong)
		}
		e.transitionSerial++
		transitionSerial := e.transitionSerial
		e.mu.Unlock()
		if automatic && fromSong != "" && snapshot.SongID != nil {
			if hook := e.currentHooks().TrackTransition; hook != nil {
				hook(model.TrackTransitionedEvent{TransitionSerial: transitionSerial, FromSongID: fromSong, ToSongID: *snapshot.SongID, State: snapshot})
			}
		}
		return nil
	}
	e.mu.Lock()
	snapshot, installErr := e.installMediaLocked(media, 0, true, useCrossfade)
	if fromSong != "" {
		e.QueueCoordinator.PushHistory(fromSong)
	}
	e.transitioning = false
	e.transitionSerial++
	transitionSerial := e.transitionSerial
	e.mu.Unlock()
	if installErr != nil {
		return installErr
	}
	e.publishState(snapshot)
	e.kickPreload()
	if automatic && fromSong != "" && snapshot.SongID != nil {
		if hook := e.currentHooks().TrackTransition; hook != nil {
			hook(model.TrackTransitionedEvent{TransitionSerial: transitionSerial, FromSongID: fromSong, ToSongID: *snapshot.SongID, State: snapshot})
		}
	}
	return nil
}

func (e *Engine) Next(ctx context.Context) error { return e.advanceTrack(ctx, false, false) }

func (e *Engine) Prev(ctx context.Context) error {
	previous := e.QueueCoordinator.PeekHistory()
	if previous == nil {
		if locked(&e.mu, func() bool { return e.player == nil && !e.videoActiveLocked() }) {
			return errors.New("audio: no previous track")
		}
		_, err := e.Seek(ctx, 0)
		return err
	}
	e.mu.Lock()
	currentSong := ""
	var currentItem model.QueueItem
	if e.songID != nil {
		currentSong = *e.songID
		currentItem.SongID = currentSong
		if e.media != nil {
			currentItem.Title, currentItem.Artist = e.media.song.Title, e.media.song.Artist
		} else if e.videoActiveLocked() {
			currentItem.Title, currentItem.Artist = e.videoItem.Title, e.videoItem.Artist
		}
	}
	e.mu.Unlock()
	if model.IsYouTubeQueueID(*previous) {
		_, err := e.startVideo(ctx, model.QueueItem{SongID: *previous})
		if err == nil {
			e.QueueCoordinator.PopHistory()
			if currentSong != "" {
				e.QueueCoordinator.pushFront(currentItem)
			}
		}
		return err
	}
	if err := e.teardownVideo(ctx); err != nil {
		return err
	}
	media, err := e.decodePlaybackSong(ctx, *previous)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.invalidatePreloadLocked()
	snapshot, installErr := e.installMediaLocked(media, 0, true, false)
	if installErr == nil {
		e.QueueCoordinator.PopHistory()
		if currentSong != "" {
			e.QueueCoordinator.pushFront(currentItem)
		}
	}
	e.mu.Unlock()
	if installErr == nil {
		e.publishState(snapshot)
		e.kickPreload()
	}
	return installErr
}

// Mixer returns the active decoder for tests and output integration wiring.
func (e *Engine) Mixer() *Mixer { return locked(&e.mu, func() *Mixer { return e.mixer }) }

// PrefetchSong debounces selection-driven remote warmup. It is best-effort and
// never blocks the UI thread.
func (e *Engine) PrefetchSong(songID string) {
	if songID == "" || model.IsYouTubeQueueID(songID) {
		return
	}
	if _, _, streaming := model.ParseStreamingQueueID(songID); streaming {
		return
	}
	e.mu.Lock()
	if e.closeCtx.Err() != nil ||
		(e.songID != nil && *e.songID == songID) ||
		(e.media != nil && e.media.song.Hash == songID) ||
		(e.prepared != nil && e.prepared.requestSong == songID) {
		e.mu.Unlock()
		return
	}
	if e.prefetchTimer != nil {
		e.prefetchTimer.Stop()
		e.prefetchTimer = nil
	}
	if e.prefetchCancel != nil {
		e.prefetchCancel()
		e.prefetchCancel = nil
	}
	e.prefetchSeq++
	seq := e.prefetchSeq
	e.prefetchTimer = time.AfterFunc(120*time.Millisecond, func() { e.startPrefetch(seq, songID) })
	e.mu.Unlock()
}

func (e *Engine) startPrefetch(seq uint64, songID string) {
	e.mu.Lock()
	if seq != e.prefetchSeq || e.closeCtx.Err() != nil {
		e.mu.Unlock()
		return
	}
	e.prefetchTimer = nil
	ctx, cancel := context.WithCancel(e.closeCtx)
	done := make(chan struct{})
	previousDone := e.prefetchDone
	e.prefetchCancel, e.prefetchDone = cancel, done
	e.mu.Unlock()

	go func() {
		defer close(done)
		if previousDone != nil {
			<-previousDone
		}
		if ctx.Err() == nil {
			e.runPrefetch(ctx, songID)
		}
		e.mu.Lock()
		if e.prefetchDone == done {
			e.prefetchCancel, e.prefetchDone = nil, nil
		}
		e.mu.Unlock()
	}()
}

func appendStemPath(paths []string, path *string) []string {
	if path != nil && *path != "" {
		return append(paths, *path)
	}
	return paths
}

func warmReaderHead(reader io.Reader) {
	if warmer, ok := reader.(interface{ WarmAhead(uint64) }); ok {
		warmer.WarmAhead(256 << 10)
	}
	_, _ = io.ReadFull(reader, make([]byte, 64<<10))
}

func (e *Engine) warmStemHead(ctx context.Context, path string) {
	if path == "" || filepath.IsAbs(path) {
		return
	}
	open := e.stemOpener
	if open == nil {
		open = openLocalStem
	}
	warmCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reader, err := open(warmCtx, path)
	if err != nil {
		return
	}
	defer reader.Close()
	warmReaderHead(reader)
}

func (e *Engine) warmOriginalHead(ctx context.Context, song model.Song) {
	if e.remoteRangeResolver == nil {
		return
	}
	warmCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var reader io.ReadSeekCloser
	var err error
	if background, ok := e.remoteRangeResolver.(backgroundRangeResolver); ok {
		reader, _, err = background.OpenBackgroundRangeReader(warmCtx, song.Hash)
	} else {
		reader, _, err = e.remoteRangeResolver.OpenRangeReader(warmCtx, song.Hash)
	}
	if err != nil {
		return
	}
	defer reader.Close()
	warmReaderHead(reader)
}

func (e *Engine) runPrefetch(ctx context.Context, songID string) {
	song, err := e.resolveSong(ctx, songID)
	if err != nil || !song.IsRemote() {
		return
	}
	stemPaths := []string{}
	if e.stemResolver != nil {
		if stems, ok, resolveErr := e.stemResolver.ResolveStems(ctx, songID); resolveErr == nil && ok {
			stemPaths = appendStemPath(stemPaths, stems.Vocals)
			stemPaths = appendStemPath(stemPaths, stems.Accomp)
			stemPaths = appendStemPath(stemPaths, stems.Drums)
			stemPaths = appendStemPath(stemPaths, stems.Bass)
			stemPaths = appendStemPath(stemPaths, stems.Other)
		}
	}
	if warmer, ok := e.remoteRangeResolver.(remoteSongWarmer); ok {
		warmer.WarmMedia(ctx, songID, stemPaths, 256<<10)
		return
	}
	if len(stemPaths) != 0 {
		for _, path := range stemPaths {
			e.warmStemHead(ctx, path)
		}
		return
	}
	e.warmOriginalHead(ctx, song)
}

func (e *Engine) invalidatePreloadLocked() {
	e.preloadToken++
	if e.preloadCancel != nil {
		e.preloadCancel()
		e.preloadCancel = nil
	}
	e.preloadPendingEntry = ""
	e.preloadDone = nil
	e.preloadFailure.entryID, e.preloadFailure.err = "", nil
	if e.prepared != nil {
		e.prepared.media.Close()
		e.prepared = nil
	}
}

// kickPreload keeps the queue head decoded before the crossfade window.
func (e *Engine) kickPreload() {
	e.mu.Lock()
	if e.closeCtx.Err() != nil {
		e.mu.Unlock()
		return
	}
	next := e.QueueCoordinator.Peek()
	if next == nil || model.IsYouTubeQueueID(next.SongID) {
		e.invalidatePreloadLocked()
		e.mu.Unlock()
		return
	}
	if e.prepared != nil && e.prepared.queueEntryID == next.ID {
		e.mu.Unlock()
		return
	}
	if e.preloadPendingEntry == next.ID || e.preloadFailure.entryID == next.ID {
		e.mu.Unlock()
		return
	}
	e.invalidatePreloadLocked()
	entryID, songID := next.ID, next.SongID
	e.preloadToken++
	token := e.preloadToken
	ctx, cancel := context.WithCancel(e.closeCtx)
	done := make(chan struct{})
	e.preloadCancel, e.preloadPendingEntry, e.preloadDone = cancel, entryID, done
	e.mu.Unlock()

	go func() {
		defer close(done)
		media, err := e.decodePlaybackSong(ctx, songID)
		keep := false
		e.mu.Lock()
		if token == e.preloadToken && e.preloadPendingEntry == entryID {
			e.preloadPendingEntry, e.preloadCancel, e.preloadDone = "", nil, nil
			if err != nil {
				// Only a dead stream is skipped; a library song retries when played.
				if _, _, stream := model.ParseStreamingQueueID(songID); stream {
					e.preloadFailure.entryID, e.preloadFailure.err = entryID, err
				}
			} else {
				head := e.QueueCoordinator.Peek()
				if head != nil && head.ID == entryID {
					if e.prepared != nil {
						e.prepared.media.Close()
					}
					e.prepared = &preparedMedia{media: media, requestSong: songID, queueEntryID: entryID}
					keep = true
				}
			}
		}
		e.mu.Unlock()
		if !keep && media != nil {
			media.Close()
		}
	}()
}
