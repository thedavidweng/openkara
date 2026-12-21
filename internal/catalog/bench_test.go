package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type benchmarkTrackLibrary struct {
	songs []model.Song
}

func (l *benchmarkTrackLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	return model.ImportSongsResult{}, nil
}

func (l *benchmarkTrackLibrary) ListSongs(ctx context.Context) ([]model.Song, error) {
	return append([]model.Song(nil), l.songs...), nil
}

func benchmarkCatalogService(tb testing.TB, songCount int) (*Service, *cache.DB) {
	tb.Helper()
	ctx := context.Background()
	root := tb.TempDir()
	db, err := cache.Open(filepath.Join(root, cache.LibraryDatabaseFilename))
	if err != nil {
		tb.Fatal(err)
	}
	items := make([]cache.ImportBatchItem, songCount)
	songs := make([]model.Song, songCount)
	for i := 0; i < songCount; i++ {
		hash := fmt.Sprintf("song-%05d", i)
		title := fmt.Sprintf("Song %05d", i)
		song := &model.Song{Hash: hash, Title: &title, DurationMS: 1000, ImportedAt: int64(i + 1)}
		items[i] = cache.ImportBatchItem{Song: song}
		songs[i] = *song
	}
	for _, err := range db.BatchImportSongs(ctx, items) {
		if err != nil {
			tb.Fatal(err)
		}
	}
	cfg, err := config.Open(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	libraryID := "benchmark-library"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: root}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		tb.Fatal(err)
	}
	source := &fakeSource{handlers: map[string]func(any) (any, error){}}
	service, err := New(Options{DataRoot: tb.TempDir(), Source: source, Library: &benchmarkTrackLibrary{songs: songs}, Config: cfg})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = service.Close()
		_ = db.Close()
	})
	return service, db
}

func BenchmarkTracksFrom_200Imported(b *testing.B) {
	ctx := context.Background()
	service, db := benchmarkCatalogService(b, 200)
	for i := 0; i < 200; i++ {
		if _, err := db.ExecContext(ctx, `INSERT INTO streaming_track_identities(source,remote_track_id,song_hash) VALUES(?,?,?)`, "bench", fmt.Sprintf("remote-%03d", i), fmt.Sprintf("song-%05d", i)); err != nil {
			b.Fatal(err)
		}
	}
	raw := make([]pluginTrack, 200)
	for i := range raw {
		title := fmt.Sprintf("Song %03d", i)
		raw[i] = pluginTrack{ID: fmt.Sprintf("remote-%03d", i), Title: title, Artists: []string{"Artist"}}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tracks, err := service.tracksFrom(ctx, "bench", raw)
		if err != nil {
			b.Fatal(err)
		}
		if tracks[199].LibrarySongID == nil {
			b.Fatal("missing imported identity")
		}
	}
}

func BenchmarkFindSong_5000(b *testing.B) {
	ctx := context.Background()
	service, _ := benchmarkCatalogService(b, 5000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		song, err := service.findSong(ctx, "song-04999")
		if err != nil {
			b.Fatal(err)
		}
		if song.Hash != "song-04999" {
			b.Fatalf("wrong song %q", song.Hash)
		}
	}
}
