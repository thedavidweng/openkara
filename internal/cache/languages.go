package cache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/thedavidweng/openkara/internal/songlang"
)

// The origins of a song's languages. The user's choice replaces the others.
const (
	languagesFromUser   = "user"
	LanguagesFromSource = "source"
	LanguagesFromTag    = "tag"
	LanguagesFromLyrics = "lyrics"
)

const languageTagUnreadIndexSQL = `CREATE INDEX IF NOT EXISTS idx_songs_language_tag_unread ON songs(hash) WHERE language_tag_read = 0;`

func (d *DB) ensureLanguageScanIndex(ctx context.Context) error {
	if _, err := d.ExecContext(ctx, languageTagUnreadIndexSQL); err != nil {
		return fmt.Errorf("create language scan index: %w", err)
	}
	return nil
}

func (d *DB) ensureLanguageScanIndexIfMissing(ctx context.Context) error {
	var count int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_songs_language_tag_unread'`).Scan(&count)
	if err != nil {
		return err
	}
	if count == 1 {
		return nil
	}
	return d.ensureLanguageScanIndex(ctx)
}

// addSongLanguages carries over the one language that songs.language could hold.
// That column stays for older versions that share the library.
func (d *DB) addSongLanguages(ctx context.Context) error {
	for _, ddl := range []string{
		`ALTER TABLE songs ADD COLUMN language_tag_read INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE songs ADD COLUMN language_lyrics TEXT`,
	} {
		if err := d.addColumn(ctx, ddl); err != nil {
			return err
		}
	}
	if err := d.ensureLanguageScanIndex(ctx); err != nil {
		return err
	}
	var tables int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='song_languages'`).Scan(&tables); err != nil || tables != 0 {
		return err
	}
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE song_languages (song_hash TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE, origin TEXT NOT NULL, language TEXT NOT NULL, position INTEGER NOT NULL, PRIMARY KEY (song_hash, origin, language)) WITHOUT ROWID`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT hash,language FROM songs WHERE COALESCE(language,'')<>''`)
		if err != nil {
			return err
		}
		chosen := map[string]string{}
		for rows.Next() {
			var hash, language string
			if err := rows.Scan(&hash, &language); err != nil {
				rows.Close()
				return err
			}
			chosen[hash] = language
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for hash, language := range chosen {
			if err := SetSongLanguages(ctx, tx, hash, languagesFromUser, songlang.Parse(language)); err != nil {
				return err
			}
		}
		return nil
	})
}

type executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// SetSongLanguages replaces what one origin says. It does nothing for a song
// that is no longer in the library.
func SetSongLanguages(ctx context.Context, tx executor, hash, origin string, languages []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM song_languages WHERE song_hash=? AND origin=?`, hash, origin); err != nil {
		return err
	}
	for i, language := range languages {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO song_languages(song_hash,origin,language,position) SELECT hash,?,?,? FROM songs WHERE hash=?`, origin, language, i, hash); err != nil {
			return err
		}
	}
	return nil
}

// ChooseSongLanguages stores the user's choice, and in songs.language the
// closest value that an older version understands.
func (d *DB) ChooseSongLanguages(ctx context.Context, hash string, languages []string) (count int64, err error) {
	var legacy any
	if id := songlang.Romanizer(languages); id != "" {
		legacy = id
	}
	err = d.WithTx(ctx, func(tx *sql.Tx) error {
		if count, err = affected(tx.ExecContext(ctx, `UPDATE songs SET language=? WHERE hash=?`, legacy, hash)); err != nil {
			return err
		}
		return SetSongLanguages(ctx, tx, hash, languagesFromUser, languages)
	})
	return count, err
}

func mergeLanguages(joined string) (languages []string, chosen bool) {
	found := map[string][]string{}
	for _, entry := range strings.Split(joined, ",") {
		origin, language, _ := strings.Cut(entry, ":")
		found[origin] = append(found[origin], language)
	}
	if user := found[languagesFromUser]; len(user) > 0 {
		return user, true
	}
	return songlang.Merge(found[LanguagesFromSource], found[LanguagesFromTag], found[LanguagesFromLyrics]), false
}

// LanguageScan is a song whose file tag or current lyrics were not read for
// languages yet.
type LanguageScan struct {
	Hash     string
	FilePath string
	TagRead  bool
	Lyrics   string
	// NewLyrics is false when only the file tag was not read yet.
	NewLyrics bool
	// LyricsKey identifies the lyrics that were read; nil without lyrics.
	LyricsKey *string
}

// lyricsKey includes the length because a change of source within one second
// keeps fetched_at.
const lyricsKey = `l.fetched_at||':'||length(l.lrc)`

// LanguageScanResult is the outcome of scanning one song's file tag and lyrics.
type LanguageScanResult struct {
	Scan   LanguageScan
	Tag    []string
	Lyrics []string
}

// LanguageScanToken snapshots the local mutation generation and SQLite
// data_version before a full language scan starts.
type LanguageScanToken struct {
	gen         uint64
	dataVersion int64
}

func (d *DB) dataVersion(ctx context.Context) (int64, error) {
	var version int64
	if err := d.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&version); err != nil {
		return 0, err
	}
	return version, nil
}

// MarkLanguageScanDirty marks the database as needing a language scan check.
func (d *DB) MarkLanguageScanDirty() {
	d.languageScanMu.Lock()
	d.languageScanClean = false
	d.languageScanGen++
	d.languageScanMu.Unlock()
}

// LanguageScanClean reports whether a full language scan already completed with
// no skipped unread files and neither this handle nor another connection has
// written to the database since.
func (d *DB) LanguageScanClean(ctx context.Context) (bool, error) {
	d.languageScanMu.Lock()
	clean := d.languageScanClean
	savedVersion := d.languageScanDataVersion
	d.languageScanMu.Unlock()
	if !clean {
		return false, nil
	}
	version, err := d.dataVersion(ctx)
	if err != nil {
		return false, err
	}
	if version != savedVersion {
		d.MarkLanguageScanDirty()
		return false, nil
	}
	return true, nil
}

// BeginLanguageScanCheck captures the current mutation generation and SQLite
// data_version so MarkLanguageScanClean can verify nothing changed mid-scan.
func (d *DB) BeginLanguageScanCheck(ctx context.Context) (LanguageScanToken, error) {
	d.languageScanMu.Lock()
	gen := d.languageScanGen
	d.languageScanMu.Unlock()
	version, err := d.dataVersion(ctx)
	if err != nil {
		return LanguageScanToken{}, err
	}
	return LanguageScanToken{gen: gen, dataVersion: version}, nil
}

// MarkLanguageScanClean records that no pending language scans remain, unless
// this handle or another connection wrote to the database since token was taken.
func (d *DB) MarkLanguageScanClean(ctx context.Context, token LanguageScanToken) error {
	version, err := d.dataVersion(ctx)
	if err != nil {
		return err
	}
	d.languageScanMu.Lock()
	defer d.languageScanMu.Unlock()
	if d.languageScanGen != token.gen || version != token.dataVersion {
		return nil
	}
	d.languageScanClean = true
	d.languageScanDataVersion = version
	return nil
}

// PendingLanguageScan returns the song if its file tag or current lyrics were
// not read for languages yet.
func (d *DB) PendingLanguageScan(ctx context.Context, hash string) (LanguageScan, bool, error) {
	var scan LanguageScan
	err := d.QueryRowContext(ctx, `SELECT s.hash,COALESCE(s.file_path,''),s.language_tag_read,COALESCE(l.lrc,''),`+lyricsKey+`,`+lyricsKey+` IS NOT s.language_lyrics FROM songs s LEFT JOIN lyrics l ON l.song_hash=s.hash
		WHERE s.hash=? AND (s.language_tag_read=0 OR `+lyricsKey+` IS NOT s.language_lyrics)`, hash).Scan(
		&scan.Hash, &scan.FilePath, &scan.TagRead, &scan.Lyrics, &scan.LyricsKey, &scan.NewLyrics,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LanguageScan{}, false, nil
	}
	if err != nil {
		return LanguageScan{}, false, err
	}
	return scan, true, nil
}

// PendingLanguageScans pages through the songs by hash.
func (d *DB) PendingLanguageScans(ctx context.Context, after string, limit int) ([]LanguageScan, error) {
	rows, err := d.QueryContext(ctx, `SELECT s.hash,COALESCE(s.file_path,''),s.language_tag_read,COALESCE(l.lrc,''),`+lyricsKey+`,`+lyricsKey+` IS NOT s.language_lyrics FROM songs s LEFT JOIN lyrics l ON l.song_hash=s.hash
		WHERE s.hash>? AND (s.language_tag_read=0 OR `+lyricsKey+` IS NOT s.language_lyrics) ORDER BY s.hash LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LanguageScan
	for rows.Next() {
		var scan LanguageScan
		if err := rows.Scan(&scan.Hash, &scan.FilePath, &scan.TagRead, &scan.Lyrics, &scan.LyricsKey, &scan.NewLyrics); err != nil {
			return nil, err
		}
		out = append(out, scan)
	}
	return out, rows.Err()
}

