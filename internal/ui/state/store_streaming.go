package state

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Store) nextSourceToggleSeq(sourceID string) uint64 {
	s.sourceToggleMu.Lock()
	defer s.sourceToggleMu.Unlock()
	if s.sourceToggleSeq == nil {
		s.sourceToggleSeq = map[string]uint64{}
	}
	next := s.sourceToggleSeq[sourceID] + 1
	s.sourceToggleSeq[sourceID] = next
	return next
}

func (s *Store) isLatestSourceToggleSeq(sourceID string, seq uint64) bool {
	s.sourceToggleMu.Lock()
	defer s.sourceToggleMu.Unlock()
	return s.sourceToggleSeq[sourceID] == seq
}

func (s *Store) RefreshStreaming() {
	host := s.services().SourceHost
	if host == nil {
		return
	}
	seq := s.streamingSessionSeq.Add(1)
	notice := host.ReplacementNotice()
	s.dispatch(func() { s.SourceReplacementNotice.Set(notice) })
	s.Run("Refresh streaming sources", func(ctx context.Context) error {
		sources, err := host.ListSources(ctx)
		if err != nil {
			return err
		}
		// The list shows before the slower session probes finish.
		s.dispatch(func() {
			if s.streamingSessionSeq.Load() == seq {
				setSlice(s.StreamingSources, sources)
			}
		})
		// Probe enabled source sessions concurrently OFF the main UI thread so
		// plugin runtime boot / network session.restore never freezes UI frames.
		var wg sync.WaitGroup
		var mu sync.Mutex
		sessions := make(map[string]model.StreamingSession, len(sources))
		for _, source := range sources {
			if !source.Enabled {
				mu.Lock()
				sessions[source.SourceID] = model.StreamingSession{SourceID: source.SourceID}
				mu.Unlock()
				continue
			}
			sourceID := source.SourceID
			wg.Add(1)
			go func() {
				defer wg.Done()
				if session, err := host.Session(ctx, sourceID); err == nil {
					mu.Lock()
					sessions[sourceID] = session
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		s.dispatch(func() {
			if s.streamingSessionSeq.Load() == seq {
				s.StreamingSessions.Set(sessions)
			}
		})
		return nil
	})
}

// SetSourceEnabled toggles an installed streaming source with immediate
// optimistic UI feedback while persisting state and restoring its session
// asynchronously off the main thread.
func (s *Store) SetSourceEnabled(sourceID string, enabled bool) {
	host := s.services().SourceHost
	if host == nil {
		return
	}
	toggleSeq := s.nextSourceToggleSeq(sourceID)
	s.streamingSessionSeq.Add(1)
	s.dispatch(func() {
		items := append([]model.StreamingSource(nil), s.StreamingSources.Peek()...)
		for i := range items {
			if items[i].SourceID != sourceID {
				continue
			}
			items[i].Enabled = enabled
			if enabled {
				items[i].State = model.SourceReady
			} else {
				items[i].State = model.SourceDisabled
			}
			break
		}
		s.StreamingSources.Set(items)
		if !enabled {
			sessions := map[string]model.StreamingSession{}
			for id, old := range s.StreamingSessions.Peek() {
				sessions[id] = old
			}
			sessions[sourceID] = model.StreamingSession{SourceID: sourceID}
			s.StreamingSessions.Set(sessions)
		}
	})
	go func() {
		ctx := context.Background()
		if err := host.SetSourceEnabled(ctx, sourceID, enabled); err != nil {
			s.ReportError(s.T("settings.streaming.title"), err)
			if s.isLatestSourceToggleSeq(sourceID, toggleSeq) {
				s.RefreshStreaming()
			}
			return
		}
		if s.isLatestSourceToggleSeq(sourceID, toggleSeq) {
			s.RefreshStreaming()
		}
	}()
}

func (s *Store) UpsertStreamingSource(source model.StreamingSource) {
	items := append([]model.StreamingSource(nil), s.StreamingSources.Get()...)
	replaced := false
	for i := range items {
		if items[i].SourceID == source.SourceID {
			items[i] = source
			replaced = true
			break
		}
	}
	if !replaced {
		items = append(items, source)
	}
	slices.SortFunc(items, func(a, b model.StreamingSource) int { return strings.Compare(a.SourceID, b.SourceID) })
	s.StreamingSources.Set(items)
}
