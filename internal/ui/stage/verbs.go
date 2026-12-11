package stage

import (
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func seekTo(store *appstate.Store, positionMS uint64) { store.Seek(positionMS) }
func togglePlayback(store *appstate.Store)            { store.TogglePlayback() }
func setMasterVolume(store *appstate.Store, volume float32) {
	store.SetVolume(volume)
}
func changeTrack(store *appstate.Store, previous bool) { store.ChangeTrack(previous) }
func canChangeTrack(store *appstate.Store, previous bool) bool {
	return store != nil && store.Services != nil && store.Services.Audio != nil
}
func playSong(store *appstate.Store, songID string) { store.PlaySong(songID) }
func playNow(store *appstate.Store, songID string)  { store.PlayNow(songID) }

// tr translates a catalog key through the i18n service.
func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	return store.T(key, vars...)
}
