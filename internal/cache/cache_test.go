package cache

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "openkara.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func sp(s string) *string { return &s }

func song(hash, title string) *model.Song {
	return &model.Song{Hash: hash, FilePath: sp("media/" + hash + ".mp3"), Title: sp(title), Artist: sp("Artist " + title), Album: sp("Album"), DurationMS: 1234, ImportedAt: time.Now().Unix(), OriginalExt: sp("mp3"), AudioSourceKind: model.AudioSourceOriginal}
}

func TestOpenMigrateIdempotentAndSongCRUD(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "openkara.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("second migration: %v", err)
	}
	if err := db.UpsertSong(ctx, song("abc", "Hello World")); err != nil {
		t.Fatal(err)
	}
	again := song("abc", "Hello Again")
	if err := db.UpsertSong(ctx, again); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSong(ctx, "abc")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if *got.Title != "Hello Again" {
		t.Fatalf("upsert did not replace title: %+v", got)
	}
	matches, err := db.ListSongTitleArtists(ctx)
	if err != nil || len(matches) != 1 || matches[0].Hash != "abc" || matches[0].Title == nil || *matches[0].Title != "Hello Again" {
		t.Fatalf("title/artist matches: %v %#v", err, matches)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatalf("reopen migrated database: %v", err)
	}
	defer db.Close()
	songs, err := db.ListSongs(ctx)
	if err != nil || len(songs) != 1 {
		t.Fatalf("list: %v %#v", err, songs)
	}
}

