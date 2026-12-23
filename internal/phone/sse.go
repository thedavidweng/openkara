package phone

import (
	"context"
	"sync"
	"time"
)

// sseClient is a per-connection coalescing mailbox for pre-marshaled SSE frames.
// Delivery is strictly non-blocking so a slow or stalled phone cannot block
// the shared broadcaster or other guests, and memory per client is bounded to
// at most one pending state frame and one pending tick frame.
type sseClient struct {
	mu           sync.Mutex
	pendingState []byte
	pendingTick  []byte
	closed       bool
	notify       chan struct{}
	closeCh      chan struct{}
}

func newSSEClient() *sseClient {
	return &sseClient{
		notify:  make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
}

func (c *sseClient) deliver(frame []byte, isState bool) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if isState {
		c.pendingState = frame
		c.pendingTick = nil
	} else {
		c.pendingTick = frame
	}
	c.mu.Unlock()
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *sseClient) takePending() (stateFrame, tickFrame []byte) {
	c.mu.Lock()
	stateFrame, tickFrame = c.pendingState, c.pendingTick
	c.pendingState, c.pendingTick = nil, nil
	c.mu.Unlock()
	return stateFrame, tickFrame
}

func (c *sseClient) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.pendingState = nil
	c.pendingTick = nil
	close(c.closeCh)
	c.mu.Unlock()
}

func (s *phoneServer) registerSSEClient(p *pairing, initial stateSnapshot, session string) (*sseClient, bool) {
	client := newSSEClient()
	s.mu.Lock()
	select {
	case <-s.closed:
		s.mu.Unlock()
		return nil, false
	default:
	}
	if !p.hasSession(session) {
		s.mu.Unlock()
		return nil, false
	}
	p.clients[client] = struct{}{}
	if s.broadcasterStop == nil {
		stopCh := make(chan struct{})
		s.broadcasterStop = stopCh
		s.broadcasterWG.Add(1)
		go s.runSSEBroadcaster(stopCh, p, initial)
	}
	s.mu.Unlock()
	if s.notify != nil {
		s.notify()
	}
	return client, true
}

func (s *phoneServer) unregisterSSEClient(p *pairing, client *sseClient) {
	s.mu.Lock()
	delete(p.clients, client)
	s.stopBroadcasterIfIdleLocked()
	s.mu.Unlock()
	client.close()
	if s.notify != nil {
		s.notify()
	}
}

func (s *phoneServer) stopBroadcasterIfIdleLocked() {
	if len(s.trusted.clients) == 0 && len(s.guest.clients) == 0 {
		s.stopBroadcasterLocked()
	}
}

func (s *phoneServer) stopBroadcasterLocked() {
	if s.broadcasterStop != nil {
		close(s.broadcasterStop)
		s.broadcasterStop = nil
	}
}

func (s *phoneServer) broadcastFrame(p *pairing, frame []byte, isState bool) {
	s.mu.Lock()
	for client := range p.clients {
		client.deliver(frame, isState)
	}
	s.mu.Unlock()
}

type sseBroadcasterState struct {
	lastState stateSnapshot
	lastTick  tickPayload
	hasLast   bool
}

func seededBroadcasterState(initial stateSnapshot) sseBroadcasterState {
	return sseBroadcasterState{lastState: initial, lastTick: tickFromState(initial), hasLast: true}
}

func (b *sseBroadcasterState) step(next stateSnapshot) (frame []byte, isState bool, ok bool) {
	nextTick := tickFromState(next)
	if !b.hasLast || !structuralEqual(b.lastState, next) {
		data, err := formatStateFrame(next)
		if err != nil {
			return nil, false, false
		}
		b.lastState = next
		b.lastTick = nextTick
		b.hasLast = true
		return data, true, true
	}
	if !nextTick.equal(b.lastTick) {
		data, err := formatTickFrame(nextTick)
		if err != nil {
			return nil, false, false
		}
		b.lastState = next
		b.lastTick = nextTick
		return data, false, true
	}
	return nil, false, false
}

// runSSEBroadcaster builds one snapshot per tick for every connected phone.
// Guests get their own view of it, diffed separately, so a permission change
// reaches them as a full state frame.
func (s *phoneServer) runSSEBroadcaster(stopCh <-chan struct{}, seeded *pairing, initial stateSnapshot) {
	defer s.broadcasterWG.Done()
	interval := s.sseInterval
	if interval <= 0 {
		interval = sseInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var trusted, guest sseBroadcasterState
	if seeded == &s.guest {
		guest = seededBroadcasterState(initial)
	} else {
		trusted = seededBroadcasterState(initial)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	for {
		select {
		case <-stopCh:
			return
		case <-s.closed:
			return
		case <-ticker.C:
		case <-s.refresh:
		}
		next := s.buildSnapshot(ctx)
		s.mu.Lock()
		full := s.guestFullControl
		s.mu.Unlock()
		trustedFrame, trustedIsState, trustedOK := trusted.step(next)
		guestFrame, guestIsState, guestOK := guest.step(guestView(next, full))
		if trustedOK {
			s.broadcastFrame(&s.trusted, trustedFrame, trustedIsState)
		}
		if guestOK {
			s.broadcastFrame(&s.guest, guestFrame, guestIsState)
		}
	}
}
