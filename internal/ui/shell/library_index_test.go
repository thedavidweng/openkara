package shell

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestLibraryIndexMatchesLegacyFilteringAndSorting(t *testing.T) {
	text := func(v string) *string { return &v }
	songs := append(benchmarkSongs(128),
		model.Song{Hash: "kelvin", Title: text("\u212aelvin"), Artist: text("Unicode"), ImportedAt: 500},
		model.Song{Hash: "tie-old", Title: text("Same"), Artist: text("Tie"), ImportedAt: 10},
		model.Song{Hash: "tie-new", Title: text("Same"), Artist: text("Tie"), ImportedAt: 20},
		model.Song{Hash: "han", Title: text("李四"), Artist: text("周杰伦"), ImportedAt: 30},
	)
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	index.UpdateSeparations(nil)
	modes := []config.LibrarySortMode{
		config.LibrarySortRecentlyImported,
		config.LibrarySortTitleAsc,
		config.LibrarySortArtistAsc,
		config.LibrarySortMode("duration"),
	}
	queries := []string{"", "alpha", "北京", "ÉCL", "ecl", "alpha adele", "10cc", "k", "same", "李"}
	for _, mode := range modes {
		for _, query := range queries {
			want := filteredSortedSongs(songs, query, mode)
			got := index.View(query, mode, false).Songs
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("mode %q query %q mismatch:\ngot  %#v\nwant %#v", mode, query, got, want)
			}
		}
	}
}

func TestLibraryIndexMatchesLegacyAcrossDeterministicMetadataMix(t *testing.T) {
	text := func(v string) *string { return &v }
	titles := []string{"", "Same", "same", "Song 2", "Song 10", "李四", "张三", "Éclair", "\u212aelvin", "Adele"}
	artists := []string{"", "Tie", "Adele", "周杰伦", "陈奕迅", "Íris"}
	queries := []string{"", "s", "same", "adele", "李", "é", "ecl adele", "k", "missing"}
	modes := []config.LibrarySortMode{
		config.LibrarySortRecentlyImported,
		config.LibrarySortTitleAsc,
		config.LibrarySortArtistAsc,
		config.LibrarySortMode("duration"),
	}
	songs := make([]model.Song, 0, 180)
	for i := 0; i < 180; i++ {
		title := titles[(i*7+i/3)%len(titles)]
		artist := artists[(i*5+i/4)%len(artists)]
		album := titles[(i*3+1)%len(titles)]
		path := "/music/" + artist + "/" + title + ".flac"
		song := model.Song{
			Hash:       fmt.Sprintf("song-%03d", i),
			Title:      text(title),
			Artist:     text(artist),
			Album:      text(album),
			FilePath:   text(path),
			DurationMS: int64(120_000 + (i%7)*1000),
			ImportedAt: int64(100 + i%11),
		}
		if i%13 == 0 {
			song.Title = nil
		}
		if i%17 == 0 {
			song.Artist = nil
		}
		songs = append(songs, song)
	}
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	index.UpdateSeparations(nil)
	for _, mode := range modes {
		for _, query := range queries {
			want := filteredSortedSongs(songs, query, mode)
			got := index.View(query, mode, false).Songs
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("mode %q query %q mismatch:\ngot  %#v\nwant %#v", mode, query, got, want)
			}
		}
	}
}

func TestLibraryIndexFilterOrderedSongsKeepsPlaylistOrder(t *testing.T) {
	text := func(v string) *string { return &v }
	songs := []model.Song{
		{Hash: "a", Title: text("Alpha One"), Artist: text("Adele"), ImportedAt: 1},
		{Hash: "b", Title: text("Beta"), Artist: text("Adele"), ImportedAt: 2},
		{Hash: "c", Title: text("Alphaville"), Artist: text("Adele"), ImportedAt: 3},
	}
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	ordered := []model.Song{songs[2], songs[1], songs[0]}
	got := index.FilterOrderedSongs(ordered, "alpha adele")
	if len(got) != 2 || got[0].Hash != "c" || got[1].Hash != "a" {
		t.Fatalf("ordered filtered songs = %#v", got)
	}
}

func TestLibraryIndexAlphabetUsesDisplayTitleFallback(t *testing.T) {
	path := "music/untitled.flac"
	songs := []model.Song{{Hash: "untitled", FilePath: &path, ImportedAt: 1}}
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	view := index.View("", config.LibrarySortTitleAsc, false)
	if view.AlphabetIndex["M"] != 0 {
		t.Fatalf("untitled song did not use its display path for the rail: %#v", view.AlphabetIndex)
	}
	if !reflect.DeepEqual(view.AlphabetIndex, alphabetIndex(view.Songs, config.LibrarySortTitleAsc)) {
		t.Fatalf("alphabet fallback mismatch: got %#v want %#v", view.AlphabetIndex, alphabetIndex(view.Songs, config.LibrarySortTitleAsc))
	}
}

func TestLibraryIndexAlphabetMatchesLegacyIndex(t *testing.T) {
	songs := benchmarkSongs(256)
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	for _, mode := range []config.LibrarySortMode{config.LibrarySortTitleAsc, config.LibrarySortArtistAsc} {
		view := index.View("", mode, false)
		want := alphabetIndex(view.Songs, mode)
		if !reflect.DeepEqual(view.AlphabetIndex, want) {
			t.Fatalf("mode %q alphabet mismatch: got %#v want %#v", mode, view.AlphabetIndex, want)
		}
	}
}

func TestLibraryIndexSeparatedFilter(t *testing.T) {
	titleA, titleB := "A", "B"
	songs := []model.Song{
		{Hash: "plain", Title: &titleA, ImportedAt: 1},
		{Hash: "done", Title: &titleB, ImportedAt: 2},
	}
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	index.UpdateSeparations(map[string]model.SeparationStatus{
		"done": {SongID: "done", State: model.SeparationCompleted},
	})
	got := index.View("", config.LibrarySortTitleAsc, true).Songs
	if len(got) != 1 || got[0].Hash != "done" {
		t.Fatalf("separated filter mismatch: %#v", got)
	}
	index.UpdateSeparations(map[string]model.SeparationStatus{
		"done": {SongID: "done", State: model.SeparationRunning, Percent: 40},
	})
	if got := index.View("", config.LibrarySortTitleAsc, true).Songs; len(got) != 0 {
		t.Fatalf("separated filter did not refresh: %#v", got)
	}
}
