// Package cache owns OpenKara's portable SQLite schema and repositories.
package cache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	AppDatabaseFilename     = "openkara.sqlite3"
	LibraryDatabaseFilename = "openkara.db"
)

// DB is a serialized SQLite handle. One connection is intentional: SQLite has
// a single writer and a larger pool only turns concurrent writes into SQLITE_BUSY.
type DB struct {
	*sql.DB
	mutationHook func()
	ftsAvailable bool
	getSongOnce  sync.Once
	getSongStmt  *sql.Stmt
	getSongErr   error
	stmtsMu      sync.Mutex
	stmts        map[string]*sql.Stmt
}

func Open(path string) (*DB, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	raw, err := sql.Open("sqlite", SQLiteDSN(path))
	if err != nil {
		return nil, err
	}
	raw.SetMaxOpenConns(1)
	raw.SetMaxIdleConns(1)
	// auto_vacuum only takes effect on a new file; MigrateCoverArtOut applies it
	// to older libraries with a VACUUM.
	pragma := `PRAGMA auto_vacuum = FULL; PRAGMA foreign_keys = ON; PRAGMA temp_store = MEMORY; PRAGMA cache_size = -32000; PRAGMA busy_timeout = 5000;`
	if path != ":memory:" {
		pragma += ` PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;`
	}
	if _, err := raw.Exec(pragma); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("configure sqlite: %w", err)
	}
	db := &DB{DB: raw}
	if err := db.Migrate(context.Background()); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return db, nil
}

func (d *DB) Close() error {
	d.stmtsMu.Lock()
	statements := make([]*sql.Stmt, 0, len(d.stmts)+1)
	if d.getSongStmt != nil {
		statements = append(statements, d.getSongStmt)
		d.getSongStmt = nil
	}
	for _, stmt := range d.stmts {
		statements = append(statements, stmt)
	}
	d.stmts = nil
	d.stmtsMu.Unlock()
	var result error
	for _, stmt := range statements {
		result = errors.Join(result, stmt.Close())
	}
	return errors.Join(result, d.DB.Close())
}

// PrepareOnce returns a shared prepared statement for a repeated query.
// The cache is intentionally small; dynamic queries beyond it fall back to a
// normal uncached prepare at the database/sql layer.
func (d *DB) PrepareOnce(ctx context.Context, query string) (*sql.Stmt, error) {
	d.stmtsMu.Lock()
	if d.stmts == nil {
		d.stmts = make(map[string]*sql.Stmt)
	} else if stmt, ok := d.stmts[query]; ok {
		d.stmtsMu.Unlock()
		return stmt, nil
	}
	cacheable := len(d.stmts) < 16
	d.stmtsMu.Unlock()
	stmt, err := d.PrepareContext(ctx, query)
	if err != nil || !cacheable {
		return stmt, err
	}
	d.stmtsMu.Lock()
	if prior, ok := d.stmts[query]; ok {
		d.stmtsMu.Unlock()
		_ = stmt.Close()
		return prior, nil
	}
	d.stmts[query] = stmt
	d.stmtsMu.Unlock()
	return stmt, nil
}

// Schema 8 stores no cover-art or waveform blobs: cover art lives in artwork/
// files and waveforms in a local file cache. The legacy column and table remain
// as empty compatibility shells so devices running schema 7 can still open a
// shared library. Schema 7 libraries reach 8 through MigrateCoverArtOut, which
// needs the library root to write the artwork.
const currentSchemaVersion = 8

func (d *DB) columnInfo(ctx context.Context, table, column string) (exists, notNull bool, err error) {
	rows, err := d.QueryContext(ctx, `PRAGMA table_info("`+table+`")`)
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, nn, pk int
		var name, typ string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &nn, &defaultValue, &pk); err != nil {
			return false, false, err
		}
		if name == column {
			return true, nn != 0, rows.Err()
		}
	}
	return false, false, rows.Err()
}

func (d *DB) addColumn(ctx context.Context, ddl string) error {
	_, err := d.ExecContext(ctx, ddl)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return nil
	}
	return err
}

