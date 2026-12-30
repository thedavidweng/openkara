package shell

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songsearch"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"golang.org/x/text/collate"
)

type songMetadataFingerprint struct {
	FilePath           string
	AudioSourceKind    model.AudioSourceKind
	CdgPath            string
	MediaGContainer    model.MediaGContainer
	Languages          string
	Title              string
	Artist             string
	Album              string
	DurationMS         int64
	ArtworkThumbPath   string
	ArtworkPreviewPath string
	ImportedAt         int64
	OriginalExt        string
	Flags              uint16
}

const (
	songFingerprintFilePathSet uint16 = 1 << iota
	songFingerprintCdgPathSet
	songFingerprintMediaGContainerSet
	songFingerprintInstrumental
	songFingerprintLanguagesChosen
	songFingerprintTitleSet
	songFingerprintArtistSet
	songFingerprintAlbumSet
	songFingerprintHasCoverArt
	songFingerprintArtworkThumbPathSet
	songFingerprintOriginalExtSet
)

func fingerprintSongMetadata(song *model.Song) songMetadataFingerprint {
	fingerprint := songMetadataFingerprint{
		AudioSourceKind:    song.AudioSourceKind,
		DurationMS:         song.DurationMS,
		ArtworkPreviewPath: song.ArtworkPreviewPath,
		ImportedAt:         song.ImportedAt,
	}
	if song.FilePath != nil {
		fingerprint.FilePath = *song.FilePath
		fingerprint.Flags |= songFingerprintFilePathSet
	}
	if song.CdgPath != nil {
		fingerprint.CdgPath = *song.CdgPath
		fingerprint.Flags |= songFingerprintCdgPathSet
	}
	if song.MediaGContainer != nil {
		fingerprint.MediaGContainer = *song.MediaGContainer
		fingerprint.Flags |= songFingerprintMediaGContainerSet
	}
	if song.Instrumental {
		fingerprint.Flags |= songFingerprintInstrumental
	}
	fingerprint.Languages = strings.Join(song.Languages, ",")
	if song.LanguagesChosen {
		fingerprint.Flags |= songFingerprintLanguagesChosen
	}
	if song.Title != nil {
		fingerprint.Title = *song.Title
		fingerprint.Flags |= songFingerprintTitleSet
	}
	if song.Artist != nil {
		fingerprint.Artist = *song.Artist
		fingerprint.Flags |= songFingerprintArtistSet
	}
	if song.Album != nil {
		fingerprint.Album = *song.Album
		fingerprint.Flags |= songFingerprintAlbumSet
	}
	if song.HasCoverArt {
		fingerprint.Flags |= songFingerprintHasCoverArt
	}
	if song.ArtworkThumbPath != nil {
		fingerprint.ArtworkThumbPath = *song.ArtworkThumbPath
		fingerprint.Flags |= songFingerprintArtworkThumbPathSet
	}
	if song.OriginalExt != nil {
		fingerprint.OriginalExt = *song.OriginalExt
		fingerprint.Flags |= songFingerprintOriginalExtSet
	}
	return fingerprint
}

type libraryIndexRow struct {
	song             model.Song
	fingerprint      songMetadataFingerprint
	fields           songSortFields
	ordinal          int
	present          bool
	separated        bool
	titleRailBucket  byte
	artistRailBucket byte

	titleTextReady  bool
	artistTextReady bool
}

func initLibraryIndexRow(row *libraryIndexRow, song *model.Song, ordinal int) *libraryIndexRow {
	row.song = *song
	row.ordinal = ordinal
	row.rebuild()
	return row
}

func newLibraryIndexRow(song *model.Song, ordinal int) *libraryIndexRow {
	return initLibraryIndexRow(&libraryIndexRow{}, song, ordinal)
}

func (row *libraryIndexRow) rebuild() {
	row.fingerprint = fingerprintSongMetadata(&row.song)
	row.fields = newSongSortFields(&row.song, true, config.LibrarySortRecentlyImported)
	row.titleTextReady = false
	row.artistTextReady = false
	row.separated = row.song.IsRemoteStems()
}

func alphabetRailOrder(value string) byte {
	bucket := alphabetBucket(value)
	if bucket == "#" {
		return 26
	}
	return bucket[0] - 'A'
}

func (row *libraryIndexRow) ensureSortText(title, artist bool) {
	if title && !row.titleTextReady {
		row.fields.sortTitle = normalizeText(row.song.Title)
		row.fields.titleBucket = alphabetBucketOrderNormalized(row.fields.sortTitle)
		row.titleRailBucket = alphabetRailOrder(displayTitle(row.song))
		row.titleTextReady = true
	}
	if artist && !row.artistTextReady {
		row.fields.sortArtist = normalizeText(row.song.Artist)
		row.fields.artistBucket = alphabetBucketOrderNormalized(row.fields.sortArtist)
		row.artistRailBucket = alphabetRailOrder(displayArtist(row.song))
		row.artistTextReady = true
	}
}

