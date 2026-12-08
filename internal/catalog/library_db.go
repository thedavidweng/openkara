package catalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

var errLibraryDatabaseUnavailable = errors.New("active library database is unavailable")

type sqlExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// activeLibraryLocation returns the portable library working copy. Remote
// libraries intentionally use the mirror root that contains their synced
// openkara.db; no remote object is ever treated as the library database.
func (s *Service) activeLibraryLocation() (root, database string, ok bool) {
	if s.config == nil {
		return "", "", false
	}
	cfg := s.config.Config()
	active := cfg.ActiveLibrary()
	if active == nil {
		return "", "", false
	}
	if active.Kind == model.LibraryKindLocal {
		if active.RootPath == "" {
			return "", "", false
		}
		return active.RootPath, filepath.Join(active.RootPath, cache.LibraryDatabaseFilename), true
	}
	if active.CachedDBPath == nil || *active.CachedDBPath == "" {
		return "", "", false
	}
	database = *active.CachedDBPath
	return filepath.Dir(database), database, true
}

type libraryDatabaseHandle struct {
	db   *cache.DB
	root string
}

func (s *Service) openLibraryDatabase() (*cache.DB, string, error) {
	root, database, ok := s.activeLibraryLocation()
	if !ok {
		return nil, "", errLibraryDatabaseUnavailable
	}
	s.libraryDBMu.Lock()
	defer s.libraryDBMu.Unlock()
	if handle, ok := s.libraryDBs[database]; ok {
		return handle.db, handle.root, nil
	}
	db, err := cache.Open(database)
	if err != nil {
		return nil, "", err
	}
	_, _ = db.Exec(`PRAGMA busy_timeout=5000`)
	s.libraryDBs[database] = libraryDatabaseHandle{db: db, root: root}
	return db, root, nil
}

func lookupIdentity(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string) (string, bool, error) {
	var songID string
	err := q.QueryRowContext(ctx, `SELECT song_hash FROM streaming_track_identities WHERE source=? AND remote_track_id=?`, sourceID, remoteTrackID).Scan(&songID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return songID, true, nil
}

func storeIdentity(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID, songID string) error {
	_, err := q.ExecContext(ctx, `INSERT OR REPLACE INTO streaming_track_identities(source,remote_track_id,song_hash) VALUES(?,?,?)`, sourceID, remoteTrackID, songID)
	return err
}

func lookupPlaylistOrigin(ctx context.Context, q sqlExecutor, sourceID, remotePlaylistID string) (string, bool, error) {
	var playlistID string
	err := q.QueryRowContext(ctx, `SELECT playlist_id FROM playlist_origin_stamps WHERE source=? AND remote_playlist_id=?`, sourceID, remotePlaylistID).Scan(&playlistID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return playlistID, true, nil
}

func ensurePlaylistInTx(ctx context.Context, tx *sql.Tx, sourceID, remotePlaylistID, name string) (string, error) {
	if existing, ok, err := lookupPlaylistOrigin(ctx, tx, sourceID, remotePlaylistID); err != nil {
		return "", err
	} else if ok {
		return existing, nil
	}
	if name = trimOrDefault(name, "Streaming playlist"); name == "" {
		name = "Streaming playlist"
	}
	now := time.Now().Unix()
	playlistID := uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO playlists(id,name,created_at,updated_at,sort_order) VALUES(?,?,?,?,0)`, playlistID, name, now, now); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO playlist_origin_stamps(source,remote_playlist_id,playlist_id) VALUES(?,?,?)`, sourceID, remotePlaylistID, playlistID); err != nil {
		return "", err
	}
	return playlistID, nil
}

func trimOrDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func addSongToPlaylistTx(ctx context.Context, tx *sql.Tx, playlistID, songID string) error {
	var maxSort sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(sort_order) FROM playlist_songs WHERE playlist_id=?`, playlistID).Scan(&maxSort); err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO playlist_songs(playlist_id,song_hash,added_at,sort_order) VALUES(?,?,?,?)`, playlistID, songID, now, maxSort.Int64+1); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, now, playlistID)
	return err
}

func lookupPlayableMatch(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string) (model.PlayableMatchTarget, bool, error) {
	var target model.PlayableMatchTarget
	err := q.QueryRowContext(ctx, `SELECT match_source,match_remote_track_id FROM playable_matches WHERE source=? AND remote_track_id=?`, sourceID, remoteTrackID).Scan(&target.SourceID, &target.RemoteTrackID)
	if errors.Is(err, sql.ErrNoRows) {
		return target, false, nil
	}
	if err != nil {
		return target, false, err
	}
	return target, true, nil
}

func storePlayableMatch(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string, target model.PlayableMatchTarget) error {
	_, err := q.ExecContext(ctx, `INSERT OR REPLACE INTO playable_matches(source,remote_track_id,match_source,match_remote_track_id,matched_at_ms) VALUES(?,?,?,?,?)`, sourceID, remoteTrackID, target.SourceID, target.RemoteTrackID, time.Now().UnixMilli())
	return err
}
