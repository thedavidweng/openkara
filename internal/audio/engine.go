package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.AudioService = (*Engine)(nil)

// MeteringTopic carries full L/R peak and RMS metering. PlaybackPeaks is also
// published for compatibility with the frozen UI event contract.
var MeteringTopic = events.NewTopic[Metering]("audio-metering")

type SongResolver interface {
	ResolveSong(ctx context.Context, songID string) (model.Song, error)
}

// RemoteRangeResolver opens the authoritative remote object for a song. The
// returned reader stays owned by playback decode and is closed after decode.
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
	return func(engine *Engine) {
		engine.waveformCacheLoad = load
		engine.waveformCacheSave = save
	}
}

func WithPlayerFactory(factory PlayerFactory) EngineOption {
	return func(engine *Engine) { engine.playerFactory = factory }
}

func WithRemoteRangeResolver(resolver RemoteRangeResolver) EngineOption {
	return func(engine *Engine) { engine.remoteRangeResolver = resolver }
}

func WithPCMTap(callback func(sampleRate uint32, channels uint16, samples []float32)) EngineOption {
	return func(engine *Engine) { engine.pcmTap = callback }
}

type loadedMedia struct {
	song         model.Song
	original     PCM
	stemTracks   []StemTrack
	stemMode     *model.StemMode
	preparedOnly bool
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

type waveformKey struct {
	songID  string
	buckets int
}

type waveformFlight struct {
	done chan struct{}
	data model.WaveformData
	err  error
}

// Engine is the playback and queue coordinator. Decode and control state are
// serialized here, while Mixer provides the real-time-safe decoder boundary.
type Engine struct {
	*QueueCoordinator

	mu                  sync.Mutex
	resolver            SongResolver
	remoteRangeResolver RemoteRangeResolver
	stemResolver        StemResolver
	bus                 *events.Bus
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
	streamRequestSeq    uint64
	waveformCacheLoad   WaveformCacheLoadFunc
	waveformCacheSave   WaveformCacheSaveFunc
	waveformFlightMu    sync.Mutex
	waveformFlights     map[waveformKey]*waveformFlight
}

func NewEngine(resolver SongResolver, bus *events.Bus, options ...EngineOption) *Engine {
	closeCtx, closeCancel := context.WithCancel(context.Background())
	engine := &Engine{
		QueueCoordinator: NewQueueCoordinator(),
		resolver:         resolver,
		bus:              bus,
		playerFactory:    MyGoPlayerFactory,
		levels:           model.DefaultStemLevels(),
		tempoRate:        1,
		closeCtx:         closeCtx,
		closeCancel:      closeCancel,
	}
	for _, option := range options {
		option(engine)
	}
	engine.QueueCoordinator.SetOnChange(func(queue []model.QueueItem, history []string) {
		if engine.bus != nil {
			events.Publish(engine.bus, events.QueueUpdated, events.QueueUpdatedEvent{Queue: queue, History: history})
		}
		engine.kickPreload()
	})
	return engine
}

func (e *Engine) Close() {
	if e.closeCancel != nil {
		e.closeCancel()
	}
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
		if err != nil {
			return nil, nil, err
		}
		return reader, reader, nil
	}
	if song.FilePath == nil || *song.FilePath == "" {
		return nil, nil, fmt.Errorf("song %s has no audio path", song.Hash)
	}
	path := *song.FilePath
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		reader, err := NewHTTPRangeReader(ctx, path, HTTPRangeOptions{Client: http.DefaultClient})
		if err != nil {
			return nil, nil, err
		}
		return reader, nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, file, nil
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
	if closer != nil {
		defer closer.Close()
	}
	if song.IsMediaGZip() {
		reader, err = extractMediaGZipAudio(reader)
		if err != nil {
			return nil, fmt.Errorf("decode song %s: %w", songID, err)
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	pcm, _, err := DecodeReadSeeker(reader)
	if err != nil {
		return nil, fmt.Errorf("decode song %s: %w", songID, err)
	}
	pcm = pcm.Stereo()
	media := &loadedMedia{
		song:       song,
		original:   pcm,
		stemTracks: []StemTrack{{Role: StemRoleOriginal, Label: "Original", PCM: pcm, Volume: 1}},
	}
	if e.stemResolver != nil {
		if stems, ok, resolveErr := e.stemResolver.ResolveStems(ctx, songID); resolveErr == nil && ok {
			if tracks, mode, stemErr := loadStemTracksForOriginal(stems, pcm); stemErr == nil {
				media.stemTracks = tracks
				media.stemMode = &mode
			}
		}
	}
	return media, nil
}

func decodeStemFile(path string, role StemRole) (StemTrack, error) {
	pcm, err := DecodeFile(path)
	if err != nil {
		return StemTrack{}, err
	}
	return StemTrack{Role: role, Label: string(role), PCM: pcm.Stereo(), Volume: 1}, nil
}

func (e *Engine) installMediaLocked(media *loadedMedia, startMS uint64, autoplay bool, crossfade bool) (model.PlaybackSnapshot, error) {
	mixer, err := NewMixer(media.stemTracks)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	// Match the established playback controller: key and tempo are per-track
	// performance controls and reset at every track boundary.
	e.pitchSemitones = 0
	e.tempoRate = 1
	mixer.SetStemLevels(e.levels)
	mixer.SetPitchSemitones(e.pitchSemitones)
	mixer.SetTempoRate(e.tempoRate)
	_ = mixer.SetEQGains(e.eqGains)
	mixer.SetEQEnabled(e.eqEnabled)
	if e.bus != nil {
		bus := e.bus
		mixer.SetMeterCallback(func(metering Metering) {
			events.Publish(bus, events.PlaybackPeaks, metering.Peaks)
			events.Publish(bus, MeteringTopic, metering)
		})
	}
	if e.pcmTap != nil {
		mixer.SetPCMTap(e.pcmTap)
	}
	player := e.playerFactory(mixer)
	e.generation++
	generation := e.generation
	player.OnEnd(func() {
		go e.handlePlayerEnd(generation)
	})
	if startMS > 0 {
		player.Seek(time.Duration(startMS) * time.Millisecond)
	}
	e.clockSourceMS = float64(startMS)
	e.clockOutputMS = durationMilliseconds(player.Position())
	e.clockValid = true

	e.stopMonitorLocked()
	outgoing := e.player
	if outgoing != nil {
		if crossfade && e.crossfade.Enabled && e.crossfade.DurationMS > 0 {
			e.crossfadePlayers(outgoing, player, time.Duration(e.crossfade.DurationMS)*time.Millisecond)
		} else {
			outgoing.Close()
		}
	}
	e.player = player
	e.mixer = mixer
	e.media = media
	e.songID = cloneString(media.song.Hash)
	e.isPlaying = autoplay
	if autoplay {
		player.Play()
	}
	e.startMonitorLocked(generation)
	return e.snapshotLocked(), nil
}

func (e *Engine) crossfadePlayers(outgoing, incoming PlayerHandle, duration time.Duration) {
	incoming.SetVolume(0)
	steps := max(1, int(duration/(20*time.Millisecond)))
	go func() {
		for step := 1; step <= steps; step++ {
			time.Sleep(duration / time.Duration(steps))
			outgoingGain, incomingGain := EqualPowerGains(uint64(step), uint64(steps+1))
			incoming.SetVolume(float64(incomingGain))
			outgoing.SetVolume(float64(outgoingGain))
		}
		outgoing.Close()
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
			if e.bus != nil {
				events.Publish(e.bus, events.PlaybackPosition, model.PlaybackPositionEvent{MS: snapshot.PositionMS, TransportGeneration: generation, Snapshot: snapshot})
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
	if e.prepared == nil {
		if e.preloadPendingEntry != "" || e.QueueCoordinator.Peek() == nil {
			return false
		}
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
	effectiveFrames, ok := EffectiveOverlapFrames(e.crossfade.DurationMS, rate, durationFrames, incomingFrames, remainingFrames)
	return ok && remainingFrames <= effectiveFrames
}

func durationMilliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}

// updateClockLocked converts the output device's presented-frame clock back
// to the source-media clock. MyGo intentionally decodes streams ahead, so the
// mixer's input cursor cannot be used as playback position in production.
func (e *Engine) updateClockLocked() {
	if e.player == nil {
		return
	}
	outputMS := durationMilliseconds(e.player.Position())
	if !e.clockValid {
		e.clockOutputMS = outputMS
		e.clockValid = true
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
	if duration != nil && position > float64(*duration) {
		position = float64(*duration)
	}
	if position < 0 {
		return 0
	}
	return uint64(position + 0.5)
}

func (e *Engine) snapshotLocked() model.PlaybackSnapshot {
	var duration *uint64
	state := model.PlaybackIdle
	if e.media != nil {
		value := e.media.original.DurationMS()
		duration = &value
		state = model.PlaybackPlaying
	}
	position := e.positionMSLocked(duration)
	buffered := uint64(0)
	if duration != nil {
		buffered = *duration
	}
	return model.PlaybackSnapshot{
		SongID:              cloneStringPtr(e.songID),
		TransportGeneration: e.generation,
		State:               state,
		IsPlaying:           e.isPlaying,
		PositionMS:          position,
		DurationMS:          duration,
		BufferedMS:          buffered,
		Volume:              e.levels.Master,
		StemVolumes:         e.levels,
		HasStems:            e.media != nil && e.media.stemMode != nil,
		StemMode:            cloneStemModePtr(e.mediaStemMode()),
		PreviewStems:        []model.PreviewStemChannel{},
		PitchSemitones:      e.pitchSemitones,
		TempoRate:           e.tempoRate,
	}
}

func (e *Engine) mediaStemMode() *model.StemMode {
	if e.media == nil {
		return nil
	}
	return e.media.stemMode
}

func cloneString(v string) *string { return &v }
func cloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}
func cloneStemModePtr(v *model.StemMode) *model.StemMode {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}

func (e *Engine) publishState(snapshot model.PlaybackSnapshot) {
	if e.bus != nil {
		events.Publish(e.bus, events.PlaybackStateChanged, snapshot)
	}
}

func (e *Engine) Snapshot(ctx context.Context) (model.PlaybackSnapshot, error) {
	select {
	case <-ctx.Done():
		return model.PlaybackSnapshot{}, ctx.Err()
	default:
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked(), nil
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

func (e *Engine) Play(ctx context.Context) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.player == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no track loaded")
	}
	e.player.Play()
	e.isPlaying = true
	snapshot := e.snapshotLocked()
	go e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) Pause(ctx context.Context) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.player == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no track loaded")
	}
	e.player.Pause()
	e.isPlaying = false
	snapshot := e.snapshotLocked()
	go e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) Stop(ctx context.Context) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.player != nil {
		e.player.Stop()
	}
	e.clockSourceMS = 0
	e.clockOutputMS = 0
	e.clockValid = e.player != nil
	e.isPlaying = false
	snapshot := e.snapshotLocked()
	go e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) Seek(ctx context.Context, positionMS uint64) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mixer == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no track loaded")
	}
	if e.player != nil {
		e.player.Seek(time.Duration(positionMS) * time.Millisecond)
	} else {
		frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
		if err := e.mixer.SetPosition(frame); err != nil {
			return model.PlaybackSnapshot{}, err
		}
	}
	e.clockSourceMS = float64(positionMS)
	if e.player != nil {
		e.clockOutputMS = durationMilliseconds(e.player.Position())
	} else {
		e.clockOutputMS = float64(positionMS)
	}
	e.clockValid = true
	snapshot := e.snapshotLocked()
	go e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetVolume(ctx context.Context, volume float32) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	e.levels.Master = clampUnitVolume(volume)
	if e.mixer != nil {
		e.mixer.SetStemLevels(e.levels)
	}
	snapshot := e.snapshotLocked()
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetStemLevels(ctx context.Context, levels model.StemLevels) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	e.levels = levels
	if e.mixer != nil {
		e.mixer.SetStemLevels(levels)
	}
	snapshot := e.snapshotLocked()
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) AttachStems(ctx context.Context, songID string, stems model.StemPaths) (model.PlaybackSnapshot, error) {
	select {
	case <-ctx.Done():
		return model.PlaybackSnapshot{}, ctx.Err()
	default:
	}
	e.mu.Lock()
	if e.media == nil || e.songID == nil || *e.songID != songID {
		e.mu.Unlock()
		return model.PlaybackSnapshot{}, errors.New("audio: stems do not belong to the loaded song")
	}
	original := e.media.original
	e.mu.Unlock()

	tracks, mode, err := decodeStemTracks(stems)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	tracks, err = alignStemTracksToOriginal(tracks, original)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.media == nil || e.songID == nil || *e.songID != songID {
		return model.PlaybackSnapshot{}, errors.New("audio: stems do not belong to the loaded song")
	}
	if e.mixer == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no track loaded")
	}
	positionMS := e.positionMSLocked(nil)
	frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
	if err := e.mixer.SetStemTracksAtFrame(tracks, frame); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if e.player != nil {
		e.player.Seek(time.Duration(positionMS) * time.Millisecond)
	}
	e.mixer.SetStemLevels(e.levels)
	e.clockSourceMS = float64(positionMS)
	if e.player != nil {
		e.clockOutputMS = durationMilliseconds(e.player.Position())
	} else {
		e.clockOutputMS = float64(positionMS)
	}
	e.clockValid = true
	e.media.stemTracks = tracks
	e.media.stemMode = &mode
	snapshot := e.snapshotLocked()
	go e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) DetachStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.media == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no track loaded")
	}
	originalTracks := []StemTrack{{Role: StemRoleOriginal, Label: "Original", PCM: e.media.original, Volume: 1}}
	positionMS := e.positionMSLocked(nil)
	if e.mixer != nil {
		frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
		if err := e.mixer.SetStemTracksAtFrame(originalTracks, frame); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		if e.player != nil {
			e.player.Seek(time.Duration(positionMS) * time.Millisecond)
		}
		e.mixer.SetStemLevels(e.levels)
	}
	e.media.stemTracks = originalTracks
	e.media.stemMode = nil
	e.clockSourceMS = float64(positionMS)
	if e.player != nil {
		e.clockOutputMS = durationMilliseconds(e.player.Position())
	} else {
		e.clockOutputMS = float64(positionMS)
	}
	e.clockValid = true
	snapshot := e.snapshotLocked()
	go e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetPitchSemitones(ctx context.Context, semitones int8) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	e.pitchSemitones = ClampSemitones(semitones)
	if e.mixer != nil {
		e.mixer.SetPitchSemitones(e.pitchSemitones)
	}
	snapshot := e.snapshotLocked()
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetTempoRate(ctx context.Context, rate float32) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	e.updateClockLocked()
	e.tempoRate = ClampTempo(rate)
	if e.mixer != nil {
		e.mixer.SetTempoRate(e.tempoRate)
	}
	snapshot := e.snapshotLocked()
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetEqEnabled(ctx context.Context, enabled bool) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	e.eqEnabled = enabled
	if e.mixer != nil {
		e.mixer.SetEQEnabled(enabled)
	}
	snapshot := e.snapshotLocked()
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetEqGains(ctx context.Context, gains [5]float32) (model.PlaybackSnapshot, error) {
	if err := ValidateGains(gains[:]); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	e.mu.Lock()
	e.eqGains = gains
	if e.mixer != nil {
		if err := e.mixer.SetEQGains(gains); err != nil {
			e.mu.Unlock()
			return model.PlaybackSnapshot{}, err
		}
	}
	snapshot := e.snapshotLocked()
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

func (e *Engine) SetCrossfade(ctx context.Context, settings model.CrossfadeSettings) error {
	e.mu.Lock()
	e.crossfade = settings
	e.mu.Unlock()
	return nil
}

func (e *Engine) PrepareNext(ctx context.Context, prepared *contracts.PlaybackPrepareOptions) error {
	var songID string
	var startMS uint64
	var autoplay bool
	queueEntryID := ""
	if prepared != nil {
		songID = prepared.SongID
		startMS = prepared.StartMS
		autoplay = prepared.Autoplay
		if next := e.QueueCoordinator.Peek(); next != nil && next.SongID == songID {
			queueEntryID = next.ID
		}
	} else if next := e.QueueCoordinator.Peek(); next != nil {
		songID = next.SongID
		autoplay = true
		queueEntryID = next.ID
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
	e.prepared = &preparedMedia{media: media, startMS: startMS, autoplay: autoplay, generation: e.prepareSeq, requestSong: songID, queueEntryID: queueEntryID}
	e.mu.Unlock()
	return nil
}

func (e *Engine) PreparedGeneration() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.prepareSeq
}

func (e *Engine) CancelPreparedNext(ctx context.Context, expectedGeneration uint64) error {
	e.mu.Lock()
	if e.prepared != nil && e.prepared.generation == expectedGeneration {
		e.prepared = nil
	}
	e.mu.Unlock()
	e.kickPreload()
	return nil
}

func (e *Engine) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	e.mu.Lock()
	e.invalidatePreloadLocked()
	currentDeleted := false
	if e.songID != nil {
		for _, songID := range songIDs {
			if *e.songID == songID {
				currentDeleted = true
			}
		}
	}
	if e.prepared != nil {
		for _, songID := range songIDs {
			if e.prepared.requestSong == songID {
				e.prepared = nil
			}
		}
	}
	if currentDeleted {
		e.stopMonitorLocked()
		if e.player != nil {
			e.player.Close()
		}
		e.player = nil
		e.mixer = nil
		e.media = nil
		e.songID = nil
		e.isPlaying = false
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
	songID := ""
	if e.songID != nil {
		songID = *e.songID
	}
	e.mu.Unlock()
	if e.bus != nil && songID != "" {
		events.Publish(e.bus, events.PlaybackEnded, model.PlaybackEndedEvent{SongID: songID})
	}
	// Reaching EOF is already past the overlap window; use a gapless transition.
	_ = e.advanceTrack(context.Background(), true, false)
}

func (e *Engine) advanceTrack(ctx context.Context, automatic bool, crossfade bool) error {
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
	var autoplay = true
	var nextSong string
	if e.prepared != nil {
		media = e.prepared.media
		startMS = e.prepared.startMS
		autoplay = e.prepared.autoplay
		nextSong = e.prepared.requestSong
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
			e.transitioning = false
			e.isPlaying = false
			e.mu.Unlock()
			return errors.New("audio: queue is empty")
		}
		media, err = e.decodeSong(ctx, nextSong)
		if err != nil {
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return err
		}
	}
	e.mu.Lock()
	if media != nil && media.stemMode == nil {
		// Preserve a same-song stem attachment only when explicitly reattached;
		// otherwise every track starts in the unified original representation.
		media.stemTracks = []StemTrack{{Role: StemRoleOriginal, Label: "Original", PCM: media.original, Volume: 1}}
	}
	snapshot, installErr := e.installMediaLocked(media, startMS, autoplay, crossfade)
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
	if automatic && e.bus != nil && fromSong != "" && snapshot.SongID != nil {
		events.Publish(e.bus, events.TrackTransitioned, model.TrackTransitionedEvent{
			TransitionSerial: transitionSerial,
			FromSongID:       fromSong,
			ToSongID:         *snapshot.SongID,
			State:            snapshot,
		})
	}
	return nil
}

func (e *Engine) Next(ctx context.Context) error {
	return e.advanceTrack(ctx, false, false)
}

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
			currentItem.Title = e.media.song.Title
			currentItem.Artist = e.media.song.Artist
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

// Mixer returns the active decoder for tests and for the composition root's
// non-blocking AirPlay tap wiring. It is nil before the first load.
func (e *Engine) Mixer() *Mixer {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mixer
}
