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
func (s *Service) RotationState(ctx context.Context) (model.RotationState, error) {
	return withDB(s, func(db *cache.DB) (model.RotationState, error) { return db.RotationState(ctx) })
}
func (s *Service) SetRotationState(ctx context.Context, state model.RotationState) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.SetRotationState(ctx, state); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) AdvanceRotation(ctx context.Context) (model.RotationState, error) {
	return withDB(s, func(db *cache.DB) (model.RotationState, error) {
		state, err := db.AdvanceRotation(ctx)
		if err == nil {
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
		return db.SetRotationState(ctx, st)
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
func (s *Service) GetWaveformCache(ctx context.Context, songID string, buckets int) ([]float32, error) {
	return withDB(s, func(db *cache.DB) ([]float32, error) { return db.GetWaveform(ctx, songID, buckets) })
}
func (s *Service) SaveWaveformCache(ctx context.Context, songID string, buckets int, peaks []float32) error {
	return s.withDBErr(func(db *cache.DB) error { return db.SaveWaveform(ctx, songID, buckets, peaks) })
}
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
