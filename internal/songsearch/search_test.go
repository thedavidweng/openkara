package songsearch

import (
	"strings"
	"sync"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/text/transform"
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

func TestFoldMatchesFreshTransformer(t *testing.T) {
	inputs := []string{
		"",
		"plain ascii",
		"MIXED Case 123",
		"Beyoncé",
		"Éclair Ômega Íris Özlem",
		"ＥＡＲＦＱＵＡＫＥ",
		"ｶﾗｵｹ",
		"北京欢迎你",
		"cafe\u0301",
		strings.Repeat("Éclair ｶﾗｵｹ 北京 ", 400), // exceeds maxPooledScratchCap
		"Beyoncé", // verify clean reuse after oversized input
	}
	for _, input := range inputs {
		want, _, _ := transform.String(newFolder(), input)
		if got := Fold(input); got != want {
			t.Fatalf("Fold(%q) = %q, want %q", input, got, want)
		}
	}

	song := model.Song{
		Title:    text("Éclair ｶﾗｵｹ"),
		Artist:   text("周杰伦 / Beyoncé"),
		Album:    text("ＥＡＲＦ"),
		FilePath: text("/音乐/Özlem/北京欢迎你.flac"),
	}
	doc := NewDocument(song)
	wantTitle, _, _ := transform.String(newFolder(), *song.Title)
	wantArtist, _, _ := transform.String(newFolder(), *song.Artist)
	wantAlbum, _, _ := transform.String(newFolder(), *song.Album)
	wantPath, _, _ := transform.String(newFolder(), *song.FilePath)
	if doc.title != wantTitle || doc.artist != wantArtist || doc.album != wantAlbum || doc.path != wantPath {
		t.Fatalf("NewDocument() = %+v, want (%q, %q, %q, %q)", doc, wantTitle, wantArtist, wantAlbum, wantPath)
	}
}

func TestFoldWorkerCapsRetainedScratchBuffers(t *testing.T) {
	worker := getFoldWorker()
	oversized := strings.Repeat("Éclair ｶﾗｵｹ ", 600)
	_ = worker.foldBytes(oversized)
	if cap(worker.src) <= maxPooledScratchCap || cap(worker.dst) <= maxPooledScratchCap {
		t.Fatalf("expected oversized scratch buffers, got src=%d dst=%d", cap(worker.src), cap(worker.dst))
	}
	putFoldWorker(worker)
	if cap(worker.src) > maxPooledScratchCap || cap(worker.dst) > maxPooledScratchCap {
		t.Fatalf("putFoldWorker retained oversized buffers: src=%d dst=%d (max %d)", cap(worker.src), cap(worker.dst), maxPooledScratchCap)
	}
}

func TestFastFoldMatchesFreshTransformerExhaustively(t *testing.T) {
	chain := newFolder()
	for r := rune(0x0080); r <= 0x00FF; r++ {
		s := string(r)
		want, _, _ := transform.String(chain, s)
		if got := Fold(s); got != want {
			t.Fatalf("Fold(U+%04X %q) = %q, want %q", r, s, got, want)
		}
	}
	for r := rune(0x4E00); r <= 0x9FFF; r++ {
		s := string(r)
		want, _, _ := transform.String(chain, s)
		if got := Fold(s); got != want {
			t.Fatalf("Fold(U+%04X %q) = %q, want %q", r, s, got, want)
		}
	}
}

func TestFoldAndNewDocumentPoolAllocations(t *testing.T) {
	// Use half-width katakana and full-width text so every field exercises the
	// pooled 5-stage transform.Chain rather than the ASCII/CJK/Latin-1 fast path.
	// Unpooled transform.Chain allocates ~14+ objects (~18 KB) per non-ASCII field.
	var sinkString string
	foldAllocs := testing.AllocsPerRun(100, func() {
		sinkString = Fold("ｶﾗｵｹ ＥＡＲＦ")
	})
	if sinkString != "カラオケ earf" {
		t.Fatalf("unexpected folded string: %q", sinkString)
	}
	if foldAllocs > 5 {
		t.Fatalf("Fold non-ASCII allocs/run = %.2f, want <= 5 (pooling regression)", foldAllocs)
	}

	song := model.Song{
		Title:    text("ｶﾗｵｹ 0042"),
		Artist:   text("ＥＡＲＦ 07"),
		Album:    text("ｶﾗｵｹ 012"),
		FilePath: text("/music/ＥＡＲＦ/ｶﾗｵｹ 0042.flac"),
	}
	var sinkDoc Document
	docAllocs := testing.AllocsPerRun(100, func() {
		sinkDoc = NewDocument(song)
	})
	if sinkDoc.title == "" {
		t.Fatal("unexpected empty document")
	}
	if docAllocs > 6 {
		t.Fatalf("NewDocument non-ASCII allocs/run = %.2f, want <= 6 (pooling regression)", docAllocs)
	}
}
