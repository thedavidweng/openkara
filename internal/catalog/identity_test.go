package catalog

import (
	"context"
	"fmt"
	"testing"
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
