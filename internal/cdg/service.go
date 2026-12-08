package cdg

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.CdgService = (*Service)(nil)

const (
	packetsPerSecond         = 300
	checkpointPacketInterval = 9000
)

// Resolver locates the graphics stream belonging to a song. It is deliberately
// narrow so the library subsystem can adapt its song store without this package
// depending on database implementation details.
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

// Service keeps a time-indexed, seekable CD+G timeline. Snapshots are retained
// once per second; rendering a time restores the nearest snapshot and replays
// at most one second of packets.
type Service struct {
	mu             sync.RWMutex
	resolver       Resolver
	songID         *string
	generation     uint64
	packets        []Packet
	checkpoints    map[int]RendererSnapshot
	renderer       *Renderer
	packetIndex    uint64
	positionMS     uint64
	frameVersion   uint64
	availability   model.CdgAvailability
	errorCode      *model.CdgErrorCode
	unsubscribeBus func()
}

func NewService(bus *events.Bus, options ...Option) *Service {
	service := &Service{
		renderer:     NewRenderer(),
		checkpoints:  make(map[int]RendererSnapshot),
		availability: model.CdgNone,
	}
	for _, option := range options {
		option(service)
	}
	if bus != nil {
		service.unsubscribeBus = events.Subscribe(bus, events.PlaybackPosition, service.observePlayback)
	}
	return service
}

func (s *Service) Close() {
	if s.unsubscribeBus != nil {
		s.unsubscribeBus()
	}
}

func (s *Service) observePlayback(event model.PlaybackPositionEvent) {
	songID := event.Snapshot.SongID
	s.mu.Lock()
	songChanged := (s.songID == nil) != (songID == nil) ||
		(s.songID != nil && songID != nil && *s.songID != *songID)
	s.positionMS = event.MS
	s.generation = event.TransportGeneration
	s.mu.Unlock()
	if songChanged && songID != nil && s.resolver != nil {
		path, err := s.resolver.CDGPath(context.Background(), *songID)
		if err != nil {
			s.setError(*songID, event.TransportGeneration, errorCodeForLoad(err))
			return
		}
		_ = s.LoadFile(context.Background(), *songID, path, event.TransportGeneration)
	} else if songChanged && songID == nil {
		s.Clear()
	}
}

func errorCodeForLoad(err error) model.CdgErrorCode {
	var zipErr ZipError
	if errors.As(err, &zipErr) {
		return model.CdgErrorZipFailed
	}
	if errors.Is(err, os.ErrNotExist) {
		return model.CdgErrorMissing
	}
	return model.CdgErrorReadFailed
}

func (s *Service) setError(songID string, generation uint64, code model.CdgErrorCode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.songID = &songID
	s.generation = generation
	s.availability = model.CdgError
	s.errorCode = &code
	s.packets = nil
	s.checkpoints = make(map[int]RendererSnapshot)
}

// Clear removes the current graphics timeline.
func (s *Service) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.songID = nil
	s.packets = nil
	s.checkpoints = make(map[int]RendererSnapshot)
	s.renderer.Reset()
	s.packetIndex = 0
	s.positionMS = 0
	s.frameVersion = 0
	s.availability = model.CdgNone
	s.errorCode = nil
}

// LoadPackets installs an already parsed timeline.
func (s *Service) LoadPackets(songID string, packets []Packet, generation uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.songID = &songID
	s.generation = generation
	s.packets = append([]Packet(nil), packets...)
	s.packetIndex = 0
	s.positionMS = 0
	s.frameVersion = 0
	s.renderer.Reset()
	s.checkpoints = buildCheckpoints(s.packets)
	if len(packets) == 0 {
		code := model.CdgErrorEmpty
		s.errorCode = &code
		s.availability = model.CdgError
		return
	}
	if !(ParseResult{Packets: packets}).HasCDGCommands() {
		code := model.CdgErrorInvalid
		s.errorCode = &code
		s.availability = model.CdgError
		return
	}
	s.errorCode = nil
	s.availability = model.CdgReady
}

