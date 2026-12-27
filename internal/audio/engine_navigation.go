package audio

import (
	"context"
	"errors"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func (e *Engine) pushCurrentToHistory() {
	if current := locked(&e.mu, func() string {
		if e.songID == nil {
			return ""
		}
		return *e.songID
	}); current != "" {
		e.QueueCoordinator.PushHistory(current)
	}
}

var (
	ErrNoTrack    = errors.New("audio: no track loaded")
	ErrQueueEmpty = errors.New("audio: queue is empty")
)

func (e *Engine) Play(ctx context.Context) (model.PlaybackSnapshot, error) {
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) { return transport.Resume(ctx) }, true)
	}
	e.mu.Lock()
	idle := e.media == nil
	queued := e.QueueCoordinator.Peek() != nil
	e.mu.Unlock()
	if idle && queued {
		if err := e.advanceTrack(ctx, false, false); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		return e.Snapshot(ctx)
	}
	return e.mutateSnapshot(func() error { return e.setPlayingLocked(true) })
}

func (e *Engine) Pause(ctx context.Context) (model.PlaybackSnapshot, error) {
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) { return transport.Pause(ctx) }, false)
	}
	return e.mutateSnapshot(func() error { return e.setPlayingLocked(false) })
}

func (e *Engine) Stop(ctx context.Context) (model.PlaybackSnapshot, error) {
	return e.mutateSnapshot(func() error {
		if e.player != nil {
			e.player.Stop()
		}
		e.clockSourceMS, e.clockOutputMS, e.clockValid = 0, 0, e.player != nil
		e.isPlaying = false
		return nil
	})
}

func (e *Engine) resetClockLocked(positionMS uint64) {
	e.clockSourceMS = float64(positionMS)
	if e.player != nil {
		e.clockOutputMS = durationMilliseconds(e.player.Position())
	} else {
		e.clockOutputMS = float64(positionMS)
	}
	e.clockValid = true
}

func (e *Engine) Seek(ctx context.Context, positionMS uint64) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	playing, active := e.isPlaying, e.videoActiveLocked()
	e.mu.Unlock()
	if active {
		return e.controlVideo(ctx, func(transport VideoTransport) (model.VideoMediaState, error) { return transport.Seek(ctx, positionMS) }, playing)
	}
	return e.mutateSnapshot(func() error {
		if e.mixer == nil {
			return ErrNoTrack
		}
		if e.player != nil {
			e.player.Seek(time.Duration(positionMS) * time.Millisecond)
		} else if err := e.mixer.SetPosition(int64(positionMS) * int64(e.mixer.SampleRate()) / 1000); err != nil {
			return err
		}
		e.resetClockLocked(positionMS)
		return nil
	})
}

