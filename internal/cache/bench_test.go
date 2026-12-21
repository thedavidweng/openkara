package cache

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func benchmarkDB(tb testing.TB) *DB {
	tb.Helper()
	db, err := Open(filepath.Join(tb.TempDir(), LibraryDatabaseFilename))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	return db
}

func seedBenchmarkSongs(tb testing.TB, db *DB, count int) []string {
	tb.Helper()
	hashes := make([]string, count)
	items := make([]ImportBatchItem, count)
	for i := 0; i < count; i++ {
		hash := fmt.Sprintf("song-%05d", i)
		title := fmt.Sprintf("Benchmark Song %05d", i)
		hashes[i] = hash
		items[i] = ImportBatchItem{Song: &model.Song{Hash: hash, Title: &title, DurationMS: 1000, ImportedAt: int64(i + 1)}}
	}
	for _, err := range db.BatchImportSongs(context.Background(), items) {
		if err != nil {
			tb.Fatal(err)
		}
	}
	return hashes
}

func BenchmarkAddSongsToPlaylist_500(b *testing.B) {
	ctx := context.Background()
	db := benchmarkDB(b)
	hashes := seedBenchmarkSongs(b, db, 500)
	playlist, err := db.CreatePlaylist(ctx, "benchmark")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := db.ExecContext(ctx, `DELETE FROM playlist_songs WHERE playlist_id=?`, playlist.ID); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := db.AddSongsToPlaylist(ctx, playlist.ID, hashes); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkListSongs_20000(b *testing.B) {
	ctx := context.Background()
	db := benchmarkDB(b)
	seedBenchmarkSongs(b, db, 20000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		songs, err := db.ListSongs(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(songs) != 20000 {
			b.Fatalf("got %d songs", len(songs))
		}
	}
}
