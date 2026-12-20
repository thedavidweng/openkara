package library

import (
	"context"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) ListPlaylists(ctx context.Context) ([]model.Playlist, error) {
	return withDB(s, func(db *cache.DB) ([]model.Playlist, error) { return db.ListPlaylists(ctx) })
}
func (s *Service) CreatePlaylist(ctx context.Context, name string) (model.Playlist, error) {
	return withDB(s, func(db *cache.DB) (model.Playlist, error) {
		p, err := db.CreatePlaylist(ctx, name)
		if err == nil {
			err = db.RecordMutation(ctx)
		}
		return p, err
	})
}
func (s *Service) RenamePlaylist(ctx context.Context, id, name string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.RenamePlaylist(ctx, id, name); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) DeletePlaylist(ctx context.Context, id string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.DeletePlaylist(ctx, id); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) AddSongsToPlaylist(ctx context.Context, id string, ids []string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.AddSongsToPlaylist(ctx, id, ids); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) RemoveSongFromPlaylist(ctx context.Context, id, song string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.RemoveSongFromPlaylist(ctx, id, song); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) RemoveSongsFromPlaylist(ctx context.Context, id string, songs []string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.RemoveSongsFromPlaylist(ctx, id, songs); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) PlaylistSongs(ctx context.Context, id string) ([]model.PlaylistTrack, error) {
	return withDB(s, func(db *cache.DB) ([]model.PlaylistTrack, error) { return db.PlaylistSongs(ctx, id) })
}
func cloneRotationState(state model.RotationState) model.RotationState {
	if state.SingerNames != nil {
		cp := make([]string, len(state.SingerNames))
		copy(cp, state.SingerNames)
		state.SingerNames = cp
	}
	return state
}

func (s *Service) cacheRotationState(db *cache.DB, state model.RotationState) {
	s.mu.Lock()
	if s.db == db {
		s.rotationState = cloneRotationState(state)
		s.rotationCached = true
	}
	s.mu.Unlock()
}

func (s *Service) RotationState(ctx context.Context) (model.RotationState, error) {
	_, db, err := s.active()
	if err != nil {
		return model.RotationState{}, err
	}
	s.mu.Lock()
	if s.db == db && s.rotationCached {
		state := cloneRotationState(s.rotationState)
		s.mu.Unlock()
		return state, nil
	}
	s.mu.Unlock()
	state, err := db.RotationState(ctx)
	if err != nil {
		return model.RotationState{}, err
	}
	s.cacheRotationState(db, state)
	return cloneRotationState(state), nil
}
func (s *Service) SetRotationState(ctx context.Context, state model.RotationState) error {
	return s.withDBErr(func(db *cache.DB) error { return s.saveRotationState(ctx, db, state) })
}

// SetRotationStateIfActive discards a deferred save after a library switch.
// Resolve the ID and the handle together: checking the config and then calling
// SetRotationState could select a different database between the two calls.
func (s *Service) SetRotationStateIfActive(ctx context.Context, libraryID string, state model.RotationState) error {
	_, db, activeID, err := s.activeWithID()
	if err != nil || activeID != libraryID {
		return err
	}
	return s.saveRotationState(ctx, db, state)
}

func (s *Service) saveRotationState(ctx context.Context, db *cache.DB, state model.RotationState) error {
	if err := db.SetRotationState(ctx, state); err != nil {
		return err
	}
	s.cacheRotationState(db, state)
	return db.RecordMutation(ctx)
}
func (s *Service) AdvanceRotation(ctx context.Context) (model.RotationState, error) {
	return withDB(s, func(db *cache.DB) (model.RotationState, error) {
		state, err := db.AdvanceRotation(ctx)
		if err == nil {
			s.cacheRotationState(db, state)
			err = db.RecordMutation(ctx)
		}
		return state, err
	})
}
func (s *Service) SetRotationSingers(ctx context.Context, singers []string) error {
	return s.withDBErr(func(db *cache.DB) error {
		st, err := db.RotationState(ctx)
		if err != nil {
			return err
		}
		st.SingerNames = append([]string(nil), singers...)
		if st.CurrentIndex >= len(singers) {
			st.CurrentIndex = 0
		}
		if err := db.SetRotationState(ctx, st); err != nil {
			return err
		}
		s.cacheRotationState(db, st)
		return nil
	})
}

func (s *Service) SetPlaylistSongSinger(ctx context.Context, playlistID, songHash string, singer *string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.SetPlaylistSongSinger(ctx, playlistID, songHash, singer); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) AssignSingerToQueueEntry(ctx context.Context, entryID string, singer *string) error {
	return s.withDBErr(func(db *cache.DB) error { return db.SetQueueEntrySinger(ctx, entryID, singer) })
}

// Extra cache helpers exposed for sibling subsystems.
func (s *Service) GetStemsCache(ctx context.Context, songID string) (*cache.StemCacheEntry, error) {
	return withDB(s, func(db *cache.DB) (*cache.StemCacheEntry, error) { return db.GetStems(ctx, songID) })
}
func (s *Service) SaveStemsCache(ctx context.Context, entry cache.StemCacheEntry) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.UpsertStems(ctx, entry); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
