package lyrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

type Update struct {
	SongID string
	Lyrics *model.LyricsDocument
}

type Options struct {
	DBPath       string
	LibraryRoot  string
	HTTP         HTTPDoer
	AMLLBaseURL  string
	LRCLIBURL    string
	LrcAPIURL    string
	TrackFetcher TrackFetcher
	// Sources returns the IDs of the enabled online sources in the user's
	// order. It is read on each lookup; nil means DefaultSourceOrder.
	Sources       func() []string
	MusixmatchURL string
	MusixmatchKey func() string
	OnUpdate      func(Update)
	OnMutation    func()
}

type inflightLookup struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	doc     model.LyricsDocument
	err     error
}

type Service struct {
	db          *cache.DB
	libraryRoot string
	providers   providers
	sources     func() []string
	onUpdate    func(Update)
	onMutation  func()

	mu        sync.Mutex
	closed    bool
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	upgrading map[string]struct{}
	inflight  map[string]*inflightLookup
	// retryAfter holds back the next upgrade of a song whose last one failed,
	// so that an unreachable source is not asked at every playback.
	retryAfter map[string]time.Time

	cacheMu  sync.RWMutex
	memCache map[string]memLyricsEntry
	version  atomic.Uint64
}

type memLyricsEntry struct {
	doc                model.LyricsDocument
	absent             bool
	fetchedAt          int64
	pinned             bool
	wordTimedCheckedAt *int64
}

func New(opts Options) (*Service, error) {
	if opts.DBPath == "" {
		return nil, errors.New("lyrics: DBPath is required")
	}
	db, err := cache.Open(opts.DBPath)
	if err != nil {
		return nil, err
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	s := &Service{
		db:          db,
		libraryRoot: opts.LibraryRoot,
		sources:     opts.Sources,
		onUpdate:    opts.OnUpdate,
		onMutation:  opts.OnMutation,
		bgCtx:       bgCtx,
		bgCancel:    bgCancel,
		upgrading:   make(map[string]struct{}),
		inflight:    make(map[string]*inflightLookup),
		retryAfter:  make(map[string]time.Time),
		memCache:    map[string]memLyricsEntry{},
	}
	s.providers = newProviders(opts)
	return s, nil
}

func (s *Service) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.bgCancel()
	}
	s.mu.Unlock()
	s.bgWG.Wait()
	s.clearMemCache()
	return s.db.Close()
}

// Version returns a monotonic counter incremented on every lyrics mutation.
func (s *Service) Version() uint64 { return s.version.Load() }

// InvalidateMemory discards lyrics materialized in memory after writes that
// bypass this service, such as bulk library imports or song metadata edits.
func (s *Service) InvalidateMemory() {
	s.clearMemCache()
	s.version.Add(1)
}

func (s *Service) getMemCache(songID string) (memLyricsEntry, bool) {
	s.cacheMu.RLock()
	entry, ok := s.memCache[songID]
	s.cacheMu.RUnlock()
	return entry, ok
}

func (s *Service) setMemCache(songID string, entry memLyricsEntry) {
	s.cacheMu.Lock()
	if s.memCache == nil {
		s.memCache = map[string]memLyricsEntry{}
	}
	s.memCache[songID] = entry
	s.cacheMu.Unlock()
}

func (s *Service) deleteMemCache(songID string) {
	s.cacheMu.Lock()
	delete(s.memCache, songID)
	s.cacheMu.Unlock()
}

func (s *Service) clearMemCache() {
	s.cacheMu.Lock()
	clear(s.memCache)
	s.cacheMu.Unlock()
}

func (s *Service) stampMemProbe(songID string, now int64) {
	s.cacheMu.Lock()
	if entry, ok := s.memCache[songID]; ok {
		ts := now
		entry.wordTimedCheckedAt = &ts
		s.memCache[songID] = entry
	}
	s.cacheMu.Unlock()
}

