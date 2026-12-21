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

func benchmarkLibraryIndex() *LibraryIndex {
	index := NewLibraryIndex()
	index.UpdateSongs(benchmarkSongs(2000))
	index.UpdateSeparations(nil)
	return index
}

func BenchmarkLibraryIndex_Build_2000(b *testing.B) {
	songs := benchmarkSongs(2000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		index := NewLibraryIndex()
		index.UpdateSongs(songs)
		benchmarkLibraryIndexResult = index
	}
}

func BenchmarkLibraryIndex_QueryKeystrokes_2000(b *testing.B) {
	index := benchmarkLibraryIndex()
	queries := []string{"a", "al", "alp", "alph", "alpha"}
	var view LibraryView
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, query := range queries {
			view = index.View(query, config.LibrarySortTitleAsc, false)
		}
	}
	benchmarkLibraryViewResult = view
}

func BenchmarkLibraryIndex_SortModeSwitch_2000(b *testing.B) {
	index := benchmarkLibraryIndex()
	modes := []config.LibrarySortMode{config.LibrarySortTitleAsc, config.LibrarySortArtistAsc, config.LibrarySortRecentlyImported}
	for _, mode := range modes {
		index.View("", mode, false)
	}
	var view LibraryView
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		view = index.View("", modes[i%len(modes)], false)
	}
	benchmarkLibraryViewResult = view
}

func BenchmarkAlphabetIndexScrub_2000(b *testing.B) {
	index := benchmarkLibraryIndex()
	view := index.View("", config.LibrarySortTitleAsc, false)
	letters := "ABCDEFGHIJKLMNOPQRSTUVWXYZ#"
	var result map[string]int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		letter := string(letters[i%len(letters)])
		if _, _, ok := resolveAlphabetIndex(view.AlphabetIndex, letter); ok {
			result = view.AlphabetIndex
		}
	}
	benchmarkAlphabetIndexResult = result
}

var benchmarkLibraryIndexResult *LibraryIndex
var benchmarkLibraryViewResult LibraryView
var benchmarkAlphabetIndexResult map[string]int
