package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type sqlImportLibrary struct {
	dbPath string
	songs  []model.Song
}

func (f *sqlImportLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	var out model.ImportSongsResult
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return out, err
		}
		hash := hashBytes(data)
		db, err := cache.Open(f.dbPath)
		if err != nil {
			return out, err
		}
		_, err = db.ExecContext(ctx, `INSERT OR REPLACE INTO songs(hash,file_path,title,artist,album,duration_ms,imported_at,original_ext) VALUES(?,?,?,?,?,?,?,?)`, hash, "media/"+hash+".bin", nil, nil, nil, 0, 1, "bin")
		_ = db.Close()
		if err != nil {
			return out, err
		}
		song := model.Song{Hash: hash}
		f.songs = append(f.songs, song)
		out.Imported = append(out.Imported, song)
		out.ImportedPaths = append(out.ImportedPaths, path)
	}
	return out, nil
}

func (f *sqlImportLibrary) ListSongs(ctx context.Context) ([]model.Song, error) { return f.songs, nil }

func closeLibraryDatabasesForTest(service *Service) {
	service.libraryDBMu.Lock()
	defer service.libraryDBMu.Unlock()
	for path, handle := range service.libraryDBs {
		_ = handle.db.Close()
		delete(service.libraryDBs, path)
	}
}

