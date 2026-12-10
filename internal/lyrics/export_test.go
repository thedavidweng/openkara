package lyrics

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func EnsureSongForTest(ctx context.Context, db *sql.DB, songID, filePath, title, artist string, durationMS int64) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS songs(hash TEXT PRIMARY KEY, file_path TEXT, title TEXT, artist TEXT, album TEXT, duration_ms INTEGER, cover_art BLOB, imported_at INTEGER NOT NULL DEFAULT 0, media_g_container TEXT)`); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO songs(hash,file_path,title,artist,album,duration_ms,imported_at,media_g_container) VALUES(?,?,?,?,?,?,0,NULL)`, songID, filePath, title, artist, "", durationMS)
	return err
}

func OpenRawDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return sql.Open("sqlite", path)
}

func (s *Service) DB() *sql.DB { return s.db.DB }