func TestLegacyNotNullSongSchemaRebuildKeepsArtworkColumns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "openkara.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE songs (hash TEXT PRIMARY KEY, file_path TEXT NOT NULL, title TEXT, artist TEXT, album TEXT, duration_ms INTEGER, cover_art BLOB, imported_at INTEGER NOT NULL);
	INSERT INTO songs(hash,file_path,imported_at) VALUES('legacy','media/legacy.mp3',1);`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, column := range []string{"audio_source_kind", "artwork_thumb_path", "artwork_preview_path"} {
		exists, _, err := db.columnInfo(ctx, "songs", column)
		if err != nil || !exists {
			t.Fatalf("column %s exists=%v err=%v", column, exists, err)
		}
	}
	_, notNull, err := db.columnInfo(ctx, "songs", "file_path")
	if err != nil || notNull {
		t.Fatalf("file_path constraint not removed: notNull=%v err=%v", notNull, err)
	}
	got, err := db.GetSong(ctx, "legacy")
	if err != nil || got == nil || got.FilePath == nil || *got.FilePath != "media/legacy.mp3" {
		t.Fatalf("legacy row %#v %v", got, err)
	}
}

func TestPlaylistAndRotation(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	if err := db.UpsertSong(ctx, song("p1", "One")); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, song("p2", "Two")); err != nil {
		t.Fatal(err)
	}
	p, err := db.CreatePlaylist(ctx, "Party")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddSongsToPlaylist(ctx, p.ID, []string{"p1", "p2", "p1"}); err != nil {
		t.Fatal(err)
	}
	tracks, err := db.PlaylistSongs(ctx, p.ID)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("tracks: %v %#v", err, tracks)
	}
	if tracks[0].SongHash != "p1" || tracks[1].SongHash != "p2" {
		t.Fatalf("wrong ordering: %#v", tracks)
	}
	playlists, err := db.ListPlaylists(ctx)
	if err != nil || len(playlists) != 1 || playlists[0].SongCount != 2 {
		t.Fatalf("playlists: %v %#v", err, playlists)
	}
	name := "Singer"
	if err := db.SetPlaylistSongSinger(ctx, p.ID, "p1", &name); err != nil {
		t.Fatal(err)
	}
	tracks, _ = db.PlaylistSongs(ctx, p.ID)
	if tracks[0].Singer == nil || *tracks[0].Singer != name {
		t.Fatalf("singer not assigned: %#v", tracks[0])
	}
	if err := db.RenamePlaylist(ctx, p.ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if err := db.RemoveSongsFromPlaylist(ctx, p.ID, []string{"p2"}); err != nil {
		t.Fatal(err)
	}
	tracks, _ = db.PlaylistSongs(ctx, p.ID)
	if len(tracks) != 1 || tracks[0].SongHash != "p1" {
		t.Fatalf("batch removal: %#v", tracks)
	}
	playlists, _ = db.ListPlaylists(ctx)
	if playlists[0].Name != "Renamed" {
		t.Fatalf("rename did not persist: %#v", playlists[0])
	}
	if err := db.SetRotationState(ctx, model.RotationState{SingerNames: []string{"a", "b"}, Mode: model.RotationRoundRobin, Active: true}); err != nil {
		t.Fatal(err)
	}
	st, err := db.AdvanceRotation(ctx)
	if err != nil || st.CurrentIndex != 1 {
		t.Fatalf("advance rotation: %v %#v", err, st)
	}
	st, err = db.RotationState(ctx)
	if err != nil || len(st.SingerNames) != 2 || st.CurrentIndex != 1 {
		t.Fatalf("rotation: %v %#v", err, st)
	}
	if err := db.DeletePlaylist(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if playlists, err := db.ListPlaylists(ctx); err != nil || len(playlists) != 0 {
		t.Fatalf("delete playlist: %v %#v", err, playlists)
	}
}

func TestLyricsAndStems(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	if err := db.UpsertSong(ctx, song("l", "Lyrics")); err != nil {
		t.Fatal(err)
	}
	checked := time.Now().Unix()
	entry := LyricsCacheEntry{SongHash: "l", LRC: "[00:01.00]hi", Source: "embedded", FetchedAt: checked, WordTimedCheckedAt: &checked}
	if err := db.UpsertLyrics(ctx, entry); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetLyrics(ctx, "l")
	if err != nil || got == nil || got.LRC != entry.LRC || got.WordTimedCheckedAt == nil {
		t.Fatalf("lyrics: %v %#v", err, got)
	}
	stem := StemCacheEntry{SongHash: "l", DrumsPath: sp("d"), BassPath: sp("b"), OtherPath: sp("o")}
	if err := db.UpsertStems(ctx, stem); err != nil {
		t.Fatalf("stems: %v %#v", err, stem)
	}
	gotStem, err := db.GetStems(ctx, "l")
	if err != nil || gotStem == nil || gotStem.DrumsPath == nil {
		t.Fatalf("get stems: %v %#v", err, gotStem)
	}
}

func TestLegacySongsTableRebuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE songs(
		hash TEXT PRIMARY KEY, file_path TEXT NOT NULL, title TEXT, artist TEXT,
		album TEXT, duration_ms INTEGER, cover_art BLOB, imported_at INTEGER NOT NULL
	); INSERT INTO songs VALUES('h','media/h.mp3','title',NULL,NULL,0,NULL,1);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var notNull int
	if err := db.QueryRow(`SELECT "notnull" FROM pragma_table_info('songs') WHERE name='file_path'`).Scan(&notNull); err != nil {
		t.Fatal(err)
	}
	if notNull != 0 {
		t.Fatal("legacy NOT NULL constraint survived rebuild")
	}
	var title sql.NullString
	if err := db.QueryRow(`SELECT title FROM songs WHERE hash='h'`).Scan(&title); err != nil || !title.Valid {
		t.Fatalf("legacy row lost: %v %#v", err, title)
	}
	var userVersion int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatal(err)
	}
	if userVersion != currentSchemaVersion {
		t.Fatalf("migrated user_version = %d", userVersion)
	}
}

func TestMigrateDropsSongFTSObjects(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "openkara.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, song("fts-song", "Earfquake")); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `CREATE VIRTUAL TABLE songs_fts USING fts5(title,artist,album,file_path,content='songs',content_rowid='rowid');
		CREATE TRIGGER songs_ai AFTER INSERT ON songs BEGIN INSERT INTO songs_fts(rowid,title,artist,album,file_path) VALUES (new.rowid,new.title,new.artist,new.album,new.file_path); END;
		CREATE TRIGGER songs_ad AFTER DELETE ON songs BEGIN INSERT INTO songs_fts(songs_fts,rowid,title,artist,album,file_path) VALUES ('delete',old.rowid,old.title,old.artist,old.album,old.file_path); END;
		CREATE TRIGGER songs_au AFTER UPDATE ON songs BEGIN INSERT INTO songs_fts(songs_fts,rowid,title,artist,album,file_path) VALUES ('delete',old.rowid,old.title,old.artist,old.album,old.file_path); INSERT INTO songs_fts(rowid,title,artist,album,file_path) VALUES (new.rowid,new.title,new.artist,new.album,new.file_path); END;
		PRAGMA user_version = 8`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var objects int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('songs_fts','songs_ai','songs_ad','songs_au') OR name LIKE 'songs_fts\_%' ESCAPE '\'`).Scan(&objects); err != nil {
		t.Fatal(err)
	}
	if objects != 0 {
		t.Fatalf("FTS objects remaining after migration: %d", objects)
	}
	if err := db.UpsertSong(ctx, song("after-drop", "After Drop")); err != nil {
		t.Fatalf("song write after trigger removal: %v", err)
	}
}

