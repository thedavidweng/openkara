package songsearch

import (
	"sync"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func text(value string) *string { return &value }

func TestMatcherMatches(t *testing.T) {
	song := model.Song{
		Hash:     "earf",
		Title:    text("Earfquake"),
		Artist:   text("Tyler, The Creator"),
		Album:    text("Igor"),
		FilePath: text("/音乐/ＥＡＲＦ/ earthquake.flac"),
	}
	document := NewDocument(song)
	tests := []struct {
		name  string
		song  model.Song
		query string
		want  bool
	}{
		{name: "partial word", song: song, query: "earf", want: true},
		{name: "title falls back to path", song: model.Song{FilePath: text("/music/Earfquake.flac")}, query: "earf", want: true},
		{name: "terms across fields", song: song, query: "earf tyler", want: true},
		{name: "case", song: song, query: "EARFQUAKE", want: true},
		{name: "diacritics", song: model.Song{Title: text("Beyoncé")}, query: "beyonce", want: true},
		{name: "full width", song: song, query: "ｅａｒｆ", want: true},
		{name: "half width katakana", song: model.Song{Title: text("カラオケ")}, query: "ｶﾗｵｹ", want: true},
		{name: "cjk substring", song: model.Song{Title: text("北京欢迎你")}, query: "欢迎", want: true},
		{name: "overlapping match", song: model.Song{Title: text("Aaaaa")}, query: "aa", want: true},
		{name: "missing term", song: song, query: "earf kendrick", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			query := ParseQuery(test.query)
			if got := NewDocument(test.song).Matches(query); got != test.want {
				t.Fatalf("Document.Matches(%q) = %v, want %v", test.query, got, test.want)
			}
		})
	}
	if !document.Matches(ParseQuery("creator igor")) {
		t.Fatal("terms in artist and album did not match together")
	}
}

func TestRankOrder(t *testing.T) {
	query := ParseQuery("earf")
	songs := []struct {
		name  string
		title string
		rank  int
	}{
		{name: "exact", title: "Earf", rank: RankTitleExact},
		{name: "prefix", title: "Earfquake", rank: RankTitlePrefix},
		{name: "word prefix", title: "The Earfquake", rank: RankTitleWordPrefix},
		{name: "contains", title: "Wearfquake", rank: RankTitleContains},
	}
	for _, test := range songs {
		t.Run(test.name, func(t *testing.T) {
			document := NewDocument(model.Song{Title: text(test.title)})
			if got := document.Rank(query); got != test.rank {
				t.Fatalf("Rank() = %d, want %d", got, test.rank)
			}
		})
	}
	if got := NewDocument(model.Song{Artist: text("Earf Artist")}).Rank(query); got != RankArtist {
		t.Fatalf("artist rank = %d", got)
	}
	if got := NewDocument(model.Song{Album: text("Earf Album")}).Rank(query); got != RankAlbum {
		t.Fatalf("album rank = %d", got)
	}
	if got := NewDocument(model.Song{Title: text("Other"), FilePath: text("/music/earfquake.mp3")}).Rank(query); got != RankPath {
		t.Fatalf("path rank = %d", got)
	}
	multi := NewDocument(model.Song{Title: text("Blue"), Artist: text("Moon"), FilePath: text("media/blue-moon.mp3")})
	if got := multi.Rank(ParseQuery("blue moon")); got != RankTitleContains {
		t.Fatalf("multi-term rank = %d, want the best field", got)
	}
}

func TestFoldIsSafeForConcurrentSearches(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				if got := Fold("Beyoncé"); got != "beyonce" {
					t.Errorf("Fold = %q", got)
					return
				}
				if got := Fold("ｶﾗｵｹ"); got != "カラオケ" {
					t.Errorf("Fold = %q", got)
					return
				}
			}
		})
	}
	wg.Wait()
}
