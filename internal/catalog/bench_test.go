package catalog

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

func BenchmarkImportPlaylist_25Tracks(b *testing.B) {
	const trackCount = 25
	wavs := make([][]byte, trackCount)
	for i := 0; i < trackCount; i++ {
		wavs[i] = makeTestWAVBytes(i + 1)
	}
	coverPNG := makeTestPNGBytes()

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/audio/"):
			idxStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/audio/"), ".wav")
			idx, _ := strconv.Atoi(idxStr)
			time.Sleep(15 * time.Millisecond)
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wavs[idx])
		case strings.HasPrefix(r.URL.Path, "/cover/"):
			time.Sleep(10 * time.Millisecond)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(coverPNG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	tracks := make([]map[string]any, trackCount)
	for i := 0; i < trackCount; i++ {
		tracks[i] = map[string]any{
			"id":          fmt.Sprintf("b-%02d", i),
			"title":       fmt.Sprintf("Bench Track %02d", i),
			"artists":     []string{"Bench Artist"},
			"album":       "Bench Album",
			"duration_ms": 1000,
			"artwork":     map[string]any{"url": fmt.Sprintf("%s/cover/%d.png", mediaServer.URL, i)},
		}
	}

	source := &concurrentFakeSource{handlers: map[string]func(context.Context, any) (any, error){
		"playlist.tracks": func(ctx context.Context, params any) (any, error) {
			return map[string]any{
				"playlist":    map[string]any{"id": "p-bench", "name": "Bench Playlist", "track_count": trackCount},
				"items":       tracks,
				"next_cursor": nil,
			}, nil
		},
		"tracks.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
		},
		"media.resolve": func(ctx context.Context, params any) (any, error) {
			time.Sleep(10 * time.Millisecond)
			m, _ := params.(map[string]any)
			id, _ := m["track_id"].(string)
			idx, _ := strconv.Atoi(strings.TrimPrefix(id, "b-"))
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            fmt.Sprintf("%s/audio/%d.wav", mediaServer.URL, idx),
					"headers":        map[string]string{},
					"file_extension": "wav",
				},
			}, nil
		},
		"lyrics.get": func(ctx context.Context, params any) (any, error) {
			time.Sleep(10 * time.Millisecond)
			return map[string]any{
				"lyrics": map[string]any{
					"format": "lrc",
					"text":   "[00:01.00]Bench lyric line",
				},
			}, nil
		},
	}}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		libSvc, cfg, _ := newRealLibraryForCatalogTest(b)
		service, err := New(Options{
			DataRoot:          b.TempDir(),
			Source:            source,
			Host:              fakeHost{sources: []model.StreamingSource{{SourceID: "bench", Enabled: true, State: model.SourceReady}}},
			Library:           libSvc,
			Config:            cfg,
			AllowLoopbackHTTP: true,
		})
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		progress, err := service.ImportPlaylist(context.Background(), "bench", "p-bench")
		b.StopTimer()
		_ = service.Close()
		if err != nil {
			b.Fatal(err)
		}
		if len(progress.ImportedSongIDs) != trackCount {
			b.Fatalf("imported %d tracks, want %d", len(progress.ImportedSongIDs), trackCount)
		}
	}
}