type cachedLyrics struct {
	raw                string
	source             string
	offsetMS           int64
	wordTimedCheckedAt *int64
	fetchedAt          int64
	pinned             bool
}

type songRow struct {
	hash, filePath, title, artist, album, container string
	durationMS                                      int64
}

func (s *Service) song(ctx context.Context, songID string) (songRow, error) {
	var row songRow
	var filePath, title, artist, album, container sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT hash,file_path,title,artist,album,duration_ms,COALESCE(media_g_container,'') FROM songs WHERE hash=?`, songID).
		Scan(&row.hash, &filePath, &title, &artist, &album, &row.durationMS, &container)
	if errors.Is(err, sql.ErrNoRows) {
		return row, fmt.Errorf("song not found: %s", songID)
	}
	row.filePath, row.title, row.artist, row.album, row.container = filePath.String, title.String, artist.String, album.String, container.String
	return row, err
}

func (s *Service) cacheEntry(ctx context.Context, songID string) (*cachedLyrics, error) {
	stored, err := s.db.GetLyrics(ctx, songID)
	if stored == nil || err != nil {
		return nil, err
	}
	return &cachedLyrics{raw: stored.LRC, source: stored.Source, offsetMS: stored.OffsetMS, wordTimedCheckedAt: stored.WordTimedCheckedAt, fetchedAt: stored.FetchedAt, pinned: stored.Pinned}, nil
}

func dbSource(source model.LyricsSource) string {
	if source == model.LyricsSourceLRCLib {
		return "lrclib"
	}
	return string(source)
}

func ipcSource(source string) model.LyricsSource {
	if source == "lrclib" {
		return model.LyricsSourceLRCLib
	}
	return model.LyricsSource(source)
}

// canUpgrade reports whether an automatic lookup may replace lyrics with a
// finer timing level. It must never replace the user's own choice or edit.
func canUpgrade(source model.LyricsSource, timing model.LyricsTimingKind, pinned bool) bool {
	return !pinned && !isManualSource(source) && timing != model.LyricsTimingWord
}

func wordTimedProbeFreshAt(checkedAt *int64) bool {
	return checkedAt != nil && unixNow()-*checkedAt <= 7*24*60*60
}

func wordTimedProbeFresh(entry *cachedLyrics) bool {
	return entry != nil && wordTimedProbeFreshAt(entry.wordTimedCheckedAt)
}

func (s *Service) notifyMutation() {
	if s.onMutation != nil {
		s.onMutation()
	}
}
func (s *Service) upsert(ctx context.Context, songID, raw string, source model.LyricsSource, offsetMS int64, probe *int64) error {
	return s.upsertEntry(ctx, cache.LyricsCacheEntry{SongHash: songID, LRC: raw, Source: dbSource(source), OffsetMS: offsetMS, FetchedAt: unixNow(), WordTimedCheckedAt: probe})
}

func (s *Service) upsertEntry(ctx context.Context, entry cache.LyricsCacheEntry) error {
	songID := entry.SongHash
	if err := s.db.UpsertLyrics(ctx, entry); err != nil {
		return err
	}
	s.deleteMemCache(songID)
	s.version.Add(1)
	s.notifyMutation()
	return nil
}

func (s *Service) replaceCachedLyrics(ctx context.Context, songID string, expected *cachedLyrics, raw string, source model.LyricsSource, offsetMS int64, probe *int64) (bool, int64, error) {
	if expected == nil {
		return false, 0, nil
	}
	fetchedAt := unixNow()
	var expectedProbe any
	if expected.wordTimedCheckedAt != nil {
		expectedProbe = *expected.wordTimedCheckedAt
	}
	var newProbe any
	if probe != nil {
		newProbe = *probe
	}
	result, err := s.db.ExecContext(
		ctx,
		`UPDATE lyrics SET lrc=?, source=?, offset_ms=?, fetched_at=?, word_timed_checked_at=?
		 WHERE song_hash=? AND lrc=? AND source=? AND offset_ms=? AND fetched_at=? AND pinned=0 AND word_timed_checked_at IS ?`,
		raw, dbSource(source), offsetMS, fetchedAt, newProbe,
		songID, expected.raw, expected.source, expected.offsetMS, expected.fetchedAt, expectedProbe,
	)
	if err != nil {
		return false, 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, 0, err
	}
	if affected == 0 {
		return false, 0, nil
	}
	s.deleteMemCache(songID)
	s.version.Add(1)
	s.notifyMutation()
	return true, fetchedAt, nil
}

func (s *Service) markAbsent(ctx context.Context, songID string) {
	if err := s.upsert(ctx, songID, "", model.LyricsSource("absent"), 0, nil); err == nil {
		s.setMemCache(songID, memLyricsEntry{absent: true, fetchedAt: unixNow()})
	}
}

func documentFromRaw(songID, raw string, source *model.LyricsSource, offsetMS int64) (model.LyricsDocument, error) {
	lines, err := ParseAuto(raw)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	lines = splitCompanionRomanization(lines)
	timing := model.LyricsTimingLine
	if HasWordTokens(lines) {
		timing = model.LyricsTimingWord
	} else if len(lines) == 0 {
		lines, timing = ParsePlainText(raw), model.LyricsTimingPlain
	}
	return model.LyricsDocument{SongID: songID, Lines: lines, Source: source, OffsetMS: offsetMS, RawLRC: raw, Timing: timing}, nil
}

func emptyDocument(songID string) model.LyricsDocument {
	return model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{}, Timing: model.LyricsTimingPlain}
}

func (s *Service) SetUpdateHook(hook func(Update)) {
	s.mu.Lock()
	s.onUpdate = hook
	s.mu.Unlock()
}

func (s *Service) publish(songID string, doc *model.LyricsDocument) {
	s.mu.Lock()
	hook := s.onUpdate
	s.mu.Unlock()
	if hook != nil {
		hook(Update{SongID: songID, Lyrics: doc})
	}
}

func (s *Service) storeDocument(ctx context.Context, songID, raw string, source model.LyricsSource, probe *int64) (model.LyricsDocument, error) {
	offset := OffsetMSForRaw(raw)
	return s.storeEntry(ctx, cache.LyricsCacheEntry{SongHash: songID, LRC: raw, Source: dbSource(source), OffsetMS: offset, FetchedAt: unixNow(), WordTimedCheckedAt: probe})
}

func (s *Service) storeEntry(ctx context.Context, entry cache.LyricsCacheEntry) (model.LyricsDocument, error) {
	source := ipcSource(entry.Source)
	doc, err := documentFromRaw(entry.SongHash, entry.LRC, &source, entry.OffsetMS)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if err := s.keepCurrentCandidate(ctx, entry.SongHash, false); err != nil {
		return model.LyricsDocument{}, err
	}
	if err := s.upsertEntry(ctx, entry); err != nil {
		return model.LyricsDocument{}, err
	}
	if err := s.keepCurrentCandidate(ctx, entry.SongHash, true); err != nil {
		return model.LyricsDocument{}, err
	}
	s.setMemCache(entry.SongHash, memLyricsEntry{doc: doc, fetchedAt: entry.FetchedAt, pinned: entry.Pinned, wordTimedCheckedAt: entry.WordTimedCheckedAt})
	s.publish(entry.SongHash, &doc)
	return doc, nil
}

func lookupQuery(song songRow) (LookupQuery, bool) {
	if song.title == "" || song.artist == "" {
		return LookupQuery{}, false
	}
	query := LookupQuery{TrackName: song.title, ArtistName: song.artist, AlbumName: song.album}
	if song.durationMS >= 1000 {
		seconds := uint64(song.durationMS / 1000)
		query.DurationSeconds = &seconds
	}
	return query, true
}

func (s *Service) cachedOrAbsent(ctx context.Context, songID string, entry *cachedLyrics) (model.LyricsDocument, bool, error) {
	if entry == nil {
		return model.LyricsDocument{}, false, nil
	}
	if entry.source == "absent" {
		if unixNow()-entry.fetchedAt < 7*24*60*60 {
			return emptyDocument(songID), true, nil
		}
		return model.LyricsDocument{}, false, nil
	}
	source := ipcSource(entry.source)
	doc, err := documentFromRaw(songID, entry.raw, &source, entry.offsetMS)
	return doc, err == nil, err
}

func (s *Service) scheduleWordTimedUpgrade(songID string, entry *cachedLyrics) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if _, exists := s.upgrading[songID]; exists || time.Now().Before(s.retryAfter[songID]) {
		s.mu.Unlock()
		return
	}
	s.upgrading[songID] = struct{}{}
	s.bgWG.Add(1)
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.upgrading, songID)
			s.mu.Unlock()
			s.bgWG.Done()
		}()
		song, err := s.song(s.bgCtx, songID)
		if err != nil {
			return
		}
		updated, _, err := s.upgradeWordTimed(s.bgCtx, song, entry)
		if err != nil || updated != nil && updated.wordTimedCheckedAt == nil {
			s.mu.Lock()
			s.retryAfter[songID] = time.Now().Add(time.Hour)
			s.mu.Unlock()
		}
	}()
}

func (s *Service) fetchUncached(ctx context.Context, songID string) (model.LyricsDocument, error) {
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if local := s.fetchLocal(song); len(local) > 0 {
		s.saveCandidates(ctx, songID, local)
		best := bestLyrics(local, nil)
		doc, err := s.storeDocument(ctx, songID, best.raw, best.source, nil)
		if err == nil {
			s.upgradeStored(ctx, songID)
		}
		return doc, err
	}
	query, ok := lookupQuery(song)
	if !ok {
		return emptyDocument(songID), nil
	}
	result := fetchOnline(ctx, query, s.onlineSources(), betterSourceGrace)
	if err := ctx.Err(); err != nil {
		return model.LyricsDocument{}, err
	}
	s.saveCandidates(ctx, songID, result.found)
	// The user can choose or write lyrics while the lookup runs.
	if doc, entry, err := s.currentDocument(ctx, songID); err != nil || entry != nil {
		return doc, err
	}
	if result.best != nil {
		doc, err := s.storeDocument(ctx, songID, result.best.raw, result.best.source, probeStamp(result))
		if err == nil && result.unfinished {
			s.upgradeStored(ctx, songID)
		}
		return doc, err
	}
	if result.err != nil {
		return model.LyricsDocument{}, result.err
	}
	s.markAbsent(ctx, songID)
	return emptyDocument(songID), nil
}

// upgradeStored starts the background search for a finer timing level than the
// lyrics just stored.
func (s *Service) upgradeStored(ctx context.Context, songID string) {
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil || entry == nil || wordTimedProbeFresh(entry) {
		return
	}
	if doc, err := cachedDocument(songID, entry); err == nil && canUpgrade(*doc.Source, doc.Timing, entry.pinned) {
		s.scheduleWordTimedUpgrade(songID, entry)
	}
}

func (s *Service) fetchUncachedCoalesced(ctx context.Context, songID string) (model.LyricsDocument, error) {
	if err := ctx.Err(); err != nil {
		return model.LyricsDocument{}, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return model.LyricsDocument{}, context.Canceled
	}
	call, ok := s.inflight[songID]
	if ok {
		call.waiters++
		s.mu.Unlock()
	} else {
		lookupCtx, cancel := context.WithCancel(s.bgCtx)
		call = &inflightLookup{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		s.inflight[songID] = call
		s.bgWG.Add(1)
		s.mu.Unlock()

		go func() {
			defer func() {
				cancel()
				s.mu.Lock()
				if s.inflight[songID] == call {
					delete(s.inflight, songID)
				}
				s.mu.Unlock()
				close(call.done)
				s.bgWG.Done()
			}()
			call.doc, call.err = s.fetchUncached(lookupCtx, songID)
		}()
	}

	select {
	case <-call.done:
		return call.doc, call.err
	case <-ctx.Done():
		s.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if s.inflight[songID] == call {
				delete(s.inflight, songID)
			}
			call.cancel()
		}
		s.mu.Unlock()
		return model.LyricsDocument{}, ctx.Err()
	}
}

func memEntry(doc model.LyricsDocument, entry *cachedLyrics) memLyricsEntry {
	return memLyricsEntry{doc: doc, fetchedAt: entry.fetchedAt, pinned: entry.pinned, wordTimedCheckedAt: entry.wordTimedCheckedAt}
}

func (s *Service) Lyrics(ctx context.Context, songID string, positionMS *uint64) (model.LyricsDocument, error) {
	_ = positionMS
	if cached, ok := s.getMemCache(songID); ok {
		if cached.absent {
			if unixNow()-cached.fetchedAt < 7*24*60*60 {
				return emptyDocument(songID), nil
			}
			s.deleteMemCache(songID)
		} else if !canUpgrade(*cached.doc.Source, cached.doc.Timing, cached.pinned) || wordTimedProbeFreshAt(cached.wordTimedCheckedAt) {
			return cached.doc, nil
		}
	}
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if doc, ok, err := s.cachedOrAbsent(ctx, songID, entry); ok || err != nil {
		if err == nil && entry != nil {
			if entry.source == "absent" {
				s.setMemCache(songID, memLyricsEntry{absent: true, fetchedAt: entry.fetchedAt})
				return doc, nil
			}
			if canUpgrade(*doc.Source, doc.Timing, entry.pinned) && !wordTimedProbeFresh(entry) {
				s.scheduleWordTimedUpgrade(songID, entry)
			}
			s.setMemCache(songID, memEntry(doc, entry))
		}
		return doc, err
	}
	return s.fetchUncachedCoalesced(ctx, songID)
}

func (s *Service) Delete(ctx context.Context, songID string) error {
	err := s.deleteStored(ctx, songID)
	if err == nil {
		s.deleteMemCache(songID)
		s.version.Add(1)
		s.notifyMutation()
		s.publish(songID, nil)
	}
	return err
}
func (s *Service) DeleteAll(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT song_hash FROM lyrics`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	var affected int64
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM lyrics_candidates`); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM lyrics`)
		if err == nil {
			affected, err = result.RowsAffected()
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	if affected > 0 {
		s.clearMemCache()
		s.version.Add(1)
		s.notifyMutation()
		for _, id := range ids {
			s.publish(id, nil)
		}
	}
	return int(affected), nil
}

