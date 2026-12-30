package library

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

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
