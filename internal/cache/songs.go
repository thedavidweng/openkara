package cache

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

func songArgs(s *model.Song, withArtwork bool) []any {
	args := []any{s.Hash, s.FilePath, s.CdgPath, s.MediaGContainer, s.Instrumental,
		s.Language, string(s.AudioSourceKind), s.Title, s.Artist, s.Album,
		s.DurationMS, s.ImportedAt, s.OriginalExt}
	if withArtwork {
		var preview *string
		if s.ArtworkPreviewPath != "" {
			preview = &s.ArtworkPreviewPath
		}
		args = append(args, s.ArtworkThumbPath, preview)
	}
	return args
}

const upsertSongSQL = `INSERT INTO songs (hash,file_path,cdg_path,media_g_container,instrumental,language,audio_source_kind,title,artist,album,duration_ms,imported_at,original_ext) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(hash) DO UPDATE SET file_path=excluded.file_path,cdg_path=excluded.cdg_path,media_g_container=excluded.media_g_container,instrumental=excluded.instrumental,language=excluded.language,audio_source_kind=excluded.audio_source_kind,title=excluded.title,artist=excluded.artist,album=excluded.album,duration_ms=excluded.duration_ms,imported_at=excluded.imported_at,original_ext=excluded.original_ext`
const upsertImportSongSQL = `INSERT INTO songs (hash,file_path,cdg_path,media_g_container,instrumental,language,audio_source_kind,title,artist,album,duration_ms,imported_at,original_ext,artwork_thumb_path,artwork_preview_path) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(hash) DO UPDATE SET file_path=excluded.file_path,cdg_path=excluded.cdg_path,media_g_container=excluded.media_g_container,instrumental=excluded.instrumental,language=excluded.language,audio_source_kind=excluded.audio_source_kind,title=excluded.title,artist=excluded.artist,album=excluded.album,duration_ms=excluded.duration_ms,imported_at=excluded.imported_at,original_ext=excluded.original_ext,artwork_thumb_path=excluded.artwork_thumb_path,artwork_preview_path=excluded.artwork_preview_path`

func (d *DB) UpsertSong(ctx context.Context, s *model.Song) error {
	_, err := d.ExecContext(ctx, upsertSongSQL, songArgs(s, false)...)
	return err
}

type ImportBatchItem struct {
	Song   *model.Song
	Lyrics *LyricsCacheEntry
}

type importExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

func importItemErrors(err error, count int) []error {
	errs := make([]error, count)
	for i := range errs {
		errs[i] = err
	}
	return errs
}

func persistImportItems(ctx context.Context, db importExecutor, items []ImportBatchItem, savepoints bool) []error {
	songStmt, err := db.PrepareContext(ctx, upsertImportSongSQL)
	if err != nil {
		return importItemErrors(err, len(items))
	}
	defer songStmt.Close()
	lyricsStmt, err := db.PrepareContext(ctx, `INSERT INTO lyrics (song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) VALUES (?,?,?,?,?,?) ON CONFLICT(song_hash) DO NOTHING`)
	if err != nil {
		return importItemErrors(err, len(items))
	}
	defer lyricsStmt.Close()

	errs := make([]error, len(items))
	for i, item := range items {
		if savepoints {
			_, _ = db.ExecContext(ctx, `SAVEPOINT import_song`)
		}
		song := item.Song
		if song == nil {
			errs[i] = errors.New("batch import item is missing its song")
		} else if _, err := songStmt.ExecContext(ctx, songArgs(song, true)...); err != nil {
			errs[i] = err
		} else if item.Lyrics != nil && strings.TrimSpace(item.Lyrics.LRC) != "" {
			var checked any
			if item.Lyrics.WordTimedCheckedAt != nil {
				checked = *item.Lyrics.WordTimedCheckedAt
			}
			_, errs[i] = lyricsStmt.ExecContext(ctx, song.Hash, item.Lyrics.LRC, item.Lyrics.Source, item.Lyrics.OffsetMS, item.Lyrics.FetchedAt, checked)
		}
		if savepoints {
			if errs[i] == nil {
				_, _ = db.ExecContext(ctx, `RELEASE SAVEPOINT import_song`)
			} else {
				_, _ = db.ExecContext(ctx, `ROLLBACK TO SAVEPOINT import_song; RELEASE SAVEPOINT import_song`)
			}
		}
	}
	return errs
}

