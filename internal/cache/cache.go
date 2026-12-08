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

	_ "modernc.org/sqlite"
)

const (
	AppDatabaseFilename     = "openkara.sqlite3"
	LibraryDatabaseFilename = "openkara.db"
)

// DB is a serialized SQLite handle. One connection is intentional: SQLite has
// a single writer and a larger pool only turns concurrent writes into SQLITE_BUSY.
type DB struct {
	*sql.DB
	ftsAvailable bool
}

func Open(path string) (*DB, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	raw.SetMaxOpenConns(1)
	raw.SetMaxIdleConns(1)
	db := &DB{DB: raw, ftsAvailable: true}
	if _, err := raw.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return db, nil
}

func OpenAppDatabase(appDataDir string) (*DB, string, error) {
	path := filepath.Join(appDataDir, AppDatabaseFilename)
	db, err := Open(path)
	return db, path, err
}

func (d *DB) FTSAvailable() bool { return d.ftsAvailable }

// SchemaVersion is the length of the original hard-coded migration array. It
// is retained only for compatibility diagnostics; it is not a durable version.
func SchemaVersion() int { return 6 }

func validIdentifier(s string) bool {
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	for _, c := range s {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func (d *DB) columnExists(ctx context.Context, table, column string) (bool, error) {
	if !validIdentifier(table) {
		return false, fmt.Errorf("invalid table identifier %q", table)
	}
	rows, err := d.QueryContext(ctx, `PRAGMA table_info("`+table+`")`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, rows.Err()
		}
	}
	return false, rows.Err()
}

func (d *DB) columnIsNotNull(ctx context.Context, table, column string) (bool, error) {
	if !validIdentifier(table) {
		return false, fmt.Errorf("invalid table identifier %q", table)
	}
	rows, err := d.QueryContext(ctx, `PRAGMA table_info("`+table+`")`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return notNull != 0, rows.Err()
		}
	}
	return false, rows.Err()
}

func (d *DB) addColumn(ctx context.Context, table, column, ddl string) error {
	exists, err := d.columnExists(ctx, table, column)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = d.ExecContext(ctx, ddl)
	return err
}

