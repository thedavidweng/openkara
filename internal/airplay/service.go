package airplay

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.AirPlayService = (*Service)(nil)

type ServiceOption func(*Service)

func WithHLSServer(server *HLSServer) ServiceOption { return func(s *Service) { s.hls = server } }
func WithAudioTap(tap *AudioTap) ServiceOption      { return func(s *Service) { s.tap = tap } }

// Service coordinates audience-window state, the HLS route endpoint and the
// PCM tap. It is safe without a native bridge: on non-macOS platforms and in
// unit tests all native operations become successful no-ops.
type Service struct {
	mu             sync.RWMutex
	state          model.AirPlayState
	audience       *model.AudienceState
	playback       model.PlaybackSnapshot
	hls            *HLSServer
	tap            *AudioTap
	bus            *events.Bus
	plainTextPage  int
	active         atomic.Bool
	unsubscribeBus func()
}

func NewService(bus *events.Bus, options ...ServiceOption) *Service {
	service := &Service{
		state: model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle},
		tap:   NewAudioTap(32), bus: bus,
	}
	for _, option := range options {
		option(service)
	}
	if bus != nil {
		service.unsubscribeBus = events.Subscribe(bus, events.PlaybackPosition, func(event model.PlaybackPositionEvent) {
			if !service.active.Load() {
				return
			}
			service.mu.Lock()
			service.playback = event.Snapshot
			service.mu.Unlock()
		})
	}
	return service
}

func (s *Service) Close() {
	if s.unsubscribeBus != nil {
		s.unsubscribeBus()
	}
}

func (s *Service) OutputState(ctx context.Context) (model.AirPlayState, error) {
	if err := ctx.Err(); err != nil {
		return model.AirPlayState{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneAirPlayState(s.state), nil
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
	active, hls := s.state.Active, s.hls
	s.active.Store(active)
	s.mu.Unlock()

	var routeErr error
	if active && hls != nil {
		routeErr = activeNativeBridge().SyncRoutePicker(RoutePickerConfig{StreamRoot: hls.RootDir(), PlaylistURL: hls.PlaylistURL()})
		if routeErr != nil {
			s.mu.Lock()
			s.state.Phase = model.AirPlayPhaseFailed
			detail := routeErr.Error()
			s.state.Detail = &detail
			s.mu.Unlock()
		}
	}
	state := s.currentState()
	if s.bus != nil {
		events.Publish(s.bus, events.AirPlayOutputState, state)
	}
	return state, routeErr
}

func (s *Service) ShowAudienceWindow(ctx context.Context, monitorID *string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return activeNativeBridge().ShowAudienceWindow(monitorID)
}
func (s *Service) CloseAudienceWindow(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return activeNativeBridge().CloseAudienceWindow()
}
func (s *Service) ListMonitors(ctx context.Context) ([]model.MonitorInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]model.MonitorInfo(nil), activeNativeBridge().ListMonitors()...), nil
}

func (s *Service) SyncAudience(ctx context.Context, audience model.AudienceState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	previousMode := model.AirPlayAudienceIdle
	if s.audience != nil {
		previousMode = s.audience.Mode
	}
	s.audience = &audience
	if previousMode != audience.Mode {
		s.state.StreamGeneration++
	}
	s.state.Mode = audience.Mode
	s.state.Active = audience.Mode != model.AirPlayAudienceIdle
	s.active.Store(s.state.Active)
	playback, generation, page := s.playback, s.state.StreamGeneration, s.plainTextPage
	if audience.Mode == model.AirPlayAudienceIdle {
		s.plainTextPage, page = 0, 0
	}
	s.mu.Unlock()

	config := BuildAudienceSceneConfig(&audience)
	runtime := BuildAudienceRuntime(&audience, playback, generation, page)
	bridge := activeNativeBridge()
	if err := bridge.SyncAudienceConfig(config); err != nil {
		return err
	}
	if err := bridge.SyncAudienceRuntime(runtime, nil); err != nil {
		return err
	}
	if s.bus != nil {
		events.Publish(s.bus, events.AudienceSync, audience)
		events.Publish(s.bus, events.AirPlayOutputState, s.currentState())
	}
	return nil
}

func (s *Service) currentState() model.AirPlayState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneAirPlayState(s.state)
}

// PushPCMSamples is the intake used by the audio engine's non-blocking PCM tap
// callback. Pushing audio marks the output audio path active and assigns the
// samples to the current epoch.
func (s *Service) PushPCMSamples(sampleRate uint32, channels uint16, samples []float32) {
	s.tap.PushInterleaved(sampleRate, channels, samples)
	s.mu.Lock()
	s.state.AudioActive = true
	if s.state.Active && s.state.Phase == model.AirPlayPhaseRouteSelected {
		s.state.Phase = model.AirPlayPhaseBuffering
	}
	s.mu.Unlock()
}

func (s *Service) DrainAudioChunks() []AudioChunk { return s.tap.DrainPending() }
func (s *Service) AudioTap() *AudioTap            { return s.tap }
func (s *Service) HLSServer() *HLSServer          { return s.hls }
func (s *Service) BumpAudioEpoch() uint64         { return s.tap.BumpEpoch() }

