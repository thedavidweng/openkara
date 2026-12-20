package catalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	librarylib "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestTracksFromBatchHydratesImportedIdentities(t *testing.T) {
	ctx := context.Background()
	service, db := benchmarkCatalogService(t, 3)
	for i := 0; i < 2; i++ {
		if _, err := db.ExecContext(ctx, `INSERT INTO streaming_track_identities(source,remote_track_id,song_hash) VALUES(?,?,?)`, "bench", fmt.Sprintf("remote-%d", i), fmt.Sprintf("song-%05d", i)); err != nil {
			t.Fatal(err)
		}
	}
	raw := []pluginTrack{
		{ID: "remote-0", Title: "One", Artists: []string{"Artist"}},
		{ID: "remote-1", Title: "Two", Artists: []string{"Artist"}},
		{ID: "remote-2", Title: "Three", Artists: []string{"Artist"}},
	}
	tracks, err := service.tracksFrom(ctx, "bench", raw)
	if err != nil {
		t.Fatal(err)
	}
	if tracks[0].LibrarySongID == nil || *tracks[0].LibrarySongID != "song-00000" {
		t.Fatalf("first identity %#v", tracks[0].LibrarySongID)
	}
	if tracks[1].LibrarySongID == nil || *tracks[1].LibrarySongID != "song-00001" {
		t.Fatalf("second identity %#v", tracks[1].LibrarySongID)
	}
	if tracks[2].LibrarySongID != nil {
		t.Fatalf("unexpected identity %#v", tracks[2].LibrarySongID)
	}
}

func TestFindSongUsesOpenLibraryDatabase(t *testing.T) {
	service, _ := benchmarkCatalogService(t, 4)
	service.library = &benchmarkTrackLibrary{}
	song, err := service.findSong(context.Background(), "song-00003")
	if err != nil {
		t.Fatal(err)
	}
	if song.Hash != "song-00003" {
		t.Fatalf("wrong song %q", song.Hash)
	}
}

func TestTracksFromDoesNotHydrateDeletedSongFromMemory(t *testing.T) {
	ctx := context.Background()
	service, db := benchmarkCatalogService(t, 1)
	service.storeImportedSongID(ctx, db, "bench", "remote-0", "song-00000", "sha")
	if err := db.DeleteSongRows(ctx, []string{"song-00000"}); err != nil {
		t.Fatal(err)
	}
	tracks, err := service.tracksFrom(ctx, "bench", []pluginTrack{{ID: "remote-0", Title: "One", Artists: []string{"Artist"}}})
	if err != nil {
		t.Fatal(err)
	}
	if tracks[0].LibrarySongID != nil {
		t.Fatalf("deleted song was hydrated from memory: %#v", tracks[0].LibrarySongID)
	}
}

func TestFindSongUsesReopenedLibraryDatabase(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	libraryRoot := filepath.Join(root, "library")
	if _, err := librarylib.CreateRoot(libraryRoot); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "replacement-library"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: libraryRoot}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	librarySvc, err := librarylib.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = librarySvc.Close() })
	if err := librarySvc.OpenActive(); err != nil {
		t.Fatal(err)
	}
	db, _, err := librarySvc.ActiveLibraryDatabase()
	if err != nil {
		t.Fatal(err)
	}
	title := "Removed"
	song := &model.Song{Hash: "removed-song", Title: &title, DurationMS: 1000, ImportedAt: 1}
	if errs := db.BatchImportSongs(ctx, []cache.ImportBatchItem{{Song: song}}); errs[0] != nil {
		t.Fatal(errs[0])
	}
	service, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{handlers: map[string]func(any) (any, error){}}, Library: librarySvc, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if _, err := service.findSong(ctx, "removed-song"); err != nil {
		t.Fatal(err)
	}

	librarySvc.CloseActive()
	databasePath := filepath.Join(libraryRoot, cache.LibraryDatabaseFilename)
	replacementPath := filepath.Join(t.TempDir(), cache.LibraryDatabaseFilename)
	replacement, err := cache.Open(replacementPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := replacement.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(databasePath + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := os.Rename(replacementPath, databasePath); err != nil {
		t.Fatal(err)
	}
	if err := librarySvc.OpenActive(); err != nil {
		t.Fatal(err)
	}
	if _, err := service.findSong(ctx, "removed-song"); err == nil {
		t.Fatal("replaced database still returned the removed song")
	}
}

func TestFinishImportedTrackReportsPlaylistWriteFailure(t *testing.T) {
	ctx := context.Background()
	service, db := benchmarkCatalogService(t, 1)
	if _, err := db.ExecContext(ctx, `DROP TABLE playlist_songs`); err != nil {
		t.Fatal(err)
	}
	remotePlaylistID := "remote-playlist"
	job := &importJob{
		sourceID:         "bench",
		remotePlaylistID: &remotePlaylistID,
		playlistName:     "Playlist",
		states:           map[string]model.StreamingImportTrackState{"remote-0": stateKind("queued")},
	}
	track := model.StreamingTrack{SourceID: "bench", RemoteTrackID: "remote-0", Title: "One", Artist: "Artist"}
	cont, err := service.finishImportedTrack(ctx, job, track, "song-00000", "sha")
	if err != nil {
		t.Fatalf("playlist write failure stopped the import: %v", err)
	}
	if !cont {
		t.Fatal("track processing should continue after reporting the failure")
	}
	if got := job.states["remote-0"].Kind; got != "failed" {
		t.Fatalf("track state %q, want failed", got)
	}
	if len(job.failures) != 1 || job.failures[0].Reason != model.StreamingImportFailureImportFailed {
		t.Fatalf("recorded failures %#v", job.failures)
	}
}
