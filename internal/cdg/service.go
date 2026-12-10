package cdg

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

const (
	packetsPerSecond         = 300
	checkpointPacketInterval = 9000
)

type Resolver interface {
	CDGPath(ctx context.Context, songID string) (string, error)
}

type ResolverFunc func(ctx context.Context, songID string) (string, error)

func (f ResolverFunc) CDGPath(ctx context.Context, songID string) (string, error) {
	return f(ctx, songID)
}

type Option func(*Service)

func WithResolver(resolver Resolver) Option {
	return func(service *Service) { service.resolver = resolver }
}

type Service struct {
	mu           sync.RWMutex
	resolver     Resolver
	songID       *string
	generation   uint64
	packets      []Packet
	checkpoints  map[int]RendererSnapshot
	renderer     *Renderer
	packetIndex  uint64
	positionMS   uint64
	frameVersion uint64
	availability CdgAvailability
	errorCode    *CdgErrorCode
}

func NewService(options ...Option) *Service {
	service := &Service{renderer: NewRenderer(), checkpoints: make(map[int]RendererSnapshot), availability: CdgNone}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *Service) Close() {}

func (s *Service) ObservePlayback(event model.PlaybackPositionEvent) {
	songID := event.Snapshot.SongID
	s.mu.Lock()
	songChanged := (s.songID == nil) != (songID == nil) || (s.songID != nil && songID != nil && *s.songID != *songID)
	if !songChanged && (s.availability == CdgNone || s.availability == CdgError) {
		s.mu.Unlock()
		return
	}
	s.positionMS, s.generation = event.MS, event.TransportGeneration
	if !songChanged {
		s.mu.Unlock()
		return
	}
	if songID == nil {
		s.clearLocked()
		s.positionMS = 0
		s.mu.Unlock()
		return
	}
	id := *songID
	s.songID = &id
	s.availability, s.errorCode = CdgLoading, nil
	resolver := s.resolver
	s.mu.Unlock()
	if resolver == nil {
		return
	}
	go s.load(id, event.TransportGeneration, resolver)
}

func (s *Service) load(songID string, generation uint64, resolver Resolver) {
	path, err := resolver.CDGPath(context.Background(), songID)
	var packets []Packet
	if err == nil {
		packets, err = ParseFileOrZip(context.Background(), path)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.songID == nil || *s.songID != songID || s.generation != generation {
		return
	}
	if err != nil {
		s.setErrorLocked(errorCodeForLoad(err))
		return
	}
	s.loadPacketsLocked(songID, packets, generation)
}

func errorCodeForLoad(err error) CdgErrorCode {
	var zipErr ZipError
	if errors.As(err, &zipErr) {
		return CdgErrorZipFailed
	}
	if errors.Is(err, os.ErrNotExist) {
		return CdgErrorMissing
	}
	return CdgErrorReadFailed
}

func (s *Service) setErrorLocked(code CdgErrorCode) {
	s.availability, s.errorCode = CdgError, &code
	s.packets = nil
	s.checkpoints = make(map[int]RendererSnapshot)
}

func (s *Service) clearLocked() {
	s.songID, s.packets = nil, nil
	s.checkpoints = make(map[int]RendererSnapshot)
	s.renderer.Reset()
	s.packetIndex, s.frameVersion = 0, 0
	s.availability, s.errorCode = CdgNone, nil
}

// LoadPackets installs an already parsed timeline.
func (s *Service) loadPacketsLocked(songID string, packets []Packet, generation uint64) {
	s.songID, s.generation = &songID, generation
	s.packets = packets
	s.packetIndex, s.positionMS, s.frameVersion = 0, 0, 0
	s.renderer.Reset()
	s.checkpoints = buildCheckpoints(s.packets)
	if len(packets) == 0 || !slices.ContainsFunc(packets, Packet.IsCDGCommand) {
		code := CdgErrorInvalid
		if len(packets) == 0 {
			code = CdgErrorEmpty
		}
		s.errorCode, s.availability = &code, CdgError
		return
	}
	s.errorCode, s.availability = nil, CdgReady
}

func (s *Service) LoadPackets(songID string, packets []Packet, generation uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadPacketsLocked(songID, packets, generation)
}

func buildCheckpoints(packets []Packet) map[int]RendererSnapshot {
	checkpoints := make(map[int]RendererSnapshot)
	renderer := NewRenderer()
	checkpoints[0] = renderer.Snapshot()
	for i, packet := range packets {
		renderer.ProcessPacket(packet)
		if (i+1)%checkpointPacketInterval == 0 {
			checkpoints[i+1] = renderer.Snapshot()
		}
	}
	return checkpoints
}

func (s *Service) renderAtLocked(positionMS uint64) {
	if len(s.packets) == 0 {
		s.positionMS = positionMS
		return
	}
	targetIndex := min(int((positionMS*packetsPerSecond)/1000), len(s.packets))
	currentIndex := int(s.packetIndex)
	changed := false
	if targetIndex < currentIndex || s.frameVersion == 0 {
		checkpoint := (targetIndex / checkpointPacketInterval) * checkpointPacketInterval
		snapshot := s.checkpoints[checkpoint]
		s.renderer.Restore(snapshot)
		changed = s.renderer.ProcessRange(s.packets, checkpoint, targetIndex) || true
	} else if targetIndex > currentIndex {
		changed = s.renderer.ProcessRange(s.packets, currentIndex, targetIndex)
	}
	s.packetIndex, s.positionMS = uint64(targetIndex), positionMS
	if changed {
		s.frameVersion++
	}
}

func (s *Service) Status(ctx context.Context) (CdgStatus, error) {
	if err := ctx.Err(); err != nil {
		return CdgStatus{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	count, generation := len(s.packets), s.generation
	return CdgStatus{
		Availability:        s.availability,
		SongID:              s.songID,
		TransportGeneration: &generation,
		PacketCount:         &count,
		ErrorCode:           s.errorCode,
	}, nil
}

func (s *Service) Frame(ctx context.Context) (model.CdgFrame, error) {
	if err := ctx.Err(); err != nil {
		return model.CdgFrame{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	position := s.positionMS
	s.renderAtLocked(position)
	frame := model.CdgFrame{
		TransportGeneration: s.generation,
		FrameVersion:        s.frameVersion,
		PacketIndex:         s.packetIndex,
		Width:               VisibleWidth,
		Height:              VisibleHeight,
	}
	if s.availability == CdgReady {
		frame.RGBA = s.renderer.ToVisibleRGBA()
	}
	return frame, nil
}

func (s *Service) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.songID == nil {
		return nil
	}
	if slices.Contains(songIDs, *s.songID) {
		s.clearLocked()
	}
	return nil
}