func importBatchSucceeded(errs []error) bool {
	for _, err := range errs {
		if err == nil {
			return true
		}
	}
	return false
}

func (d *DB) BatchImportSongs(ctx context.Context, items []ImportBatchItem) []error {
	if len(items) == 0 {
		return nil
	}
	if tx, err := d.BeginTx(ctx, nil); err == nil {
		errs := persistImportItems(ctx, tx, items, true)
		if err := tx.Commit(); err == nil {
			if importBatchSucceeded(errs) {
				d.notifyMutation()
			}
			return errs
		}
		_ = tx.Rollback()
	}
	errs := persistImportItems(ctx, d.DB, items, false)
	if importBatchSucceeded(errs) {
		d.notifyMutation()
	}
	return errs
}

const songColumns = `hash, file_path, cdg_path, media_g_container, instrumental, language,
	audio_source_kind, title, artist, album, duration_ms, imported_at,
	original_ext, artwork_thumb_path, artwork_preview_path`

func scanSong(sc interface{ Scan(...any) error }) (model.Song, error) {
	var s model.Song
	var kind string
	var preview *string
	var instrumental bool
	var duration sql.NullInt64
	var imported int64
	if err := sc.Scan(&s.Hash, &s.FilePath, &s.CdgPath, &s.MediaGContainer, &instrumental, &s.Language, &kind, &s.Title, &s.Artist, &s.Album, &duration, &imported, &s.OriginalExt, &s.ArtworkThumbPath, &preview); err != nil {
		return s, err
	}
	s.Instrumental, s.AudioSourceKind = instrumental, model.AudioSourceKind(kind)
	if duration.Valid {
		s.DurationMS = duration.Int64
	}
	s.ImportedAt = imported
	if preview != nil {
		s.ArtworkPreviewPath = *preview
	}
	s.HasCoverArt = s.ArtworkThumbPath != nil || preview != nil
	return s, nil
}