// FinishLanguageScans stores a batch of language scan results in a single
// transaction. It is not a change by the user, so it does not mark the library
// as changed or dirty the language scan state.
func (d *DB) FinishLanguageScans(ctx context.Context, results []LanguageScanResult) error {
	if len(results) == 0 {
		return nil
	}
	return d.withTx(ctx, func(tx *sql.Tx) error {
		for _, res := range results {
			if err := SetSongLanguages(ctx, tx, res.Scan.Hash, LanguagesFromLyrics, res.Lyrics); err != nil {
				return err
			}
			if res.Tag != nil {
				if err := SetSongLanguages(ctx, tx, res.Scan.Hash, LanguagesFromTag, res.Tag); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE songs SET language_tag_read=?,language_lyrics=? WHERE hash=?`, res.Scan.TagRead, res.Scan.LyricsKey, res.Scan.Hash); err != nil {
				return err
			}
		}
		return nil
	})
}

// FinishLanguageScan stores what was found. It is not a change by the user, so
// it does not mark the library as changed.
func (d *DB) FinishLanguageScan(ctx context.Context, scan LanguageScan, tag, lyrics []string) error {
	return d.FinishLanguageScans(ctx, []LanguageScanResult{{
		Scan:   scan,
		Tag:    tag,
		Lyrics: lyrics,
	}})
}
