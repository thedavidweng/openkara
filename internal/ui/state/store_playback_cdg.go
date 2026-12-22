package state

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/video"
)

type PlaybackMediaKey struct {
	SongID                 string
	Generation, PositionMS uint64
	State                  model.PlaybackState
}

type cdgMediaKey struct {
	songID     string
	generation uint64
}

func (s *Store) replaceLyricsCancel(cancel context.CancelFunc) uint64 {
	s.lyricsMu.Lock()
	defer s.lyricsMu.Unlock()
	s.lyricsSequence++
	if s.lyricsCancel != nil {
		s.lyricsCancel()
	}
	s.lyricsCancel = cancel
	return s.lyricsSequence
}

func (s *Store) startLyricsLoad(songID string) {
	if songID == "" || s.Services == nil || s.Services.Lyrics == nil {
		s.replaceLyricsCancel(nil)
		if s.Lyrics.Peek() != nil || s.LyricsLoading.Peek() {
			s.dispatch(func() {
				s.Lyrics.Set(nil)
				s.LyricsLoading.Set(false)
				s.RomanizedLines.Set(nil)
			})
		}
		return
	}
	service := s.Services.Lyrics
	ctx, cancel := context.WithCancel(context.Background())
	sequence := s.replaceLyricsCancel(cancel)
	s.dispatch(func() { s.LyricsLoading.Set(true) })
	go func() {
		document, err := service.Lyrics(ctx, songID, nil)
		s.lyricsMu.Lock()
		current := s.lyricsSequence == sequence
		if current {
			s.lyricsCancel = nil
		}
		s.lyricsMu.Unlock()
		if !current || errors.Is(err, context.Canceled) {
			return
		}
		s.dispatch(func() {
			s.LyricsLoading.Set(false)
			if err == nil {
				s.Lyrics.Set(ptr(document))
				s.LyricsOffsetMs.Set(document.OffsetMS)
				s.RomanizedLines.Set(nil)
				s.MaybeGenerateRomanization()
			}
		})
	}()
}

func (s *Store) handlePlaybackSongChange(songID, previousSongID string) {
	if songID != "" || previousSongID != "" {
		s.startLyricsLoad(songID)
	}
	remoteState := s.RemotePlayback.Peek()
	if remoteState.SongID != "" && remoteState.SongID != songID {
		s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackIdle})
	}
}

func (s *Store) ApplyRemotePlaybackReconnect(event model.RemotePlaybackReconnectEvent) {
	s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackReconnecting, SongID: event.SongID, Attempt: event.Attempt, MaxAttempts: event.MaxAttempts, Reason: event.Reason})
}

func (s *Store) ApplyRemotePlaybackResync(event model.RemotePlaybackResyncEvent) {
	delta := int64(event.RequestedPositionMS) - int64(event.ActualPositionMS)
	s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackResynced, SongID: event.SongID, ResyncDeltaMS: &delta})
}

func (s *Store) ApplyRemotePlaybackFailed(event model.RemotePlaybackFailedEvent) {
	s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackFailed, SongID: event.SongID, Reason: event.Reason})
}

func (s *Store) HandlePlaybackMediaKey(key, previousKey PlaybackMediaKey) {
	s.handlePlaybackMediaKey(key, previousKey)
}

func (s *Store) handlePlaybackMediaKey(key, previousKey PlaybackMediaKey) {
	s.cdgMu.Lock()
	s.cdgCurrentKey = key
	media := cdgMediaKey{songID: key.SongID, generation: key.Generation}
	ready, known := s.cdgStatus[media]
	unsupported := known && !ready
	s.cdgMu.Unlock()
	if key.SongID == "" || key.State == model.PlaybackIdle || s.services().CDG == nil || unsupported || s.songKnownWithoutCDG(key.SongID) {
		if previousKey != (PlaybackMediaKey{}) || s.CdgFrame.Peek() != nil {
			s.clearCdgFrame()
		}
		return
	}
	s.requestCdgPump(key)
}

func (s *Store) songKnownWithoutCDG(songID string) bool {
	if songID == "" {
		return false
	}
	if _, _, stream := model.ParseStreamingQueueID(songID); stream {
		return true
	}
	if song := s.CurrentSong.Peek(); song != nil && song.Hash == songID {
		return song.CdgPath == nil && !song.IsMediaGZip()
	}
	return slices.ContainsFunc(s.Songs.Peek(), func(song model.Song) bool {
		return song.Hash == songID && song.CdgPath == nil && !song.IsMediaGZip()
	})
}

func (s *Store) clearCdgFrame() {
	s.cdgMu.Lock()
	s.cdgPending = false
	s.cdgPublishedSongID, s.cdgPublishedFrame, s.cdgFrameVisible = "", 0, false
	s.cdgMu.Unlock()
	if s.CdgFrame.Peek() != nil {
		s.dispatch(func() { s.CdgFrame.Set(nil) })
	}
}

func (s *Store) requestCdgPump(key PlaybackMediaKey) {
	if s.services().CDG == nil {
		return
	}
	service := s.Services.CDG
	s.cdgMu.Lock()
	s.cdgPendingKey, s.cdgPending = key, true
	if s.cdgRunning {
		s.cdgMu.Unlock()
		return
	}
	s.cdgRunning = true
	s.cdgMu.Unlock()
	go s.cdgPumpLoop(service)
}

func (s *Store) markCdgMediaLocked(key cdgMediaKey, ready bool) {
	if s.cdgStatus == nil {
		s.cdgStatus = make(map[cdgMediaKey]bool)
	}
	s.cdgStatus[key] = ready
}

