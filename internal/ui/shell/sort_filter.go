package shell

import (
	"bytes"
	"cmp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songsearch"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

var (
	libraryCollator   = collate.New(language.MustParse("zh-Hans-CN"), collate.Loose, collate.Numeric)
	libraryCollatorMu sync.Mutex
)

type songSortFields struct {
	song           *model.Song
	sortTitle      string
	sortArtist     string
	searchDocument songsearch.Document
	titleKey       []byte
	artistKey      []byte
	titleBucket    byte
	artistBucket   byte
}

func displayTitle(song model.Song) string {
	return songsearch.DisplayTitle(song)
}

func displayArtist(song model.Song) string {
	return songsearch.DisplayArtist(song)
}

func normalizeText(s *string) string {
	if s == nil {
		return ""
	}
	value := strings.TrimSpace(*s)
	ascii := true
	for i := 0; i < len(value); i++ {
		if value[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return value
	}
	return norm.NFC.String(value)
}

func newSongSortFields(song *model.Song, includeSearch bool, primary config.LibrarySortMode) songSortFields {
	fields := songSortFields{song: song}
	if includeSearch {
		fields.searchDocument = songsearch.NewDocument(*song)
	}
	switch primary {
	case config.LibrarySortTitleAsc, "title":
		fields.sortTitle = normalizeText(song.Title)
		fields.titleBucket = alphabetBucketOrderNormalized(fields.sortTitle)
	case config.LibrarySortArtistAsc, "artist":
		fields.sortArtist = normalizeText(song.Artist)
		fields.artistBucket = alphabetBucketOrderNormalized(fields.sortArtist)
	}
	return fields
}

func (fields *songSortFields) matchesQuery(query songsearch.Query) bool {
	return fields.searchDocument.Matches(query)
}

func filterSongs(songs []model.Song, keep func(model.Song) bool) []model.Song {
	filtered := make([]model.Song, 0, len(songs))
	for _, song := range songs {
		if keep(song) {
			filtered = append(filtered, song)
		}
	}
	return filtered
}

func compareCollatedText(a, b string, aKey, bKey []byte, aBucket, bBucket byte, useAlphabetBucketOrder bool) int {
	if a == "" || b == "" {
		return cmp.Compare(boolScore(a == ""), boolScore(b == ""))
	}
	if useAlphabetBucketOrder {
		if c := cmp.Compare(aBucket, bBucket); c != 0 {
			return c
		}
	}
	return bytes.Compare(aKey, bKey)
}

func hashCollationKey(key []byte, bucket byte) uint64 {
	h := uint64(14695981039346656037)
	mix := func(b byte) {
		h ^= uint64(b)
		h *= 1099511628211
	}
	mix(bucket)
	for _, b := range key {
		mix(b)
	}
	return h
}

func boolScore(v bool) int {
	if v {
		return 1
	}
	return 0
}

func compareSongFields(a, b *songSortFields, mode config.LibrarySortMode) int {
	var c int
	switch mode {
	case config.LibrarySortTitleAsc, "title":
		c = compareCollatedText(a.sortTitle, b.sortTitle, a.titleKey, b.titleKey, a.titleBucket, b.titleBucket, true)
		if c == 0 {
			c = compareCollatedText(a.sortArtist, b.sortArtist, a.artistKey, b.artistKey, 0, 0, false)
		}
	case config.LibrarySortArtistAsc, "artist":
		c = compareCollatedText(a.sortArtist, b.sortArtist, a.artistKey, b.artistKey, a.artistBucket, b.artistBucket, true)
		if c == 0 {
			c = compareCollatedText(a.sortTitle, b.sortTitle, a.titleKey, b.titleKey, 0, 0, false)
		}
	case "duration", "duration_desc":
		c = cmp.Compare(b.song.DurationMS, a.song.DurationMS)
	default:
		c = cmp.Compare(b.song.ImportedAt, a.song.ImportedAt)
		if c == 0 {
			c = compareCollatedText(a.sortTitle, b.sortTitle, a.titleKey, b.titleKey, 0, 0, false)
		}
		if c == 0 {
			c = compareCollatedText(a.sortArtist, b.sortArtist, a.artistKey, b.artistKey, 0, 0, false)
		}
	}
	if c == 0 && mode != config.LibrarySortRecentlyImported {
		c = cmp.Compare(b.song.ImportedAt, a.song.ImportedAt)
	}
	if c == 0 {
		c = compareCollatedText(a.sortTitle, b.sortTitle, a.titleKey, b.titleKey, 0, 0, false)
	}
	if c == 0 {
		c = strings.Compare(a.song.Hash, b.song.Hash)
	}
	return c
}

func sortModeOption(store *appstate.Store, mode config.LibrarySortMode) string {
	switch mode {
	case config.LibrarySortTitleAsc:
		return tr(store, "sidebar.sortMode.title_asc")
	case config.LibrarySortArtistAsc:
		return tr(store, "sidebar.sortMode.artist_asc")
	default:
		return tr(store, "sidebar.sortMode.recently_imported")
	}
}

func setSortMode(store *appstate.Store, mode config.LibrarySortMode) {
	store.SortMode.Set(mode)
	if store.Services != nil && store.Services.Config != nil {
		_ = store.Services.Config.Update(func(cfg *config.AppConfig) { cfg.LibrarySortMode = &mode })
	}
}

func alphabetBucketOrderNormalized(value string) byte {
	bucket := alphabetBucketNormalized(value)
	if bucket == "#" {
		return 26
	}
	if len(bucket) == 1 && bucket[0] >= 'A' && bucket[0] <= 'Z' {
		return bucket[0] - 'A'
	}
	return 26
}

func alphabetBucket(s string) string {
	return alphabetBucketNormalized(strings.TrimSpace(norm.NFC.String(s)))
}

func alphabetBucketNormalized(s string) string {
	if s == "" {
		return "#"
	}
	first, _ := utf8.DecodeRuneInString(s)
	if first < utf8.RuneSelf {
		if first >= 'a' && first <= 'z' {
			return string(first - 'a' + 'A')
		}
		if first >= 'A' && first <= 'Z' {
			return string(first)
		}
		return "#"
	}
	if first >= 0x3400 && first <= 0xfaff {
		if initial := hanPinyinInitial(first); initial >= 'A' && initial <= 'Z' {
			return string(initial)
		}
		return "#"
	}
	for _, r := range norm.NFD.String(string(first)) {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r) {
			continue
		}
		if r >= 'a' && r <= 'z' {
			return string(r - 'a' + 'A')
		}
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
		break
	}
	return "#"
}
