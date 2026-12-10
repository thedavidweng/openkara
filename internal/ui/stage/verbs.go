package stage

import (
	"context"

	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// Playback verbs call the audio engine directly; snapshot and queue signals
// are refreshed from the engine hooks wired in internal/desktop. Where the
// engine does not emit a hook (volume, seek), the returned snapshot is applied.

func playbackCall(store *appstate.Store, action string, call func(context.Context) (model.PlaybackSnapshot, error)) {
	if store == nil || store.Services == nil || store.Services.Audio == nil {
		return
	}
	updatePlayback(store, action, call)
}

func seekTo(store *appstate.Store, positionMS uint64) {
	engine := store.Services.Audio
	playbackCall(store, "Seek", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Seek(ctx, positionMS) })
}

func togglePlayback(store *appstate.Store) {
	engine := store.Services.Audio
	if store.Playback.Peek().IsPlaying {
		playbackCall(store, "Pause", engine.Pause)
	} else {
		playbackCall(store, "Play", engine.Play)
	}
}

func setMasterVolume(store *appstate.Store, volume float32) {
	engine := store.Services.Audio
	playbackCall(store, "Set volume", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.SetVolume(ctx, volume) })
}

func changeTrack(store *appstate.Store, previous bool) {
	engine := store.Services.Audio
	if engine == nil {
		return
	}
	change := engine.Next
	action := "Next track"
	if previous {
		change = engine.Prev
		action = "Previous track"
	}
	playbackCall(store, action, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		if err := change(ctx); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		return engine.Snapshot(ctx)
	})
}

func canChangeTrack(store *appstate.Store, previous bool) bool {
	return store != nil && store.Services != nil && store.Services.Audio != nil
}

func playSong(store *appstate.Store, songID string) {
	engine := store.Services.Audio
	playbackCall(store, "Play song", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Load(ctx, songID, 0, true) })
}

// tr translates a catalog key through the i18n service.
func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		return store.Services.I18n.T(key, vars...)
	}
	return key
}