func (s *Store) probeCdgStatus(service *cdg.Service, key cdgMediaKey) bool {
	s.cdgMu.Lock()
	ready := s.cdgStatus[key]
	s.cdgMu.Unlock()
	if ready {
		return true
	}
	status, err := service.Status(context.Background())
	matchesGeneration := status.TransportGeneration != nil && *status.TransportGeneration == key.generation
	matchesSong := status.SongID == nil || *status.SongID == key.songID
	if err == nil && matchesGeneration && matchesSong {
		s.cdgMu.Lock()
		defer s.cdgMu.Unlock()
		switch status.Availability {
		case cdg.CdgReady:
			s.markCdgMediaLocked(key, true)
			return true
		case cdg.CdgNone, cdg.CdgError:
			s.markCdgMediaLocked(key, false)
			return false
		}
	}
	// Loading and ambiguous fake/legacy services still get one frame probe.
	return true
}

func (s *Store) cdgPumpLoop(service *cdg.Service) {
	for {
		s.cdgMu.Lock()
		key := s.cdgPendingKey
		s.cdgPending = false
		s.cdgMu.Unlock()

		media := cdgMediaKey{songID: key.SongID, generation: key.Generation}
		var frame model.CdgFrame
		var err error
		if s.probeCdgStatus(service, media) {
			frame, err = service.Frame(context.Background())
		} else {
			err = errors.New("cdg unavailable")
		}

		s.cdgMu.Lock()
		current := s.cdgCurrentKey
		sameMedia := current.SongID == key.SongID && current.Generation == key.Generation && current.State != model.PlaybackIdle
		if err == nil && sameMedia && frame.TransportGeneration == key.Generation {
			switch {
			case frame.FrameVersion > 0 && len(frame.RGBA) > 0:
				s.markCdgMediaLocked(media, true)
				if frame.FrameVersion != s.cdgPublishedFrame || key.SongID != s.cdgPublishedSongID {
					s.cdgPublishedFrame, s.cdgPublishedSongID, s.cdgFrameVisible = frame.FrameVersion, key.SongID, true
					s.dispatch(func() { s.CdgFrame.Set(ptr(frame)) })
				}
			case s.cdgFrameVisible:
				s.cdgPublishedFrame, s.cdgPublishedSongID, s.cdgFrameVisible = 0, "", false
				s.dispatch(func() { s.CdgFrame.Set(nil) })
			}
		}
		if s.cdgPending {
			s.cdgMu.Unlock()
			continue
		}
		s.cdgRunning = false
		s.cdgMu.Unlock()
		return
	}
}

func (s *Store) ApplyPlaybackSnapshot(snapshot model.PlaybackSnapshot) {
	s.setPlaybackState(snapshot)
}

func (s *Store) setPlaybackState(snapshot model.PlaybackSnapshot) {
	s.Playback.Set(snapshot)
	s.PlaybackPositionMS.Set(snapshot.PositionMS)
	s.StemLevels.Set(snapshot.StemVolumes)
	s.PitchSemitones.Set(snapshot.PitchSemitones)
	if snapshot.TempoRate > 0 {
		s.TempoRatio.Set(snapshot.TempoRate)
	}
	if snapshot.SongID != nil {
		songID := *snapshot.SongID
		if model.IsYouTubeQueueID(songID) {
			duration := int64(0)
			if snapshot.DurationMS != nil {
				duration = int64(*snapshot.DurationMS)
			}
			s.CurrentSong.Set(&model.Song{Hash: songID, Title: snapshot.Title, Artist: snapshot.Artist, DurationMS: duration})
			if watchURL, err := video.WatchURLForQueueID(songID); err == nil && s.ActiveYoutubeURL.Peek() != watchURL {
				s.ActiveYoutubeURL.Set(watchURL)
			}
		} else {
			if s.ActiveYoutubeURL.Peek() != "" {
				s.ActiveYoutubeURL.Set("")
			}
			if _, _, stream := model.ParseStreamingQueueID(songID); stream {
				duration := int64(0)
				if snapshot.DurationMS != nil {
					duration = int64(*snapshot.DurationMS)
				}
				song := StreamedSong(songID, snapshot.Title, snapshot.Artist, snapshot.ArtworkURL, duration)
				if !reflect.DeepEqual(song, s.CurrentSong.Peek()) {
					s.CurrentSong.Set(song)
				}
			} else if current := s.CurrentSong.Peek(); current == nil || current.Hash != songID {
				s.setCurrentSong(songID)
			}
		}
	} else {
		if s.ActiveYoutubeURL.Peek() != "" {
			s.ActiveYoutubeURL.Set("")
		}
		if s.CurrentSong.Peek() != nil {
			s.CurrentSong.Set(nil)
		}
	}
}

func (s *Store) SetCurrentSong(songID string) {
	s.setCurrentSong(songID)
}

func (s *Store) setCurrentSong(songID string) {
	songs := s.Songs.Peek()
	if index := slices.IndexFunc(songs, func(song model.Song) bool { return song.Hash == songID }); index >= 0 {
		s.CurrentSong.Set(ptr(songs[index]))
	}
}

func PlaybackMediaKeyFor(snapshot model.PlaybackSnapshot, positionMS uint64) PlaybackMediaKey {
	return PlaybackMediaKey{SongID: stringValue(snapshot.SongID), Generation: snapshot.TransportGeneration, PositionMS: positionMS, State: snapshot.State}
}
