package airplay

import (
	"context"
	"fmt"
	"image"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const (
	VideoFPS    = 30
	VideoWidth  = 1280
	VideoHeight = 720

	audioFramesPerTick = outputSampleRate / VideoFPS
)

type PickerFrame struct{ X, Y, W, H float64 }

type driverStatus struct {
	ExternalActive bool
	ItemReady      bool
	Playing        bool
	Failed         bool
	Detail         string
}

type streamDriver interface {
	Start(root, playlistURL string, generation uint64) error
	Restart(generation uint64) error
	Stop()
	WriteTick(img *image.RGBA, pcm []float32) error
	Status() driverStatus
	SyncRoutePicker(window uintptr, frame PickerFrame, mounted bool)
	Close()
}

type ServiceOption func(*Service)

func WithHLSServer(server *HLSServer) ServiceOption { return func(s *Service) { s.hls = server } }
func WithAudioTap(tap *AudioTap) ServiceOption      { return func(s *Service) { s.tap = tap } }

func withDriver(driver streamDriver) ServiceOption {
	return func(s *Service) { s.driver = driver }
}

// Service owns AirPlay output state. Playback operations change the data in
// the continuous stream, never the stream's generation.
type Service struct {
	mu                sync.RWMutex
	state             model.AirPlayState
	hls               *HLSServer
	tap               *AudioTap
	driver            streamDriver
	onState           func(model.AirPlayState)
	continuity        playbackContinuity
	route             routeActivationTracker
	generationCounter uint64
	streaming         bool
	startPending      bool
	writeError        bool
	pollStop          chan struct{}
	closed            bool
}

func NewService(options ...ServiceOption) *Service {
	service := &Service{state: model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle}}
	for _, option := range options {
		option(service)
	}
	if service.driver == nil {
		service.driver = newPlatformDriver()
	}
	return service
}

func (s *Service) SetStateHook(hook func(model.AirPlayState)) {
	s.mu.Lock()
	s.onState = hook
	s.mu.Unlock()
}

func (s *Service) publish(state model.AirPlayState) {
	s.mu.RLock()
	hook := s.onState
	s.mu.RUnlock()
	if hook != nil {
		hook(state)
	}
}

func (s *Service) OutputState(ctx context.Context) (model.AirPlayState, error) {
	if err := ctx.Err(); err != nil {
		return model.AirPlayState{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state, nil
}

func (s *Service) SetMode(ctx context.Context, mode model.AirPlayAudienceMode, monitorID *string) (model.AirPlayState, error) {
	_ = monitorID
	if err := ctx.Err(); err != nil {
		return model.AirPlayState{}, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return model.AirPlayState{}, fmt.Errorf("airplay: service is closed")
	}
	if s.state.Mode == mode {
		state := s.state
		s.mu.Unlock()
		return state, nil
	}
	// Mode selects the audience content. It is not an output power switch and
	// therefore never starts a new stream generation.
	s.state.Mode = mode
	state := s.state
	s.mu.Unlock()
	s.publish(state)
	return state, nil
}

// ObservePlayback keeps the audio handoff aligned with the transport. It never
// changes the stream generation.
func (s *Service) ObservePlayback(ev model.PlaybackPositionEvent) { s.observeTransport(ev.Snapshot) }

// ObserveState handles immediate control-plane transitions for the same
// continuity check as ObservePlayback.
func (s *Service) ObserveState(snapshot model.PlaybackSnapshot) { s.observeTransport(snapshot) }

func (s *Service) observeTransport(snapshot model.PlaybackSnapshot) {
	s.mu.Lock()
	active := s.streaming
	reset := active && s.continuity.Observe(snapshot, time.Now())
	s.mu.Unlock()
	if reset && s.tap != nil {
		s.tap.Reset()
	}
}

// WriteTick writes one video frame and the matching 1/30 second of stereo
// audio. It is called by the offscreen audience renderer at stream rate.
func (s *Service) WriteTick(img *image.RGBA) error {
	if s.tap == nil {
		return nil
	}
	pcm := s.tap.Drain44100(audioFramesPerTick)
	s.mu.RLock()
	streaming, failed, driver := s.streaming, s.writeError, s.driver
	s.mu.RUnlock()
	if !streaming || failed || driver == nil {
		return nil
	}
	if err := driver.WriteTick(img, pcm); err != nil {
		s.failLocked(err)
		return err
	}
	return nil
}

func (s *Service) failLocked(err error) {
	if err == nil {
		return
	}
	detail := err.Error()
	s.mu.Lock()
	if !s.writeError {
		s.writeError = true
		s.state.Phase = model.AirPlayPhaseFailed
		s.state.Detail = &detail
	}
	state := s.state
	s.mu.Unlock()
	s.publish(state)
}

func (s *Service) startPollingLocked() {
	if s.driver == nil || s.pollStop != nil {
		return
	}
	stop := make(chan struct{})
	s.pollStop = stop
	go s.pollDriver(stop)
}

func (s *Service) stopPollingLocked() {
	if s.pollStop != nil {
		close(s.pollStop)
		s.pollStop = nil
	}
}

func (s *Service) pollDriver(stop <-chan struct{}) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		s.mu.RLock()
		driver, active := s.driver, s.streaming
		s.mu.RUnlock()
		if !active || driver == nil {
			continue
		}
		s.applyDriverStatus(driver.Status())
	}
}

