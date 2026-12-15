package cache

import (
	"context"
	"database/sql"
	"path/filepath"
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
	if userVersion != 8 {
		t.Fatalf("migrated user_version = %d", userVersion)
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
	language := "zh"
	if _, err := db.UpdateSongsLanguage(ctx, []string{"batch-a", "batch-b"}, &language); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetSong(ctx, "batch-b")
	if err != nil || got == nil || got.Language == nil || *got.Language != language {
		t.Fatalf("language not updated: %v %#v", err, got)
	}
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
	if autoVacuum != 1 || version != 8 || freeAfter != 0 {
		t.Fatalf("auto_vacuum=%d user_version=%d freelist=%d", autoVacuum, version, freeAfter)
	}
}
