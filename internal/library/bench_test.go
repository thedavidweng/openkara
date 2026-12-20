package library

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func makeCoverJPEG(tb testing.TB, size int) []byte {
	tb.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 255 / size), G: uint8(y * 255 / size), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

func makeSmallWAV(tb testing.TB, path string, seed byte) {
	tb.Helper()
	const frames = 4410
	dataBytes := uint32(frames * 4)
	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataBytes)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 2)
	binary.LittleEndian.PutUint32(buf[24:28], 44100)
	binary.LittleEndian.PutUint32(buf[28:32], 44100*4)
	binary.LittleEndian.PutUint16(buf[32:34], 4)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataBytes)
	buf[44] = seed
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		tb.Fatal(err)
	}
}

func BenchmarkArtworkDerivatives_1000px(b *testing.B) {
	cover := makeCoverJPEG(b, 1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		root, err := CreateRoot(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		if _, err := GenerateArtworkDerivatives(root, cover); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDBOpen(b *testing.B) {
	dir := b.TempDir()
	dbPath := filepath.Join(dir, "openkara.db")
	db, err := cache.Open(dbPath)
	if err != nil {
		b.Fatal(err)
	}
	_ = db.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d, err := cache.Open(dbPath)
		if err != nil {
			b.Fatal(err)
		}
		_ = d.Close()
	}
}

func BenchmarkImportSongs_20Files(b *testing.B) {
	srcDir := b.TempDir()
	paths := make([]string, 20)
	for i := range paths {
		p := filepath.Join(srcDir, fmt.Sprintf("track-%02d.wav", i))
		makeSmallWAV(b, p, byte(i+1))
		paths[i] = p
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		appDir := b.TempDir()
		libDir := b.TempDir()
		cfg, err := config.Open(appDir)
		if err != nil {
			b.Fatal(err)
		}
		svc, err := NewService(cfg)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := svc.AddLocalLibrary(ctx, libDir); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := svc.ImportSongs(ctx, paths, model.ImportSongsOptions{}); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		_ = svc.Close()
	}
}

func benchmarkService(tb testing.TB) (*Service, *Root, *cache.DB) {
	tb.Helper()
	cfg, err := config.Open(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = svc.Close() })
	if _, err := svc.AddLocalLibrary(context.Background(), tb.TempDir()); err != nil {
		tb.Fatal(err)
	}
	root, db, err := svc.active()
	if err != nil {
		tb.Fatal(err)
	}
	return svc, root, db
}

func BenchmarkCheckLibraryIntegrity_500Songs(b *testing.B) {
	svc, root, db := benchmarkService(b)
	ctx := context.Background()
	for i := 0; i < 500; i++ {
		hash := fmt.Sprintf("song-%03d", i)
		mediaRel := "media/" + hash + ".wav"
		vocalsRel := "stems/" + hash + "/vocals.wav"
		accompRel := "stems/" + hash + "/accompaniment.wav"
		for _, rel := range []string{mediaRel, vocalsRel, accompRel} {
			path := root.Resolve(rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(path, []byte{byte(i + 1)}, 0o644); err != nil {
				b.Fatal(err)
			}
		}
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &mediaRel, ImportedAt: int64(i + 1)}); err != nil {
			b.Fatal(err)
		}
		if err := db.UpsertStems(ctx, cache.StemCacheEntry{SongHash: hash, VocalsPath: vocalsRel, AccompPath: accompRel, SeparatedAt: 1}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.CheckLibraryIntegrity(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkImportLyricsFiles_100Files_500Songs(b *testing.B) {
	svc, _, db := benchmarkService(b)
	ctx := context.Background()
	dir := b.TempDir()
	paths := make([]string, 100)
	for i := 0; i < 500; i++ {
		hash := fmt.Sprintf("song-%03d", i)
		title := fmt.Sprintf("Benchmark Song %03d", i)
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, Title: &title, ImportedAt: int64(i + 1)}); err != nil {
			b.Fatal(err)
		}
		if i < 100 {
			path := filepath.Join(dir, title+".lrc")
			if err := os.WriteFile(path, []byte("[00:01.00] benchmark lyrics"), 0o644); err != nil {
				b.Fatal(err)
			}
			paths[i] = path
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.ImportLyricsFiles(ctx, paths); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSetSongsInstrumental_200Songs(b *testing.B) {
	svc, _, db := benchmarkService(b)
	ctx := context.Background()
	ids := make([]string, 200)
	for i := range ids {
		ids[i] = fmt.Sprintf("song-%03d", i)
		if err := db.UpsertSong(ctx, &model.Song{Hash: ids[i], ImportedAt: int64(i + 1)}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := svc.SetSongsInstrumental(ctx, ids, i%2 == 0); err != nil {
			b.Fatal(err)
		}
	}
}

func seedBenchmarkLibrary(tb testing.TB, root *Root, db *cache.DB, totalSongs, targetSongs int, createTargetMedia bool) []string {
	tb.Helper()
	ctx := context.Background()
	items := make([]cache.ImportBatchItem, totalSongs)
	targets := make([]string, 0, targetSongs)
	for i := 0; i < totalSongs; i++ {
		hash := fmt.Sprintf("song-%05d", i)
		mediaRel := "media/" + hash + ".wav"
		cdgRel := "media-g/" + hash + ".cdg"
		thumbRel := fmt.Sprintf("artwork/ab/thumb_%05d_80.jpg", i)
		previewRel := fmt.Sprintf("artwork/ab/preview_%05d_256.jpg", i)
		song := &model.Song{
			Hash:               hash,
			FilePath:           &mediaRel,
			CdgPath:            &cdgRel,
			AudioSourceKind:    model.AudioSourceOriginal,
			ImportedAt:         int64(i + 1),
			ArtworkThumbPath:   &thumbRel,
			ArtworkPreviewPath: previewRel,
		}
		items[i] = cache.ImportBatchItem{Song: song}
		if i < targetSongs {
			targets = append(targets, hash)
			if createTargetMedia {
				for _, rel := range []string{mediaRel, cdgRel, thumbRel, previewRel} {
					abs := root.Resolve(rel)
					if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
						tb.Fatal(err)
					}
					if err := os.WriteFile(abs, []byte("x"), 0o644); err != nil {
						tb.Fatal(err)
					}
				}
			} else {
				for _, rel := range []string{cdgRel, thumbRel, previewRel} {
					abs := root.Resolve(rel)
					if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
						tb.Fatal(err)
					}
					if err := os.WriteFile(abs, []byte("x"), 0o644); err != nil {
						tb.Fatal(err)
					}
				}
			}
		}
	}
	for _, err := range db.BatchImportSongs(ctx, items) {
		if err != nil {
			tb.Fatal(err)
		}
	}
	return targets
}

func benchmarkDeleteSongs(b *testing.B, totalSongs, deleteCount int) {
	ctx := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		svc, root, db := benchmarkService(b)
		targets := seedBenchmarkLibrary(b, root, db, totalSongs, deleteCount, true)
		b.StartTimer()
		res, err := svc.DeleteSongs(ctx, targets)
		b.StopTimer()
		if err != nil || len(res.DeletedSongIDs) != deleteCount || len(res.Failed) != 0 {
			b.Fatalf("DeleteSongs: err=%v deleted=%d failed=%d", err, len(res.DeletedSongIDs), len(res.Failed))
		}
	}
}

func benchmarkRemoveMissingLibraryEntries(b *testing.B, totalSongs, missingCount int) {
	ctx := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		svc, root, db := benchmarkService(b)
		targets := seedBenchmarkLibrary(b, root, db, totalSongs, missingCount, false)
		b.StartTimer()
		res, err := svc.RemoveMissingLibraryEntries(ctx, targets)
		b.StopTimer()
		if err != nil || len(res.DeletedSongHashes) != missingCount || len(res.SkippedSongHashes) != 0 {
			b.Fatalf("RemoveMissingLibraryEntries: err=%v deleted=%d skipped=%d", err, len(res.DeletedSongHashes), len(res.SkippedSongHashes))
		}
	}
}

func BenchmarkDeleteSongs_100Of500(b *testing.B) {
	benchmarkDeleteSongs(b, 500, 100)
}

func BenchmarkDeleteSongs_100Of5000(b *testing.B) {
	benchmarkDeleteSongs(b, 5000, 100)
}

func BenchmarkRemoveMissingLibraryEntries_100Of500(b *testing.B) {
	benchmarkRemoveMissingLibraryEntries(b, 500, 100)
}

func BenchmarkRemoveMissingLibraryEntries_100Of5000(b *testing.B) {
	benchmarkRemoveMissingLibraryEntries(b, 5000, 100)
}
