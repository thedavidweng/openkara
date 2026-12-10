package state

import (
	"context"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

// T translates a user-visible string through the app's selected locale.
func (s *Store) T(key string, vars ...map[string]any) string {
	if s != nil && s.Services != nil && s.Services.I18n != nil {
		return s.Services.I18n.T(key, vars...)
	}
	return key
}

// TD is the dynamic form of T for reactive text.
func (s *Store) TD(key string, vars ...map[string]any) func() string {
	return func() string {
		s.Locale.Get()
		return s.T(key, vars...)
	}
}

// SaveConfig persists one settings mutation without blocking the UI thread.
func (s *Store) SaveConfig(action string, mutate func(*config.AppConfig)) {
	if s == nil || s.Services == nil || s.Services.Config == nil || mutate == nil {
		return
	}
	manager := s.Services.Config
	s.Run(action, func(context.Context) error { return manager.Update(mutate) })
}

// Playback runs one audio operation and applies its returned snapshot. Engine
// events remain authoritative; this covers verbs that do not emit one.
func (s *Store) RunPlayback(action string, call func(context.Context) (model.PlaybackSnapshot, error)) {
	if s == nil || s.Services == nil || s.Services.Audio == nil || call == nil {
		return
	}
	s.RunValue(action, func(ctx context.Context) (any, error) { return call(ctx) }, func(value any) {
		if snapshot, ok := value.(model.PlaybackSnapshot); ok {
			s.ApplyPlaybackSnapshot(snapshot)
		}
	})
}

// SeparateSongs starts batch stem separation when the separator service exists.
func (s *Store) SeparateSongs(ids []string) {
	if len(ids) == 0 || s == nil || s.Services == nil || s.Services.Separator == nil {
		return
	}
	s.Run("Separate stems", func(ctx context.Context) error {
		return s.Services.Separator.StartBatch(ctx, ids)
	})
}

func (s *Store) PlaySong(songID string) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	s.RunPlayback(s.T("library.playNow"), func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Load(ctx, songID, 0, true) })
}

func (s *Store) TogglePlayback() {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	if s.PlaybackSnapshot().IsPlaying {
		s.RunPlayback("Pause", engine.Pause)
	} else {
		s.RunPlayback("Play", engine.Play)
	}
}

func (s *Store) Seek(positionMS uint64) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	s.RunPlayback("Seek", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Seek(ctx, positionMS) })
}

func (s *Store) SetVolume(volume float32) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	s.RunPlayback("Set volume", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.SetVolume(ctx, volume) })
}

func (s *Store) ChangeTrack(previous bool) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	change, action := engine.Next, "Next track"
	if previous {
		change, action = engine.Prev, "Previous track"
	}
	s.RunPlayback(action, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		if err := change(ctx); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		return engine.Snapshot(ctx)
	})
}

func (s *Store) PlaybackSnapshot() model.PlaybackSnapshot { return s.Playback.Peek() }

func (s *Store) ToggleLyricsRomanization() {
	next := !s.LyricsRomanization.Peek()
	s.LyricsRomanization.Set(next)
	s.SaveConfig("Save lyrics settings", func(cfg *config.AppConfig) { cfg.LyricsRomanizationEnabled = &next })
}

func (s *Store) ToggleLyricsAlignment() {
	next := config.LyricsAlignmentCenter
	if s.LyricsAlign.Peek() == config.LyricsAlignmentCenter {
		next = config.LyricsAlignmentLeft
	}
	s.LyricsAlign.Set(next)
	s.SaveConfig("Save lyrics settings", func(cfg *config.AppConfig) { cfg.LyricsAlignment = &next })
}