func (row *libraryIndexRow) update(song *model.Song, ordinal int) bool {
	row.ordinal = ordinal
	row.present = true
	fingerprint := fingerprintSongMetadata(song)
	if fingerprint == row.fingerprint {
		return false
	}
	row.song = *song
	row.rebuild()
	return true
}

func (row *libraryIndexRow) matchesQuery(query songsearch.Query) bool {
	return row.fields.matchesQuery(query)
}

type libraryViewKey struct {
	query         string
	mode          config.LibrarySortMode
	separatedOnly bool
}

// LibraryView is the sidebar's prepared view-model for one library query,
// sort mode, and separated-only filter generation.
type LibraryView struct {
	Songs         []model.Song
	AlphabetIndex map[string]int
	Generation    uint64
	Query         string
	Mode          config.LibrarySortMode
	SeparatedOnly bool
}

type librarySortOrder struct {
	rows []*libraryIndexRow
}

type cachedLibraryView struct {
	view LibraryView
	rows []*libraryIndexRow
}

// LibraryIndex is the sidebar's persistent incremental library index. Song
// rows keyed by hash retain normalized search text, collation keys, alphabet
// buckets, timestamps, and separated state across UI re-renders; only rows
// whose metadata fingerprint changes are rebuilt when a snapshot arrives.
type LibraryIndex struct {
	mu             sync.Mutex
	rows           map[string]*libraryIndexRow
	generation     uint64
	orders         map[config.LibrarySortMode]*librarySortOrder
	views          map[libraryViewKey]cachedLibraryView
	viewQueries    int
	separatedCount int
}

func NewLibraryIndex() *LibraryIndex {
	return &LibraryIndex{
		rows:   map[string]*libraryIndexRow{},
		orders: map[config.LibrarySortMode]*librarySortOrder{},
		views:  map[libraryViewKey]cachedLibraryView{},
	}
}

func (index *LibraryIndex) invalidateSongsLocked() {
	index.generation++
	index.orders = map[config.LibrarySortMode]*librarySortOrder{}
	index.views = map[libraryViewKey]cachedLibraryView{}
	index.viewQueries = 0
}

// UpdateSongs incrementally reconciles a library snapshot. Rows whose metadata
// is unchanged keep every cached normalized string and collation key.
func (index *LibraryIndex) UpdateSongs(songs []model.Song) {
	index.mu.Lock()
	defer index.mu.Unlock()
	for _, row := range index.rows {
		row.present = false
	}
	changed := false
	var slab []libraryIndexRow
	slabUsed := 0
	if len(index.rows) == 0 && len(songs) != 0 {
		slab = make([]libraryIndexRow, len(songs))
	}
	for i := range songs {
		song := &songs[i]
		row, ok := index.rows[song.Hash]
		if !ok {
			if slabUsed < len(slab) {
				row = initLibraryIndexRow(&slab[slabUsed], song, i)
				slabUsed++
			} else {
				row = newLibraryIndexRow(song, i)
			}
			row.present = true
			index.rows[song.Hash] = row
			changed = true
			continue
		}
		if row.ordinal != i {
			changed = true
		}
		if row.update(song, i) {
			changed = true
		}
	}
	for hash, row := range index.rows {
		if !row.present {
			delete(index.rows, hash)
			changed = true
		}
	}
	index.separatedCount = 0
	for _, row := range index.rows {
		if row.separated {
			index.separatedCount++
		}
	}
	if changed {
		index.invalidateSongsLocked()
	}
}

// UpdateSeparations refreshes the separated flag used by the separated-only
// library filter. Progress-only updates do not invalidate prepared views.
func (index *LibraryIndex) UpdateSeparations(statuses map[string]model.SeparationStatus) {
	index.mu.Lock()
	defer index.mu.Unlock()
	changed := false
	separatedCount := 0
	for hash, row := range index.rows {
		separated := row.song.IsRemoteStems()
		if status, ok := statuses[hash]; ok {
			separated = status.State == model.SeparationCompleted
		}
		if row.separated != separated {
			row.separated = separated
			changed = true
		}
		if separated {
			separatedCount++
		}
	}
	index.separatedCount = separatedCount
	if changed {
		index.generation++
		index.views = map[libraryViewKey]cachedLibraryView{}
		index.viewQueries = 0
	}
}

func ensureLibrarySortText(rows []*libraryIndexRow, title, artist bool) {
	for _, row := range rows {
		row.ensureSortText(title, artist)
	}
}