func (s *Service) SetOffset(ctx context.Context, songID string, offsetMS int64) error {
	result, err := s.db.ExecContext(ctx, `UPDATE lyrics SET offset_ms=? WHERE song_hash=?`, offsetMS, songID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return fmt.Errorf("lyrics not found: %s", songID)
	}
	if err := s.keepCurrentCandidate(ctx, songID, false); err != nil {
		return err
	}
	s.deleteMemCache(songID)
	s.version.Add(1)
	s.notifyMutation()
	if entry, err := s.cacheEntry(ctx, songID); err == nil && entry != nil && entry.source != "absent" {
		source := ipcSource(entry.source)
		if doc, err := documentFromRaw(songID, entry.raw, &source, offsetMS); err == nil {
			s.setMemCache(songID, memEntry(doc, entry))
			s.publish(songID, &doc)
		}
	}
	return nil
}

func (s *Service) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	for _, songID := range songIDs {
		if err := s.deleteStored(ctx, songID); err != nil {
			return err
		}
		s.deleteMemCache(songID)
	}
	if len(songIDs) > 0 {
		s.version.Add(1)
		s.notifyMutation()
	}
	return nil
}

type TrackFetcher interface {
	SourceID() string
	Fetch(ctx context.Context) (string, bool, error)
}

func unixNow() int64 { return time.Now().Unix() }
