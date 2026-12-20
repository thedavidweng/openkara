package catalog

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/openkara/internal/cache"
)

func (s *Service) ensureImportPlaylist(ctx context.Context, db *cache.DB, job *importJob) (string, error) {
	job.mu.Lock()
	if job.playlistID != nil {
		id := *job.playlistID
		job.mu.Unlock()
		return id, nil
	}
	remote, name := "", job.playlistName
	if job.remotePlaylistID != nil {
		remote = *job.remotePlaylistID
	}
	job.mu.Unlock()
	if remote == "" {
		return "", nil
	}
	if db == nil {
		return "", errLibraryDatabaseUnavailable
	}
	var id string
	err := db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		id, txErr = ensurePlaylistInTx(ctx, tx, job.sourceID, remote, name)
		return txErr
	})
	if err != nil {
		return "", err
	}
	job.mu.Lock()
	job.playlistID = &id
	job.mu.Unlock()
	return id, nil
}

func (s *Service) addSongToImportPlaylist(ctx context.Context, unit importCommitUnit, job *importJob, songID string) error {
	// The song has already been committed to the library when this runs. Keep
	// the short playlist writes alive even if the import was cancelled while
	// optional metadata such as artwork was still being fetched.
	writeCtx := context.WithoutCancel(ctx)
	playlistID, err := s.ensureImportPlaylist(writeCtx, unit.db, job)
	if err != nil {
		return err
	}
	if playlistID == "" || unit.db == nil {
		return nil
	}
	if err := unit.db.WithTx(writeCtx, func(tx *sql.Tx) error { return addSongToPlaylistTx(writeCtx, tx, playlistID, songID) }); err != nil {
		return err
	}
	if s.hooks.LibraryChanged != nil {
		s.hooks.LibraryChanged("streaming-import-playlist")
	}
	return nil
}

func (s *Service) PlaylistLibraryID(ctx context.Context, sourceID, remotePlaylistID string) (*string, error) {
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return nil, err
	}
	playlistID, ok, err := lookupPlaylistOrigin(ctx, db, sourceID, remotePlaylistID)
	if err != nil || !ok {
		return nil, err
	}
	return &playlistID, nil
}

func lookupPlaylistOrigin(ctx context.Context, q sqlExecutor, sourceID, remotePlaylistID string) (string, bool, error) {
	return lookupOne(ctx, q, `SELECT playlist_id FROM playlist_origin_stamps WHERE source=? AND remote_playlist_id=?`, sourceID, remotePlaylistID)
}

func ensurePlaylistInTx(ctx context.Context, tx *sql.Tx, sourceID, remotePlaylistID, name string) (string, error) {
	if existing, ok, err := lookupPlaylistOrigin(ctx, tx, sourceID, remotePlaylistID); err != nil || ok {
		return existing, err
	}
	if name == "" {
		name = "Streaming playlist"
	}
	now, playlistID := time.Now().Unix(), uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO playlists(id,name,created_at,updated_at,sort_order) VALUES(?,?,?,?,0)`, playlistID, name, now, now); err != nil {
		return "", err
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO playlist_origin_stamps(source,remote_playlist_id,playlist_id) VALUES(?,?,?)`, sourceID, remotePlaylistID, playlistID)
	return playlistID, err
}

func addSongsToPlaylistTx(ctx context.Context, tx *sql.Tx, playlistID string, songIDs []string) error {
	var maxSort sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(sort_order) FROM playlist_songs WHERE playlist_id=?`, playlistID).Scan(&maxSort); err != nil {
		return err
	}
	now := time.Now().Unix()
	const chunkSize = 100
	for start := 0; start < len(songIDs); start += chunkSize {
		chunk := songIDs[start:min(start+chunkSize, len(songIDs))]
		values := strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(chunk)), ",")
		args := make([]any, 0, len(chunk)*4)
		for i, songID := range chunk {
			args = append(args, playlistID, songID, now, maxSort.Int64+1+int64(start+i))
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO playlist_songs(playlist_id,song_hash,added_at,sort_order) VALUES `+values, args...); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, now, playlistID)
	return err
}

func addSongToPlaylistTx(ctx context.Context, tx *sql.Tx, playlistID, songID string) error {
	return addSongsToPlaylistTx(ctx, tx, playlistID, []string{songID})
}