func ensureLibraryRowKeys(rows []*libraryIndexRow, title, artist bool) {
	libraryCollatorMu.Lock()
	defer libraryCollatorMu.Unlock()
	var buffer collateBuffer
	for _, row := range rows {
		if title && row.fields.sortTitle != "" && row.fields.titleKey == nil {
			row.fields.titleKey = buffer.keyFromString(row.fields.sortTitle)
		}
		if artist && row.fields.sortArtist != "" && row.fields.artistKey == nil {
			row.fields.artistKey = buffer.keyFromString(row.fields.sortArtist)
		}
	}
}

// collateBuffer wraps collate.Buffer so key generation stays local to the
// index while using the same zh-Hans-CN collator as the legacy comparator.
type collateBuffer struct {
	buffer collate.Buffer
}

func (buffer *collateBuffer) keyFromString(value string) []byte {
	return libraryCollator.KeyFromString(&buffer.buffer, value)
}

func duplicateLibraryPrimary(rows []*libraryIndexRow, title bool) bool {
	seen := make(map[uint64]struct{}, len(rows))
	for _, row := range rows {
		var h uint64
		if title {
			if row.fields.sortTitle == "" {
				h = 1
			} else {
				h = hashCollationKey(row.fields.titleKey, row.fields.titleBucket)
			}
		} else {
			if row.fields.sortArtist == "" {
				h = 1
			} else {
				h = hashCollationKey(row.fields.artistKey, row.fields.artistBucket)
			}
		}
		if _, ok := seen[h]; ok {
			return true
		}
		seen[h] = struct{}{}
	}
	return false
}

func duplicateLibraryInt64(rows []*libraryIndexRow, duration bool) bool {
	seen := make(map[int64]struct{}, len(rows))
	for _, row := range rows {
		value := row.song.ImportedAt
		if duration {
			value = row.song.DurationMS
		}
		if _, ok := seen[value]; ok {
			return true
		}
		seen[value] = struct{}{}
	}
	return false
}

func compareLibraryIndexRows(a, b *libraryIndexRow, mode config.LibrarySortMode) int {
	if c := compareSongFields(&a.fields, &b.fields, mode); c != 0 {
		return c
	}
	return cmp.Compare(a.ordinal, b.ordinal)
}

func (index *LibraryIndex) orderLocked(mode config.LibrarySortMode) *librarySortOrder {
	if order, ok := index.orders[mode]; ok {
		return order
	}
	rows := make([]*libraryIndexRow, 0, len(index.rows))
	for _, row := range index.rows {
		rows = append(rows, row)
	}
	switch mode {
	case config.LibrarySortTitleAsc, "title":
		ensureLibrarySortText(rows, true, false)
		ensureLibraryRowKeys(rows, true, false)
		if duplicateLibraryPrimary(rows, true) {
			ensureLibrarySortText(rows, true, true)
			ensureLibraryRowKeys(rows, true, true)
		}
	case config.LibrarySortArtistAsc, "artist":
		ensureLibrarySortText(rows, false, true)
		ensureLibraryRowKeys(rows, false, true)
		if duplicateLibraryPrimary(rows, false) {
			ensureLibrarySortText(rows, true, true)
			ensureLibraryRowKeys(rows, true, true)
		}
	case "duration", "duration_desc":
		if duplicateLibraryInt64(rows, true) {
			ensureLibrarySortText(rows, true, true)
			ensureLibraryRowKeys(rows, true, true)
		}
	default:
		if duplicateLibraryInt64(rows, false) {
			ensureLibrarySortText(rows, true, true)
			ensureLibraryRowKeys(rows, true, true)
		}
	}
	slices.SortStableFunc(rows, func(a, b *libraryIndexRow) int { return compareLibraryIndexRows(a, b, mode) })
	order := &librarySortOrder{rows: rows}
	index.orders[mode] = order
	return order
}

var alphabetLetters = [...]string{
	"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L", "M",
	"N", "O", "P", "Q", "R", "S", "T", "U", "V", "W", "X", "Y", "Z", "#",
}

func alphabetLetterFromOrder(bucket byte) string {
	if bucket >= 26 {
		return "#"
	}
	return alphabetLetters[bucket]
}

func buildLibraryAlphabetIndex(rows []*libraryIndexRow, mode config.LibrarySortMode) map[string]int {
	out := map[string]int{}
	if railSortMode(mode) == "" {
		return out
	}
	for i, row := range rows {
		bucket := row.titleRailBucket
		if mode == config.LibrarySortArtistAsc {
			bucket = row.artistRailBucket
		}
		letter := alphabetLetterFromOrder(bucket)
		if _, ok := out[letter]; !ok {
			out[letter] = i
		}
	}
	return out
}

