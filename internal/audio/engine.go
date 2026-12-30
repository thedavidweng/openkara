package audio

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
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

type NativeMediaOpener interface {
	OpenNativeMedia(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error)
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
func WithNativeMediaOpener(opener NativeMediaOpener) EngineOption {
	return func(e *Engine) { e.nativeMediaOpener = opener }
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
	nativeMediaOpener            NativeMediaOpener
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

func (e *Engine) Snapshot(ctx context.Context) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	return locked(&e.mu, func() model.PlaybackSnapshot { return e.snapshotLocked() }), nil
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

// Mixer returns the active decoder for tests and output integration wiring.
func (e *Engine) Mixer() *Mixer { return locked(&e.mu, func() *Mixer { return e.mixer }) }
