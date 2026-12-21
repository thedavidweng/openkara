package songsearch

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

// newFolder returns a fresh transformer: transformers keep state and must not
// be shared between concurrent searches.
func newFolder() transform.Transformer {
	return transform.Chain(
		width.Fold,
		cases.Fold(),
		norm.NFD,
		runes.Remove(runes.Predicate(unicode.IsMark)),
		norm.NFC,
	)
}

func lowerASCIIByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func scanASCII(value string) (ascii, upper bool) {
	ascii = true
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= utf8.RuneSelf {
			return false, upper
		}
		upper = upper || c >= 'A' && c <= 'Z'
	}
	return ascii, upper
}

func transformFold(value string) string {
	folded, _, _ := transform.String(newFolder(), value)
	return folded
}

// Fold lowercases text and removes width and diacritic distinctions.
func Fold(value string) string {
	ascii, upper := scanASCII(value)
	if !ascii {
		return transformFold(value)
	}
	if !upper {
		return value
	}
	folded := []byte(value)
	for i := range folded {
		folded[i] = lowerASCIIByte(folded[i])
	}
	return string(folded)
}

func appendFolded(out *strings.Builder, value string) {
	ascii, upper := scanASCII(value)
	if !ascii {
		out.WriteString(transformFold(value))
		return
	}
	if !upper {
		out.WriteString(value)
		return
	}
	for i := 0; i < len(value); i++ {
		out.WriteByte(lowerASCIIByte(value[i]))
	}
}

func DisplayTitle(song model.Song) string {
	if song.Title != nil && strings.TrimSpace(*song.Title) != "" {
		return strings.TrimSpace(*song.Title)
	}
	if song.FilePath != nil && *song.FilePath != "" {
		return *song.FilePath
	}
	return ""
}

func DisplayArtist(song model.Song) string {
	if song.Artist != nil && strings.TrimSpace(*song.Artist) != "" {
		return strings.TrimSpace(*song.Artist)
	}
	return ""
}

type Query struct {
	text string
	term string
	rest []string
}

func ParseQuery(raw string) Query {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Query{}
	}
	oneWord := true
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			oneWord = false
			break
		}
	}
	if oneWord {
		folded := Fold(trimmed)
		if folded == "" {
			return Query{}
		}
		return Query{text: folded, term: folded}
	}
	parts := strings.Fields(trimmed)
	terms := make([]string, 0, len(parts))
	for _, part := range parts {
		if folded := Fold(part); folded != "" {
			terms = append(terms, folded)
		}
	}
	if len(terms) == 1 {
		return Query{text: terms[0], term: terms[0]}
	}
	return Query{text: strings.Join(terms, " "), rest: terms}
}

func (q Query) Empty() bool { return q.term == "" && len(q.rest) == 0 }

func (q Query) String() string { return q.text }

// Document is a song's folded search text. The fields share one backing
// allocation, but stay separate so matching can stop at the first hit.
type Document struct {
	title  string
	artist string
	album  string
	path   string
}

func NewDocument(song model.Song) Document {
	title := DisplayTitle(song)
	artist := DisplayArtist(song)
	album := ""
	if song.Album != nil {
		album = *song.Album
	}
	path := ""
	if song.FilePath != nil {
		path = *song.FilePath
	}
	var combined strings.Builder
	combined.Grow(len(title) + len(artist) + len(album) + len(path))
	appendFolded(&combined, title)
	titleEnd := combined.Len()
	appendFolded(&combined, artist)
	artistEnd := combined.Len()
	appendFolded(&combined, album)
	albumEnd := combined.Len()
	appendFolded(&combined, path)
	text := combined.String()
	return Document{
		title:  text[:titleEnd],
		artist: text[titleEnd:artistEnd],
		album:  text[artistEnd:albumEnd],
		path:   text[albumEnd:],
	}
}

func (d Document) containsTerm(term string) bool {
	return strings.Contains(d.title, term) || strings.Contains(d.artist, term) ||
		strings.Contains(d.album, term) || strings.Contains(d.path, term)
}

func (d Document) Matches(query Query) bool {
	if query.term != "" {
		return d.containsTerm(query.term)
	}
	for _, term := range query.rest {
		if !d.containsTerm(term) {
			return false
		}
	}
	return true
}

const (
	RankTitleExact = iota
	RankTitlePrefix
	RankTitleWordPrefix
	RankTitleContains
	RankArtist
	RankAlbum
	RankPath
	RankNone
)

func wordPrefix(value, query string) bool {
	for start := 0; start <= len(value); {
		at := strings.Index(value[start:], query)
		if at < 0 {
			return false
		}
		at += start
		if at == 0 {
			return true
		}
		previous, _ := utf8.DecodeLastRuneInString(value[:at])
		if unicode.IsSpace(previous) {
			return true
		}
		start = at + 1
	}
	return false
}

func titleRank(title, query string) int {
	switch {
	case title == query:
		return RankTitleExact
	case strings.HasPrefix(title, query):
		return RankTitlePrefix
	case wordPrefix(title, query):
		return RankTitleWordPrefix
	case strings.Contains(title, query):
		return RankTitleContains
	}
	return RankNone
}

func containsAll(field string, terms []string) bool {
	for _, term := range terms {
		if !strings.Contains(field, term) {
			return false
		}
	}
	return true
}

func (d Document) Rank(query Query) int {
	if query.Empty() {
		return RankTitleExact
	}
	if rank := titleRank(d.title, query.text); rank != RankNone {
		return rank
	}
	if query.term != "" {
		switch {
		case strings.Contains(d.artist, query.term):
			return RankArtist
		case strings.Contains(d.album, query.term):
			return RankAlbum
		case strings.Contains(d.path, query.term):
			return RankPath
		}
		return RankNone
	}
	switch {
	case containsAll(d.artist, query.rest):
		return RankArtist
	case containsAll(d.album, query.rest):
		return RankAlbum
	case containsAll(d.path, query.rest):
		return RankPath
	}
	best := RankNone
	for _, term := range query.rest {
		switch {
		case strings.Contains(d.title, term):
			best = min(best, RankTitleContains)
		case strings.Contains(d.artist, term):
			best = min(best, RankArtist)
		case strings.Contains(d.album, term):
			best = min(best, RankAlbum)
		case strings.Contains(d.path, term):
			best = min(best, RankPath)
		}
	}
	return best
}