// Migrate applies the forward-only, idempotent OpenKara migration family.
func (d *DB) Migrate(ctx context.Context) error {
	var version int
	if err := d.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version == currentSchemaVersion {
		if err := d.ensureAssetPathIndexesIfMissing(ctx); err != nil {
			return err
		}
		d.ftsAvailable = true
		return nil
	}
	var songTables int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='songs'`).Scan(&songTables); err != nil {
		return err
	}
	hadSongsTable := songTables != 0
	base := `CREATE TABLE IF NOT EXISTS songs (hash TEXT PRIMARY KEY, file_path TEXT, title TEXT, artist TEXT, album TEXT, duration_ms INTEGER, imported_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS stems (song_hash TEXT PRIMARY KEY REFERENCES songs(hash), vocals_path TEXT NOT NULL, accomp_path TEXT NOT NULL, separated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS lyrics (song_hash TEXT PRIMARY KEY REFERENCES songs(hash), lrc TEXT NOT NULL, source TEXT NOT NULL, offset_ms INTEGER NOT NULL DEFAULT 0, fetched_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS library_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`
	if _, err := d.ExecContext(ctx, base); err != nil {
		return fmt.Errorf("apply base migration: %w", err)
	}
	for _, ddl := range []string{
		`ALTER TABLE songs ADD COLUMN original_ext TEXT`,
		`ALTER TABLE songs ADD COLUMN cdg_path TEXT`,
		`ALTER TABLE songs ADD COLUMN media_g_container TEXT`,
		`ALTER TABLE songs ADD COLUMN instrumental INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE songs ADD COLUMN language TEXT`,
		`ALTER TABLE songs ADD COLUMN audio_source_kind TEXT NOT NULL DEFAULT 'original'`,
		`ALTER TABLE stems ADD COLUMN drums_path TEXT`,
		`ALTER TABLE stems ADD COLUMN bass_path TEXT`,
		`ALTER TABLE stems ADD COLUMN other_path TEXT`,
		`ALTER TABLE stems ADD COLUMN model_variant TEXT DEFAULT 'htdemucs'`,
	} {
		if err := d.addColumn(ctx, ddl); err != nil {
			return err
		}
	}
	if err := d.migrateLegacySongs(ctx); err != nil {
		return err
	}
	for _, ddl := range []string{
		`ALTER TABLE songs ADD COLUMN artwork_thumb_path TEXT`,
		`ALTER TABLE songs ADD COLUMN artwork_preview_path TEXT`,
	} {
		if err := d.addColumn(ctx, ddl); err != nil {
			return err
		}
	}
	if err := d.addColumn(ctx, `ALTER TABLE songs ADD COLUMN cover_art BLOB`); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS waveforms (song_hash TEXT NOT NULL, buckets INTEGER NOT NULL CHECK (buckets BETWEEN 24 AND 1000), peaks BLOB NOT NULL, PRIMARY KEY (song_hash, buckets), FOREIGN KEY (song_hash) REFERENCES songs(hash) ON DELETE CASCADE)`); err != nil {
		return err
	}
	if err := d.migrateFTS(ctx); err != nil {
		// FTS5 may be unavailable in a downstream SQLite build; LIKE search remains.
		if isFTSUnavailable(err) {
			d.ftsAvailable = false
		} else {
			return err
		}
	}
	later := `CREATE TABLE IF NOT EXISTS playlists (id TEXT PRIMARY KEY, name TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, sort_order INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS playlist_songs (playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE, song_hash TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE, added_at INTEGER NOT NULL, sort_order INTEGER NOT NULL DEFAULT 0, singer TEXT, PRIMARY KEY (playlist_id, song_hash));
CREATE TABLE IF NOT EXISTS rotation_state (id INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1), singer_names TEXT NOT NULL DEFAULT '[]', current_index INTEGER NOT NULL DEFAULT 0, mode TEXT NOT NULL DEFAULT 'round_robin', active INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS streaming_track_identities (source TEXT NOT NULL, remote_track_id TEXT NOT NULL, song_hash TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE, PRIMARY KEY (source, remote_track_id));
CREATE TABLE IF NOT EXISTS playlist_origin_stamps (source TEXT NOT NULL, remote_playlist_id TEXT NOT NULL, playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE, PRIMARY KEY (source, remote_playlist_id));
CREATE TABLE IF NOT EXISTS playable_matches (source TEXT NOT NULL, remote_track_id TEXT NOT NULL, match_source TEXT NOT NULL, match_remote_track_id TEXT NOT NULL, matched_at_ms INTEGER NOT NULL, PRIMARY KEY (source, remote_track_id));`
	if _, err := d.ExecContext(ctx, later); err != nil {
		return fmt.Errorf("apply later migration: %w", err)
	}
	if err := d.addColumn(ctx, `ALTER TABLE lyrics ADD COLUMN word_timed_checked_at INTEGER`); err != nil {
		return err
	}
	if err := d.ensureAssetPathIndexes(ctx); err != nil {
		return err
	}
	legacy, err := d.hasLegacyBlobs(ctx)
	if err != nil {
		return err
	}
	var autoVacuum int
	if err := d.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		return err
	}
	if legacy || (hadSongsTable && autoVacuum != 1) {
		if err := d.setCoverArtVacuumPending(ctx, true); err != nil {
			return err
		}
	}
	version = currentSchemaVersion
	if legacy {
		version = 7
	}
	_, err = d.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version))
	return err
}