func TestListSongsHydratesNullDurationAsZero(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	_, err := db.ExecContext(ctx, `INSERT INTO songs (hash, file_path, title, duration_ms, imported_at, audio_source_kind)
		VALUES ('null-duration', 'media/null-duration.mp3', 'Untitled', NULL, 1, 'original')`)
	if err != nil {
		t.Fatal(err)
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1 || songs[0].DurationMS != 0 {
		t.Fatalf("null duration should hydrate as zero: %#v", songs)
	}
}

func TestBatchImportSongsKeepsPerSongFailuresIsolated(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	errs := db.BatchImportSongs(ctx, []ImportBatchItem{
		{Song: song("batch-ok-1", "First")},
		{},
		{Song: song("batch-ok-2", "Second")},
	})
	if len(errs) != 3 || errs[0] != nil || errs[1] == nil || errs[2] != nil {
		t.Fatalf("per-song errors %#v", errs)
	}
	for _, hash := range []string{"batch-ok-1", "batch-ok-2"} {
		got, err := db.GetSong(ctx, hash)
		if err != nil || got == nil {
			t.Fatalf("successful song %q was not persisted: %v %#v", hash, err, got)
		}
	}
}

func TestBatchUpsertLyrics(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	for _, hash := range []string{"lyrics-a", "lyrics-b"} {
		if err := db.UpsertSong(ctx, song(hash, hash)); err != nil {
			t.Fatal(err)
		}
	}
	entries := []LyricsCacheEntry{
		{SongHash: "lyrics-a", LRC: "[00:01.00]a", Source: "sidecar", FetchedAt: 10},
		{SongHash: "lyrics-b", LRC: "[00:02.00]b", Source: "sidecar_ttml", FetchedAt: 11},
	}
	if err := db.BatchUpsertLyrics(ctx, entries); err != nil {
		t.Fatal(err)
	}
	entries[0].LRC = "[00:03.00]updated"
	if err := db.BatchUpsertLyrics(ctx, []LyricsCacheEntry{entries[0], {SongHash: entries[0].SongHash, LRC: "[00:04.00]last", Source: entries[0].Source, FetchedAt: entries[0].FetchedAt}}); err != nil {
		t.Fatal(err)
	}
	entries[0].LRC = "[00:04.00]last"
	got, err := db.GetLyrics(ctx, "lyrics-a")
	if err != nil || got == nil || got.LRC != entries[0].LRC {
		t.Fatalf("batch lyrics update: %v %#v", err, got)
	}
	got, err = db.GetLyrics(ctx, "lyrics-b")
	if err != nil || got == nil || got.Source != "sidecar_ttml" {
		t.Fatalf("batch lyrics insert: %v %#v", err, got)
	}
}

func TestUpdateSongsFieldsAreAtomic(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	for _, hash := range []string{"batch-a", "batch-b"} {
		if err := db.UpsertSong(ctx, song(hash, hash)); err != nil {
			t.Fatal(err)
		}
	}
	n, err := db.UpdateSongsInstrumental(ctx, []string{"batch-a", "batch-b"}, true)
	if err != nil || n != 2 {
		t.Fatalf("batch instrumental update n=%d err=%v", n, err)
	}
	for _, hash := range []string{"batch-a", "batch-b"} {
		got, err := db.GetSong(ctx, hash)
		if err != nil || got == nil || !got.Instrumental {
			t.Fatalf("instrumental not updated for %s: %v %#v", hash, err, got)
		}
	}
	if _, err := db.UpdateSongsInstrumental(ctx, []string{"batch-a", "missing", "batch-b"}, false); err != sql.ErrNoRows {
		t.Fatalf("missing song error = %v", err)
	}
	got, err := db.GetSong(ctx, "batch-a")
	if err != nil || got == nil || !got.Instrumental {
		t.Fatalf("missing song update was not atomic: %v %#v", err, got)
	}
}

func TestMigrationTurnsTheOldLanguageIntoTheUsersChoice(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "library.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for hash, language := range map[string]any{"a": "cantonese", "b": "ja", "c": nil} {
		if _, err := db.Exec(`INSERT INTO songs(hash,imported_at,language) VALUES(?,1,?)`, hash, language); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`DROP TABLE song_languages; PRAGMA user_version=10`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for hash, want := range map[string][]string{"a": {"yue"}, "b": {"ja"}, "c": nil} {
		song, err := db.GetSong(ctx, hash)
		if err != nil || !slices.Equal(song.Languages, want) || song.LanguagesChosen != (want != nil) {
			t.Fatalf("%s: %v chosen=%v err=%v, want %v", hash, song.Languages, song.LanguagesChosen, err, want)
		}
	}
}

func TestSongLanguagesPreferTheUserThenTheMostExactOrigin(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.UpsertSong(ctx, &model.Song{Hash: "a"}); err != nil {
		t.Fatal(err)
	}
	check := func(chosen bool, want ...string) {
		t.Helper()
		song, err := db.GetSong(ctx, "a")
		if err != nil || !slices.Equal(song.Languages, want) || song.LanguagesChosen != chosen {
			t.Fatalf("languages = %v chosen=%v err=%v, want %v", song.Languages, song.LanguagesChosen, err, want)
		}
	}
	for origin, languages := range map[string][]string{LanguagesFromLyrics: {"zh", "en"}, LanguagesFromSource: {"yue"}} {
		if err := SetSongLanguages(ctx, db, "a", origin, languages); err != nil {
			t.Fatal(err)
		}
	}
	check(false, "yue", "en")
	if n, err := db.ChooseSongLanguages(ctx, "a", []string{"ja", "zh"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	// Importing the same file again must keep the choice.
	if err := db.UpsertSong(ctx, &model.Song{Hash: "a"}); err != nil {
		t.Fatal(err)
	}
	check(true, "ja", "zh")
	if _, err := db.ChooseSongLanguages(ctx, "a", nil); err != nil {
		t.Fatal(err)
	}
	check(false, "yue", "en")
}

func TestCoverArtMigrationRetriesInterruptedVacuum(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.setCoverArtVacuumPending(ctx, true); err != nil {
		t.Fatal(err)
	}
	exported := false
	changed, err := db.MigrateCoverArtOut(ctx, func([]byte) (*string, *string, error) {
		exported = true
		return nil, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("pending vacuum was not retried")
	}
	if exported {
		t.Fatal("cover export ran for a database with no legacy blobs")
	}
	pending, err := db.coverArtVacuumPending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending {
		t.Fatal("vacuum completion marker remains")
	}
}

func TestSchema7WithoutBlobsIsStillCompacted(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "library.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA auto_vacuum = NONE; VACUUM; PRAGMA user_version = 7;
		CREATE TABLE filler(data BLOB); INSERT INTO filler VALUES (zeroblob(100000)); DROP TABLE filler`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var freeBefore int
	if err := db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freeBefore); err != nil {
		t.Fatal(err)
	}
	if freeBefore == 0 {
		t.Fatal("fixture did not create free pages")
	}
	changed, err := db.MigrateCoverArtOut(ctx, func([]byte) (*string, *string, error) {
		t.Fatal("unexpected cover export")
		return nil, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("schema 7 database without blobs was not compacted")
	}
	var autoVacuum, version int
	if err := db.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	var freeAfter int
	if err := db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freeAfter); err != nil {
		t.Fatal(err)
	}
	if autoVacuum != 1 || version != currentSchemaVersion || freeAfter != 0 {
		t.Fatalf("auto_vacuum=%d user_version=%d freelist=%d", autoVacuum, version, freeAfter)
	}
}

func explainQueryPlan(t *testing.T, db *DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %q: %v", query, err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(details, "\n")
}

func TestAssetPathReferenceQueriesUseSecondaryIndexes(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	thumb, preview, cdg := "artwork/aa/thumb.jpg", "artwork/aa/preview.jpg", "media-g/song.cdg"
	s := song("indexed-song", "Indexed")
	s.CdgPath = &cdg
	if err := db.UpsertSong(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ReplaceArtworkPaths(ctx, s.Hash, &thumb, &preview); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		query string
		args  []any
	}{
		{
			name:  "CountArtworkPathReferences",
			query: `SELECT COUNT(*) FROM songs WHERE artwork_thumb_path=? OR artwork_preview_path=?`,
			args:  []any{thumb, thumb},
		},
		{
			name:  "CountCDGPathReferences",
			query: `SELECT COUNT(*) FROM songs WHERE cdg_path=?`,
			args:  []any{cdg},
		},
		{
			name:  "ReferencedArtworkPaths",
			query: `SELECT artwork_thumb_path FROM songs WHERE artwork_thumb_path IN (?,?) UNION SELECT artwork_preview_path FROM songs WHERE artwork_preview_path IN (?,?)`,
			args:  []any{thumb, preview, thumb, preview},
		},
		{
			name:  "ReferencedCDGPaths",
			query: `SELECT DISTINCT cdg_path FROM songs WHERE cdg_path IN (?)`,
			args:  []any{cdg},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := explainQueryPlan(t, db, tc.query, tc.args...)
			if strings.Contains(plan, "SCAN songs") {
				t.Fatalf("%s performed full table scan:\n%s", tc.name, plan)
			}
			if !strings.Contains(plan, "SEARCH songs USING") || !strings.Contains(plan, "INDEX") {
				t.Fatalf("%s did not use index lookup:\n%s", tc.name, plan)
			}
		})
	}
}

func TestSchema8UpgradeCreatesSecondaryIndexesWithoutBreakingMigrateCoverArtOut(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "schema8.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing schema-8 database created before secondary indexes were added.
	for _, idx := range []string{"idx_songs_artwork_thumb_path", "idx_songs_artwork_preview_path", "idx_songs_cdg_path"} {
		if _, err := db.ExecContext(ctx, `DROP INDEX IF EXISTS `+idx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `PRAGMA user_version = 8`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	var idxCount int
	if err := reopened.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_songs_artwork_thumb_path','idx_songs_artwork_preview_path','idx_songs_cdg_path')`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 3 {
		t.Fatalf("secondary index count = %d, want 3", idxCount)
	}
	var version int
	if err := reopened.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != currentSchemaVersion {
		t.Fatalf("user_version = %d, want %d", version, currentSchemaVersion)
	}
	changed, err := reopened.MigrateCoverArtOut(ctx, func([]byte) (*string, *string, error) {
		t.Fatal("unexpected cover export on schema-8 upgrade")
		return nil, nil, nil
	})
	if err != nil || changed {
		t.Fatalf("MigrateCoverArtOut changed=%v err=%v", changed, err)
	}
	plan := explainQueryPlan(t, reopened, `SELECT COUNT(*) FROM songs WHERE cdg_path=?`, "media-g/a.cdg")
	if strings.Contains(plan, "SCAN songs") || !strings.Contains(plan, "INDEX") {
		t.Fatalf("upgraded schema-8 query plan did not use index:\n%s", plan)
	}
}

func TestBatchSongLookupAndDeletionAcrossChunkBoundaries(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	const total = 240
	items := make([]ImportBatchItem, total)
	hashes := make([]string, total)
	for i := 0; i < total; i++ {
		h := fmt.Sprintf("song-%03d", i)
		hashes[i] = h
		s := song(h, fmt.Sprintf("Title %03d", i))
		cdg := fmt.Sprintf("media-g/%s.cdg", h)
		thumb := fmt.Sprintf("artwork/aa/thumb_%03d.jpg", i)
		preview := fmt.Sprintf("artwork/aa/preview_%03d.jpg", i)
		s.CdgPath = &cdg
		s.ArtworkThumbPath = &thumb
		s.ArtworkPreviewPath = preview
		items[i] = ImportBatchItem{
			Song:   s,
			Lyrics: &LyricsCacheEntry{SongHash: h, LRC: "[00:01.00]hi", Source: "sidecar", FetchedAt: 1},
		}
	}
	for _, err := range db.BatchImportSongs(ctx, items) {
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 10; i++ {
		if err := db.UpsertStems(ctx, StemCacheEntry{SongHash: hashes[i], VocalsPath: "stems/v.wav", AccompPath: "stems/a.wav", SeparatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}

	gotSongs, err := db.GetSongsByHash(ctx, append(append([]string(nil), hashes...), "missing", hashes[0]))
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSongs) != total {
		t.Fatalf("GetSongsByHash returned %d songs, want %d", len(gotSongs), total)
	}
	gotStems, err := db.GetStemsBySongHashes(ctx, hashes)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotStems) != 10 {
		t.Fatalf("GetStemsBySongHashes returned %d stems, want 10", len(gotStems))
	}

	deleteBatch := make([]DeleteSongRowItem, 210)
	for i := 0; i < 210; i++ {
		item := DeleteSongRowItem{Hash: hashes[i]}
		if i < 5 {
			item.ExcludedMediaPath = "media/" + hashes[i] + ".mp3"
		}
		deleteBatch[i] = item
	}
	if err := db.DeleteSongRowsBatch(ctx, deleteBatch); err != nil {
		t.Fatal(err)
	}

	remaining, err := db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != total-210 {
		t.Fatalf("remaining songs = %d, want %d", len(remaining), total-210)
	}
	for i := 0; i < 5; i++ {
		gotHash, err := db.DeletedMediaHash(ctx, "media/"+hashes[i]+".mp3")
		if err != nil || gotHash != hashes[i] {
			t.Fatalf("DeletedMediaHash(%d) = %q, %v", i, gotHash, err)
		}
	}
	refArt, err := db.ReferencedArtworkPaths(ctx, []string{"artwork/aa/thumb_000.jpg", "artwork/aa/thumb_220.jpg", "artwork/aa/preview_225.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if refArt["artwork/aa/thumb_000.jpg"] || !refArt["artwork/aa/thumb_220.jpg"] || !refArt["artwork/aa/preview_225.jpg"] {
		t.Fatalf("unexpected ReferencedArtworkPaths: %#v", refArt)
	}
	refCDG, err := db.ReferencedCDGPaths(ctx, []string{"media-g/song-000.cdg", "media-g/song-220.cdg"})
	if err != nil {
		t.Fatal(err)
	}
	if refCDG["media-g/song-000.cdg"] || !refCDG["media-g/song-220.cdg"] {
		t.Fatalf("unexpected ReferencedCDGPaths: %#v", refCDG)
	}
}

func TestDeleteSongRowsIfFilePathsSkipsRepairedRows(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	for _, hash := range []string{"unchanged", "repaired"} {
		if err := db.UpsertSong(ctx, song(hash, hash)); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertStems(ctx, StemCacheEntry{SongHash: hash, VocalsPath: "stems/v.wav", AccompPath: "stems/a.wav", SeparatedAt: 1}); err != nil {
			t.Fatal(err)
		}
		if err := db.BatchUpsertLyrics(ctx, []LyricsCacheEntry{{SongHash: hash, LRC: "[00:01.00]hi", Source: "sidecar", FetchedAt: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpdateSongFilePath(ctx, "repaired", "media/repaired-new-location.mp3"); err != nil {
		t.Fatal(err)
	}

	deleted, err := db.DeleteSongRowsIfFilePaths(ctx, []DeleteSongFilePathItem{
		{Hash: "unchanged", FilePath: sp("media/unchanged.mp3")},
		{Hash: "repaired", FilePath: sp("media/repaired.mp3")},
		{Hash: "missing", FilePath: sp("media/missing.mp3")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 1 || deleted[0] != "unchanged" {
		t.Fatalf("deleted %v, want [unchanged]", deleted)
	}
	if got, err := db.GetSong(ctx, "unchanged"); err != nil || got != nil {
		t.Fatalf("unchanged row %#v, %v", got, err)
	}
	got, err := db.GetSong(ctx, "repaired")
	if err != nil || got == nil || got.FilePath == nil || *got.FilePath != "media/repaired-new-location.mp3" {
		t.Fatalf("repaired row %#v, %v", got, err)
	}
	if stems, err := db.GetStems(ctx, "repaired"); err != nil || stems == nil {
		t.Fatalf("repaired stems %#v, %v", stems, err)
	}
	if lyrics, err := db.GetLyrics(ctx, "repaired"); err != nil || lyrics == nil {
		t.Fatalf("repaired lyrics %#v, %v", lyrics, err)
	}
}

func TestListSongManagedAssetsNewestFirst(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	thumb := "artwork/ab/thumb.jpg"
	preview := "artwork/ab/preview.jpg"
	cdg := "media-g/s1.cdg"
	s1 := &model.Song{
		Hash:               "s1",
		FilePath:           sp("media/s1.wav"),
		CdgPath:            &cdg,
		AudioSourceKind:    model.AudioSourceOriginal,
		ImportedAt:         10,
		ArtworkThumbPath:   &thumb,
		ArtworkPreviewPath: preview,
	}
	s2 := &model.Song{
		Hash:            "s2",
		FilePath:        sp("media/s2.wav"),
		AudioSourceKind: model.AudioSourceOriginalRemote,
		ImportedAt:      20,
	}
	if errs := db.BatchImportSongs(ctx, []ImportBatchItem{{Song: s1}, {Song: s2}}); len(errs) != 2 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("BatchImportSongs errs = %v", errs)
	}

	got, err := db.ListSongManagedAssets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("ListSongManagedAssets len = %d, want 2", len(got))
	}
	if got[0].Hash != "s2" || got[1].Hash != "s1" {
		t.Fatalf("order = %s, %s, want newest first", got[0].Hash, got[1].Hash)
	}
	byHash := make(map[string]model.Song, len(got))
	for _, s := range got {
		byHash[s.Hash] = s
	}
	g1 := byHash["s1"]
	if g1.FilePath == nil || *g1.FilePath != "media/s1.wav" ||
		g1.CdgPath == nil || *g1.CdgPath != cdg ||
		g1.ArtworkThumbPath == nil || *g1.ArtworkThumbPath != thumb ||
		g1.ArtworkPreviewPath != preview ||
		g1.AudioSourceKind != model.AudioSourceOriginal {
		t.Fatalf("unexpected s1 managed assets: %+v", g1)
	}
	g2 := byHash["s2"]
	if g2.FilePath == nil || *g2.FilePath != "media/s2.wav" ||
		g2.AudioSourceKind != model.AudioSourceOriginalRemote ||
		g2.ArtworkThumbPath != nil || g2.ArtworkPreviewPath != "" {
		t.Fatalf("unexpected s2 managed assets: %+v", g2)
	}
}

func TestMigrationAddsLyricsCandidatesAndReopensLookups(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "openkara.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"line", "none"} {
		if err := db.UpsertSong(ctx, song(hash, hash)); err != nil {
			t.Fatal(err)
		}
	}
	reopen := func(prepare string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, prepare); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if db, err = Open(path); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { db.Close() }()
	reopen(`DROP TABLE lyrics_candidates; ALTER TABLE lyrics DROP COLUMN pinned;
		INSERT INTO lyrics(song_hash,lrc,source,fetched_at,word_timed_checked_at) VALUES('line','[00:01.00]a','lrclib',1,5),('none','','absent',1,NULL);
		PRAGMA user_version = 9`)
	entry, err := db.GetLyrics(ctx, "line")
	if err != nil || entry == nil || entry.LRC != "[00:01.00]a" || entry.WordTimedCheckedAt != nil || entry.Pinned {
		t.Fatalf("line lyrics after migration = %+v err=%v", entry, err)
	}
	if entry, err := db.GetLyrics(ctx, "none"); err != nil || entry != nil {
		t.Fatalf("missing-lyrics mark survived: %+v err=%v", entry, err)
	}

	// An older version that opens the shared library lowers user_version.
	reopen(`UPDATE lyrics SET word_timed_checked_at=7; PRAGMA user_version = 9`)
	if entry, err := db.GetLyrics(ctx, "line"); err != nil || entry.WordTimedCheckedAt == nil {
		t.Fatalf("the reset ran twice: %+v err=%v", entry, err)
	}
	if err := db.UpsertLyricsCandidate(ctx, LyricsCandidate{SongHash: "none", Source: "amll", LRC: "x", Timing: "word"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM songs WHERE hash='none'`); err != nil {
		t.Fatal(err)
	}
	if left, err := db.LyricsCandidates(ctx, "none"); err != nil || len(left) != 0 {
		t.Fatalf("candidates of a deleted song = %+v err=%v", left, err)
	}
}

func TestOpenWaitsForALockedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openkara.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// SQLite locks the file like this while its last connection closes.
	locker, err := sql.Open("sqlite", SQLiteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	locker.SetMaxOpenConns(1)
	if _, err := locker.Exec(`PRAGMA locking_mode = EXCLUSIVE; BEGIN EXCLUSIVE; COMMIT;`); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = locker.Close() })
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLanguageScanIndexCreatedAndIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "openkara.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	hasIndex := func(d *DB) bool {
		t.Helper()
		var n int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_songs_language_tag_unread'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !hasIndex(db) {
		_ = db.Close()
		t.Fatal("idx_songs_language_tag_unread missing on fresh Open")
	}
	if _, err := db.ExecContext(ctx, `DROP INDEX idx_songs_language_tag_unread`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if hasIndex(db) {
		_ = db.Close()
		t.Fatal("failed to drop idx_songs_language_tag_unread")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if !hasIndex(db) {
		t.Fatal("idx_songs_language_tag_unread not recreated on schema-v11 reopen")
	}
}

func TestFinishLanguageScansBatchedAndPendingLanguageScan(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	for _, h := range []string{"s1", "s2", "s3"} {
		if err := db.UpsertSong(ctx, song(h, h)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertLyrics(ctx, LyricsCacheEntry{SongHash: "s1", LRC: "[00:01.00]hello", Source: "manual", FetchedAt: 10}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.PendingLanguageScan(ctx, "missing"); err != nil || ok {
		t.Fatalf("missing PendingLanguageScan = ok:%v err:%v, want false, nil", ok, err)
	}
	scan1, ok, err := db.PendingLanguageScan(ctx, "s1")
	if err != nil || !ok || scan1.Hash != "s1" || !scan1.NewLyrics || scan1.TagRead {
		t.Fatalf("PendingLanguageScan(s1) = %+v ok=%v err=%v", scan1, ok, err)
	}
	scan2, ok, err := db.PendingLanguageScan(ctx, "s2")
	if err != nil || !ok || scan2.Hash != "s2" || scan2.NewLyrics || scan2.TagRead {
		t.Fatalf("PendingLanguageScan(s2) = %+v ok=%v err=%v", scan2, ok, err)
	}
	scan1.TagRead = true
	scan2.TagRead = true
	if err := db.FinishLanguageScans(ctx, []LanguageScanResult{
		{Scan: scan1, Tag: []string{"ja"}, Lyrics: []string{"en"}},
		{Scan: scan2, Tag: []string{"ko"}, Lyrics: nil},
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.PendingLanguageScan(ctx, "s1"); err != nil || ok {
		t.Fatalf("s1 still pending after FinishLanguageScans: ok=%v err=%v", ok, err)
	}
	if _, ok, err := db.PendingLanguageScan(ctx, "s2"); err != nil || ok {
		t.Fatalf("s2 still pending after FinishLanguageScans: ok=%v err=%v", ok, err)
	}
	g1, err := db.GetSong(ctx, "s1")
	if err != nil || !slices.Equal(g1.Languages, []string{"ja", "en"}) {
		t.Fatalf("s1 languages = %v err=%v, want [ja en]", g1.Languages, err)
	}
	g2, err := db.GetSong(ctx, "s2")
	if err != nil || !slices.Equal(g2.Languages, []string{"ko"}) {
		t.Fatalf("s2 languages = %v err=%v, want [ko]", g2.Languages, err)
	}
	// Single-item wrapper FinishLanguageScan remains compatible.
	scan3, ok, err := db.PendingLanguageScan(ctx, "s3")
	if err != nil || !ok {
		t.Fatalf("PendingLanguageScan(s3) = ok:%v err:%v", ok, err)
	}
	scan3.TagRead = true
	if err := db.FinishLanguageScan(ctx, scan3, []string{"zh"}, nil); err != nil {
		t.Fatal(err)
	}
	g3, err := db.GetSong(ctx, "s3")
	if err != nil || !slices.Equal(g3.Languages, []string{"zh"}) {
		t.Fatalf("s3 languages = %v err=%v, want [zh]", g3.Languages, err)
	}
}

func TestLanguageScanDirtyTrackingAndExternalDataVersion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "openkara.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	assertClean := func(want bool, msg string) {
		t.Helper()
		got, err := db.LanguageScanClean(ctx)
		if err != nil {
			t.Fatalf("%s: LanguageScanClean err = %v", msg, err)
		}
		if got != want {
			t.Fatalf("%s: LanguageScanClean = %v, want %v", msg, got, want)
		}
	}
	markClean := func() {
		t.Helper()
		tok, err := db.BeginLanguageScanCheck(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.MarkLanguageScanClean(ctx, tok); err != nil {
			t.Fatal(err)
		}
	}

	assertClean(false, "initial state")
	markClean()
	assertClean(true, "after MarkLanguageScanClean")

	// FinishLanguageScans must not dirty the scan state.
	if err := db.FinishLanguageScans(ctx, []LanguageScanResult{{
		Scan: LanguageScan{Hash: "nonexistent", TagRead: true},
	}}); err != nil {
		t.Fatal(err)
	}
	assertClean(true, "after FinishLanguageScans")

	// Mutations via UpsertSong, UpsertLyrics, BatchImportSongs, BatchUpsertLyrics, WithTx dirty the state.
	if err := db.UpsertSong(ctx, song("a", "A")); err != nil {
		t.Fatal(err)
	}
	assertClean(false, "after UpsertSong")

	markClean()
	if err := db.UpsertLyrics(ctx, LyricsCacheEntry{SongHash: "a", LRC: "[00:01.00]x", Source: "manual", FetchedAt: 1}); err != nil {
		t.Fatal(err)
	}
	assertClean(false, "after UpsertLyrics")

	markClean()
	if errs := db.BatchImportSongs(ctx, []ImportBatchItem{{Song: song("b", "B")}}); len(errs) != 1 || errs[0] != nil {
		t.Fatalf("BatchImportSongs errs = %v", errs)
	}
	assertClean(false, "after BatchImportSongs")

	markClean()
	if err := db.BatchUpsertLyrics(ctx, []LyricsCacheEntry{{SongHash: "b", LRC: "[00:01.00]y", Source: "manual", FetchedAt: 2}}); err != nil {
		t.Fatal(err)
	}
	assertClean(false, "after BatchUpsertLyrics")

	// Concurrent mutation between BeginLanguageScanCheck and MarkLanguageScanClean prevents marking clean.
	tok, err := db.BeginLanguageScanCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, song("c", "C")); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkLanguageScanClean(ctx, tok); err != nil {
		t.Fatal(err)
	}
	assertClean(false, "after concurrent mutation during scan")

	// External connection write changes PRAGMA data_version and invalidates clean state.
	markClean()
	assertClean(true, "before external write")
	ext, err := sql.Open("sqlite", SQLiteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	ext.SetMaxOpenConns(1)
	_, extErr := ext.ExecContext(ctx, `INSERT INTO songs(hash,file_path,imported_at) VALUES('ext','media/ext.mp3',1)`)
	closeErr := ext.Close()
	if extErr != nil {
		t.Fatal(extErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	assertClean(false, "after external connection write")
}