func (s *Service) applyDriverStatus(status driverStatus) {
	restartGeneration := uint64(0)
	s.mu.Lock()
	if !s.streaming || s.closed {
		s.mu.Unlock()
		return
	}
	activate := s.route.Observe(status.ExternalActive, 100*time.Millisecond)
	if activate && !status.Failed {
		restartGeneration = s.generationCounter + 1
	}
	s.mu.Unlock()

	if activate && restartGeneration != 0 && s.driver != nil {
		if s.tap != nil {
			s.tap.Reset()
		}
		if err := s.driver.Restart(restartGeneration); err != nil {
			s.failLocked(err)
			return
		}
	}

	s.mu.Lock()
	if restartGeneration != 0 {
		s.generationCounter = restartGeneration
		s.state.StreamGeneration = restartGeneration
		s.writeError = false
	}
	s.state.Active = status.ExternalActive && status.ItemReady && status.Playing
	s.state.AudioActive = s.state.Active
	switch {
	case status.Failed:
		detail := status.Detail
		s.state.Phase = model.AirPlayPhaseFailed
		s.state.Detail = &detail
	case status.ExternalActive && status.ItemReady && status.Playing:
		s.state.Phase = model.AirPlayPhasePlaying
		s.state.Detail = nil
	case status.ExternalActive:
		s.state.Phase = model.AirPlayPhaseRouteSelected
		s.state.Detail = nil
	default:
		s.state.Phase = model.AirPlayPhaseBuffering
		s.state.Detail = nil
	}
	state := s.state
	s.mu.Unlock()
	s.publish(state)
}

// SyncRoutePicker places the native picker over the button in window
// coordinates. Mounting the picker starts the continuous stream, as the
// picker is the user's only AirPlay power control.
func (s *Service) SyncRoutePicker(window uintptr, frame PickerFrame, mounted bool) {
	if mounted && window != 0 {
		s.ensureStreamStarted()
	}
	s.mu.RLock()
	driver := s.driver
	s.mu.RUnlock()
	if driver != nil {
		driver.SyncRoutePicker(window, frame, mounted)
	}
}

func (s *Service) ensureStreamStarted() {
	s.mu.Lock()
	if s.closed || s.streaming || s.startPending {
		s.mu.Unlock()
		return
	}
	if s.driver == nil || s.hls == nil {
		s.mu.Unlock()
		return
	}
	generation := s.generationCounter + 1
	driver, hls := s.driver, s.hls
	s.startPending = true
	s.mu.Unlock()

	err := driver.Start(hls.RootDir(), hls.PlaylistURL(), generation)

	s.mu.Lock()
	s.startPending = false
	if err == nil && !s.closed {
		s.generationCounter = generation
		s.streaming = true
		s.writeError = false
		s.route = routeActivationTracker{}
		s.state.StreamGeneration = generation
		s.state.Phase = model.AirPlayPhaseBuffering
		s.state.Detail = nil
		s.startPollingLocked()
	} else if err != nil {
		detail := err.Error()
		s.state.Phase = model.AirPlayPhaseFailed
		s.state.Detail = &detail
	}
	state := s.state
	s.mu.Unlock()
	s.publish(state)
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.stopPollingLocked()
	driver := s.driver
	s.mu.Unlock()
	if driver != nil {
		driver.Close()
	}
}

func (s *Service) ListMonitors(ctx context.Context) ([]model.MonitorInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []model.MonitorInfo{}, nil
}

type playbackContinuity struct {
	seen       bool
	generation uint64
	playing    bool
	pitch      int8
	tempo      float32
	positionMS uint64
	at         time.Time
}

func (c *playbackContinuity) Observe(snapshot model.PlaybackSnapshot, now time.Time) bool {
	if !c.seen {
		c.seen = true
		c.update(snapshot, now)
		return false
	}
	expected := c.positionMS
	if c.playing {
		rate := c.tempo
		if rate <= 0 {
			rate = 1
		}
		expected += uint64(now.Sub(c.at).Seconds() * 1000 * float64(rate))
	}
	delta := int64(snapshot.PositionMS) - int64(expected)
	if delta < 0 {
		delta = -delta
	}
	reset := snapshot.TransportGeneration != c.generation || snapshot.IsPlaying != c.playing ||
		snapshot.PitchSemitones != c.pitch || snapshot.TempoRate != c.tempo || delta > 250
	c.update(snapshot, now)
	return reset
}

func (c *playbackContinuity) update(snapshot model.PlaybackSnapshot, now time.Time) {
	c.generation = snapshot.TransportGeneration
	c.playing = snapshot.IsPlaying
	c.pitch = snapshot.PitchSemitones
	c.tempo = snapshot.TempoRate
	c.positionMS = snapshot.PositionMS
	c.at = now
}

type routeActivationTracker struct {
	activated bool
	trueFor   time.Duration
	falseFor  time.Duration
}

func (r *routeActivationTracker) Observe(external bool, elapsed time.Duration) bool {
	if external {
		r.falseFor = 0
		r.trueFor += elapsed
		if !r.activated && r.trueFor >= 300*time.Millisecond {
			r.activated = true
			r.trueFor = 0
			return true
		}
		return false
	}
	r.trueFor = 0
	r.falseFor += elapsed
	if r.activated && r.falseFor >= 1500*time.Millisecond {
		r.activated = false
		r.falseFor = 0
	}
	return false
}
