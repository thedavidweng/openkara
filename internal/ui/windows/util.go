package windows

import (
	"context"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// runValue is the typed form of Store.RunValue: the type assertion is
// unavoidable only at the untyped store boundary, so keep it in one place.
func runValue[T any](store *appstate.Store, action string, fn func(context.Context) (T, error), apply func(T)) {
	store.RunValue(action, func(ctx context.Context) (any, error) { return fn(ctx) }, func(value any) { apply(value.(T)) })
}
func lockedValue[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
func nonEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
func whenElse[T any](cond func() bool, yes, no T) T {
	if cond() {
		return yes
	}
	return no
}
func choose[T any](cond bool, yes, no T) T {
	if cond {
		return yes
	}
	return no
}

// playSong loads a library track in the audio engine. Engine hooks refresh the
// playback and queue signals.
func playSong(store *appstate.Store, songID string) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	runValue(store, "Play song", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return engine.Load(ctx, songID, 0, true)
	}, func(snapshot model.PlaybackSnapshot) { store.Playback.Set(snapshot) })
}

func toggleAudio(store *appstate.Store) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	call := engine.Play
	if store.Playback.Peek().IsPlaying {
		call = engine.Pause
	}
	runValue(store, "Toggle playback", call, func(snapshot model.PlaybackSnapshot) { store.Playback.Set(snapshot) })
}

func seekAudio(store *appstate.Store, positionMS uint64) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	runValue(store, "Seek", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return engine.Seek(ctx, positionMS)
	}, func(snapshot model.PlaybackSnapshot) { store.Playback.Set(snapshot) })
}

func volumeAudio(store *appstate.Store, volume float32) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	runValue(store, "Set volume", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return engine.SetVolume(ctx, volume)
	}, func(snapshot model.PlaybackSnapshot) { store.Playback.Set(snapshot) })
}

// tr translates a catalog key through the i18n service.
func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		return store.Services.I18n.T(key, vars...)
	}
	return key
}
