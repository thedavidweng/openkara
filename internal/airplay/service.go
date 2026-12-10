package airplay

import (
	"context"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type ServiceOption func(*Service)

func WithHLSServer(server *HLSServer) ServiceOption { return func(s *Service) { s.hls = server } }
func WithAudioTap(tap *AudioTap) ServiceOption      { return func(s *Service) { s.tap = tap } }

// Service owns AirPlay output state. Native audience-window plumbing was
// removed with the old bridge; monitor enumeration is supplied by the desktop
// window layer in the current Go UI.
type Service struct {
	mu      sync.RWMutex
	state   model.AirPlayState
	hls     *HLSServer
	tap     *AudioTap
	onState func(model.AirPlayState)
}

func NewService(options ...ServiceOption) *Service {
	service := &Service{state: model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle}}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *Service) SetStateHook(hook func(model.AirPlayState))  { s.onState = hook }
func (s *Service) ObservePlayback(model.PlaybackPositionEvent) {}
func (s *Service) Close()                                      {}

func (s *Service) OutputState(ctx context.Context) (model.AirPlayState, error) {
	if err := ctx.Err(); err != nil {
		return model.AirPlayState{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state, nil
}

func (s *Service) SetMode(ctx context.Context, mode model.AirPlayAudienceMode, monitorID *string) (model.AirPlayState, error) {
	if err := ctx.Err(); err != nil {
		return model.AirPlayState{}, err
	}
	s.mu.Lock()
	if s.state.Mode != mode {
		s.state.StreamGeneration++
	}
	s.state.Mode = mode
	s.state.Active = mode != model.AirPlayAudienceIdle
	if s.state.Active {
		s.state.Phase = model.AirPlayPhaseRouteSelected
	} else {
		s.state.Phase = model.AirPlayPhaseIdle
		s.state.AudioActive = false
		s.state.RouteName = nil
		s.state.DisplayedPositionMS = nil
	}
	state := s.state
	s.mu.Unlock()
	if s.onState != nil {
		s.onState(state)
	}
	return state, nil
}

func (s *Service) ListMonitors(ctx context.Context) ([]model.MonitorInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []model.MonitorInfo{}, nil
}