// LoadFile loads either a plain .cdg file or the first .cdg member of a zip.
func (s *Service) LoadFile(ctx context.Context, songID, path string, generation uint64) error {
	packets, err := ParseFileOrZip(ctx, path)
	if err != nil {
		s.setError(songID, generation, errorCodeForLoad(err))
		return err
	}
	s.LoadPackets(songID, packets, generation)
	return nil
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

// RenderAt renders the frame for a position in milliseconds. It reports whether
// the visible framebuffer changed while reaching that position.
func (s *Service) RenderAt(positionMS uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renderAtLocked(positionMS)
}

func (s *Service) renderAtLocked(positionMS uint64) bool {
	if len(s.packets) == 0 {
		s.positionMS = positionMS
		return false
	}
	// packetIndex is the next unprocessed packet, matching the Rust timeline.
	// Thus time zero is before packet zero and position 4ms has consumed it.
	targetIndex := int((positionMS * packetsPerSecond) / 1000)
	if targetIndex > len(s.packets) {
		targetIndex = len(s.packets)
	}
	if targetIndex < 0 {
		targetIndex = 0
	}
	currentIndex := int(s.packetIndex)
	changed := false
	if targetIndex < currentIndex || s.frameVersion == 0 {
		checkpoint := (targetIndex / checkpointPacketInterval) * checkpointPacketInterval
		snapshot, ok := s.checkpoints[checkpoint]
		if !ok {
			checkpoint = 0
			snapshot = s.checkpoints[0]
		}
		s.renderer.Restore(snapshot)
		for i := checkpoint; i < targetIndex && i < len(s.packets); i++ {
			s.renderer.ProcessPacket(s.packets[i])
		}
		// Repositioning always produces a frame even when the pixels happen to
		// be identical: consumers use the version as a generation boundary.
		changed = true
	} else if targetIndex > currentIndex {
		changed = s.renderer.ProcessRange(s.packets, currentIndex, targetIndex)
	}
	s.packetIndex = uint64(targetIndex)
	s.positionMS = positionMS
	if changed {
		s.frameVersion++
	}
	return changed
}

func (s *Service) Status(ctx context.Context) (model.CdgStatus, error) {
	select {
	case <-ctx.Done():
		return model.CdgStatus{}, ctx.Err()
	default:
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := len(s.packets)
	generation := s.generation
	return model.CdgStatus{
		Availability:        s.availability,
		SongID:              cloneStringPtr(s.songID),
		TransportGeneration: &generation,
		PacketCount:         &count,
		ErrorCode:           cloneErrorCodePtr(s.errorCode),
	}, nil
}

func (s *Service) Frame(ctx context.Context) (model.CdgFrame, error) {
	select {
	case <-ctx.Done():
		return model.CdgFrame{}, ctx.Err()
	default:
	}
	s.mu.Lock()
	position := s.positionMS
	s.renderAtLocked(position)
	frame := model.CdgFrame{
		TransportGeneration: s.generation,
		FrameVersion:        s.frameVersion,
		PacketIndex:         s.packetIndex,
		Width:               VisibleWidth,
		Height:              VisibleHeight,
	}
	if s.availability == model.CdgReady {
		frame.RGBA = s.renderer.ToVisibleRGBA()
	}
	s.mu.Unlock()
	return frame, nil
}

func (s *Service) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.songID == nil {
		return nil
	}
	for _, songID := range songIDs {
		if *s.songID == songID {
			s.songID = nil
			s.packets = nil
			s.checkpoints = make(map[int]RendererSnapshot)
			s.renderer.Reset()
			s.packetIndex = 0
			s.frameVersion = 0
			s.availability = model.CdgNone
			s.errorCode = nil
			return nil
		}
	}
	return nil
}

func cloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}

func cloneErrorCodePtr(v *model.CdgErrorCode) *model.CdgErrorCode {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}
