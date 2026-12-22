package songsearch

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

// newFolder returns a fresh transformer chain. Each chain holds internal state
// and is pooled per active worker in foldWorkerPool so concurrent searches never
// share a transformer instance.
func newFolder() transform.Transformer {
	return transform.Chain(
		width.Fold,
		cases.Fold(),
		norm.NFD,
		runes.Remove(runes.Predicate(unicode.IsMark)),
		norm.NFC,
	)
}

const (
	initialFoldScratchCap = 256
	maxPooledScratchCap   = 4096
)

type foldWorker struct {
	chain transform.Transformer
	src   []byte
	dst   []byte
}

var foldWorkerPool = sync.Pool{
	New: func() any {
		return &foldWorker{
			chain: newFolder(),
			src:   make([]byte, 0, initialFoldScratchCap),
			dst:   make([]byte, 0, initialFoldScratchCap),
		}
	},
}

func getFoldWorker() *foldWorker {
	return foldWorkerPool.Get().(*foldWorker)
}

func putFoldWorker(w *foldWorker) {
	if cap(w.src) > maxPooledScratchCap {
		w.src = nil
	} else {
		w.src = w.src[:0]
	}
	if cap(w.dst) > maxPooledScratchCap {
		w.dst = nil
	} else {
		w.dst = w.dst[:0]
	}
	foldWorkerPool.Put(w)
}

func (w *foldWorker) foldBytes(value string) []byte {
	w.chain.Reset()
	w.src = append(w.src[:0], value...)
	w.dst, _, _ = transform.Append(w.chain, w.dst[:0], w.src)
	return w.dst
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

func foldLatin1Letter(r rune) byte {
	switch r {
	case 'À', 'Á', 'Â', 'Ã', 'Ä', 'Å', 'à', 'á', 'â', 'ã', 'ä', 'å':
		return 'a'
	case 'Ç', 'ç':
		return 'c'
	case 'È', 'É', 'Ê', 'Ë', 'è', 'é', 'ê', 'ë':
		return 'e'
	case 'Ì', 'Í', 'Î', 'Ï', 'ì', 'í', 'î', 'ï':
		return 'i'
	case 'Ñ', 'ñ':
		return 'n'
	case 'Ò', 'Ó', 'Ô', 'Õ', 'Ö', 'ò', 'ó', 'ô', 'õ', 'ö':
		return 'o'
	case 'Ù', 'Ú', 'Û', 'Ü', 'ù', 'ú', 'û', 'ü':
		return 'u'
	case 'Ý', 'ý', 'ÿ':
		return 'y'
	default:
		return 0
	}
}

// scanFastFold reports whether every rune in value is either ASCII, a CJK
// Unified Ideograph (U+4E00..U+9FFF, invariant under the 5-stage chain), or a
// simple Latin-1 accented letter that folds to a single ASCII byte.
func scanFastFold(value string) (ok, changed bool) {
	for i := 0; i < len(value); {
		c := value[i]
		if c < utf8.RuneSelf {
			if c >= 'A' && c <= 'Z' {
				changed = true
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(value[i:])
		if r == utf8.RuneError && size == 1 {
			return false, false
		}
		if r >= 0x4E00 && r <= 0x9FFF {
			i += size
			continue
		}
		if foldLatin1Letter(r) != 0 {
			changed = true
			i += size
			continue
		}
		return false, false
	}
	return true, changed
}

func appendFastFolded(out *strings.Builder, value string) {
	for i := 0; i < len(value); {
		c := value[i]
		if c < utf8.RuneSelf {
			out.WriteByte(lowerASCIIByte(c))
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(value[i:])
		if folded := foldLatin1Letter(r); folded != 0 {
			out.WriteByte(folded)
		} else {
			out.WriteString(value[i : i+size])
		}
		i += size
	}
}

// Fold lowercases text and removes width and diacritic distinctions.
func Fold(value string) string {
	ascii, upper := scanASCII(value)
	if !ascii {
		if ok, changed := scanFastFold(value); ok {
			if !changed {
				return value
			}
			var out strings.Builder
			out.Grow(len(value))
			appendFastFolded(&out, value)
			return out.String()
		}
		worker := getFoldWorker()
		folded := string(worker.foldBytes(value))
		putFoldWorker(worker)
		return folded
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

func appendFolded(out *strings.Builder, value string, worker **foldWorker) {
	ascii, upper := scanASCII(value)
	if !ascii {
		if ok, changed := scanFastFold(value); ok {
			if !changed {
				out.WriteString(value)
				return
			}
			appendFastFolded(out, value)
			return
		}
		if *worker == nil {
			*worker = getFoldWorker()
		}
		out.Write((*worker).foldBytes(value))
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
	var worker *foldWorker
	appendFolded(&combined, title, &worker)
	titleEnd := combined.Len()
	appendFolded(&combined, artist, &worker)
	artistEnd := combined.Len()
	appendFolded(&combined, album, &worker)
	albumEnd := combined.Len()
	appendFolded(&combined, path, &worker)
	if worker != nil {
		putFoldWorker(worker)
	}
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
