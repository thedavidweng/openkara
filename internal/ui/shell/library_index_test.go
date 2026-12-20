package shell

import (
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
	queries := []string{"", "alpha", "北京", "ÉCL", "10cc", "k", "same", "李"}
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