// Migrate applies the forward-only, idempotent OpenKara migration family. No
// PRAGMA user_version is read or written, matching existing library databases.
func (d *DB) Migrate(ctx context.Context) error {
	initial := []string{
		`CREATE TABLE IF NOT EXISTS songs (
		    hash        TEXT PRIMARY KEY,
		    file_path   TEXT,
		    title       TEXT,
		    artist      TEXT,
		    album       TEXT,
		    duration_ms INTEGER,
		    cover_art   BLOB,
		    imported_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS stems (
		    song_hash    TEXT PRIMARY KEY REFERENCES songs(hash),
		    vocals_path  TEXT NOT NULL,
		    accomp_path  TEXT NOT NULL,
		    separated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS lyrics (
		    song_hash   TEXT PRIMARY KEY REFERENCES songs(hash),
		    lrc         TEXT NOT NULL,
		    source      TEXT NOT NULL,
		    offset_ms   INTEGER NOT NULL DEFAULT 0,
		    fetched_at  INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS library_meta (
		    key   TEXT PRIMARY KEY,
		    value TEXT NOT NULL
		);`,
	}
	for _, stmt := range initial {
		if _, err := d.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply base migration: %w", err)
		}
	}
	if err := d.migrateFTS(ctx); err != nil {
		// modernc.org/sqlite normally includes FTS5. If a downstream build removes
		// it, retain a functional database and use LIKE search instead.
		if isFTSUnavailable(err) {
			d.ftsAvailable = false
		} else {
			return err
		}
	}
	if _, err := d.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS waveforms (
	    song_hash TEXT NOT NULL,
	    buckets   INTEGER NOT NULL CHECK (buckets BETWEEN 24 AND 1000),
	    peaks     BLOB NOT NULL,
	    PRIMARY KEY (song_hash, buckets),
	    FOREIGN KEY (song_hash) REFERENCES songs(hash) ON DELETE CASCADE
	);`); err != nil {
		return err
	}

	columns := []struct{ table, column, ddl string }{
		{"songs", "original_ext", `ALTER TABLE songs ADD COLUMN original_ext TEXT;`},
		{"songs", "cdg_path", `ALTER TABLE songs ADD COLUMN cdg_path TEXT;`},
		{"songs", "media_g_container", `ALTER TABLE songs ADD COLUMN media_g_container TEXT;`},
		{"songs", "instrumental", `ALTER TABLE songs ADD COLUMN instrumental INTEGER NOT NULL DEFAULT 0;`},
		{"songs", "language", `ALTER TABLE songs ADD COLUMN language TEXT;`},
		{"songs", "audio_source_kind", `ALTER TABLE songs ADD COLUMN audio_source_kind TEXT NOT NULL DEFAULT 'original';`},
		{"stems", "drums_path", `ALTER TABLE stems ADD COLUMN drums_path TEXT;`},
		{"stems", "bass_path", `ALTER TABLE stems ADD COLUMN bass_path TEXT;`},
		{"stems", "other_path", `ALTER TABLE stems ADD COLUMN other_path TEXT;`},
		{"stems", "model_variant", `ALTER TABLE stems ADD COLUMN model_variant TEXT DEFAULT 'htdemucs';`},
	}
	for _, c := range columns {
		if err := d.addColumn(ctx, c.table, c.column, c.ddl); err != nil {
			return err
		}
	}
	if err := d.migrateLegacySongs(ctx); err != nil {
		return err
	}
	for _, c := range [][3]string{
		{"songs", "artwork_thumb_path", `ALTER TABLE songs ADD COLUMN artwork_thumb_path TEXT;`},
		{"songs", "artwork_preview_path", `ALTER TABLE songs ADD COLUMN artwork_preview_path TEXT;`},
	} {
		if err := d.addColumn(ctx, c[0], c[1], c[2]); err != nil {
			return err
		}
	}

	later := []string{
		`CREATE TABLE IF NOT EXISTS playlists (
		    id         TEXT PRIMARY KEY,
		    name       TEXT NOT NULL,
		    created_at INTEGER NOT NULL,
		    updated_at INTEGER NOT NULL,
		    sort_order INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS playlist_songs (
		    playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
		    song_hash   TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE,
		    added_at    INTEGER NOT NULL,
		    sort_order  INTEGER NOT NULL DEFAULT 0,
		    singer      TEXT,
		    PRIMARY KEY (playlist_id, song_hash)
		);`,
		`CREATE TABLE IF NOT EXISTS rotation_state (
		    id              INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1),
		    singer_names    TEXT NOT NULL DEFAULT '[]',
		    current_index   INTEGER NOT NULL DEFAULT 0,
		    mode            TEXT NOT NULL DEFAULT 'round_robin',
		    active          INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS remote_publish_outbox (
		    operation_id TEXT PRIMARY KEY NOT NULL,
		    song_ids_json TEXT NOT NULL,
		    whole_repository INTEGER NOT NULL DEFAULT 0,
		    expected_generation INTEGER,
		    source_db_digest TEXT,
		    created_at_ms INTEGER NOT NULL,
		    projected_at_ms INTEGER
		);`,
		`CREATE TABLE IF NOT EXISTS streaming_track_identities (
		    source TEXT NOT NULL,
		    remote_track_id TEXT NOT NULL,
		    song_hash TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE,
		    PRIMARY KEY (source, remote_track_id)
		);`,
		`CREATE TABLE IF NOT EXISTS playlist_origin_stamps (
		    source TEXT NOT NULL,
		    remote_playlist_id TEXT NOT NULL,
		    playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
		    PRIMARY KEY (source, remote_playlist_id)
		);`,
		`CREATE TABLE IF NOT EXISTS playable_matches (
		    source TEXT NOT NULL,
		    remote_track_id TEXT NOT NULL,
		    match_source TEXT NOT NULL,
		    match_remote_track_id TEXT NOT NULL,
		    matched_at_ms INTEGER NOT NULL,
		    PRIMARY KEY (source, remote_track_id)
		);`,
	}
	for _, stmt := range later {
		if _, err := d.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply later migration: %w", err)
		}
	}
	if err := d.addColumn(ctx, "remote_publish_outbox", "whole_repository", `ALTER TABLE remote_publish_outbox ADD COLUMN whole_repository INTEGER NOT NULL DEFAULT 0;`); err != nil {
		return err
	}
	return d.addColumn(ctx, "lyrics", "word_timed_checked_at", `ALTER TABLE lyrics ADD COLUMN word_timed_checked_at INTEGER;`)
}

func isFTSUnavailable(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no such module") || strings.Contains(s, "fts5")
}

func (d *DB) migrateFTS(ctx context.Context) error {
	statements := []string{
		`CREATE VIRTUAL TABLE IF NOT EXISTS songs_fts USING fts5(
		    title,
		    artist,
		    album,
		    file_path,
		    content='songs',
		    content_rowid='rowid'
		);`,
		`INSERT INTO songs_fts(rowid, title, artist, album, file_path)
		SELECT s.rowid, s.title, s.artist, s.album, s.file_path FROM songs s
		WHERE NOT EXISTS (SELECT 1 FROM songs_fts f WHERE f.rowid = s.rowid);`,
		`CREATE TRIGGER IF NOT EXISTS songs_ai AFTER INSERT ON songs BEGIN
		    INSERT INTO songs_fts(rowid, title, artist, album, file_path)
		    VALUES (new.rowid, new.title, new.artist, new.album, new.file_path);
		END;`,
		`CREATE TRIGGER IF NOT EXISTS songs_ad AFTER DELETE ON songs BEGIN
		    INSERT INTO songs_fts(songs_fts, rowid, title, artist, album, file_path)
		    VALUES ('delete', old.rowid, old.title, old.artist, old.album, old.file_path);
		END;`,
		`CREATE TRIGGER IF NOT EXISTS songs_au AFTER UPDATE ON songs BEGIN
		    INSERT INTO songs_fts(songs_fts, rowid, title, artist, album, file_path)
		    VALUES ('delete', old.rowid, old.title, old.artist, old.album, old.file_path);
		    INSERT INTO songs_fts(rowid, title, artist, album, file_path)
		    VALUES (new.rowid, new.title, new.artist, new.album, new.file_path);
		END;`,
	}
	for _, stmt := range statements {
		if _, err := d.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply FTS migration: %w", err)
		}
	}
	return nil
}

func (d *DB) migrateLegacySongs(ctx context.Context) error {
	filePathNotNull, err := d.columnIsNotNull(ctx, "songs", "file_path")
	if err != nil {
		return err
	}
	hasAudioSource, err := d.columnExists(ctx, "songs", "audio_source_kind")
	if err != nil {
		return err
	}
	if !filePathNotNull && hasAudioSource {
		return nil
	}
	// Rebuild once to remove the legacy NOT NULL constraint while preserving the
	// exact effective column order. Foreign keys are restored even on success.
	_, err = d.ExecContext(ctx, `
	PRAGMA foreign_keys = OFF;
	BEGIN;
	DROP TABLE IF EXISTS songs_new;
	CREATE TABLE songs_new (
	    hash               TEXT PRIMARY KEY,
	    file_path          TEXT,
	    title              TEXT,
	    artist             TEXT,
	    album              TEXT,
	    duration_ms        INTEGER,
	    cover_art          BLOB,
	    imported_at        INTEGER NOT NULL,
	    original_ext       TEXT,
	    cdg_path           TEXT,
	    media_g_container  TEXT,
	    instrumental       INTEGER NOT NULL DEFAULT 0,
	    language           TEXT,
	    audio_source_kind  TEXT NOT NULL DEFAULT 'original'
	);
	INSERT INTO songs_new (
	    hash, file_path, title, artist, album, duration_ms, cover_art,
	    imported_at, original_ext, cdg_path, media_g_container, instrumental,
	    language, audio_source_kind
	)
	SELECT
	    hash, file_path, title, artist, album, duration_ms, cover_art,
	    imported_at, original_ext, cdg_path, media_g_container, instrumental,
	    language, COALESCE(audio_source_kind, 'original')
	FROM songs;
	DROP TABLE songs;
	ALTER TABLE songs_new RENAME TO songs;
	COMMIT;
	PRAGMA foreign_keys = ON;
	`)
	if err != nil {
		_, _ = d.ExecContext(context.Background(), `ROLLBACK; PRAGMA foreign_keys = ON;`)
	}
	return err
}

func IsNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }
