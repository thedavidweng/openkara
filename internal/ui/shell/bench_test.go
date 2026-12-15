package shell

import (
	"fmt"
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

var benchmarkSongResult []model.Song

func benchmarkSongs(n int) []model.Song {
	words := []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo", "北京", "上海", "广州", "Éclair", "Ômega", "10cc", "2 Unlimited"}
	artists := []string{"Adele", "Beatles", "Celine", "Daft Punk", "陈奕迅", "周杰伦", "Íris", "Özlem"}
	songs := make([]model.Song, n)
	for i := 0; i < n; i++ {
		title := fmt.Sprintf("%s %04d", words[i%len(words)], (i*37)%997)
		artist := fmt.Sprintf("%s %02d", artists[(i/3)%len(artists)], (i*11)%89)
		album := fmt.Sprintf("Album %03d", i%173)
		path := fmt.Sprintf("/music/%s/%s.flac", artist, title)
		songs[i] = model.Song{
			Hash:       fmt.Sprintf("hash-%06d", i),
			Title:      &title,
			Artist:     &artist,
			Album:      &album,
			FilePath:   &path,
			DurationMS: int64(120_000 + i%180_000),
			ImportedAt: int64(1_700_000_000 + i),
		}
	}
	return songs
}

func benchmarkFilteredSortedSongs(b *testing.B, mode config.LibrarySortMode, query string) {
	songs := benchmarkSongs(2000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSongResult = filteredSortedSongs(songs, query, mode)
	}
}

func BenchmarkFilteredSortedSongs_Title_2000(b *testing.B) {
	benchmarkFilteredSortedSongs(b, config.LibrarySortTitleAsc, "")
}

func BenchmarkFilteredSortedSongs_Artist_2000(b *testing.B) {
	benchmarkFilteredSortedSongs(b, config.LibrarySortArtistAsc, "")
}

func BenchmarkFilteredSortedSongs_Query_2000(b *testing.B) {
	benchmarkFilteredSortedSongs(b, config.LibrarySortTitleAsc, "alpha")
}
