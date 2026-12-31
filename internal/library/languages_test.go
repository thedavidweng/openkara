package library

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
)

func id3LanguageTagMP3(lang string) []byte {
	frame := "TLAN" + string([]byte{0, 0, 0, byte(len(lang) + 1), 0, 0, 0}) + lang
	return []byte("ID3\x03\x00\x00\x00\x00\x00" + string([]byte{byte(len(frame))}) + frame)
}

func TestScanLanguagesReadsTagsAndLyrics(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	root, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	tag := "TLAN" + string([]byte{0, 0, 0, 4, 0, 0, 0}) + "jpn"
	file := "ID3\x03\x00\x00\x00\x00\x00" + string([]byte{byte(len(tag))}) + tag
	if err := os.MkdirAll(filepath.Join(root.Path(), "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path(), "media", "a.mp3"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	for hash, path := range map[string]string{"tagged": "media/a.mp3", "remote": "media/missing.mp3"} {
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &path}); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(wantChanged bool, want map[string][]string) {
		t.Helper()
		changed, err := s.ScanLanguages(ctx)
		if err != nil || changed != wantChanged {
			t.Fatalf("changed = %v err=%v, want %v", changed, err, wantChanged)
		}
		songs, err := s.ListSongs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, song := range songs {
			if !slices.Equal(song.Languages, want[song.Hash]) {
				t.Fatalf("%s: %v, want %v", song.Hash, song.Languages, want[song.Hash])
			}
		}
	}
	scan(true, map[string][]string{"tagged": {"ja"}})
	// A file that is not on this computer must not make every scan report news.
	scan(false, map[string][]string{"tagged": {"ja"}})
	for i, hash := range []string{"tagged", "remote"} {
		if err := db.UpsertLyrics(ctx, cache.LyricsCacheEntry{SongHash: hash, LRC: "[00:01.00]너를 사랑해 언제까지나\n[00:05.00]기다릴게 여기서", Source: "manual", FetchedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	scan(true, map[string][]string{"tagged": {"ja", "ko"}, "remote": {"ko"}})
	scan(false, map[string][]string{"tagged": {"ja", "ko"}, "remote": {"ko"}})
	// Another source chosen within the same second has the same time.
	if err := db.UpsertLyrics(ctx, cache.LyricsCacheEntry{SongHash: "remote", LRC: "[00:01.00]我走在清晨的河边\n[00:05.00]听见你说过的话", Source: "manual", FetchedAt: 2}); err != nil {
		t.Fatal(err)
	}
	scan(true, map[string][]string{"tagged": {"ja", "ko"}, "remote": {"zh"}})
}

func TestScanLanguagesBatchedMultiPage(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	root, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	const count = 250 // > 2 pages of languageScanBatch (100)
	if err := os.MkdirAll(filepath.Join(root.Path(), "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	mp3Bytes := id3LanguageTagMP3("jpn")
	if err := os.WriteFile(filepath.Join(root.Path(), "media", "shared.mp3"), mp3Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	items := make([]cache.ImportBatchItem, count)
	for i := 0; i < count; i++ {
		hash := fmt.Sprintf("song-%03d", i)
		rel := "media/shared.mp3"
		items[i] = cache.ImportBatchItem{
			Song: &model.Song{Hash: hash, FilePath: &rel, ImportedAt: int64(i + 1)},
		}
	}
	for _, err := range db.BatchImportSongs(ctx, items) {
		if err != nil {
			t.Fatal(err)
		}
	}
	changed, err := s.ScanLanguages(ctx)
	if err != nil || !changed {
		t.Fatalf("ScanLanguages = (%v, %v), want (true, nil)", changed, err)
	}
	clean, err := db.LanguageScanClean(ctx)
	if err != nil || !clean {
		t.Fatalf("LanguageScanClean = (%v, %v), want (true, nil)", clean, err)
	}
	songs, err := s.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != count {
		t.Fatalf("ListSongs len = %d, want %d", len(songs), count)
	}
	for _, song := range songs {
		if !slices.Equal(song.Languages, []string{"ja"}) {
			t.Fatalf("%s languages = %v, want [ja]", song.Hash, song.Languages)
		}
	}
	// Steady-state second scan takes the O(1) clean fast path.
	changed, err = s.ScanLanguages(ctx)
	if err != nil || changed {
		t.Fatalf("second ScanLanguages = (%v, %v), want (false, nil)", changed, err)
	}
}

func TestScanSongLanguageTargetsSingleSong(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	root, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root.Path(), "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path(), "media", "a.mp3"), id3LanguageTagMP3("jpn"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"a", "b"} {
		rel := "media/a.mp3"
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &rel}); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := s.ScanLanguages(ctx); err != nil || !changed {
		t.Fatalf("initial ScanLanguages = (%v, %v), want (true, nil)", changed, err)
	}
	// Update lyrics for both songs, then scan only song "a".
	for i, hash := range []string{"a", "b"} {
		if err := db.UpsertLyrics(ctx, cache.LyricsCacheEntry{
			SongHash:  hash,
			LRC:       "[00:01.00]너를 사랑해 언제까지나\n[00:05.00]기다릴게 여기서",
			Source:    "manual",
			FetchedAt: int64(i + 1),
		}); err != nil {
			t.Fatal(err)
		}
	}
	changed, err := s.ScanSongLanguage(ctx, "a")
	if err != nil || !changed {
		t.Fatalf("ScanSongLanguage(a) = (%v, %v), want (true, nil)", changed, err)
	}
	songA, err := db.GetSong(ctx, "a")
	if err != nil || !slices.Equal(songA.Languages, []string{"ja", "ko"}) {
		t.Fatalf("song a languages = %v err=%v, want [ja ko]", songA.Languages, err)
	}
	songB, err := db.GetSong(ctx, "b")
	if err != nil || !slices.Equal(songB.Languages, []string{"ja"}) {
		t.Fatalf("song b languages = %v err=%v, want [ja] (untouched)", songB.Languages, err)
	}
	if _, ok, err := db.PendingLanguageScan(ctx, "b"); err != nil || !ok {
		t.Fatalf("song b should still be pending: ok=%v err=%v", ok, err)
	}
	// Repeating targeted scan on already-updated song "a" is a no-op.
	if changed, err := s.ScanSongLanguage(ctx, "a"); err != nil || changed {
		t.Fatalf("second ScanSongLanguage(a) = (%v, %v), want (false, nil)", changed, err)
	}
}

func TestScanLanguagesSteadyStateAndRemoteMissingFile(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	root, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	rel := "media/remote.mp3"
	if err := db.UpsertSong(ctx, &model.Song{Hash: "remote", FilePath: &rel}); err != nil {
		t.Fatal(err)
	}
	// File is missing on disk: scan reports no change and keeps dirty flag set.
	if changed, err := s.ScanLanguages(ctx); err != nil || changed {
		t.Fatalf("missing-file ScanLanguages = (%v, %v), want (false, nil)", changed, err)
	}
	if clean, err := db.LanguageScanClean(ctx); err != nil || clean {
		t.Fatalf("LanguageScanClean with missing file = (%v, %v), want (false, nil)", clean, err)
	}
	// Once the remote file is downloaded, the next scan picks it up and marks clean.
	if err := os.MkdirAll(filepath.Join(root.Path(), "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path(), "media", "remote.mp3"), id3LanguageTagMP3("jpn"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.ScanLanguages(ctx); err != nil || !changed {
		t.Fatalf("after download ScanLanguages = (%v, %v), want (true, nil)", changed, err)
	}
	if clean, err := db.LanguageScanClean(ctx); err != nil || !clean {
		t.Fatalf("LanguageScanClean after download = (%v, %v), want (true, nil)", clean, err)
	}
	got, err := db.GetSong(ctx, "remote")
	if err != nil || !slices.Equal(got.Languages, []string{"ja"}) {
		t.Fatalf("remote languages = %v err=%v, want [ja]", got.Languages, err)
	}
}

func TestReadTagLanguagesSkipsCDGDecompressionInZip(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	root, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root.Path(), "media-g"), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	af, err := zw.Create("track.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := af.Write(id3LanguageTagMP3("jpn")); err != nil {
		t.Fatal(err)
	}
	cf, err := zw.Create("track.cdg")
	if err != nil {
		t.Fatal(err)
	}
	cdgPayload := bytes.Repeat([]byte("CDGDATA!"), 64)
	if _, err := cf.Write(cdgPayload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	// Corrupt the compressed CDG payload in the archive so decompressing track.cdg fails.
	raw := buf.Bytes()
	cdgMarker := []byte("track.cdg")
	idx := bytes.Index(raw, cdgMarker)
	if idx < 0 {
		t.Fatal("track.cdg header not found in zip")
	}
	// Corrupt the bytes immediately after the local file header filename.
	payloadStart := idx + len(cdgMarker)
	raw[payloadStart] ^= 0xff
	raw[payloadStart+1] ^= 0xff

	zipPath := filepath.Join(root.Path(), "media-g", "track.zip")
	if err := os.WriteFile(zipPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectMediaGZip(zipPath); err == nil {
		t.Fatal("inspectMediaGZip unexpectedly succeeded on corrupt CDG entry")
	}
	asset, err := inspectMediaGZipAudio(zipPath)
	if err != nil {
		t.Fatalf("inspectMediaGZipAudio failed: %v", err)
	}
	if asset.cdg != nil {
		t.Fatalf("inspectMediaGZipAudio populated cdg bytes: len=%d", len(asset.cdg))
	}
	rel := "media-g/track.zip"
	if err := db.UpsertSong(ctx, &model.Song{Hash: "zipped", FilePath: &rel}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.ScanLanguages(ctx)
	if err != nil || !changed {
		t.Fatalf("ScanLanguages(zip) = (%v, %v), want (true, nil)", changed, err)
	}
	got, err := db.GetSong(ctx, "zipped")
	if err != nil || !slices.Equal(got.Languages, []string{"ja"}) {
		t.Fatalf("zipped languages = %v err=%v, want [ja]", got.Languages, err)
	}
}

func TestScanLanguagesContextCanceledMidPage(t *testing.T) {
	s, _ := testService(t)
	root, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root.Path(), "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path(), "media", "a.mp3"), id3LanguageTagMP3("jpn"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel := "media/a.mp3"
	if err := db.UpsertSong(context.Background(), &model.Song{Hash: "a", FilePath: &rel}); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.ScanLanguages(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ScanLanguages err = %v, want context.Canceled", err)
	}
	if clean, err := db.LanguageScanClean(context.Background()); err != nil || clean {
		t.Fatalf("LanguageScanClean after cancel = (%v, %v), want (false, nil)", clean, err)
	}
	if changed, err := s.ScanLanguages(context.Background()); err != nil || !changed {
		t.Fatalf("resumed ScanLanguages = (%v, %v), want (true, nil)", changed, err)
	}
}

func BenchmarkScanLanguages_1000Songs(b *testing.B) {
	const songCount = 1000
	ctx := context.Background()
	setup := func(b *testing.B) (*Service, *Root, *cache.DB) {
		b.Helper()
		svc, root, db := benchmarkService(b)
		if err := os.MkdirAll(filepath.Join(root.Path(), "media"), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root.Path(), "media", "song.mp3"), id3LanguageTagMP3("jpn"), 0o600); err != nil {
			b.Fatal(err)
		}
		items := make([]cache.ImportBatchItem, songCount)
		for i := 0; i < songCount; i++ {
			hash := fmt.Sprintf("bench-%04d", i)
			rel := "media/song.mp3"
			items[i] = cache.ImportBatchItem{
				Song: &model.Song{Hash: hash, FilePath: &rel, ImportedAt: int64(i + 1)},
				Lyrics: &cache.LyricsCacheEntry{
					SongHash:  hash,
					LRC:       "[00:01.00]너를 사랑해 언제까지나\n[00:05.00]기다릴게 여기서",
					Source:    "manual",
					FetchedAt: 1,
				},
			}
		}
		for _, err := range db.BatchImportSongs(ctx, items) {
			if err != nil {
				b.Fatal(err)
			}
		}
		return svc, root, db
	}
	resetPending := func(b *testing.B, db *cache.DB) {
		b.Helper()
		if _, err := db.ExecContext(ctx, `DELETE FROM song_languages; UPDATE songs SET language_tag_read=0, language_lyrics=NULL`); err != nil {
			b.Fatal(err)
		}
	}

	b.Run("Batched", func(b *testing.B) {
		svc, _, db := setup(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			resetPending(b, db)
			b.StartTimer()
			changed, err := svc.ScanLanguages(ctx)
			if err != nil || !changed {
				b.Fatalf("ScanLanguages = (%v, %v)", changed, err)
			}
		}
		b.ReportMetric(float64((songCount+languageScanBatch-1)/languageScanBatch), "tx/op")
	})

	b.Run("PerSong", func(b *testing.B) {
		_, root, db := setup(b)
		b.ReportAllocs()
		b.ResetTimer()
		var txCount int
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			resetPending(b, db)
			txCount = 0
			b.StartTimer()
			after := ""
			for {
				scans, err := db.PendingLanguageScans(ctx, after, languageScanBatch)
				if err != nil {
					b.Fatal(err)
				}
				if len(scans) == 0 {
					break
				}
				for _, scan := range scans {
					after = scan.Hash
					var fromTag []string
					if !scan.TagRead {
						if fromTag, scan.TagRead = readTagLanguages(root, scan.FilePath); fromTag == nil {
							fromTag = []string{}
						}
					}
					var lines []string
					if scan.Lyrics != "" {
						lines = lyrics.PlainLines(scan.Lyrics)
					}
					if err := db.FinishLanguageScan(ctx, scan, fromTag, songlang.FromLyrics(lines)); err != nil {
						b.Fatal(err)
					}
					txCount++
				}
			}
		}
		b.ReportMetric(float64(txCount), "tx/op")
	})
}
