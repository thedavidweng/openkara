package desktop

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/separator"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/windows"
	"github.com/thedavidweng/openkara/internal/video"
)

func sameOptionalValue[T comparable](a, b *T) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func cloneRotationState(state model.RotationState) model.RotationState {
	state.SingerNames = slices.Clone(state.SingerNames)
	return state
}

func sameRotationState(a, b model.RotationState) bool {
	return a.CurrentIndex == b.CurrentIndex && a.Mode == b.Mode && a.Active == b.Active && slices.Equal(a.SingerNames, b.SingerNames)
}

func samePlaybackStructure(a, b model.PlaybackSnapshot) bool {
	return a.TransportGeneration == b.TransportGeneration && a.IsPlaying == b.IsPlaying &&
		a.State == b.State && a.HasStems == b.HasStems && a.Volume == b.Volume &&
		a.PitchSemitones == b.PitchSemitones && a.TempoRate == b.TempoRate &&
		sameOptionalValue(a.SongID, b.SongID) && sameOptionalValue(a.DurationMS, b.DurationMS)
}

func playbackMediaKeyFor(snapshot model.PlaybackSnapshot, positionMS uint64) appstate.PlaybackMediaKey {
	songID := ""
	if snapshot.SongID != nil {
		songID = *snapshot.SongID
	}
	return appstate.PlaybackMediaKey{SongID: songID, Generation: snapshot.TransportGeneration, PositionMS: positionMS, State: snapshot.State}
}

func airPlayAudienceMode(store *appstate.Store) model.AirPlayAudienceMode {
	snapshot := store.Playback.Get()
	if snapshot.SongID == nil || strings.HasPrefix(*snapshot.SongID, "yt:") {
		return model.AirPlayAudienceIdle
	}
	if frame := store.CdgFrame.Get(); frame != nil && frame.Width > 0 && frame.Height > 0 && len(frame.RGBA) >= frame.Width*frame.Height*4 {
		return model.AirPlayAudienceCDG
	}
	return model.AirPlayAudienceLyrics
}

func mergeUploadStatusSnapshot(existing map[string]model.UploadStatusSnapshot, snapshot model.UploadStatusSnapshot) map[string]model.UploadStatusSnapshot {
	merged := make(map[string]model.UploadStatusSnapshot, len(existing)+1)
	for songID, status := range existing {
		merged[songID] = status
	}
	merged[snapshot.SongID] = snapshot
	return merged
}

func batchStatusInProgress(status model.BatchSeparationStatus) bool {
	return status.Total > 0 && status.Completed+status.Skipped+status.Failed < status.Total
}

func batchCompletionText(store *appstate.Store, status model.BatchSeparationStatus) (string, string) {
	return store.T("notifications.batchSeparationComplete"), store.T("notifications.batchSeparationSummary", map[string]any{"done": status.Completed, "failed": status.Failed})
}

