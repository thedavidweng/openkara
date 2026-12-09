package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mygoaudio "github.com/egoist/mygo/audio"
	"github.com/thedavidweng/openkara/internal/model"
)

type PlaybackPrepareOptions struct {
	SongID    string
	StartMS   uint64
	Autoplay  bool
	Streaming bool
}

type QueueUpdate struct {
	Queue   []model.QueueItem
	History []string
}

type Hooks struct {
	Position        func(model.PlaybackPositionEvent)
	State           func(model.PlaybackSnapshot)
	Peaks           func(model.PeakLevels)
	Error           func(model.PlaybackErrorEvent)
	TrackTransition func(model.TrackTransitionedEvent)
	Queue           func(QueueUpdate)
}

type SongResolver interface {
	ResolveSong(ctx context.Context, songID string) (model.Song, error)
}

type RemoteRangeResolver interface {
	OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error)
}

type RemoteRangeResolverFunc func(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error)

func (f RemoteRangeResolverFunc) OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	return f(ctx, songID)
}

type SongResolverFunc func(ctx context.Context, songID string) (model.Song, error)

func (f SongResolverFunc) ResolveSong(ctx context.Context, songID string) (model.Song, error) {
	return f(ctx, songID)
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
func WithPCMTap(callback func(uint32, uint16, []float32)) EngineOption {
	return func(e *Engine) { e.pcmTap = callback }
}

type loadedMedia struct {
	song          model.Song
	original      PCM
	originalTrack StemTrack
	stemTracks    []StemTrack
	stemMode      *model.StemMode
}

func (m *loadedMedia) Close() {
	if m == nil {
		return
	}
	closeStemTrack(m.originalTrack)
	if m.stemMode != nil {
		closeStemTracks(m.stemTracks)
	}
}

type preparedMedia struct {
	media        *loadedMedia
	startMS      uint64
	autoplay     bool
	generation   uint64
	requestSong  string
	automatic    bool
	queueEntryID string
}

// Engine serializes decode/control state; Mixer is the real-time decoder boundary.
type Engine struct {
	*QueueCoordinator
	mu                  sync.Mutex
	resolver            SongResolver
	remoteRangeResolver RemoteRangeResolver
	stemResolver        StemResolver
	hooks               atomic.Value
	latestPeaks         atomic.Value
	peakSeq             atomic.Uint64
	peakForwardOnce     sync.Once
	playerFactory       PlayerFactory
	pcmTap              func(uint32, uint16, []float32)
	player              PlayerHandle
	mixer               *Mixer
	media               *loadedMedia
	songID              *string
	isPlaying           bool
	levels              model.StemLevels
	pitchSemitones      int8
	tempoRate           float32
	eqEnabled           bool
	eqGains             [5]float32
	crossfade           model.CrossfadeSettings
	generation          uint64
	transitionSerial    uint64
	prepared            *preparedMedia
	prepareSeq          uint64
	monitorStop         chan struct{}
	transitioning       bool
	clockSourceMS       float64
	clockOutputMS       float64
	clockValid          bool
	closeCtx            context.Context
	closeCancel         context.CancelFunc
	preloadToken        uint64
	preloadPendingEntry string
	preloadCancel       context.CancelFunc
	waveformCacheLoad   WaveformCacheLoadFunc
	waveformCacheSave   WaveformCacheSaveFunc
	waveformFlightMu    sync.Mutex
	waveformFlights     map[waveformKey]*waveformFlight
}

func NewEngine(resolver SongResolver, options ...EngineOption) *Engine {
	closeCtx, closeCancel := context.WithCancel(context.Background())
	e := &Engine{QueueCoordinator: NewQueueCoordinator(), resolver: resolver, playerFactory: MyGoPlayerFactory, levels: model.DefaultStemLevels(), tempoRate: 1, closeCtx: closeCtx, closeCancel: closeCancel}
	for _, option := range options {
		option(e)
	}
	e.QueueCoordinator.SetOnChange(func(queue []model.QueueItem, history []string) {
		if hook := e.currentHooks().Queue; hook != nil {
			hook(QueueUpdate{Queue: queue, History: history})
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
	defer e.mu.Unlock()
	if e.preloadCancel != nil {
		e.preloadCancel()
		e.preloadCancel = nil
	}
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

func (e *Engine) decodeSong(ctx context.Context, songID string) (*loadedMedia, error) {
	song, err := e.resolveSong(ctx, songID)
	if err != nil {
		return nil, err
	}
	reader, closer, err := e.openSongReader(ctx, song)
	if err != nil {
		return nil, err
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
			return nil, fmt.Errorf("decode song %s: %w", songID, err)
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	decoder, _, err := mygoaudio.NewDecoder(reader)
	if err != nil {
		return nil, fmt.Errorf("decode song %s: %w", songID, err)
	}
	trackCloser := io.Closer(nil)
	if decoder.Len() > 0 && !isZip {
		trackCloser = closer
		owned = closer == nil
	}
	pcm, originalTrack, err := stemTrackFromDecoder(StemRoleOriginal, decoder, trackCloser)
	if err != nil {
		return nil, fmt.Errorf("decode song %s: %w", songID, err)
	}
	media := &loadedMedia{song: song, original: pcm, originalTrack: originalTrack, stemTracks: []StemTrack{originalTrack}}
	if e.stemResolver != nil {
		if stems, ok, resolveErr := e.stemResolver.ResolveStems(ctx, songID); resolveErr == nil && ok {
			if tracks, mode, stemErr := loadStemTracksForOriginal(stems, pcm); stemErr == nil {
				media.stemTracks, media.stemMode = tracks, &mode
			}
		}
	}
	return media, nil
}

func (e *Engine) installMediaLocked(media *loadedMedia, startMS uint64, autoplay bool, useCrossfade bool) (model.PlaybackSnapshot, error) {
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
		return errNoTrack()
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
	state := model.PlaybackIdle
	if e.media != nil {
		duration = ptrOf(e.media.original.DurationMS())
		state = model.PlaybackPlaying
	}
	position := e.positionMSLocked(duration)
	buffered := uint64(0)
	if duration != nil {
		buffered = *duration
	}
	stemMode := (*model.StemMode)(nil)
	if e.media != nil {
		stemMode = e.media.stemMode
	}
	return model.PlaybackSnapshot{SongID: ptrCopy(e.songID), TransportGeneration: e.generation, State: state, IsPlaying: e.isPlaying, PositionMS: position, DurationMS: duration, BufferedMS: buffered, Volume: e.levels.Master, StemVolumes: e.levels, HasStems: stemMode != nil, StemMode: ptrCopy(stemMode), PreviewStems: []model.PreviewStemChannel{}, PitchSemitones: e.pitchSemitones, TempoRate: e.tempoRate}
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
	media, err := e.decodeSong(ctx, songID)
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

func errNoTrack() error { return errors.New("audio: no track loaded") }

func (e *Engine) Play(ctx context.Context) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error { return e.setPlayingLocked(true) })
}

func (e *Engine) Pause(ctx context.Context) (model.PlaybackSnapshot, error) {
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
	return e.mutateSnapshot(func() error {
		if e.mixer == nil {
			return errNoTrack()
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
	return e.mutateSnapshot(func() error {
		e.levels.Master = clampUnitVolume(volume)
		mixerDo(e.mixer, func(m *Mixer) { m.SetStemLevels(e.levels) })
		return nil
	})
}

func (e *Engine) SetStemLevels(ctx context.Context, levels model.StemLevels) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		e.levels = levels
		mixerDo(e.mixer, func(m *Mixer) { m.SetStemLevels(levels) })
		return nil
	})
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
	tracks, mode, err := decodeStemTracks(stems)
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
			return errNoTrack()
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

func (e *Engine) DetachStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		if e.media == nil {
			return errNoTrack()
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

func (e *Engine) PrepareNext(ctx context.Context, prepared *PlaybackPrepareOptions) error {
	var songID string
	var startMS uint64
	autoplay := false
	queueEntryID := ""
	if prepared != nil {
		songID, startMS, autoplay = prepared.SongID, prepared.StartMS, prepared.Autoplay
		if next := e.QueueCoordinator.Peek(); next != nil && next.SongID == songID {
			queueEntryID = next.ID
		}
	} else if next := e.QueueCoordinator.Peek(); next != nil {
		songID, autoplay, queueEntryID = next.SongID, true, next.ID
	} else {
		return errors.New("audio: no next track to prepare")
	}
	e.mu.Lock()
	e.invalidatePreloadLocked()
	e.mu.Unlock()
	media, err := e.decodeSong(ctx, songID)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.prepareSeq++
	if e.prepared != nil {
		e.prepared.media.Close()
	}
	e.prepared = &preparedMedia{media: media, startMS: startMS, autoplay: autoplay, generation: e.prepareSeq, requestSong: songID, queueEntryID: queueEntryID}
	e.mu.Unlock()
	return nil
}

func (e *Engine) PreparedGeneration() uint64 {
	return locked(&e.mu, func() uint64 { return e.prepareSeq })
}

func (e *Engine) CancelPreparedNext(ctx context.Context, expectedGeneration uint64) error {
	e.mu.Lock()
	if e.prepared != nil && e.prepared.generation == expectedGeneration {
		e.prepared.media.Close()
		e.prepared = nil
	}
	e.mu.Unlock()
	e.kickPreload()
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

func (e *Engine) PeakLevels(ctx context.Context) (model.PeakLevels, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mixer == nil {
		return model.PeakLevels{Peaks: [][2]float32{}}, nil
	}
	return e.mixer.PeakLevels(), nil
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

func (e *Engine) advanceTrack(ctx context.Context, automatic bool, useCrossfade bool) error {
	e.mu.Lock()
	if e.transitioning {
		e.mu.Unlock()
		return nil
	}
	e.transitioning = true
	fromSong := ""
	if e.songID != nil {
		fromSong = *e.songID
	}
	var media *loadedMedia
	var startMS uint64
	autoplay := true
	nextSong := ""
	if e.prepared != nil {
		media, startMS, autoplay, nextSong = e.prepared.media, e.prepared.startMS, e.prepared.autoplay, e.prepared.requestSong
		queueEntryID := e.prepared.queueEntryID
		e.prepared = nil
		if queueEntryID != "" {
			e.QueueCoordinator.PopIfEntry(queueEntryID)
		}
	} else if next := e.QueueCoordinator.Pop(); next != nil {
		nextSong = next.SongID
	}
	e.invalidatePreloadLocked()
	e.mu.Unlock()

	var err error
	if media == nil {
		if nextSong == "" {
			e.mu.Lock()
			e.transitioning, e.isPlaying = false, false
			e.mu.Unlock()
			return errors.New("audio: queue is empty")
		}
		if media, err = e.decodeSong(ctx, nextSong); err != nil {
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return err
		}
	}
	e.mu.Lock()
	if media.stemMode == nil {
		media.stemTracks = []StemTrack{media.originalTrack}
	}
	snapshot, installErr := e.installMediaLocked(media, startMS, autoplay, useCrossfade)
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
		return errors.New("audio: no previous track")
	}
	media, err := e.decodeSong(ctx, *previous)
	if err != nil {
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
		}
	}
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

func (e *Engine) invalidatePreloadLocked() {
	e.preloadToken++
	if e.preloadCancel != nil {
		e.preloadCancel()
		e.preloadCancel = nil
	}
	e.preloadPendingEntry = ""
	if e.prepared != nil && e.prepared.automatic {
		e.prepared.media.Close()
		e.prepared = nil
	}
}

// kickPreload keeps the queue head decoded before the crossfade window.
func (e *Engine) kickPreload() {
	e.mu.Lock()
	if e.media == nil || e.closeCtx.Err() != nil {
		e.mu.Unlock()
		return
	}
	next := e.QueueCoordinator.Peek()
	if next == nil {
		e.invalidatePreloadLocked()
		e.mu.Unlock()
		return
	}
	if e.prepared != nil && (!e.prepared.automatic || e.prepared.queueEntryID == next.ID) {
		e.mu.Unlock()
		return
	}
	if e.preloadPendingEntry == next.ID {
		e.mu.Unlock()
		return
	}
	e.invalidatePreloadLocked()
	entryID, songID := next.ID, next.SongID
	e.preloadToken++
	token := e.preloadToken
	ctx, cancel := context.WithCancel(e.closeCtx)
	e.preloadCancel, e.preloadPendingEntry = cancel, entryID
	e.mu.Unlock()

	go func() {
		media, err := e.decodeSong(ctx, songID)
		keep := false
		e.mu.Lock()
		if token == e.preloadToken && e.preloadPendingEntry == entryID {
			e.preloadPendingEntry, e.preloadCancel = "", nil
			if err == nil {
				head := e.QueueCoordinator.Peek()
				if head != nil && head.ID == entryID && (e.prepared == nil || e.prepared.automatic) {
					if e.prepared != nil {
						e.prepared.media.Close()
					}
					e.prepareSeq++
					e.prepared = &preparedMedia{media: media, autoplay: true, generation: e.prepareSeq, requestSong: songID, automatic: true, queueEntryID: entryID}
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
