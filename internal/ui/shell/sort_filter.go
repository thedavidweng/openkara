package shell

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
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
	song         *model.Song
	sortTitle    string
	sortArtist   string
	titleKey     []byte
	artistKey    []byte
	titleBucket  byte
	artistBucket byte
	searchTitle  string
	searchArtist string
	searchAlbum  string
	searchPath   string
}

func displayTitle(song model.Song) string {
	if song.Title != nil && strings.TrimSpace(*song.Title) != "" {
		return strings.TrimSpace(*song.Title)
	}
	if song.FilePath != nil && *song.FilePath != "" {
		return *song.FilePath
	}
	return ""
}

func displayArtist(song model.Song) string {
	if song.Artist != nil && strings.TrimSpace(*song.Artist) != "" {
		return strings.TrimSpace(*song.Artist)
	}
	return ""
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

func isASCIIString(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func lowerASCIIByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func containsASCIIFold(value, query string) bool {
	if len(query) > len(value) {
		return false
	}
	for start := 0; start+len(query) <= len(value); start++ {
		matched := true
		for i := 0; i < len(query); i++ {
			if lowerASCIIByte(value[start+i]) != lowerASCIIByte(query[i]) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func containsSearchText(value, query string) bool {
	if isASCIIString(value) {
		return isASCIIString(query) && containsASCIIFold(value, query)
	}
	return strings.Contains(lowerSearchText(value), query)
}

func lowerSearchText(value string) string {
	upper := -1
	ascii := true
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= utf8.RuneSelf {
			ascii = false
			break
		}
		if upper < 0 && c >= 'A' && c <= 'Z' {
			upper = i
		}
	}
	if !ascii {
		return strings.ToLower(value)
	}
	if upper < 0 {
		return value
	}
	lowered := []byte(value)
	for i := upper; i < len(lowered); i++ {
		if lowered[i] >= 'A' && lowered[i] <= 'Z' {
			lowered[i] += 'a' - 'A'
		}
	}
	return string(lowered)
}

func normalizeSearchQuery(query string) string {
	return lowerSearchText(strings.TrimSpace(query))
}

func newSongSortFields(song *model.Song, includeSearch bool, primary config.LibrarySortMode) songSortFields {
	fields := songSortFields{song: song}
	switch primary {
	case config.LibrarySortTitleAsc, "title":
		fields.sortTitle = normalizeText(song.Title)
		fields.titleBucket = alphabetBucketOrderNormalized(fields.sortTitle)
	case config.LibrarySortArtistAsc, "artist":
		fields.sortArtist = normalizeText(song.Artist)
		fields.artistBucket = alphabetBucketOrderNormalized(fields.sortArtist)
	}
	if includeSearch {
		fields.searchTitle = displayTitle(*song)
		fields.searchArtist = displayArtist(*song)
		if song.Album != nil {
			fields.searchAlbum = *song.Album
		}
		if song.FilePath != nil {
			fields.searchPath = *song.FilePath
		}
	}
	return fields
}

func ensureSongSortText(fields []songSortFields, title, artist bool) {
	for i := range fields {
		if title && fields[i].sortTitle == "" && fields[i].song.Title != nil {
			fields[i].sortTitle = normalizeText(fields[i].song.Title)
			fields[i].titleBucket = alphabetBucketOrderNormalized(fields[i].sortTitle)
		}
		if artist && fields[i].sortArtist == "" && fields[i].song.Artist != nil {
			fields[i].sortArtist = normalizeText(fields[i].song.Artist)
			fields[i].artistBucket = alphabetBucketOrderNormalized(fields[i].sortArtist)
		}
	}
}

func (fields songSortFields) matchesQuery(query string) bool {
	return containsSearchText(fields.searchTitle, query) ||
		containsSearchText(fields.searchArtist, query) ||
		containsSearchText(fields.searchAlbum, query) ||
		containsSearchText(fields.searchPath, query)
}

func songMatchesQuery(song model.Song, query string) bool {
	query = normalizeSearchQuery(query)
	if query == "" {
		return true
	}
	return newSongSortFields(&song, true, config.LibrarySortRecentlyImported).matchesQuery(query)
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

func filterSongFields(songs []model.Song, query string, mode config.LibrarySortMode) []songSortFields {
	includeSearch := query != ""
	filtered := make([]songSortFields, 0, len(songs))
	for i := range songs {
		fields := newSongSortFields(&songs[i], includeSearch, mode)
		if !includeSearch || fields.matchesQuery(query) {
			filtered = append(filtered, fields)
		}
	}
	return filtered
}

func filterSongsByQuery(songs []model.Song, query string) []model.Song {
	query = normalizeSearchQuery(query)
	if query == "" {
		return append([]model.Song(nil), songs...)
	}
	fields := filterSongFields(songs, query, config.LibrarySortRecentlyImported)
	out := make([]model.Song, len(fields))
	for i := range fields {
		out[i] = *fields[i].song
	}
	return out
}

func compareLibraryText(a, b string) int {
	libraryCollatorMu.Lock()
	defer libraryCollatorMu.Unlock()
	return libraryCollator.CompareString(a, b)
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

func computeSongCollationKeys(buffer *collate.Buffer, fields []songSortFields, title, artist, reuse bool) {
	keys := map[string][]byte{}
	key := func(value string) []byte {
		if !reuse {
			return libraryCollator.KeyFromString(buffer, value)
		}
		if cached, ok := keys[value]; ok {
			return cached
		}
		computed := libraryCollator.KeyFromString(buffer, value)
		keys[value] = computed
		return computed
	}
	for i := range fields {
		if title && fields[i].sortTitle != "" && fields[i].titleKey == nil {
			fields[i].titleKey = key(fields[i].sortTitle)
		}
		if artist && fields[i].sortArtist != "" && fields[i].artistKey == nil {
			fields[i].artistKey = key(fields[i].sortArtist)
		}
	}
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

func hasDuplicateTextPrimary(fields []songSortFields, title bool) bool {
	seen := make(map[uint64]struct{}, len(fields))
	for i := range fields {
		var h uint64
		if title {
			if fields[i].sortTitle == "" {
				h = 1
			} else {
				h = hashCollationKey(fields[i].titleKey, fields[i].titleBucket)
			}
		} else {
			if fields[i].sortArtist == "" {
				h = 1
			} else {
				h = hashCollationKey(fields[i].artistKey, fields[i].artistBucket)
			}
		}
		if _, ok := seen[h]; ok {
			return true
		}
		seen[h] = struct{}{}
	}
	return false
}

func hasDuplicateInt64(values []int64) bool {
	seen := make(map[int64]struct{}, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			return true
		}
		seen[value] = struct{}{}
	}
	return false
}

func filteredSortedSongs(songs []model.Song, query string, mode config.LibrarySortMode) []model.Song {
	fields := filterSongFields(songs, normalizeSearchQuery(query), mode)
	libraryCollatorMu.Lock()
	var buffer collate.Buffer
	switch mode {
	case config.LibrarySortTitleAsc, "title":
		computeSongCollationKeys(&buffer, fields, true, false, false)
		if hasDuplicateTextPrimary(fields, true) {
			ensureSongSortText(fields, true, true)
			computeSongCollationKeys(&buffer, fields, true, true, true)
		}
	case config.LibrarySortArtistAsc, "artist":
		computeSongCollationKeys(&buffer, fields, false, true, true)
		if hasDuplicateTextPrimary(fields, false) {
			ensureSongSortText(fields, true, true)
			computeSongCollationKeys(&buffer, fields, true, true, true)
		}
	case "duration", "duration_desc":
		values := make([]int64, len(fields))
		for i := range fields {
			values[i] = fields[i].song.DurationMS
		}
		if hasDuplicateInt64(values) {
			ensureSongSortText(fields, true, true)
			computeSongCollationKeys(&buffer, fields, true, true, true)
		}
	default:
		values := make([]int64, len(fields))
		for i := range fields {
			values[i] = fields[i].song.ImportedAt
		}
		if hasDuplicateInt64(values) {
			ensureSongSortText(fields, true, true)
			computeSongCollationKeys(&buffer, fields, true, true, true)
		}
	}
	libraryCollatorMu.Unlock()
	order := make([]int, len(fields))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return compareSongFields(&fields[a], &fields[b], mode) })
	out := make([]model.Song, len(fields))
	for i, index := range order {
		out[i] = *fields[index].song
	}
	return out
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

func alphabetBucketOrder(value string) byte {
	return alphabetBucketOrderNormalized(strings.TrimSpace(norm.NFC.String(value)))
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

func alphabetIndex(songs []model.Song, mode config.LibrarySortMode) map[string]int {
	out := map[string]int{}
	for i, song := range songs {
		key := displayTitle(song)
		if mode == config.LibrarySortArtistAsc {
			key = displayArtist(song)
		}
		bucket := alphabetBucket(key)
		if _, ok := out[bucket]; !ok {
			out[bucket] = i
		}
	}
	return out
}