func (d *DB) querySongs(ctx context.Context, query string, args ...any) ([]model.Song, error) {
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Song{}
	for rows.Next() {
		s, err := scanSong(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) ListSongs(ctx context.Context) ([]model.Song, error) {
	return d.querySongs(ctx, `SELECT `+songColumns+`
	FROM songs ORDER BY imported_at DESC, title COLLATE NOCASE ASC, hash ASC`)
}

func (d *DB) ListSongManagedAssets(ctx context.Context) ([]model.Song, error) {
	rows, err := d.QueryContext(ctx, `SELECT hash, file_path, cdg_path, audio_source_kind, artwork_thumb_path, artwork_preview_path FROM songs ORDER BY imported_at DESC, title COLLATE NOCASE ASC, hash ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Song{}
	for rows.Next() {
		var song model.Song
		var kind string
		var preview *string
		if err := rows.Scan(&song.Hash, &song.FilePath, &song.CdgPath, &kind, &song.ArtworkThumbPath, &preview); err != nil {
			return nil, err
		}
		song.AudioSourceKind = model.AudioSourceKind(kind)
		if preview != nil {
			song.ArtworkPreviewPath = *preview
		}
		out = append(out, song)
	}
	return out, rows.Err()
}

func (d *DB) ListSongTitleArtists(ctx context.Context) ([]model.Song, error) {
	rows, err := d.QueryContext(ctx, `SELECT hash, title, artist FROM songs ORDER BY imported_at DESC, title COLLATE NOCASE ASC, hash ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Song{}
	for rows.Next() {
		var song model.Song
		if err := rows.Scan(&song.Hash, &song.Title, &song.Artist); err != nil {
			return nil, err
		}
		out = append(out, song)
	}
	return out, rows.Err()
}

func FTSQuery(query string) string {
	if strings.HasSuffix(query, "*") {
		return strings.ReplaceAll(strings.TrimSuffix(query, "*"), `"`, "") + "*"
	}
	return `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
}

func (d *DB) SearchSongs(ctx context.Context, query string) ([]model.Song, error) {
	selectCols := `s.hash, s.file_path, s.cdg_path, s.media_g_container, s.instrumental,
	s.language, s.audio_source_kind, s.title, s.artist, s.album, s.duration_ms,
	s.imported_at, s.original_ext, s.artwork_thumb_path, s.artwork_preview_path`
	if d.ftsAvailable {
		songs, err := d.querySongs(ctx, `SELECT `+selectCols+` FROM songs s
		INNER JOIN songs_fts fts ON fts.rowid = s.rowid WHERE songs_fts MATCH ?
		ORDER BY s.imported_at DESC, s.title COLLATE NOCASE ASC, s.hash ASC`, FTSQuery(query))
		if err == nil {
			return songs, nil
		}
	}
	like := `%` + strings.ToLower(query) + `%`
	return d.querySongs(ctx, `SELECT `+selectCols+` FROM songs s
	WHERE lower(COALESCE(s.title,'')) LIKE ? OR lower(COALESCE(s.artist,'')) LIKE ?
	   OR lower(COALESCE(s.album,'')) LIKE ? OR lower(COALESCE(s.file_path,'')) LIKE ?
	ORDER BY s.imported_at DESC, s.title COLLATE NOCASE ASC, s.hash ASC`, like, like, like, like)
}

func (d *DB) getSongStatement() (*sql.Stmt, error) {
	d.getSongOnce.Do(func() {
		d.getSongStmt, d.getSongErr = d.PrepareContext(context.Background(), `SELECT `+songColumns+` FROM songs WHERE hash = ? LIMIT 1`)
	})
	return d.getSongStmt, d.getSongErr
}

func (d *DB) GetSong(ctx context.Context, hash string) (*model.Song, error) {
	stmt, err := d.getSongStatement()
	if err != nil {
		return nil, err
	}
	song, err := scanSong(stmt.QueryRowContext(ctx, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &song, nil
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	unique := make([]string, 0, len(values))
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			unique = append(unique, v)
		}
	}
	return unique
}

func sqlPlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func (d *DB) GetSongsByHash(ctx context.Context, hashes []string) (map[string]model.Song, error) {
	out := make(map[string]model.Song, len(hashes))
	if len(hashes) == 0 {
		return out, nil
	}
	unique := uniqueStrings(hashes)
	const chunkSize = 200
	for start := 0; start < len(unique); start += chunkSize {
		chunk := unique[start:min(start+chunkSize, len(unique))]
		args := make([]any, len(chunk))
		for i, h := range chunk {
			args[i] = h
		}
		songs, err := d.querySongs(ctx, `SELECT `+songColumns+` FROM songs WHERE hash IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for _, s := range songs {
			out[s.Hash] = s
		}
	}
	return out, nil
}

type ArtworkRecord struct {
	ArtworkThumbPath   *string
	ArtworkPreviewPath *string
}

func (d *DB) GetArtworkRecord(ctx context.Context, hash string) (*ArtworkRecord, error) {
	var thumb, preview *string
	err := d.QueryRowContext(ctx, `SELECT artwork_thumb_path, artwork_preview_path FROM songs WHERE hash=?`, hash).Scan(&thumb, &preview)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ArtworkRecord{ArtworkThumbPath: thumb, ArtworkPreviewPath: preview}, nil
}

func (d *DB) UpdateSongFilePath(ctx context.Context, hash, filePath string) error {
	_, err := d.ExecContext(ctx, `UPDATE songs SET file_path=? WHERE hash=?`, filePath, hash)
	return err
}

func (d *DB) UpdateSongTitleArtist(ctx context.Context, hash string, title, artist *string) error {
	_, err := d.ExecContext(ctx, `UPDATE songs SET title=?, artist=? WHERE hash=?`, title, artist, hash)
	return err
}
func affected(r sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
func (d *DB) UpdateSongInstrumental(ctx context.Context, hash string, instrumental bool) (int64, error) {
	return affected(d.ExecContext(ctx, `UPDATE songs SET instrumental=? WHERE hash=?`, instrumental, hash))
}
func (d *DB) UpdateSongLanguage(ctx context.Context, hash string, language *string) (int64, error) {
	return affected(d.ExecContext(ctx, `UPDATE songs SET language=? WHERE hash=?`, language, hash))
}

func updateSongsColumnSQL(column string, count int) string {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", count), ",")
	return `UPDATE songs SET ` + column + `=? WHERE hash IN (` + placeholders + `)`
}

func (d *DB) updateSongsColumn(ctx context.Context, ids []string, column string, value any) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	seen := make(map[string]bool, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var total int64
	const chunkSize = 200
	for start := 0; start < len(unique); start += chunkSize {
		chunk := unique[start:min(start+chunkSize, len(unique))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, value)
		for _, id := range chunk {
			args = append(args, id)
		}
		n, err := affected(tx.ExecContext(ctx, updateSongsColumnSQL(column, len(chunk)), args...))
		if err != nil {
			return 0, err
		}
		if int(n) != len(chunk) {
			return 0, sql.ErrNoRows
		}
		total += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

func (d *DB) UpdateSongsInstrumental(ctx context.Context, ids []string, instrumental bool) (int64, error) {
	return d.updateSongsColumn(ctx, ids, "instrumental", instrumental)
}

func (d *DB) UpdateSongsLanguage(ctx context.Context, ids []string, language *string) (int64, error) {
	return d.updateSongsColumn(ctx, ids, "language", language)
}
func (d *DB) ReplaceArtworkPaths(ctx context.Context, hash string, thumb, preview *string) (*string, *string, error) {
	var ot, op *string
	err := d.QueryRowContext(ctx, `SELECT artwork_thumb_path, artwork_preview_path FROM songs WHERE hash=?`, hash).Scan(&ot, &op)
	if err != nil && err != sql.ErrNoRows {
		return nil, nil, err
	}
	_, err = d.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?, artwork_preview_path=? WHERE hash=?`, thumb, preview, hash)
	return ot, op, err
}
func (d *DB) CountArtworkPathReferences(ctx context.Context, path string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM songs WHERE artwork_thumb_path=? OR artwork_preview_path=?`, path, path).Scan(&n)
	return n, err
}
func (d *DB) CountCDGPathReferences(ctx context.Context, path string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM songs WHERE cdg_path=?`, path).Scan(&n)
	return n, err
}

func (d *DB) ReferencedArtworkPaths(ctx context.Context, paths []string) (map[string]bool, error) {
	referenced := make(map[string]bool)
	if len(paths) == 0 {
		return referenced, nil
	}
	unique := uniqueStrings(paths)
	const chunkSize = 200
	for start := 0; start < len(unique); start += chunkSize {
		chunk := unique[start:min(start+chunkSize, len(unique))]
		placeholders := sqlPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)*2)
		for _, p := range chunk {
			args = append(args, p)
		}
		for _, p := range chunk {
			args = append(args, p)
		}
		rows, err := d.QueryContext(ctx,
			`SELECT artwork_thumb_path FROM songs WHERE artwork_thumb_path IN (`+placeholders+`)
			UNION
			SELECT artwork_preview_path FROM songs WHERE artwork_preview_path IN (`+placeholders+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				_ = rows.Close()
				return nil, err
			}
			referenced[p] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return referenced, nil
}

func (d *DB) ReferencedCDGPaths(ctx context.Context, paths []string) (map[string]bool, error) {
	referenced := make(map[string]bool)
	if len(paths) == 0 {
		return referenced, nil
	}
	unique := uniqueStrings(paths)
	const chunkSize = 200
	for start := 0; start < len(unique); start += chunkSize {
		chunk := unique[start:min(start+chunkSize, len(unique))]
		placeholders := sqlPlaceholders(len(chunk))
		args := make([]any, len(chunk))
		for i, p := range chunk {
			args[i] = p
		}
		rows, err := d.QueryContext(ctx, `SELECT DISTINCT cdg_path FROM songs WHERE cdg_path IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				_ = rows.Close()
				return nil, err
			}
			referenced[p] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return referenced, nil
}

const deletedMediaMetaPrefix = "deleted_media/"

func (d *DB) DeleteSongRowExcludingMedia(ctx context.Context, hash, objectPath string) error {
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		if objectPath != "" {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO library_meta(key,value) VALUES(?,?)`, deletedMediaMetaPrefix+objectPath, hash); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM stems WHERE song_hash=?`, hash); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, hash); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM songs WHERE hash=?`, hash)
		return err
	})
}

func (d *DB) DeletedMediaHash(ctx context.Context, objectPath string) (string, error) {
	var hash string
	err := d.QueryRowContext(ctx, `SELECT value FROM library_meta WHERE key=?`, deletedMediaMetaPrefix+objectPath).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

func (d *DB) DeleteSongRow(ctx context.Context, hash string) error {
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM stems WHERE song_hash=?`, hash); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, hash); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM songs WHERE hash=?`, hash)
		return err
	})
}

type DeleteSongRowItem struct {
	Hash              string
	ExcludedMediaPath string
}

func deleteSongHashesTx(ctx context.Context, tx *sql.Tx, uniqueHashes []string) error {
	const chunkSize = 200
	for start := 0; start < len(uniqueHashes); start += chunkSize {
		chunk := uniqueHashes[start:min(start+chunkSize, len(uniqueHashes))]
		placeholders := sqlPlaceholders(len(chunk))
		args := make([]any, len(chunk))
		for i, h := range chunk {
			args[i] = h
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM stems WHERE song_hash IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM songs WHERE hash IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

type DeleteSongFilePathItem struct {
	Hash     string
	FilePath *string
}

func sameOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// DeleteSongRowsIfFilePaths atomically re-checks each row's media path before
// deleting it, returning only the hashes whose rows still matched. Remote
// reconciliation can repair a path while an integrity cleanup batch is being
// checked; those rows must survive and be evaluated again rather than deleted
// from a stale missing-file result.
func (d *DB) DeleteSongRowsIfFilePaths(ctx context.Context, items []DeleteSongFilePathItem) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	unique := make([]DeleteSongFilePathItem, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if seen[item.Hash] {
			continue
		}
		seen[item.Hash] = true
		unique = append(unique, item)
	}
	matched := make([]string, 0, len(unique))
	err := d.WithTx(ctx, func(tx *sql.Tx) error {
		current := make(map[string]*string, len(unique))
		const chunkSize = 200
		for start := 0; start < len(unique); start += chunkSize {
			chunk := unique[start:min(start+chunkSize, len(unique))]
			args := make([]any, len(chunk))
			for i, item := range chunk {
				args[i] = item.Hash
			}
			rows, err := tx.QueryContext(ctx, `SELECT hash, file_path FROM songs WHERE hash IN (`+sqlPlaceholders(len(chunk))+`)`, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var hash string
				var filePath *string
				if err := rows.Scan(&hash, &filePath); err != nil {
					rows.Close()
					return err
				}
				current[hash] = filePath
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
		}
		for _, item := range unique {
			filePath, ok := current[item.Hash]
			if ok && sameOptionalString(filePath, item.FilePath) {
				matched = append(matched, item.Hash)
			}
		}
		if len(matched) == 0 {
			return nil
		}
		return deleteSongHashesTx(ctx, tx, matched)
	})
	if err != nil {
		return nil, err
	}
	return matched, nil
}

func (d *DB) DeleteSongRows(ctx context.Context, hashes []string) error {
	if len(hashes) == 0 {
		return nil
	}
	unique := uniqueStrings(hashes)
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		return deleteSongHashesTx(ctx, tx, unique)
	})
}

func (d *DB) DeleteSongRowsBatch(ctx context.Context, items []DeleteSongRowItem) error {
	if len(items) == 0 {
		return nil
	}
	hashes := make([]string, 0, len(items))
	excluded := make([]DeleteSongRowItem, 0)
	for _, item := range items {
		hashes = append(hashes, item.Hash)
		if item.ExcludedMediaPath != "" {
			excluded = append(excluded, item)
		}
	}
	unique := uniqueStrings(hashes)
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		const chunkSize = 200
		for start := 0; start < len(excluded); start += chunkSize {
			chunk := excluded[start:min(start+chunkSize, len(excluded))]
			values := strings.TrimSuffix(strings.Repeat("(?,?),", len(chunk)), ",")
			args := make([]any, 0, len(chunk)*2)
			for _, item := range chunk {
				args = append(args, deletedMediaMetaPrefix+item.ExcludedMediaPath, item.Hash)
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO library_meta(key,value) VALUES `+values, args...); err != nil {
				return err
			}
		}
		return deleteSongHashesTx(ctx, tx, unique)
	})
}