// FilterOrderedSongs applies a query to songs in a caller-supplied order while
// reusing the index's folded search documents. Playlist views use this because
// their order is not a library sort order.
func (index *LibraryIndex) FilterOrderedSongs(songs []model.Song, rawQuery string) []model.Song {
	query := songsearch.ParseQuery(rawQuery)
	if query.Empty() {
		return append([]model.Song(nil), songs...)
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	filtered := make([]model.Song, 0, len(songs))
	for i := range songs {
		row := index.rows[songs[i].Hash]
		if row == nil {
			if songsearch.NewDocument(songs[i]).Matches(query) {
				filtered = append(filtered, songs[i])
			}
			continue
		}
		if row.matchesQuery(query) {
			filtered = append(filtered, songs[i])
		}
	}
	return filtered
}

func (index *LibraryIndex) findPrefixViewLocked(key libraryViewKey) (cachedLibraryView, bool) {
	var best cachedLibraryView
	bestLen := -1
	for candidateKey, cached := range index.views {
		if candidateKey.mode != key.mode || candidateKey.separatedOnly != key.separatedOnly {
			continue
		}
		if len(candidateKey.query) <= bestLen {
			continue
		}
		if strings.HasPrefix(key.query, candidateKey.query) {
			best = cached
			bestLen = len(candidateKey.query)
		}
	}
	return best, bestLen >= 0
}

func (index *LibraryIndex) storeViewLocked(key libraryViewKey, entry cachedLibraryView) {
	if index.viewQueries >= 64 {
		index.views = map[libraryViewKey]cachedLibraryView{}
		index.viewQueries = 0
	}
	index.views[key] = entry
	index.viewQueries++
}

// View returns the prepared immutable view-model for one sidebar state. Repeat
// queries and sort-mode switches reuse the cached row metadata, ordering, row
// copies, and alphabet rail until the underlying snapshot generation changes.
func (index *LibraryIndex) View(rawQuery string, mode config.LibrarySortMode, separatedOnly bool) LibraryView {
	query := songsearch.ParseQuery(rawQuery)
	key := libraryViewKey{query: query.String(), mode: mode, separatedOnly: separatedOnly}
	index.mu.Lock()
	defer index.mu.Unlock()
	if cached, ok := index.views[key]; ok {
		return cached.view
	}
	var matched []*libraryIndexRow
	if !query.Empty() {
		if source, ok := index.findPrefixViewLocked(key); ok {
			candidates := source.rows
			allMatched := true
			for i, row := range candidates {
				if !row.matchesQuery(query) {
					if allMatched {
						allMatched = false
						matched = make([]*libraryIndexRow, i, len(candidates)-1)
						copy(matched, candidates[:i])
					}
					continue
				}
				if !allMatched {
					matched = append(matched, row)
				}
			}
			if allMatched {
				view := LibraryView{
					Songs:         source.view.Songs,
					AlphabetIndex: source.view.AlphabetIndex,
					Generation:    index.generation,
					Query:         key.query,
					Mode:          mode,
					SeparatedOnly: separatedOnly,
				}
				index.storeViewLocked(key, cachedLibraryView{view: view, rows: source.rows})
				return view
			}
		}
	}
	if matched == nil {
		order := index.orderLocked(mode)
		if query.Empty() && !separatedOnly {
			matched = order.rows
		} else {
			matched = make([]*libraryIndexRow, 0, len(order.rows))
			for _, row := range order.rows {
				if separatedOnly && !row.separated {
					continue
				}
				if !query.Empty() && !row.matchesQuery(query) {
					continue
				}
				matched = append(matched, row)
			}
		}
	}
	songs := make([]model.Song, len(matched))
	for i, row := range matched {
		songs[i] = row.song
	}
	view := LibraryView{
		Songs:         songs,
		AlphabetIndex: buildLibraryAlphabetIndex(matched, mode),
		Generation:    index.generation,
		Query:         key.query,
		Mode:          mode,
		SeparatedOnly: separatedOnly,
	}
	index.storeViewLocked(key, cachedLibraryView{view: view, rows: matched})
	return view
}

// SeparatedCount returns the prepared count for the sidebar's separated row.
func (index *LibraryIndex) SeparatedCount() int {
	index.mu.Lock()
	defer index.mu.Unlock()
	return index.separatedCount
}

func sidebarLibraryView(store *appstate.Store, index *LibraryIndex, separatedOnly bool) LibraryView {
	index.UpdateSongs(store.Songs.Get())
	index.UpdateSeparations(store.SeparationProgress.Get())
	return index.View(store.SearchQuery.Get(), store.SortMode.Get(), separatedOnly)
}

func useSidebarLibraryIndex(store *appstate.Store, index *LibraryIndex, libraryFilter *ui.Signal[string]) *ui.Memo[LibraryView] {
	return ui.NewMemoFunc(func() LibraryView {
		return sidebarLibraryView(store, index, libraryFilter.Get() == "separated")
	}, func(a, b LibraryView) bool {
		return a.Generation == b.Generation && a.Query == b.Query && a.Mode == b.Mode && a.SeparatedOnly == b.SeparatedOnly
	})
}
