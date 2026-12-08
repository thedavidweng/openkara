package events

import (
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type Topic[T any] struct{ name string }

func NewTopic[T any](name string) Topic[T] { return Topic[T]{name: name} }
func (t Topic[T]) Name() string            { return t.name }

type Bus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]*subscription
	closed bool
}

func NewBus() *Bus {
	return &Bus{subs: make(map[uint64]*subscription)}
}

func Subscribe[T any](bus *Bus, topic Topic[T], handler func(T)) func() {
	sub := newSubscription(topic.name, func(v any) { handler(v.(T)) })
	bus.mu.Lock()
	if bus.closed {
		bus.mu.Unlock()
		sub.close()
		return func() {}
	}
	bus.nextID++
	id := bus.nextID
	bus.subs[id] = sub
	bus.mu.Unlock()
	go sub.run()
	var once sync.Once
	return func() {
		once.Do(func() {
			bus.mu.Lock()
			if bus.subs[id] == sub {
				delete(bus.subs, id)
			}
			bus.mu.Unlock()
			sub.close()
		})
	}
}

func Publish[T any](bus *Bus, topic Topic[T], event T) {
	bus.mu.RLock()
	var targets []*subscription
	for _, sub := range bus.subs {
		if sub.topic == topic.name {
			targets = append(targets, sub)
		}
	}
	bus.mu.RUnlock()
	for _, sub := range targets {
		sub.enqueue(event)
	}
}

func (b *Bus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := make([]*subscription, 0, len(b.subs))
	for _, sub := range b.subs {
		subs = append(subs, sub)
	}
	b.subs = make(map[uint64]*subscription)
	b.mu.Unlock()
	for _, sub := range subs {
		sub.close()
	}
}

type subscription struct {
	topic   string
	deliver func(any)
	mu      sync.Mutex
	queue   []any
	closed  bool
	notify  chan struct{}
	done    chan struct{}
	once    sync.Once
}

func newSubscription(topic string, deliver func(any)) *subscription {
	return &subscription{topic: topic, deliver: deliver, notify: make(chan struct{}, 1), done: make(chan struct{})}
}

func (s *subscription) enqueue(v any) {
	s.mu.Lock()
	if !s.closed {
		s.queue = append(s.queue, v)
	}
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *subscription) run() {
	defer close(s.done)
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
			<-s.notify
			continue
		}
		v := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		func() {
			defer func() { _ = recover() }()
			s.deliver(v)
		}()
	}
}

func (s *subscription) close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		select {
		case s.notify <- struct{}{}:
		default:
		}
		<-s.done
	})
}

// Shared OpenKara runtime topics. Topic names intentionally remain stable wire
// names used by the desktop shell.
var (
	PlaybackPosition         = NewTopic[model.PlaybackPositionEvent]("playback-position")
	PlaybackEnded            = NewTopic[model.PlaybackEndedEvent]("playback-ended")
	PlaybackError            = NewTopic[model.PlaybackErrorEvent]("playback-error")
	PlaybackStateChanged     = NewTopic[model.PlaybackSnapshot]("playback-state")
	PlaybackPeaks            = NewTopic[model.PeakLevels]("playback-peaks")
	TrackTransitioned        = NewTopic[model.TrackTransitionedEvent]("track-transitioned")
	RemotePlaybackFailed     = NewTopic[model.RemotePlaybackFailedEvent]("remote-playback-failed")
	RemotePlaybackReconnect  = NewTopic[model.RemotePlaybackReconnectEvent]("remote-playback-reconnect")
	RemotePlaybackResync     = NewTopic[model.RemotePlaybackResyncEvent]("remote-playback-resync")
	SeparationProgress       = NewTopic[model.SeparationProgress]("separation-progress")
	SeparationComplete       = NewTopic[model.SeparationStatus]("separation-complete")
	SeparationError          = NewTopic[model.SeparationStatus]("separation-error")
	SeparationCancelled      = NewTopic[model.SeparationStatus]("separation-cancelled")
	BatchSeparationProgress  = NewTopic[model.BatchSeparationStatus]("batch-separation-progress")
	BatchSeparationComplete  = NewTopic[model.BatchSeparationStatus]("batch-separation-complete")
	BatchSeparationCancelled = NewTopic[model.BatchSeparationStatus]("batch-separation-cancelled")
	ModelBootstrapProgress   = NewTopic[model.ModelBootstrapStatus]("model-bootstrap-progress")
	ModelBootstrapReady      = NewTopic[model.ModelBootstrapStatus]("model-bootstrap-ready")
	ModelBootstrapError      = NewTopic[model.ModelBootstrapStatus]("model-bootstrap-error")
	RuntimeBootstrapProgress = NewTopic[model.RuntimeStatus]("runtime-bootstrap-progress")
	RuntimeBootstrapReady    = NewTopic[model.RuntimeStatus]("runtime-bootstrap-ready")
	RuntimeBootstrapError    = NewTopic[model.RuntimeStatus]("runtime-bootstrap-error")
	LibraryUpdated           = NewTopic[LibraryUpdatedEvent]("library-updated")
	QueueUpdated             = NewTopic[QueueUpdatedEvent]("queue-updated")
	LyricsUpdated            = NewTopic[LyricsUpdatedEvent]("lyrics-updated")
	StreamingSignIn          = NewTopic[model.StreamingSession]("streaming-sign-in")
	StreamingImportProgress  = NewTopic[model.StreamingImportEvent]("streaming-import-progress")
	StreamingImportComplete  = NewTopic[model.StreamingImportProgress]("streaming-import-complete")
	RemoteUploadProgress     = NewTopic[model.RemoteSyncStatus]("remote-upload-progress")
	RemoteUploadComplete     = NewTopic[model.RemoteSyncStatus]("remote-upload-complete")
	RemoteUploadError        = NewTopic[model.RemoteSyncStatus]("remote-upload-error")
	RemoteSyncStatusChanged  = NewTopic[model.RemoteDiagnostics]("remote-sync-status")
	RemoteConflict           = NewTopic[model.RemoteConflict]("remote-conflict")
	SourceRegistryLink       = NewTopic[SourceRegistryLinkEvent]("source-registry-link")
	UpdateAvailable          = NewTopic[UpdateAvailableEvent]("update-available")
	AirPlayOutputState       = NewTopic[model.AirPlayState]("openkara://airplay-output-state")
	AudienceSync             = NewTopic[model.AudienceState]("audience-sync")
)

type LibraryUpdatedEvent struct {
	Reason string `json:"reason,omitempty"`
}

type QueueUpdatedEvent struct {
	Queue   []model.QueueItem `json:"queue"`
	History []string          `json:"history"`
}

type LyricsUpdatedEvent struct {
	SongID string                `json:"song_id"`
	Lyrics *model.LyricsDocument `json:"lyrics"`
}

type SourceRegistryLinkEvent struct {
	RegistryID  string `json:"registry_id"`
	DeepLinkURL string `json:"deep_link_url"`
}

type UpdateAvailableEvent struct {
	Version      string  `json:"version"`
	ReleaseID    string  `json:"release_id"`
	DownloadSize *uint64 `json:"download_size,omitempty"`
}
