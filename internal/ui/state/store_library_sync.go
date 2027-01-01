package state

import (
	"context"
	"log"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
)

func (s *Store) RefreshLibrary() {
	library := s.services().Library
	if library == nil {
		return
	}
	s.dispatch(func() {
		status := s.LibraryStatus.Peek()
		status.Loading, status.Error = true, nil
		s.LibraryStatus.Set(status)
	})
	s.Run("Refresh library", func(ctx context.Context) error {
		registry, err := library.RegistrySnapshot(ctx)
		if err == nil && (registry.ActiveLibraryID == nil || registry.ActiveLibraryUnavailable != nil) {
			if audioService := s.services().Audio; audioService != nil {
				audioService.SetLibraryRotationState("", model.RotationState{})
			}
			s.dispatch(func() {
				setSlice(s.Songs, nil)
				setSlice(s.Playlists, nil)
				s.Rotation.Set(model.RotationState{})
				s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
				s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
				if s.ActiveView.Peek() == ViewMissingLibrary {
					s.ActiveView.Set(startupView(registry))
				}
			})
			return nil
		}
		var songs []model.Song
		if err == nil {
			songs, err = library.ListSongs(ctx)
		}
		var playlists []model.Playlist
		if err == nil {
			playlists, err = library.ListPlaylists(ctx)
		}
		var rotation model.RotationState
		if err == nil {
			rotation, err = library.RotationState(ctx)
		}
		var separations map[string]model.SeparationStatus
		if separator := s.services().Separator; err == nil && separator != nil {
			separations, err = separator.AllStatuses(ctx)
		}
		if err == nil {
			if audioService := s.services().Audio; audioService != nil {
				audioService.SetLibraryRotationState(*registry.ActiveLibraryID, rotation)
			}
			s.dispatch(func() {
				setSlice(s.Songs, songs)
				setSlice(s.Playlists, playlists)
				if separations != nil {
					s.SeparationProgress.Set(separations)
				}
				s.Rotation.Set(rotation)
				s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
				s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
				if s.ActiveView.Peek() == ViewMissingLibrary {
					s.ActiveView.Set(startupView(registry))
				}
				if songID := s.Playback.Peek().SongID; songID != nil {
					s.setCurrentSong(*songID)
				}
			})
			s.ScanSongLanguages()
			return nil
		}
		commandErr := commandError(err)
		s.dispatch(func() {
			status := s.LibraryStatus.Peek()
			status.Loading, status.Error = false, commandErr
			s.LibraryStatus.Set(status)
		})
		return err
	})
}

func (s *Store) refreshScannedSongs(ctx context.Context) {
	library := s.services().Library
	if library == nil {
		return
	}
	if songs, err := library.ListSongs(ctx); err == nil {
		s.dispatch(func() {
			setSlice(s.Songs, songs)
			if songID := s.Playback.Peek().SongID; songID != nil {
				s.setCurrentSong(*songID)
			}
		})
	}
}

// ScanSongLanguages looks in the background for the languages of songs that are
// new or have new lyrics. A call during a scan makes it run once more.
func (s *Store) ScanSongLanguages() {
	library := s.services().Library
	if library == nil || s.languageScans.Add(1) > 1 {
		return
	}
	s.Run("Find song languages", func(ctx context.Context) error {
		for {
			seen := s.languageScans.Load()
			changed, err := library.ScanLanguages(ctx)
			if err != nil {
				log.Printf("openkara: find song languages: %v", err)
			}
			if changed {
				s.refreshScannedSongs(ctx)
			}
			if s.languageScans.CompareAndSwap(seen, 0) {
				return nil
			}
		}
	})
}

