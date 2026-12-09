package cache

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

func ns(v *string) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}
func ps(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
func mg(v *model.MediaGContainer) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(*v), Valid: true}
}
func pmg(v sql.NullString) *model.MediaGContainer {
	if !v.Valid {
		return nil
	}
	s := model.MediaGContainer(v.String)
	return &s
}
func nb(v []byte) any {
	if v == nil {
		return nil
	}
	return v
}

func songArgs(s *model.Song, withArtwork bool) []any {
	args := []any{s.Hash, ns(s.FilePath), ns(s.CdgPath), mg(s.MediaGContainer), s.Instrumental,
		ns(s.Language), string(s.AudioSourceKind), ns(s.Title), ns(s.Artist), ns(s.Album),
		s.DurationMS, nb(s.CoverArt), s.ImportedAt, ns(s.OriginalExt)}
	if withArtwork {
		var preview *string
		if s.ArtworkPreviewPath != "" {
			preview = &s.ArtworkPreviewPath
		}
		args = append(args, ns(s.ArtworkThumbPath), ns(preview))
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

func (d *DB) BatchImportSongs(ctx context.Context, items []ImportBatchItem) error {
	if len(items) == 0 {
		return nil
	}
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		songStmt, err := tx.PrepareContext(ctx, upsertImportSongSQL)
		if err != nil {
			return err
		}
		defer songStmt.Close()
		lyricsStmt, err := tx.PrepareContext(ctx, `INSERT INTO lyrics (song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) VALUES (?,?,?,?,?,?) ON CONFLICT(song_hash) DO NOTHING`)
		if err != nil {
			return err
		}
		defer lyricsStmt.Close()
		hashes := make([]string, 0, len(items))
		for _, item := range items {
			song := item.Song
			if song == nil {
				return errors.New("batch import item is missing its song")
			}
			if _, err := songStmt.ExecContext(ctx, songArgs(song, true)...); err != nil {
				return err
			}
			if item.Lyrics != nil && strings.TrimSpace(item.Lyrics.LRC) != "" {
				var checked any
				if item.Lyrics.WordTimedCheckedAt != nil {
					checked = *item.Lyrics.WordTimedCheckedAt
				}
				if _, err := lyricsStmt.ExecContext(ctx, song.Hash, item.Lyrics.LRC, item.Lyrics.Source, item.Lyrics.OffsetMS, item.Lyrics.FetchedAt, checked); err != nil {
					return err
				}
			}
			hashes = append(hashes, song.Hash)
		}
		entry, err := NewRemotePublishOutboxEntry(hashes, false)
		if err != nil {
			return err
		}
		return upsertRemotePublishOutbox(ctx, tx, entry)
	})
}

const songColumns = `hash, file_path, cdg_path, media_g_container, instrumental, language,
	audio_source_kind, title, artist, album, duration_ms, cover_art, imported_at,
	original_ext, artwork_thumb_path, artwork_preview_path`