// wireEvents is the composition root's service-to-signal wiring. Services stay
// UI-free and state stays a signal store; this is the one place that knows both.
func wireEvents(store *appstate.Store) {
	services := store.Services
	if services == nil {
		return
	}
	// Auto-advance writes must not overtake one another.
	rotationSaveTail := make(chan struct{})
	close(rotationSaveTail)
	var rotationSaveMu sync.Mutex
	if audioService := services.Audio; audioService != nil {
		audioService.SetVideoTransport(video.NewYouTubeTransport(func() video.Page {
			if page := windows.YoutubePage(); page != nil {
				return page
			}
			return nil
		}, windows.LoadYoutubeURL))
		audioService.SetHooks(audio.Hooks{
			Position: func(ev model.PlaybackPositionEvent) {
				store.Dispatch(func() {
					if !samePlaybackStructure(store.Playback.Peek(), ev.Snapshot) {
						store.ApplyPlaybackSnapshot(ev.Snapshot)
					}
					store.PlaybackPositionMS.Set(ev.MS)
					store.HandlePlaybackMediaKey(playbackMediaKeyFor(ev.Snapshot, ev.MS), appstate.PlaybackMediaKey{})
				})
				if services.CDG != nil {
					services.CDG.ObservePlayback(ev)
				}
				if services.AirPlay != nil {
					services.AirPlay.ObservePlayback(ev)
				}
				if services.Catalog != nil {
					services.Catalog.ObservePlayback(ev)
				}
			},
			State: func(snapshot model.PlaybackSnapshot) {
				if services.AirPlay != nil {
					services.AirPlay.ObserveState(snapshot)
				}
				store.Dispatch(func() { store.ApplyPlaybackSnapshot(snapshot) })
			},
			Peaks: func(peaks model.PeakLevels) { store.Dispatch(func() { store.Peaks.Set(peaks) }) },
			Error: func(ev model.PlaybackErrorEvent) {
				if ev.Error == nil {
					return
				}
				if ev.Error.Code == model.ErrStreamUnavailable {
					title := ev.Title
					if title == "" {
						title = ev.SongID
					}
					store.Notify(appstate.ToastInfo, store.T("catalog.streaming.cantPlayTitle", map[string]any{"title": title}), store.T("catalog.streaming.streamUnavailable"))
					return
				}
				store.ReportErrorWithRetry("Playback error", ev.Error, func() { store.PlaySong(ev.SongID) })
			},
			TrackTransition: func(ev model.TrackTransitionedEvent) { store.Dispatch(func() { store.SetCurrentSong(ev.ToSongID) }) },
			Queue: func(ev audio.QueueUpdate) {
				store.Dispatch(func() {
					store.Queue.Set(append([]model.QueueItem(nil), ev.Queue...))
					store.QueueHistory.Set(append([]string(nil), ev.History...))
					libraryID := ""
					if id := store.LibraryStatus.Peek().Registry.ActiveLibraryID; id != nil {
						libraryID = *id
					}
					if ev.RotationLibraryID != libraryID {
						return
					}
					rotationChanged := !sameRotationState(store.Rotation.Peek(), ev.Rotation)
					store.Rotation.Set(cloneRotationState(ev.Rotation))
					if rotationChanged && services.Library != nil && libraryID != "" {
						rotation := cloneRotationState(ev.Rotation)
						rotationSaveMu.Lock()
						previous := rotationSaveTail
						done := make(chan struct{})
						rotationSaveTail = done
						rotationSaveMu.Unlock()
						store.Run("Save rotation", func(ctx context.Context) error {
							<-previous
							defer close(done)
							return services.Library.SetRotationStateIfActive(ctx, libraryID, rotation)
						})
					}
				})
			},
			RemotePlaybackReconnect: func(ev model.RemotePlaybackReconnectEvent) {
				store.Dispatch(func() { store.ApplyRemotePlaybackReconnect(ev) })
			},
			RemotePlaybackResync: func(ev model.RemotePlaybackResyncEvent) {
				store.Dispatch(func() { store.ApplyRemotePlaybackResync(ev) })
			},
			RemotePlaybackFailed: func(ev model.RemotePlaybackFailedEvent) {
				store.Dispatch(func() { store.ApplyRemotePlaybackFailed(ev) })
			},
		})
	}
	if libraryService := services.Library; libraryService != nil {
		libraryService.SetUpdateHook(func(string) {
			if services.Remote != nil {
				services.Remote.TriggerSync()
			}
			store.RefreshLibrary()
		})
	}
	if lyricsService := services.Lyrics; lyricsService != nil {
		lyricsService.SetUpdateHook(func(ev lyrics.Update) {
			store.Dispatch(func() {
				currentSongID := ""
				if id := store.Playback.Peek().SongID; id != nil {
					currentSongID = *id
				}
				if ev.SongID != "" {
					store.ScanSongLanguage(ev.SongID)
				} else {
					store.ScanSongLanguages()
				}
				if ev.SongID != "" && currentSongID != "" && ev.SongID != currentSongID {
					return
				}
				store.Lyrics.Set(ev.Lyrics)
				store.RomanizedLines.Set(nil)
				if ev.Lyrics != nil {
					store.LyricsOffsetMs.Set(ev.Lyrics.OffsetMS)
					store.MaybeGenerateRomanization()
				}
			})
		})
	}
	if separatorService := services.Separator; separatorService != nil {
		separatorService.SetHooks(separator.Hooks{
			Progress: func(progress model.SeparationProgress) {
				store.Dispatch(func() {
					statuses := map[string]model.SeparationStatus{}
					for id, status := range store.SeparationProgress.Peek() {
						statuses[id] = status
					}
					status := statuses[progress.SongID]
					status.SongID, status.State, status.Percent = progress.SongID, model.SeparationRunning, progress.Percent
					statuses[progress.SongID] = status
					store.SeparationProgress.Set(statuses)
				})
			},
			Status: func(status model.SeparationStatus) {
				store.Dispatch(func() {
					statuses := map[string]model.SeparationStatus{}
					for id, old := range store.SeparationProgress.Peek() {
						statuses[id] = old
					}
					statuses[status.SongID] = status
					store.SeparationProgress.Set(statuses)
				})
			},
			Batch: func(status model.BatchSeparationStatus) {
				store.Dispatch(func() {
					wasRunning := batchStatusInProgress(store.BatchSeparation.Peek())
					store.BatchSeparation.Set(status)
					if wasRunning && !batchStatusInProgress(status) {
						title, message := batchCompletionText(store, status)
						kind := appstate.ToastSuccess
						if status.Failed > 0 {
							kind = appstate.ToastError
						}
						store.Notify(kind, title, message)
					}
				})
			},
			Model: func(status model.ModelBootstrapStatus) { store.Dispatch(func() { store.ModelBootstrap.Set(status) }) },
			Runtime: func() func(model.RuntimeStatus) {
				notifiedMissing := false
				return func(status model.RuntimeStatus) {
					store.Dispatch(func() {
						store.RuntimeStatus.Set(status)
						if status.State == model.RuntimeMissing && !notifiedMissing && !slices.Contains(store.DismissedBanners.Peek(), "runtime_required") {
							notifiedMissing = true
							store.Notify(appstate.ToastInfo, store.T("settings.runtime.banner.runtimeRequired"), store.T("settings.runtime.banner.runtimeRequiredHint"))
						}
					})
				}
			}(),
			CatalogUnsupported: func(string) {
				store.Dispatch(func() { store.CatalogUpgradeRequired.Set(true) })
			},
		})
	}
	if host := services.SourceHost; host != nil {
		host.SetSignInHook(func(session model.StreamingSession) {
			store.Dispatch(func() {
				// An equal session must not rebuild the open source page.
				if old, known := store.StreamingSessions.Peek()[session.SourceID]; !known || !reflect.DeepEqual(old, session) {
					sessions := map[string]model.StreamingSession{}
					for id, old := range store.StreamingSessions.Peek() {
						sessions[id] = old
					}
					sessions[session.SourceID] = session
					store.StreamingSessions.Set(sessions)
				}
				challenge := store.ActiveSignInChallenge.Peek()
				if session.SignedIn && challenge != nil && challenge.SourceID == session.SourceID {
					store.ActiveSignInChallenge.Set(nil)
				}
			})
		})
		host.SetSnapshotHook(func(source model.StreamingSource) {
			store.Dispatch(func() { store.UpsertStreamingSource(source) })
		})
	}
	if catalogService := services.Catalog; catalogService != nil {
		catalogService.SetHooks(catalog.Hooks{
			ImportProgress: func(ev model.StreamingImportEvent) {
				if services.Phone != nil {
					services.Phone.ImportProgress(ev)
				}
				store.Dispatch(func() {
					state := appstate.StreamingImportState{Active: true}
					if current := store.StreamingImport.Peek(); current != nil {
						state = *current
						state.Active = true
					}
					state.SourceID, state.JobID, state.Completed, state.Total = ev.SourceID, ev.JobID, ev.Completed, ev.Total
					state.LastTrack = &ev
					store.StreamingImport.Set(&state)
				})
			},
			ImportComplete: func(result model.StreamingImportProgress) {
				store.Dispatch(func() {
					state := appstate.StreamingImportState{}
					if current := store.StreamingImport.Peek(); current != nil {
						state = *current
					}
					state.Active = result.Status == model.StreamingImportAwaitingDecision
					state.SourceID = result.SourceID
					state.Result = &result
					store.StreamingImport.Set(&state)
				})
			},
			LibraryChanged: func(string) {
				if services.Remote != nil {
					services.Remote.TriggerSync()
				}
				store.RefreshLibrary()
			},
			OfflineChanged: func(status model.OfflineStatus) {
				store.Dispatch(func() { windows.SetOfflineStatus(store, status) })
			},
			OfflineFailed: func() {
				store.Dispatch(func() { windows.NotifyOfflineFailed(store) })
			},
		})
	}
	if remoteService := services.Remote; remoteService != nil {
		remoteService.SetHooks(remote.Hooks{
			Status: func(libraryID string, state remote.State, lastError string) {
				store.Dispatch(func() {
					if services.Config != nil {
						cfg := services.Config.Config()
						if cfg.ActiveLibraryID != nil && *cfg.ActiveLibraryID == libraryID {
							store.RemoteState.Set(state)
							store.RemoteError.Set(lastError)
							store.RefreshRemote()
						}
					}
				})
			},
			Upload: func(snapshot model.UploadStatusSnapshot) {
				store.Dispatch(func() { store.UploadStatuses.Set(mergeUploadStatusSnapshot(store.UploadStatuses.Peek(), snapshot)) })
			},
			Adopted: func(string) { store.RefreshLibrary() },
			Reconcile: func(progress model.RemoteReconcileProgress) {
				store.Dispatch(func() {
					if services.Config != nil {
						cfg := services.Config.Config()
						if cfg.ActiveLibraryID != nil && *cfg.ActiveLibraryID == progress.LibraryID {
							store.RemoteReconcile.Set(progress)
						}
					}
				})
			},
		})
	}
	if airplayService := services.AirPlay; airplayService != nil {
		airplayService.SetStateHook(func(state model.AirPlayState) { store.Dispatch(func() { store.AirPlayState.Set(state) }) })
		ui.Watch(func() model.AirPlayAudienceMode { return airPlayAudienceMode(store) }, func(mode, _ model.AirPlayAudienceMode) {
			_, _ = airplayService.SetMode(context.Background(), mode, nil)
		})
	}
	if microphone := services.Microphone; microphone != nil {
		microphone.SetLevelHook(func(level float32) { store.Dispatch(func() { store.MicrophoneLevel.Set(level) }) })
		microphone.SetPhoneHook(func() { store.Dispatch(func() { store.AdoptPhoneMicrophone(microphone.State()) }) })
	}
	if phone := services.Phone; phone != nil {
		phone.SetStateHook(func(model.PhoneRemoteStatus) { store.Dispatch(func() { store.PhoneRemote.Set(phone.Status()) }) })
	}
}