func (d *DB) hasLegacyBlobs(ctx context.Context) (bool, error) {
	cover, _, err := d.columnInfo(ctx, "songs", "cover_art")
	if err != nil {
		return false, err
	}
	if cover {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM songs WHERE cover_art IS NOT NULL AND length(cover_art) > 0`).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return true, nil
		}
	}
	var tables int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='waveforms'`).Scan(&tables); err != nil || tables == 0 {
		return false, err
	}
	var rows int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM waveforms`).Scan(&rows); err != nil {
		return false, err
	}
	return rows > 0, nil
}

// MigrateCoverArtOut hands every embedded cover of a schema 7 library to
// export, stores the artwork paths it returns, empties the legacy blob storage
// and compacts the file. It reports whether anything changed. An export error
// stops the migration with the blobs intact.
const coverArtVacuumPendingKey = "cover_art_vacuum_pending"

func (d *DB) coverArtVacuumPending(ctx context.Context) (bool, error) {
	var value string
	err := d.QueryRowContext(ctx, `SELECT value FROM library_meta WHERE key=?`, coverArtVacuumPendingKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && value == "1", err
}

func (d *DB) setCoverArtVacuumPending(ctx context.Context, pending bool) error {
	if pending {
		_, err := d.ExecContext(ctx, `INSERT OR REPLACE INTO library_meta(key,value) VALUES(?,'1')`, coverArtVacuumPendingKey)
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM library_meta WHERE key=?`, coverArtVacuumPendingKey)
	return err
}