func scanSong(sc interface{ Scan(...any) error }, withBlob bool) (model.Song, error) {
	var s model.Song
	var fp, cdg, mgc, lang, title, artist, album, ext, thumb, preview sql.NullString
	var kind string
	var instrumental bool
	var duration sql.NullInt64
	var imported int64
	var blob []byte
	var has bool
	var err error
	if withBlob {
		err = sc.Scan(&s.Hash, &fp, &cdg, &mgc, &instrumental, &lang, &kind, &title, &artist, &album, &duration, &blob, &imported, &ext, &thumb, &preview)
	} else {
		err = sc.Scan(&s.Hash, &fp, &cdg, &mgc, &instrumental, &lang, &kind, &title, &artist, &album, &duration, &has, &imported, &ext, &thumb, &preview)
	}
	if err != nil {
		return s, err
	}
	s.FilePath, s.CdgPath, s.MediaGContainer = ps(fp), ps(cdg), pmg(mgc)
	s.Language, s.Title, s.Artist, s.Album = ps(lang), ps(title), ps(artist), ps(album)
	s.Instrumental, s.AudioSourceKind = instrumental, model.AudioSourceKind(kind)
	if duration.Valid {
		s.DurationMS = duration.Int64
	}
	s.ImportedAt, s.OriginalExt, s.ArtworkThumbPath = imported, ps(ext), ps(thumb)
	if preview.Valid {
		s.ArtworkPreviewPath = preview.String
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
	return d.querySongs(ctx, `SELECT hash, file_path, cdg_path, media_g_container, instrumental,
	language, audio_source_kind, title, artist, album, duration_ms,
	CASE WHEN cover_art IS NOT NULL THEN 1 ELSE 0 END, imported_at, original_ext, artwork_thumb_path, artwork_preview_path
	FROM songs ORDER BY imported_at DESC, title COLLATE NOCASE ASC, hash ASC`, false)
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
	CASE WHEN s.cover_art IS NOT NULL THEN 1 ELSE 0 END, s.imported_at, s.original_ext, s.artwork_thumb_path, s.artwork_preview_path`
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
	songs, err := d.querySongs(ctx, `SELECT `+songColumns+` FROM songs WHERE hash = ? LIMIT 1`, true, hash)
	if err != nil || len(songs) == 0 {
		return nil, err
	}
	return &songs[0], nil
}

func (d *DB) GetSongSummary(ctx context.Context, hash string) (*model.Song, error) {
	songs, err := d.querySongs(ctx, `SELECT hash, file_path, cdg_path, media_g_container, instrumental,
	language, audio_source_kind, title, artist, album, duration_ms,
	CASE WHEN cover_art IS NOT NULL THEN 1 ELSE 0 END, imported_at, original_ext, artwork_thumb_path, artwork_preview_path
	FROM songs WHERE hash = ? LIMIT 1`, false, hash)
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
	var thumb, preview sql.NullString
	err := d.QueryRowContext(ctx, `SELECT cover_art, artwork_thumb_path, artwork_preview_path FROM songs WHERE hash=?`, hash).Scan(&blob, &thumb, &preview)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ArtworkRecord{CoverArt: blob, ArtworkThumbPath: ps(thumb), ArtworkPreviewPath: ps(preview)}, nil
}

func (d *DB) UpdateSongTitleArtist(ctx context.Context, hash string, title, artist *string) error {
	_, err := d.ExecContext(ctx, `UPDATE songs SET title=?, artist=? WHERE hash=?`, ns(title), ns(artist), hash)
	return err
}
func (d *DB) UpdateSongInstrumental(ctx context.Context, hash string, instrumental bool) (int64, error) {
	r, err := d.ExecContext(ctx, `UPDATE songs SET instrumental=? WHERE hash=?`, instrumental, hash)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
func (d *DB) UpdateSongLanguage(ctx context.Context, hash string, language *string) (int64, error) {
	r, err := d.ExecContext(ctx, `UPDATE songs SET language=? WHERE hash=?`, ns(language), hash)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
func (d *DB) ReplaceCoverArtAndDerivatives(ctx context.Context, hash string, cover []byte, thumb, preview *string) (*string, *string, error) {
	var ot, op sql.NullString
	err := d.QueryRowContext(ctx, `SELECT artwork_thumb_path, artwork_preview_path FROM songs WHERE hash=?`, hash).Scan(&ot, &op)
	if err != nil && err != sql.ErrNoRows {
		return nil, nil, err
	}
	_, err = d.ExecContext(ctx, `UPDATE songs SET cover_art=?, artwork_thumb_path=?, artwork_preview_path=? WHERE hash=?`, nb(cover), ns(thumb), ns(preview), hash)
	return ps(ot), ps(op), err
}
func (d *DB) UpdateArtworkDerivativePaths(ctx context.Context, hash string, thumb, preview *string) error {
	_, err := d.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?, artwork_preview_path=? WHERE hash=?`, ns(thumb), ns(preview), hash)
	return err
}
func (d *DB) UpdateArtworkDerivativePathsIfCoverMatches(ctx context.Context, hash string, thumb, preview *string, expected []byte) (bool, error) {
	r, err := d.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?, artwork_preview_path=? WHERE hash=? AND cover_art=?`, ns(thumb), ns(preview), hash, expected)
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
func (d *DB) DeleteSongRow(ctx context.Context, hash string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM stems WHERE song_hash=?`, hash); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, hash); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM play_history WHERE song_hash=?`, hash); err != nil {
		// play_history existed only in old app-data databases; ignore a missing table.
		if !strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return err
		}
	}
	_, err := d.ExecContext(ctx, `DELETE FROM songs WHERE hash=?`, hash)
	return err
}
