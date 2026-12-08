package audio

import "context"

func (e *Engine) invalidatePreloadLocked() {
	e.preloadToken++
	if e.preloadCancel != nil {
		e.preloadCancel()
		e.preloadCancel = nil
	}
	e.preloadPendingEntry = ""
	if e.prepared != nil && e.prepared.automatic {
		e.prepared = nil
	}
}

// kickPreload keeps the queue head decoded before the crossfade window. The
// decode is generation-guarded: reorder, removal, track promotion, and close
// all invalidate stale work before it can install a prepared track.
func (e *Engine) kickPreload() {
	e.mu.Lock()
	if e.media == nil || e.closeCtx.Err() != nil {
		e.mu.Unlock()
		return
	}
	next := e.QueueCoordinator.Peek()
	if next == nil {
		e.invalidatePreloadLocked()
		e.mu.Unlock()
		return
	}
	if e.prepared != nil {
		if !e.prepared.automatic || e.prepared.queueEntryID == next.ID {
			e.mu.Unlock()
			return
		}
	}
	if e.preloadPendingEntry == next.ID {
		e.mu.Unlock()
		return
	}
	e.invalidatePreloadLocked()
	entryID := next.ID
	songID := next.SongID
	e.preloadToken++
	token := e.preloadToken
	ctx, cancel := context.WithCancel(e.closeCtx)
	e.preloadCancel = cancel
	e.preloadPendingEntry = entryID
	e.mu.Unlock()

	go func() {
		media, err := e.decodeSong(ctx, songID)
		e.mu.Lock()
		defer e.mu.Unlock()
		if token != e.preloadToken || e.preloadPendingEntry != entryID {
			return
		}
		e.preloadPendingEntry = ""
		e.preloadCancel = nil
		if err != nil {
			return
		}
		head := e.QueueCoordinator.Peek()
		if head == nil || head.ID != entryID {
			return
		}
		if e.prepared != nil && !e.prepared.automatic {
			return
		}
		e.prepareSeq++
		e.prepared = &preparedMedia{
			media:        media,
			startMS:      0,
			autoplay:     true,
			generation:   e.prepareSeq,
			requestSong:  songID,
			automatic:    true,
			queueEntryID: entryID,
		}
	}()
}
