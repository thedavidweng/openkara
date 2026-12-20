package lyrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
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
	OnUpdate     func(Update)
	OnMutation   func()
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
	amll        *AMLLClient
	lrclib      *LRCLIBClient
	lrcapi      *LrcAPIClient
	track       TrackFetcher
	onUpdate    func(Update)
	onMutation  func()

	mu        sync.Mutex
	closed    bool
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	upgrading map[string]struct{}
	inflight  map[string]*inflightLookup

	cacheMu  sync.RWMutex
	memCache map[string]memLyricsEntry
	version  atomic.Uint64
}

type memLyricsEntry struct {
	doc                model.LyricsDocument
	absent             bool
	fetchedAt          int64
	source             model.LyricsSource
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
		track:       opts.TrackFetcher,
		onUpdate:    opts.OnUpdate,
		onMutation:  opts.OnMutation,
		bgCtx:       bgCtx,
		bgCancel:    bgCancel,
		upgrading:   make(map[string]struct{}),
		inflight:    make(map[string]*inflightLookup),
		memCache:    map[string]memLyricsEntry{},
	}
	s.amll, s.lrclib, s.lrcapi = NewAMLLClient(opts.AMLLBaseURL), NewLRCLIBClient(opts.LRCLIBURL), NewLrcAPIClient(opts.LrcAPIURL)
	s.amll.HTTP, s.lrclib.HTTP, s.lrcapi.HTTP = opts.HTTP, opts.HTTP, opts.HTTP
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
	return &cachedLyrics{raw: stored.LRC, source: stored.Source, offsetMS: stored.OffsetMS, wordTimedCheckedAt: stored.WordTimedCheckedAt, fetchedAt: stored.FetchedAt}, nil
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

func isOnlineLineTimedSource(source model.LyricsSource) bool {
	return source == model.LyricsSourceLRCLib || source == model.LyricsSourceLRCAPI || source == model.LyricsSourceLRCAPITTML || strings.HasPrefix(string(source), "streaming:")
}

func isProtectedLyricsSource(source model.LyricsSource) bool {
	return strings.HasPrefix(string(source), "manual") || strings.HasPrefix(string(source), "sidecar")
}

func isWordTimedRaw(raw string) bool {
	lines, err := ParseAuto(raw)
	return err == nil && HasWordTokens(lines)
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
	if err := s.db.UpsertLyrics(ctx, cache.LyricsCacheEntry{SongHash: songID, LRC: raw, Source: dbSource(source), OffsetMS: offsetMS, FetchedAt: unixNow(), WordTimedCheckedAt: probe}); err != nil {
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
		 WHERE song_hash=? AND lrc=? AND source=? AND offset_ms=? AND fetched_at=? AND word_timed_checked_at IS ?`,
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
	if err := s.upsert(ctx, songID, raw, source, offset, probe); err != nil {
		return model.LyricsDocument{}, err
	}
	doc, err := documentFromRaw(songID, raw, &source, offset)
	if err == nil {
		s.setMemCache(songID, memLyricsEntry{
			doc:                doc,
			fetchedAt:          unixNow(),
			source:             source,
			wordTimedCheckedAt: probe,
		})
		s.publish(songID, &doc)
	}
	return doc, err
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
	if _, exists := s.upgrading[songID]; exists {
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
		_, _, _ = s.upgradeWordTimed(s.bgCtx, song, entry)
	}()
}

func (s *Service) fetchUncached(ctx context.Context, songID string) (model.LyricsDocument, error) {
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if raw, source, ok := s.fetchLocal(song); ok {
		return s.storeDocument(ctx, songID, raw, source, nil)
	}
	query, ok := lookupQuery(song)
	if !ok {
		return emptyDocument(songID), nil
	}
	result, err := fetchOnlineTimed(ctx, query, s.track, s.amll, s.lrclib, s.lrcapi)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if result.found {
		return s.storeDocument(ctx, songID, result.raw, result.source, result.wordTimedCheckedAt)
	}
	if result.definiteMissing {
		s.markAbsent(ctx, songID)
	}
	return emptyDocument(songID), nil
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

func (s *Service) Lyrics(ctx context.Context, songID string, positionMS *uint64) (model.LyricsDocument, error) {
	_ = positionMS
	if cached, ok := s.getMemCache(songID); ok {
		if cached.absent {
			if unixNow()-cached.fetchedAt < 7*24*60*60 {
				return emptyDocument(songID), nil
			}
			s.deleteMemCache(songID)
		} else if !isOnlineLineTimedSource(cached.source) || wordTimedProbeFreshAt(cached.wordTimedCheckedAt) {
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
			source := ipcSource(entry.source)
			if isOnlineLineTimedSource(source) && !wordTimedProbeFresh(entry) {
				s.scheduleWordTimedUpgrade(songID, entry)
			}
			s.setMemCache(songID, memLyricsEntry{
				doc:                doc,
				fetchedAt:          entry.fetchedAt,
				source:             source,
				wordTimedCheckedAt: entry.wordTimedCheckedAt,
			})
		}
		return doc, err
	}
	return s.fetchUncachedCoalesced(ctx, songID)
}

func (s *Service) Delete(ctx context.Context, songID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, songID)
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
	result, err := s.db.ExecContext(ctx, `DELETE FROM lyrics`)
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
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
	s.deleteMemCache(songID)
	s.version.Add(1)
	s.notifyMutation()
	if entry, err := s.cacheEntry(ctx, songID); err == nil && entry != nil && entry.source != "absent" {
		source := ipcSource(entry.source)
		if doc, err := documentFromRaw(songID, entry.raw, &source, offsetMS); err == nil {
			s.setMemCache(songID, memLyricsEntry{
				doc:                doc,
				fetchedAt:          entry.fetchedAt,
				source:             source,
				wordTimedCheckedAt: entry.wordTimedCheckedAt,
			})
			s.publish(songID, &doc)
		}
	}
	return nil
}

func (s *Service) InvalidateDeletedSongs(ctx context.Context, songIDs []string) error {
	for _, songID := range songIDs {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, songID); err != nil {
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