// StepPlainTextPage moves the local plain-text lyric page when the native side
// accepts the step. It returns false for timed lyrics, idle output, or a clamp
// boundary.
func (s *Service) StepPlainTextPage(direction int) bool {
	s.mu.Lock()
	if s.audience == nil || !isPlainTextAudience(*s.audience) {
		s.mu.Unlock()
		return false
	}
	audience, old := *s.audience, s.plainTextPage
	next := max(0, min(old+direction, plainTextPageCount(audience)-1))
	if next == old {
		s.mu.Unlock()
		return false
	}
	bridge := activeNativeBridge()
	if !bridge.SupportsPlainTextPaging() || !bridge.StepPlainTextPage(direction) {
		s.mu.Unlock()
		return false
	}
	s.plainTextPage = next
	playback, generation := s.playback, s.state.StreamGeneration
	s.mu.Unlock()
	_ = bridge.SyncAudienceRuntime(BuildAudienceRuntime(&audience, playback, generation, next), nil)
	return true
}

func BuildAudienceSceneConfig(state *model.AudienceState) AudienceSceneConfig {
	config := AudienceSceneConfig{Messages: state.Messages, Viewport: state.Viewport, PresentationSpec: state.PresentationSpec}
	if state.Mode == model.AirPlayAudienceIdle {
		return config
	}
	config.LyricsSongID = clonePtr(state.SongID)
	config.Lines = make([]BridgeLyricLine, 0, len(state.Lines))
	for _, line := range state.Lines {
		bridgeLine := BridgeLyricLine{TimeMS: line.TimeMS, Text: line.Text}
		if len(line.Words) > 0 {
			bridgeLine.Words = make([]BridgeWordToken, 0, len(line.Words))
			for _, word := range line.Words {
				bridgeLine.Words = append(bridgeLine.Words, BridgeWordToken{TimeMS: word.TimeMS, Text: word.Text, Roman: word.Roman})
			}
		}
		config.Lines = append(config.Lines, bridgeLine)
	}
	return config
}

func BuildAudienceRuntime(state *model.AudienceState, playback model.PlaybackSnapshot, generation uint64, plainTextPage int) AudienceRuntime {
	runtime := AudienceRuntime{Mode: state.Mode, StreamGeneration: generation, ActiveLineIndex: -1}
	if state.Mode == model.AirPlayAudienceIdle {
		return runtime
	}
	runtime.SongID = clonePtr(playback.SongID)
	runtime.IsPlaying = playback.IsPlaying
	runtime.PositionMS = playback.PositionMS
	runtime.AdjustedMS = int64(playback.PositionMS) - state.OffsetMS
	runtime.IsPlainText = isPlainTextAudience(*state)
	runtime.LyricsMatchCurrentSong = state.SongID != nil && playback.SongID != nil && *state.SongID == *playback.SongID
	runtime.IsLoading = state.IsLoading || !runtime.LyricsMatchCurrentSong
	if runtime.LyricsMatchCurrentSong && !runtime.IsPlainText {
		runtime.ActiveLineIndex = activeLineIndex(state.Lines, runtime.AdjustedMS)
	}
	if runtime.IsPlainText {
		runtime.PlainTextPage = PlainTextPagination(*state, plainTextPage)
		if runtime.PlainTextPage.ActiveLineIndex >= 0 {
			runtime.ActiveLineIndex = runtime.PlainTextPage.ActiveLineIndex
		}
	}
	return runtime
}

func activeLineIndex(lines []model.LyricLine, adjustedMS int64) int {
	active := -1
	for i, line := range lines {
		if int64(line.TimeMS) > adjustedMS {
			break
		}
		active = i
	}
	return active
}

func isPlainTextAudience(state model.AudienceState) bool {
	for _, line := range state.Lines {
		if line.TimeMS != 0 {
			return false
		}
	}
	return len(state.Lines) > 0
}

func plainTextLinesPerPage(state model.AudienceState) int {
	fontSize := float64(max(uint32(1), state.PresentationSpec.FontSizePX))
	lineHeight := fontSize * state.PresentationSpec.LineHeightMultiple
	if lineHeight <= 0 {
		lineHeight = fontSize
	}
	lineHeight += float64(state.PresentationSpec.LineGapPX)
	usable := float64(state.Viewport.HeightPX) - float64(2*state.PresentationSpec.VerticalPaddingPX) - float64(state.Viewport.BottomInsetPX)
	if usable <= 0 || lineHeight <= 0 {
		return 1
	}
	return max(1, int(usable/lineHeight))
}

func plainTextPageCount(state model.AudienceState) int {
	perPage := plainTextLinesPerPage(state)
	return max(1, (len(state.Lines)+perPage-1)/perPage)
}

func PlainTextPagination(state model.AudienceState, pageIndex int) model.PlainTextPageState {
	perPage, pageCount := plainTextLinesPerPage(state), plainTextPageCount(state)
	pageIndex = max(0, min(pageIndex, pageCount-1))
	start := pageIndex * perPage
	end := min(len(state.Lines), start+perPage)
	visible := make([]int, 0, max(0, end-start))
	for i := start; i < end; i++ {
		visible = append(visible, i)
	}
	starts := make([]int, pageCount)
	for page := range starts {
		starts[page] = page * perPage
	}
	active := -1
	if len(visible) > 0 {
		active = visible[0]
	}
	return model.PlainTextPageState{PageIndex: pageIndex, PageCount: pageCount, PageStartIndices: starts, VisibleLines: visible, ActiveLineIndex: active}
}

func cloneAirPlayState(state model.AirPlayState) model.AirPlayState {
	state.RouteName = clonePtr(state.RouteName)
	state.Detail = clonePtr(state.Detail)
	state.DisplayedPositionMS = clonePtr(state.DisplayedPositionMS)
	state.LatencyMS = clonePtr(state.LatencyMS)
	return state
}

func clonePtr[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