func (d *DB) MigrateCoverArtOut(ctx context.Context, export func(cover []byte) (thumb, preview *string, err error)) (bool, error) {
	legacy, err := d.hasLegacyBlobs(ctx)
	if err != nil {
		return false, err
	}
	vacuumPending, err := d.coverArtVacuumPending(ctx)
	if err != nil {
		return false, err
	}
	if !legacy && !vacuumPending {
		return false, nil
	}
	if legacy {
		if err := d.setCoverArtVacuumPending(ctx, true); err != nil {
			return false, err
		}
	}
	if cover, _, err := d.columnInfo(ctx, "songs", "cover_art"); err != nil {
		return false, err
	} else if cover {
		var hashes []string
		rows, err := d.QueryContext(ctx, `SELECT hash FROM songs WHERE cover_art IS NOT NULL AND length(cover_art) > 0`)
		if err != nil {
			return false, err
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return false, err
			}
			hashes = append(hashes, h)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return false, err
		}
		for _, h := range hashes {
			var blob []byte
			if err := d.QueryRowContext(ctx, `SELECT cover_art FROM songs WHERE hash=?`, h).Scan(&blob); err != nil {
				return false, err
			}
			thumb, preview, err := export(blob)
			if err != nil {
				return false, err
			}
			if thumb == nil && preview == nil {
				continue
			}
			if _, err := d.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?, artwork_preview_path=? WHERE hash=?`, thumb, preview, h); err != nil {
				return false, err
			}
		}
		if _, err := d.ExecContext(ctx, `UPDATE songs SET cover_art=NULL`); err != nil {
			return false, err
		}
	}
	var waveformTables int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='waveforms'`).Scan(&waveformTables); err != nil {
		return false, err
	}
	if waveformTables != 0 {
		if _, err := d.ExecContext(ctx, `DELETE FROM waveforms`); err != nil {
			return false, err
		}
	}
	if _, err := d.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d; PRAGMA auto_vacuum = FULL`, currentSchemaVersion)); err != nil {
		return false, err
	}
	if _, err := d.ExecContext(ctx, `VACUUM`); err != nil {
		return true, err
	}
	if err := d.setCoverArtVacuumPending(ctx, false); err != nil {
		return true, err
	}
	return true, nil
}

func (d *DB) WithTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func isFTSUnavailable(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no such module") || strings.Contains(s, "fts5")
}

func (d *DB) migrateFTS(ctx context.Context) error {
	statements := []string{
		`CREATE VIRTUAL TABLE IF NOT EXISTS songs_fts USING fts5(title,artist,album,file_path,content='songs',content_rowid='rowid')`,
		`INSERT INTO songs_fts(rowid,title,artist,album,file_path) SELECT s.rowid,s.title,s.artist,s.album,s.file_path FROM songs s WHERE NOT EXISTS (SELECT 1 FROM songs_fts f WHERE f.rowid=s.rowid)`,
		`CREATE TRIGGER IF NOT EXISTS songs_ai AFTER INSERT ON songs BEGIN INSERT INTO songs_fts(rowid,title,artist,album,file_path) VALUES (new.rowid,new.title,new.artist,new.album,new.file_path); END`,
		`CREATE TRIGGER IF NOT EXISTS songs_ad AFTER DELETE ON songs BEGIN INSERT INTO songs_fts(songs_fts,rowid,title,artist,album,file_path) VALUES ('delete',old.rowid,old.title,old.artist,old.album,old.file_path); END`,
		`CREATE TRIGGER IF NOT EXISTS songs_au AFTER UPDATE ON songs BEGIN INSERT INTO songs_fts(songs_fts,rowid,title,artist,album,file_path) VALUES ('delete',old.rowid,old.title,old.artist,old.album,old.file_path); INSERT INTO songs_fts(rowid,title,artist,album,file_path) VALUES (new.rowid,new.title,new.artist,new.album,new.file_path); END`,
	}
	for _, stmt := range statements {
		if _, err := d.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply FTS migration: %w", err)
		}
	}
	return nil
}

func (d *DB) migrateLegacySongs(ctx context.Context) error {
	_, filePathNotNull, err := d.columnInfo(ctx, "songs", "file_path")
	if err != nil {
		return err
	}
	hasAudioSource, _, err := d.columnInfo(ctx, "songs", "audio_source_kind")
	if err != nil {
		return err
	}
	if !filePathNotNull && hasAudioSource {
		return nil
	}
	// Rebuild once to remove the legacy NOT NULL constraint while preserving the
	// exact effective column order. Foreign keys are restored even on success.
	_, err = d.ExecContext(ctx, `PRAGMA foreign_keys = OFF; BEGIN; DROP TABLE IF EXISTS songs_new;
	CREATE TABLE songs_new (hash TEXT PRIMARY KEY,file_path TEXT,title TEXT,artist TEXT,album TEXT,duration_ms INTEGER,cover_art BLOB,imported_at INTEGER NOT NULL,original_ext TEXT,cdg_path TEXT,media_g_container TEXT,instrumental INTEGER NOT NULL DEFAULT 0,language TEXT,audio_source_kind TEXT NOT NULL DEFAULT 'original');
	INSERT INTO songs_new (hash,file_path,title,artist,album,duration_ms,cover_art,imported_at,original_ext,cdg_path,media_g_container,instrumental,language,audio_source_kind) SELECT hash,file_path,title,artist,album,duration_ms,cover_art,imported_at,original_ext,cdg_path,media_g_container,instrumental,language,COALESCE(audio_source_kind,'original') FROM songs;
	DROP TABLE songs; ALTER TABLE songs_new RENAME TO songs; COMMIT; PRAGMA foreign_keys = ON;`)
	if err != nil {
		_, _ = d.ExecContext(context.Background(), `ROLLBACK; PRAGMA foreign_keys = ON;`)
	}
	return err
}

const assetPathIndexesSQL = `CREATE INDEX IF NOT EXISTS idx_songs_artwork_thumb_path ON songs(artwork_thumb_path) WHERE artwork_thumb_path IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_songs_artwork_preview_path ON songs(artwork_preview_path) WHERE artwork_preview_path IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_songs_cdg_path ON songs(cdg_path) WHERE cdg_path IS NOT NULL;`

func (d *DB) ensureAssetPathIndexes(ctx context.Context) error {
	if _, err := d.ExecContext(ctx, assetPathIndexesSQL); err != nil {
		return fmt.Errorf("create song asset path indexes: %w", err)
	}
	return nil
}

func (d *DB) ensureAssetPathIndexesIfMissing(ctx context.Context) error {
	var count int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_songs_artwork_thumb_path','idx_songs_artwork_preview_path','idx_songs_cdg_path')`).Scan(&count)
	if err != nil {
		return err
	}
	if count == 3 {
		return nil
	}
	return d.ensureAssetPathIndexes(ctx)
}
