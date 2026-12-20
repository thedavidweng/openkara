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

func (s *phoneServer) registerSSEClient(initial stateSnapshot, sessionToken string) (*sseClient, bool) {
	client := newSSEClient()
	s.mu.Lock()
	select {
	case <-s.closed:
		s.mu.Unlock()
		return nil, false
	default:
	}
	if !s.sessionValidLocked(sessionToken) {
		s.mu.Unlock()
		return nil, false
	}
	s.sseClients[client] = struct{}{}
	if s.broadcasterStop == nil {
		stopCh := make(chan struct{})
		s.broadcasterStop = stopCh
		s.broadcasterWG.Add(1)
		go s.runSSEBroadcaster(stopCh, initial)
	}
	s.mu.Unlock()
	s.clients.Add(1)
	if s.notify != nil {
		s.notify()
	}
	return client, true
}

func (s *phoneServer) unregisterSSEClient(client *sseClient) {
	s.mu.Lock()
	delete(s.sseClients, client)
	if len(s.sseClients) == 0 {
		s.stopBroadcasterLocked()
	}
	s.mu.Unlock()
	client.close()
	s.clients.Add(-1)
	if s.notify != nil {
		s.notify()
	}
}

func (s *phoneServer) stopBroadcasterLocked() {
	if s.broadcasterStop != nil {
		close(s.broadcasterStop)
		s.broadcasterStop = nil
	}
}

func (s *phoneServer) broadcastFrame(frame []byte, isState bool) {
	s.mu.Lock()
	for client := range s.sseClients {
		client.deliver(frame, isState)
	}
	s.mu.Unlock()
}

type sseBroadcasterState struct {
	lastState stateSnapshot
	lastTick  tickPayload
	hasLast   bool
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
	if nextTick != b.lastTick {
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

func (s *phoneServer) runSSEBroadcaster(stopCh <-chan struct{}, initial stateSnapshot) {
	defer s.broadcasterWG.Done()
	interval := s.sseInterval
	if interval <= 0 {
		interval = sseInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	state := sseBroadcasterState{
		lastState: initial,
		lastTick:  tickFromState(initial),
		hasLast:   true,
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
			next := s.buildSnapshot(ctx)
			if frame, isState, ok := state.step(next); ok {
				s.broadcastFrame(frame, isState)
			}
		}
	}
}