// ScanSongLanguage looks in the background for the languages of one song whose
// lyrics just changed.
func (s *Store) ScanSongLanguage(songID string) {
	if songID == "" {
		s.ScanSongLanguages()
		return
	}
	library := s.services().Library
	if library == nil {
		return
	}
	s.Run("Find song language", func(ctx context.Context) error {
		changed, err := library.ScanSongLanguage(ctx, songID)
		if err != nil {
			log.Printf("openkara: find song language: %v", err)
		}
		if changed {
			s.refreshScannedSongs(ctx)
		}
		return nil
	})
}

func remoteLibraries(libraries []model.RegisteredLibrary) []model.RegisteredLibrary {
	var remote []model.RegisteredLibrary
	for _, library := range libraries {
		if library.Kind == model.LibraryKindRemote {
			remote = append(remote, library)
		}
	}
	return remote
}

func (s *Store) RefreshRemote() { s.RefreshRemoteAfterSwitch("", nil) }

// RefreshRemoteAfterSwitch records the rollback target only when this switch
// leads directly to an unresolved duplicate prompt.
func (s *Store) RefreshRemoteAfterSwitch(target string, prior *model.LibraryRegistrySnapshot) {
	service := s.services().Remote
	if service == nil {
		return
	}
	fetchValue(s, "Refresh remote sync", func(ctx context.Context) (remoteStatusSnapshot, error) {
		stats, err := service.CacheStats(ctx)
		if err != nil {
			return remoteStatusSnapshot{}, err
		}
		uploads, err := service.UploadStatuses(ctx)
		if err != nil {
			return remoteStatusSnapshot{}, err
		}
		out := remoteStatusSnapshot{stats: stats, uploads: uploads}
		if cfg := s.services().Config; cfg != nil {
			cfgValue := cfg.Config()
			if active := cfgValue.ActiveLibrary(); active != nil && (active.Kind == model.LibraryKindRemote || active.Kind == model.LibraryKindSyncedFolder) {
				out.state, out.lastError = service.Status(active.ID)
				out.reauthorizationNeeded = service.ReauthorizationNeeded(active.ID)
				if out.state == remote.StateChoiceNeeded {
					choices, choicesErr := service.SnapshotChoices(ctx, active.ID)
					if choicesErr != nil {
						out.state = remote.StateOffline
						out.lastError = choicesErr.Error()
					} else if len(choices) > 0 {
						out.snapshotChoices = &RemoteSnapshotChoiceSet{LibraryID: active.ID, Choices: choices}
						if active.ID == target {
							out.snapshotChoices.Prior = prior
						}
					}
				}
				out.reconcile, _ = service.ReconcileStatus(active.ID)
			}
		}
		return out, nil
	}, func(status remoteStatusSnapshot) {
		s.RemoteState.Set(status.state)
		s.RemoteError.Set(status.lastError)
		s.RemoteReauthorizationNeeded.Set(status.reauthorizationNeeded)
		if prev := s.RemoteSnapshotChoices.Peek(); prev != nil && status.snapshotChoices != nil && prev.LibraryID == status.snapshotChoices.LibraryID && status.snapshotChoices.Prior == nil {
			status.snapshotChoices.Prior = prev.Prior
		}
		s.RemoteSnapshotChoices.Set(status.snapshotChoices)
		s.RemoteReconcile.Set(status.reconcile)
		s.RemoteCacheStats.Set(status.stats)
		uploads := map[string]model.UploadStatusSnapshot{}
		for _, upload := range status.uploads {
			uploads[upload.SongID] = upload
		}
		s.UploadStatuses.Set(uploads)
	})
}

func (s *Store) RefreshMonitors() {
	service := s.services().AirPlay
	if service == nil {
		return
	}
	fetchValue(s, "Refresh monitors", func(ctx context.Context) ([]model.MonitorInfo, error) {
		return service.ListMonitors(ctx)
	}, func(monitors []model.MonitorInfo) {
		setSlice(s.Monitors, monitors)
		if state, err := service.OutputState(context.Background()); err == nil {
			s.AirPlayState.Set(state)
		}
	})
}
