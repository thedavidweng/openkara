package shell

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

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