func (e *Engine) handlePlayerEnd(generation uint64) {
	e.mu.Lock()
	if generation != e.generation {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	_ = e.advanceTrack(context.Background(), true, false)
}

func queueEntryTitle(item *model.QueueItem, fallback string) string {
	if item != nil && item.Title != nil && *item.Title != "" {
		return *item.Title
	}
	return fallback
}

func (e *Engine) advanceTrack(ctx context.Context, automatic bool, useCrossfade bool) error {
	e.mu.Lock()
	if e.transitioning {
		e.mu.Unlock()
		return nil
	}
	e.transitioning = true
	for e.prepared == nil && e.preloadDone != nil {
		next := e.QueueCoordinator.Peek()
		if next == nil || e.preloadPendingEntry != next.ID {
			break
		}
		done := e.preloadDone
		e.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return ctx.Err()
		}
		e.mu.Lock()
	}
	fromSong := ""
	if e.songID != nil {
		fromSong = *e.songID
	}
	var media *loadedMedia
	var nextItem *model.QueueItem
	if e.prepared != nil {
		media = e.prepared.media
		requestSong := e.prepared.requestSong
		queueEntryID := e.prepared.queueEntryID
		e.prepared = nil
		if queueEntryID != "" {
			nextItem = e.QueueCoordinator.PopIfEntry(queueEntryID)
		}
		if nextItem == nil {
			nextItem = &model.QueueItem{SongID: requestSong}
		}
	} else if next := e.QueueCoordinator.Pop(); next != nil {
		item := *next
		nextItem = &item
	}
	preloadFailure := e.preloadFailure
	e.invalidatePreloadLocked()
	e.mu.Unlock()

	var err error
	var videoItem *model.QueueItem
	for media == nil {
		if nextItem == nil || nextItem.SongID == "" {
			e.mu.Lock()
			e.transitioning, e.isPlaying = false, false
			e.mu.Unlock()
			return ErrQueueEmpty
		}
		nextSong := nextItem.SongID
		if model.IsYouTubeQueueID(nextSong) {
			videoItem = nextItem
			break
		}
		if err = e.teardownVideo(ctx); err != nil {
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return err
		}
		if nextItem.ID != "" && nextItem.ID == preloadFailure.entryID {
			err = preloadFailure.err
		} else {
			media, err = e.decodePlaybackSong(ctx, nextSong)
		}
		if err == nil {
			break
		}
		if _, _, stream := model.ParseStreamingQueueID(nextSong); !stream {
			e.mu.Lock()
			e.transitioning = false
			e.mu.Unlock()
			return err
		}
		e.publishStreamSkipped(nextSong, queueEntryTitle(nextItem, nextSong), err)
		media = nil
		if next := e.QueueCoordinator.Pop(); next != nil {
			item := *next
			nextItem = &item
		} else {
			nextItem = nil
		}
	}
	if videoItem != nil {
		e.mu.Lock()
		e.transitioning = false
		e.mu.Unlock()
		snapshot, startErr := e.startVideo(ctx, *videoItem)
		if startErr != nil {
			return startErr
		}
		e.mu.Lock()
		if fromSong != "" {
			e.QueueCoordinator.PushHistory(fromSong)
		}
		e.transitionSerial++
		transitionSerial := e.transitionSerial
		e.mu.Unlock()
		if automatic && fromSong != "" && snapshot.SongID != nil {
			if hook := e.currentHooks().TrackTransition; hook != nil {
				hook(model.TrackTransitionedEvent{TransitionSerial: transitionSerial, FromSongID: fromSong, ToSongID: *snapshot.SongID, State: snapshot})
			}
		}
		return nil
	}
	e.mu.Lock()
	snapshot, installErr := e.installMediaLocked(media, 0, true, useCrossfade)
	if fromSong != "" {
		e.QueueCoordinator.PushHistory(fromSong)
	}
	e.transitioning = false
	e.transitionSerial++
	transitionSerial := e.transitionSerial
	e.mu.Unlock()
	if installErr != nil {
		return installErr
	}
	e.publishState(snapshot)
	e.kickPreload()
	if automatic && fromSong != "" && snapshot.SongID != nil {
		if hook := e.currentHooks().TrackTransition; hook != nil {
			hook(model.TrackTransitionedEvent{TransitionSerial: transitionSerial, FromSongID: fromSong, ToSongID: *snapshot.SongID, State: snapshot})
		}
	}
	return nil
}

func (e *Engine) Next(ctx context.Context) error { return e.advanceTrack(ctx, false, false) }

func (e *Engine) Prev(ctx context.Context) error {
	previous := e.QueueCoordinator.PeekHistory()
	if previous == nil {
		if locked(&e.mu, func() bool { return e.player == nil && !e.videoActiveLocked() }) {
			return errors.New("audio: no previous track")
		}
		_, err := e.Seek(ctx, 0)
		return err
	}
	e.mu.Lock()
	currentSong := ""
	var currentItem model.QueueItem
	if e.songID != nil {
		currentSong = *e.songID
		currentItem.SongID = currentSong
		if e.media != nil {
			currentItem.Title, currentItem.Artist = e.media.song.Title, e.media.song.Artist
		} else if e.videoActiveLocked() {
			currentItem.Title, currentItem.Artist = e.videoItem.Title, e.videoItem.Artist
		}
	}
	e.mu.Unlock()
	if model.IsYouTubeQueueID(*previous) {
		_, err := e.startVideo(ctx, model.QueueItem{SongID: *previous})
		if err == nil {
			e.QueueCoordinator.PopHistory()
			if currentSong != "" {
				e.QueueCoordinator.pushFront(currentItem)
			}
		}
		return err
	}
	if err := e.teardownVideo(ctx); err != nil {
		return err
	}
	media, err := e.decodePlaybackSong(ctx, *previous)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.invalidatePreloadLocked()
	snapshot, installErr := e.installMediaLocked(media, 0, true, false)
	if installErr == nil {
		e.QueueCoordinator.PopHistory()
		if currentSong != "" {
			e.QueueCoordinator.pushFront(currentItem)
		}
	}
	e.mu.Unlock()
	if installErr == nil {
		e.publishState(snapshot)
		e.kickPreload()
	}
	return installErr
}
