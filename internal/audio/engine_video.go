package audio

import (
	"context"
	"errors"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

// VideoTransport drives an external video page for video-source queue items.
type VideoTransport interface {
	Play(ctx context.Context, songID string) (model.VideoMediaState, error)
	Resume(ctx context.Context) (model.VideoMediaState, error)
	Pause(ctx context.Context) (model.VideoMediaState, error)
	Seek(ctx context.Context, positionMS uint64) (model.VideoMediaState, error)
	SetVolume(ctx context.Context, volume float32) (model.VideoMediaState, error)
	Query(ctx context.Context) (model.VideoMediaState, error)
	Teardown(ctx context.Context) error
}

func WithVideoTransport(transport VideoTransport) EngineOption {
	return func(e *Engine) { e.videoTransport = transport }
}

// SetVideoTransport installs the video transport after construction. The
// composition root uses this because the window-owned webview is created after
// the engine.
func (e *Engine) SetVideoTransport(transport VideoTransport) {
	e.mu.Lock()
	e.videoTransport = transport
	e.mu.Unlock()
}

func (e *Engine) videoActiveLocked() bool {
	return e.songID != nil && model.IsYouTubeQueueID(*e.songID)
}

func (e *Engine) startVideo(ctx context.Context, item model.QueueItem) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	transport := locked(&e.mu, func() VideoTransport { return e.videoTransport })
	if transport == nil {
		return model.PlaybackSnapshot{}, errors.New("video transport is not available")
	}

	e.mu.Lock()
	e.invalidatePreloadLocked()
	e.stopMonitorLocked()
	outgoing, outgoingMedia := e.player, e.media
	e.player, e.mixer, e.media = nil, nil, nil
	e.songID = nil
	e.isPlaying = false
	e.clockSourceMS, e.clockOutputMS, e.clockValid = 0, 0, false
	e.mu.Unlock()
	if outgoing != nil {
		outgoing.Close()
	}
	if outgoingMedia != nil {
		outgoingMedia.Close()
	}

	state, err := transport.Play(ctx, item.SongID)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if volume := locked(&e.mu, func() float32 { return e.levels.Master }); volume != 1 {
		if volumeState, volumeErr := transport.SetVolume(ctx, volume); volumeErr == nil {
			state = volumeState
		}
	}
	e.mu.Lock()
	e.generation++
	generation := e.generation
	e.songID = ptrOf(item.SongID)
	e.videoItem = item
	e.videoState = state
	e.isPlaying = true
	e.pitchSemitones, e.tempoRate = 0, 1
	snapshot := e.snapshotLocked()
	e.startVideoMonitorLocked(generation)
	e.mu.Unlock()
	e.publishState(snapshot)
	e.kickPreload()
	return snapshot, nil
}

func (e *Engine) startVideoMonitorLocked(generation uint64) {
	stop := make(chan struct{})
	e.monitorStop = stop
	e.videoMonitorRunning = true
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			e.mu.Lock()
			if e.generation == generation {
				e.videoMonitorRunning = false
			}
			e.mu.Unlock()
		}()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			transport := locked(&e.mu, func() VideoTransport {
				if e.generation != generation || !e.videoActiveLocked() {
					return nil
				}
				return e.videoTransport
			})
			if transport == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			state, err := transport.Query(ctx)
			cancel()
			if err != nil {
				continue
			}
			e.mu.Lock()
			if e.generation != generation || !e.videoActiveLocked() {
				e.mu.Unlock()
				return
			}
			e.videoState = state
			if state.Ended {
				e.isPlaying = false
			}
			// A recreated webview (audience ownership switch) autoplays even when
			// the engine is paused; reassert the pause. The reverse direction is
			// left alone so page-initiated pauses and initial loading are not fought.
			correctPause := !state.Ended && !e.isPlaying && !state.Paused
			snapshot := e.snapshotLocked()
			e.mu.Unlock()
			if correctPause {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if corrected, err := transport.Pause(ctx); err == nil {
					e.mu.Lock()
					if e.generation == generation && e.videoActiveLocked() {
						e.videoState = corrected
					}
					e.mu.Unlock()
				}
				cancel()
			}
			if hook := e.currentHooks().Position; hook != nil {
				hook(model.PlaybackPositionEvent{MS: snapshot.PositionMS, TransportGeneration: generation, Snapshot: snapshot})
			}
			if state.Ended {
				_ = e.advanceTrack(context.Background(), true, false)
				return
			}
		}
	}()
}

func (e *Engine) teardownVideo(ctx context.Context) error {
	e.mu.Lock()
	transport, active := e.videoTransport, e.videoActiveLocked()
	e.mu.Unlock()
	if !active || transport == nil {
		return nil
	}
	return transport.Teardown(ctx)
}

func (e *Engine) controlVideo(ctx context.Context, control func(VideoTransport) (model.VideoMediaState, error), playing bool) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	transport, active := e.videoTransport, e.videoActiveLocked()
	e.mu.Unlock()
	if !active {
		return model.PlaybackSnapshot{}, ErrNoTrack
	}
	if transport == nil {
		return model.PlaybackSnapshot{}, errors.New("video transport is not available")
	}
	state, err := control(transport)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	var snapshot model.PlaybackSnapshot
	e.mu.Lock()
	if e.videoActiveLocked() {
		e.videoState = state
		e.isPlaying = playing
		if playing && !e.videoMonitorRunning {
			e.startVideoMonitorLocked(e.generation)
		}
		snapshot = e.snapshotLocked()
	}
	e.mu.Unlock()
	e.publishState(snapshot)
	return snapshot, nil
}

// LoadVideo starts a video-source item whose queue metadata is already known.
func (e *Engine) LoadVideo(ctx context.Context, item model.QueueItem) (model.PlaybackSnapshot, error) {
	if !model.IsYouTubeQueueID(item.SongID) {
		return model.PlaybackSnapshot{}, errors.New("audio: video queue id must use the yt: prefix")
	}
	e.pushCurrentToHistory()
	return e.startVideo(ctx, item)
}