func TestReplacePreservesPlaylistAndManualLyrics(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(root, "media", "oldhash.bin")
	if err := os.WriteFile(oldPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, cache.LibraryDatabaseFilename)
	db, err := cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO songs(hash,file_path,title,artist,album,duration_ms,imported_at,original_ext) VALUES('oldhash','media/oldhash.bin','Old title','Old artist','Old album',1000,1,'bin')`,
		`INSERT INTO playlists(id,name,created_at,updated_at,sort_order) VALUES('pl','Keep',1,1,0)`,
		`INSERT INTO playlist_songs(playlist_id,song_hash,added_at,sort_order) VALUES('pl','oldhash',1,0)`,
		`INSERT INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at) VALUES('oldhash','[00:01.00]manual','manual',0,1)`,
		`INSERT INTO streaming_track_identities(source,remote_track_id,song_hash) VALUES('fixture','1','oldhash')`,
	} {
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "library-local"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: root}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("new"))
	}))
	defer media.Close()
	source := &fakeSource{handlers: map[string]func(any) (any, error){
		"tracks.get": func(any) (any, error) {
			return map[string]any{"items": []map[string]any{{"id": "1", "title": "Incoming", "artists": []string{"Artist"}}}}, nil
		},
		"media.resolve": func(any) (any, error) {
			return map[string]any{"kind": "media", "media": map[string]any{"url": media.URL, "file_extension": "bin"}}, nil
		},
	}}
	service, err := New(Options{DataRoot: t.TempDir(), Source: source, Library: &sqlImportLibrary{dbPath: dbPath}, Config: cfg, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLibraryDatabasesForTest(service)
	progress, err := service.ImportTracks(ctx, "fixture", []string{"1"})
	if err != nil || progress.Status != model.StreamingImportAwaitingDecision {
		t.Fatalf("expected conflict %+v err=%v", progress, err)
	}
	status, err := service.CurrentImportStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ResolveImportConflict(ctx, "fixture", status.JobID, true); err != nil {
		t.Fatal(err)
	}
	newHash := hashBytes([]byte("new"))
	db, err = cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(1) FROM playlist_songs WHERE playlist_id='pl' AND song_hash=?`, newHash).Scan(&count); err != nil || count != 1 {
		t.Fatalf("playlist membership not migrated count=%d err=%v", count, err)
	}
	var lyric, lyricSource string
	if err := db.QueryRow(`SELECT lrc,source FROM lyrics WHERE song_hash=?`, newHash).Scan(&lyric, &lyricSource); err != nil || lyric != "[00:01.00]manual" || lyricSource != "manual" {
		t.Fatalf("manual lyrics not preserved %q %q err=%v", lyric, lyricSource, err)
	}
	if err := db.QueryRow(`SELECT COUNT(1) FROM songs WHERE hash='oldhash'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old song row remains count=%d err=%v", count, err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old media file was not removed: %v", err)
	}
	var stamped string
	if err := db.QueryRow(`SELECT song_hash FROM streaming_track_identities WHERE source='fixture' AND remote_track_id='1'`).Scan(&stamped); err != nil || stamped != newHash {
		t.Fatalf("identity not restamped %q err=%v", stamped, err)
	}
	var title string
	if err := db.QueryRow(`SELECT COALESCE(title,'') FROM songs WHERE hash=?`, newHash).Scan(&title); err != nil || title != "Incoming" {
		t.Fatalf("source metadata not applied %q err=%v", title, err)
	}
}

func TestImportPlaylistCreatesOriginStampedLocalPlaylist(t *testing.T) {
	service, _, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()
	root := t.TempDir()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "library-local"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: root}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, cache.LibraryDatabaseFilename)
	service.config = cfg
	service.library = &sqlImportLibrary{dbPath: dbPath}
	defer closeLibraryDatabasesForTest(service)
	progress, err := service.ImportPlaylist(ctx, "fixture", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if progress.PlaylistID == nil || *progress.PlaylistID == "p1" {
		t.Fatalf("local playlist id missing or remote id leaked: %+v", progress.PlaylistID)
	}
	db, err := cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var stamped, name string
	if err := db.QueryRow(`SELECT playlist_id,(SELECT name FROM playlists WHERE id=playlist_id) FROM playlist_origin_stamps WHERE source='fixture' AND remote_playlist_id='p1'`).Scan(&stamped, &name); err != nil {
		t.Fatal(err)
	}
	if stamped != *progress.PlaylistID || name != "Playlist" {
		t.Fatalf("bad origin-stamped playlist %q %q want %q", stamped, name, *progress.PlaylistID)
	}
	var members int
	if err := db.QueryRow(`SELECT COUNT(1) FROM playlist_songs WHERE playlist_id=?`, stamped).Scan(&members); err != nil || members != 1 {
		t.Fatalf("bad playlist membership count=%d err=%v", members, err)
	}
}

func TestCancelledPlaylistImportKeepsCommittedSongMembership(t *testing.T) {
	coverStarted := make(chan struct{})
	var once sync.Once
	media := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.bin":
			_, _ = w.Write([]byte("media-data"))
		case "/cover.png":
			once.Do(func() { close(coverStarted) })
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	})
	service, _, _, mediaServer := catalogFixture(t, media)
	defer mediaServer.Close()
	ctx := context.Background()
	root := t.TempDir()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "library-local"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: root}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, cache.LibraryDatabaseFilename)
	service.config = cfg
	service.library = &sqlImportLibrary{dbPath: dbPath}
	defer closeLibraryDatabasesForTest(service)

	type importResult struct {
		progress model.StreamingImportProgress
		err      error
	}
	finished := make(chan importResult, 1)
	go func() {
		progress, err := service.ImportPlaylist(ctx, "fixture", "p1")
		finished <- importResult{progress: progress, err: err}
	}()
	select {
	case <-coverStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("artwork fetch did not start")
	}
	var jobID string
	service.mu.Lock()
	for id := range service.jobs {
		jobID = id
	}
	service.mu.Unlock()
	if jobID == "" {
		t.Fatal("import job not found")
	}
	if err := service.CancelImport(ctx, "fixture", jobID); err != nil {
		t.Fatal(err)
	}

	select {
	case result := <-finished:
		if result.err != nil {
			t.Fatalf("ImportPlaylist returned error after cancellation: %v", result.err)
		}
		if result.progress.Status != model.StreamingImportCompleted {
			t.Fatalf("import status after cancellation = %v", result.progress.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled artwork fetch left import active")
	}

	db, err := cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var songs, members int
	if err := db.QueryRow(`SELECT COUNT(1) FROM songs`).Scan(&songs); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(1) FROM playlist_songs WHERE playlist_id IN (SELECT playlist_id FROM playlist_origin_stamps WHERE source='fixture' AND remote_playlist_id='p1')`).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != songs {
		t.Fatalf("committed song missing from cancelled playlist import: songs=%d members=%d", songs, members)
	}
}
