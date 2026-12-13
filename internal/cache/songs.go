package cache

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

func nb(v []byte) any {
	if v == nil {
		return nil
	}
	return v
}

func songArgs(s *model.Song, withArtwork bool) []any {
	args := []any{s.Hash, s.FilePath, s.CdgPath, s.MediaGContainer, s.Instrumental,
		s.Language, string(s.AudioSourceKind), s.Title, s.Artist, s.Album,
		s.DurationMS, nb(s.CoverArt), s.ImportedAt, s.OriginalExt}
	if withArtwork {
		var preview *string
		if s.ArtworkPreviewPath != "" {
			preview = &s.ArtworkPreviewPath
		}
		args = append(args, s.ArtworkThumbPath, preview)
	}
	return args
}

const upsertSongSQL = `INSERT INTO songs (hash,file_path,cdg_path,media_g_container,instrumental,language,audio_source_kind,title,artist,album,duration_ms,cover_art,imported_at,original_ext) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(hash) DO UPDATE SET file_path=excluded.file_path,cdg_path=excluded.cdg_path,media_g_container=excluded.media_g_container,instrumental=excluded.instrumental,language=excluded.language,audio_source_kind=excluded.audio_source_kind,title=excluded.title,artist=excluded.artist,album=excluded.album,duration_ms=excluded.duration_ms,cover_art=excluded.cover_art,imported_at=excluded.imported_at,original_ext=excluded.original_ext`
const upsertImportSongSQL = `INSERT INTO songs (hash,file_path,cdg_path,media_g_container,instrumental,language,audio_source_kind,title,artist,album,duration_ms,cover_art,imported_at,original_ext,artwork_thumb_path,artwork_preview_path) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(hash) DO UPDATE SET file_path=excluded.file_path,cdg_path=excluded.cdg_path,media_g_container=excluded.media_g_container,instrumental=excluded.instrumental,language=excluded.language,audio_source_kind=excluded.audio_source_kind,title=excluded.title,artist=excluded.artist,album=excluded.album,duration_ms=excluded.duration_ms,cover_art=excluded.cover_art,imported_at=excluded.imported_at,original_ext=excluded.original_ext,artwork_thumb_path=excluded.artwork_thumb_path,artwork_preview_path=excluded.artwork_preview_path`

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

func qualifiedSongColumn(alias, column string) string {
	if alias == "" {
		return column
	}
	return alias + "." + column
}

func buildSongColumns(alias string, withBlob bool) string {
	columns := []string{"hash", "file_path", "cdg_path", "media_g_container", "instrumental", "language", "audio_source_kind", "title", "artist", "album", "duration_ms"}
	for i := range columns {
		columns[i] = qualifiedSongColumn(alias, columns[i])
	}
	cover := qualifiedSongColumn(alias, "cover_art")
	if !withBlob {
		cover = "CASE WHEN " + cover + " IS NOT NULL THEN 1 ELSE 0 END"
	}
	columns = append(columns, cover)
	for _, column := range []string{"imported_at", "original_ext", "artwork_thumb_path", "artwork_preview_path"} {
		columns = append(columns, qualifiedSongColumn(alias, column))
	}
	return strings.Join(columns, ", ")
}

var (
	songBlobColumns        = buildSongColumns("", true)
	songSummaryColumns     = buildSongColumns("", false)
	aliasedSongSummaryCols = buildSongColumns("s", false)
)

