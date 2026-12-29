package shell

import (
	"fmt"
	"maps"
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func assertViewsEqual(t *testing.T, context string, got, want LibraryView) {
	t.Helper()
	if got.Query != want.Query || got.Mode != want.Mode || got.SeparatedOnly != want.SeparatedOnly {
		t.Fatalf("%s: metadata mismatch: got=(%q,%q,%v) want=(%q,%q,%v)",
			context, got.Query, got.Mode, got.SeparatedOnly, want.Query, want.Mode, want.SeparatedOnly)
	}
	if len(got.Songs) != len(want.Songs) {
		t.Fatalf("%s: song count = %d, want %d", context, len(got.Songs), len(want.Songs))
	}
	for i := range want.Songs {
		if got.Songs[i].Hash != want.Songs[i].Hash {
			t.Fatalf("%s: song[%d].Hash = %q, want %q", context, i, got.Songs[i].Hash, want.Songs[i].Hash)
		}
	}
	if !maps.Equal(got.AlphabetIndex, want.AlphabetIndex) {
		t.Fatalf("%s: AlphabetIndex = %#v, want %#v", context, got.AlphabetIndex, want.AlphabetIndex)
	}
}

func freshLibraryView(songs []model.Song, separations map[string]model.SeparationStatus, query string, mode config.LibrarySortMode, separatedOnly bool) LibraryView {
	fresh := NewLibraryIndex()
	fresh.UpdateSongs(songs)
	if separations != nil {
		fresh.UpdateSeparations(separations)
	}
	return fresh.View(query, mode, separatedOnly)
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

func TestLibraryIndexPrefixNarrowingAndSliceReuse(t *testing.T) {
	songs := benchmarkSongs(240)
	index := NewLibraryIndex()
	index.UpdateSongs(songs)

	queries := []string{"a", "al", "alp", "alph", "alpha"}
	views := make([]LibraryView, len(queries))
	for i, q := range queries {
		views[i] = index.View(q, config.LibrarySortTitleAsc, false)
		want := freshLibraryView(songs, nil, q, config.LibrarySortTitleAsc, false)
		assertViewsEqual(t, fmt.Sprintf("query %q", q), views[i], want)
	}

	// "alp", "alph", and "alpha" match the exact same songs in benchmarkSongs,
	// so the deeper prefixes must reuse the immutable Songs slice backing array.
	if len(views[2].Songs) == 0 {
		t.Fatal("expected matches for \"alp\"")
	}
	if &views[2].Songs[0] != &views[3].Songs[0] {
		t.Fatal("expected \"alph\" to reuse \"alp\" Songs slice when all candidate rows match")
	}
	if &views[3].Songs[0] != &views[4].Songs[0] {
		t.Fatal("expected \"alpha\" to reuse \"alph\" Songs slice when all candidate rows match")
	}
}

func TestLibraryIndexMultiTermPrefixExtension(t *testing.T) {
	songs := benchmarkSongs(240)
	separations := map[string]model.SeparationStatus{}
	for i, song := range songs {
		if i%2 == 0 {
			separations[song.Hash] = model.SeparationStatus{SongID: song.Hash, State: model.SeparationCompleted}
		}
	}
	index := NewLibraryIndex()
	index.UpdateSongs(songs)
	index.UpdateSeparations(separations)

	modes := []config.LibrarySortMode{
		config.LibrarySortTitleAsc,
		config.LibrarySortArtistAsc,
		config.LibrarySortRecentlyImported,
	}
	sequence := []string{"a", "alpha", "alpha a", "alpha ad", "alpha ade", "alpha adele"}
	for _, mode := range modes {
		for _, sepOnly := range []bool{false, true} {
			for _, q := range sequence {
				got := index.View(q, mode, sepOnly)
				want := freshLibraryView(songs, separations, q, mode, sepOnly)
				assertViewsEqual(t, fmt.Sprintf("mode=%s sep=%v q=%q", mode, sepOnly, q), got, want)
			}
		}
	}
}

func TestLibraryIndexBackspaceCacheHit(t *testing.T) {
	songs := benchmarkSongs(120)
	index := NewLibraryIndex()
	index.UpdateSongs(songs)

	_ = index.View("a", config.LibrarySortTitleAsc, false)
	alFirst := index.View("al", config.LibrarySortTitleAsc, false)
	_ = index.View("alp", config.LibrarySortTitleAsc, false)

	index.mu.Lock()
	cachedBefore := index.viewQueries
	index.mu.Unlock()

	alBack := index.View("al", config.LibrarySortTitleAsc, false)

	index.mu.Lock()
	cachedAfter := index.viewQueries
	index.mu.Unlock()

	if cachedAfter != cachedBefore {
		t.Fatalf("backspace should hit cache without adding entry: before=%d after=%d", cachedBefore, cachedAfter)
	}
	if len(alFirst.Songs) == 0 || &alFirst.Songs[0] != &alBack.Songs[0] {
		t.Fatal("backspace did not return cached view's Songs slice")
	}
}

func TestLibraryIndexCacheCapEviction(t *testing.T) {
	songs := benchmarkSongs(60)
	index := NewLibraryIndex()
	index.UpdateSongs(songs)

	for i := 0; i < 80; i++ {
		q := fmt.Sprintf("alpha %04d", i)
		got := index.View(q, config.LibrarySortTitleAsc, false)
		want := freshLibraryView(songs, nil, q, config.LibrarySortTitleAsc, false)
		assertViewsEqual(t, fmt.Sprintf("eviction query %q", q), got, want)

		index.mu.Lock()
		nViews := len(index.views)
		nQueries := index.viewQueries
		index.mu.Unlock()
		if nViews > 64 || nQueries > 64 {
			t.Fatalf("cache exceeded 64-entry cap at iteration %d: views=%d viewQueries=%d", i, nViews, nQueries)
		}
	}
}

func TestLibraryIndexUnicodeFoldingEquivalence(t *testing.T) {
	songs := benchmarkSongs(240)
	index := NewLibraryIndex()
	index.UpdateSongs(songs)

	queries := []string{
		"e", "ec", "écl", "ÉCLAIR",
		"o", "om", "ôm", "ÔMEGA",
		"ａ", "ａｌ", "ＡＬＰＨＡ",
		"北", "北京", "陈", "陈奕迅",
		"éclair ad", "éclair adele",
		"北京 周", "北京 周杰伦",
		"  ＡＬＰＨＡ   ＡＤＥＬＥ  ",
		"no-such-song", "no-such-song-longer",
	}
	for _, q := range queries {
		got := index.View(q, config.LibrarySortTitleAsc, false)
		want := freshLibraryView(songs, nil, q, config.LibrarySortTitleAsc, false)
		assertViewsEqual(t, fmt.Sprintf("unicode query %q", q), got, want)
	}
}

func TestLibraryIndexInvalidatesQueryCacheOnUpdates(t *testing.T) {
	text := func(v string) *string { return &v }
	songs := []model.Song{
		{Hash: "s1", Title: text("Alpha One"), Artist: text("Adele"), ImportedAt: 1},
		{Hash: "s2", Title: text("Alpha Two"), Artist: text("Beatles"), ImportedAt: 2},
	}
	index := NewLibraryIndex()
	index.UpdateSongs(songs)

	v1 := index.View("alpha", config.LibrarySortTitleAsc, false)
	if len(v1.Songs) != 2 {
		t.Fatalf("expected 2 matches, got %d", len(v1.Songs))
	}

	// Update song metadata so s2 no longer matches "alpha".
	updated := []model.Song{
		{Hash: "s1", Title: text("Alpha One"), Artist: text("Adele"), ImportedAt: 1},
		{Hash: "s2", Title: text("Bravo Two"), Artist: text("Beatles"), ImportedAt: 2},
	}
	index.UpdateSongs(updated)

	index.mu.Lock()
	if len(index.views) != 0 || index.viewQueries != 0 {
		index.mu.Unlock()
		t.Fatalf("UpdateSongs did not clear query cache")
	}
	index.mu.Unlock()

	v2 := index.View("alpha", config.LibrarySortTitleAsc, false)
	if v2.Generation <= v1.Generation {
		t.Fatalf("expected generation increment: before=%d after=%d", v1.Generation, v2.Generation)
	}
	if len(v2.Songs) != 1 || v2.Songs[0].Hash != "s1" {
		t.Fatalf("expected only s1 after metadata update, got %#v", v2.Songs)
	}

	// Cache a separated-only query, then mark s1 separated.
	sepBefore := index.View("alpha", config.LibrarySortTitleAsc, true)
	if len(sepBefore.Songs) != 0 {
		t.Fatalf("expected 0 separated matches, got %d", len(sepBefore.Songs))
	}
	index.UpdateSeparations(map[string]model.SeparationStatus{
		"s1": {SongID: "s1", State: model.SeparationCompleted},
	})

	index.mu.Lock()
	if len(index.views) != 0 || index.viewQueries != 0 {
		index.mu.Unlock()
		t.Fatalf("UpdateSeparations did not clear query cache")
	}
	index.mu.Unlock()

	sepAfter := index.View("alpha", config.LibrarySortTitleAsc, true)
	if sepAfter.Generation <= sepBefore.Generation {
		t.Fatalf("expected generation increment on separation update: before=%d after=%d", sepBefore.Generation, sepAfter.Generation)
	}
	if len(sepAfter.Songs) != 1 || sepAfter.Songs[0].Hash != "s1" {
		t.Fatalf("expected s1 in separated view after separation completed, got %#v", sepAfter.Songs)
	}
}