func scanSong(sc interface{ Scan(...any) error }, withBlob bool) (model.Song, error) {
	var s model.Song
	var kind string
	var preview *string
	var instrumental bool
	var duration sql.NullInt64
	var imported int64
	var blob []byte
	var has bool
	var err error
	if withBlob {
		err = sc.Scan(&s.Hash, &s.FilePath, &s.CdgPath, &s.MediaGContainer, &instrumental, &s.Language, &kind, &s.Title, &s.Artist, &s.Album, &duration, &blob, &imported, &s.OriginalExt, &s.ArtworkThumbPath, &preview)
	} else {
		err = sc.Scan(&s.Hash, &s.FilePath, &s.CdgPath, &s.MediaGContainer, &instrumental, &s.Language, &kind, &s.Title, &s.Artist, &s.Album, &duration, &has, &imported, &s.OriginalExt, &s.ArtworkThumbPath, &preview)
	}
	if err != nil {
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
	if withBlob {
		s.CoverArt = blob
		s.HasCoverArt = blob != nil
	} else {
		s.HasCoverArt = has
	}
	return s, nil
}

func (d *DB) querySongs(ctx context.Context, query string, withBlob bool, args ...any) ([]model.Song, error) {
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Song{}
	for rows.Next() {
		s, err := scanSong(rows, withBlob)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) ListSongs(ctx context.Context) ([]model.Song, error) {
	return d.querySongs(ctx, `SELECT `+songSummaryColumns+` FROM songs ORDER BY imported_at DESC, title COLLATE NOCASE ASC, hash ASC`, false)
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
	selectCols := aliasedSongSummaryCols
	if d.ftsAvailable {
		songs, err := d.querySongs(ctx, `SELECT `+selectCols+` FROM songs s
		INNER JOIN songs_fts fts ON fts.rowid = s.rowid WHERE songs_fts MATCH ?
		ORDER BY s.imported_at DESC, s.title COLLATE NOCASE ASC, s.hash ASC`, false, FTSQuery(query))
		if err == nil {
			return songs, nil
		}
	}
	like := `%` + strings.ToLower(query) + `%`
	return d.querySongs(ctx, `SELECT `+selectCols+` FROM songs s
	WHERE lower(COALESCE(s.title,'')) LIKE ? OR lower(COALESCE(s.artist,'')) LIKE ?
	   OR lower(COALESCE(s.album,'')) LIKE ? OR lower(COALESCE(s.file_path,'')) LIKE ?
	ORDER BY s.imported_at DESC, s.title COLLATE NOCASE ASC, s.hash ASC`, false, like, like, like, like)
}

func (d *DB) GetSong(ctx context.Context, hash string) (*model.Song, error) {
	songs, err := d.querySongs(ctx, `SELECT `+songBlobColumns+` FROM songs WHERE hash = ? LIMIT 1`, true, hash)
	if err != nil || len(songs) == 0 {
		return nil, err
	}
	return &songs[0], nil
}

func (d *DB) GetSongSummary(ctx context.Context, hash string) (*model.Song, error) {
	songs, err := d.querySongs(ctx, `SELECT `+songSummaryColumns+` FROM songs WHERE hash = ? LIMIT 1`, false, hash)
	if err != nil || len(songs) == 0 {
		return nil, err
	}
	return &songs[0], nil
}

type ArtworkRecord struct {
	CoverArt           []byte
	ArtworkThumbPath   *string
	ArtworkPreviewPath *string
}

func (d *DB) GetArtworkRecord(ctx context.Context, hash string) (*ArtworkRecord, error) {
	var blob []byte
	var thumb, preview *string
	err := d.QueryRowContext(ctx, `SELECT cover_art, artwork_thumb_path, artwork_preview_path FROM songs WHERE hash=?`, hash).Scan(&blob, &thumb, &preview)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ArtworkRecord{CoverArt: blob, ArtworkThumbPath: thumb, ArtworkPreviewPath: preview}, nil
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
func (d *DB) ReplaceCoverArtAndDerivatives(ctx context.Context, hash string, cover []byte, thumb, preview *string) (*string, *string, error) {
	var ot, op *string
	err := d.QueryRowContext(ctx, `SELECT artwork_thumb_path, artwork_preview_path FROM songs WHERE hash=?`, hash).Scan(&ot, &op)
	if err != nil && err != sql.ErrNoRows {
		return nil, nil, err
	}
	_, err = d.ExecContext(ctx, `UPDATE songs SET cover_art=?, artwork_thumb_path=?, artwork_preview_path=? WHERE hash=?`, nb(cover), thumb, preview, hash)
	return ot, op, err
}
func (d *DB) UpdateArtworkDerivativePathsIfCoverMatches(ctx context.Context, hash string, thumb, preview *string, expected []byte) (bool, error) {
	r, err := d.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?, artwork_preview_path=? WHERE hash=? AND cover_art=?`, thumb, preview, hash, expected)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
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

func (d *DB) DeleteSongRow(ctx context.Context, hash string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM stems WHERE song_hash=?`, hash); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, hash); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM songs WHERE hash=?`, hash)
	return err
}
