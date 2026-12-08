package lyrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dhowden/tag"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
	_ "modernc.org/sqlite"
)

var _ contracts.LyricsService = (*Service)(nil)

type Options struct {
	DBPath       string
	LibraryRoot  string
	HTTP         HTTPDoer
	AMLLBaseURL  string
	LRCLIBURL    string
	LrcAPIURL    string
	TrackFetcher TrackFetcher
	Events       *events.Bus
}

type Service struct {
	db          *sql.DB
	libraryRoot string
	amll        *AMLLClient
	lrclib      *LRCLIBClient
	lrcapi      *LrcAPIClient
	track       TrackFetcher
	bus         *events.Bus
}

func New(opts Options) (*Service, error) {
	if opts.DBPath == "" {
		return nil, errors.New("lyrics: DBPath is required")
	}
	db, err := sql.Open("sqlite", opts.DBPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	service := &Service{db: db, libraryRoot: opts.LibraryRoot, track: opts.TrackFetcher, bus: opts.Events}
	service.amll = NewAMLLClient(opts.AMLLBaseURL)
	service.amll.HTTP = opts.HTTP
	service.lrclib = NewLRCLIBClient(opts.LRCLIBURL)
	service.lrclib.HTTP = opts.HTTP
	service.lrcapi = NewLrcAPIClient(opts.LrcAPIURL)
	service.lrcapi.HTTP = opts.HTTP
	if err := service.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return service, nil
}

func (s *Service) Close() error { return s.db.Close() }

func (s *Service) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lyrics (
		song_hash TEXT PRIMARY KEY,
		lrc TEXT NOT NULL,
		source TEXT NOT NULL,
		offset_ms INTEGER NOT NULL DEFAULT 0,
		fetched_at INTEGER NOT NULL,
		word_timed_checked_at INTEGER
	)`)
	return err
}

type cachedLyrics struct {
	raw                string
	source             string
	offsetMS           int64
	wordTimedCheckedAt *int64
	fetchedAt          int64
}

type songRow struct {
	hash       string
	filePath   string
	title      string
	artist     string
	album      string
	durationMS int64
	container  string
}

func (s *Service) song(ctx context.Context, songID string) (songRow, error) {
	var row songRow
	var filePath, title, artist, album, container sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT hash, file_path, title, artist, album, duration_ms, COALESCE(media_g_container,'') FROM songs WHERE hash=?`, songID).Scan(&row.hash, &filePath, &title, &artist, &album, &row.durationMS, &container)
	if errors.Is(err, sql.ErrNoRows) {
		return row, fmt.Errorf("song not found: %s", songID)
	}
	if err != nil {
		return row, err
	}
	row.filePath, row.title, row.artist, row.album, row.container = filePath.String, title.String, artist.String, album.String, container.String
	return row, nil
}

func (s *Service) cacheEntry(ctx context.Context, songID string) (*cachedLyrics, error) {
	var entry cachedLyrics
	var probe sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT lrc, source, offset_ms, word_timed_checked_at, fetched_at FROM lyrics WHERE song_hash=?`, songID).Scan(&entry.raw, &entry.source, &entry.offsetMS, &probe, &entry.fetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if probe.Valid {
		entry.wordTimedCheckedAt = &probe.Int64
	}
	return &entry, nil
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
	switch source {
	case model.LyricsSourceManual, model.LyricsSourceManualTTML, model.LyricsSourceManualLYS,
		model.LyricsSourceSidecar, model.LyricsSourceSidecarTTML, model.LyricsSourceSidecarLYS:
		return true
	default:
		return false
	}
}

func isWordTimedRaw(raw string) bool {
	lines, err := ParseAuto(raw)
	return err == nil && HasWordTokens(lines)
}

func wordTimedProbeFresh(entry *cachedLyrics) bool {
	return entry != nil && entry.wordTimedCheckedAt != nil && unixNow()-*entry.wordTimedCheckedAt <= 7*24*60*60
}

func (s *Service) upsert(ctx context.Context, songID, raw string, source model.LyricsSource, offsetMS int64, probe *int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(song_hash) DO UPDATE SET lrc=excluded.lrc,source=excluded.source,offset_ms=excluded.offset_ms,fetched_at=excluded.fetched_at,word_timed_checked_at=excluded.word_timed_checked_at`, songID, raw, dbSource(source), offsetMS, unixNow(), probe)
	return err
}

func documentFromRaw(songID, raw string, source *model.LyricsSource, offsetMS int64) (model.LyricsDocument, error) {
	lines, err := ParseAuto(raw)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	timing := model.LyricsTimingLine
	if HasWordTokens(lines) {
		timing = model.LyricsTimingWord
	} else if len(lines) == 0 {
		lines = ParsePlainText(raw)
		timing = model.LyricsTimingPlain
	}
	return model.LyricsDocument{SongID: songID, Lines: lines, Source: source, OffsetMS: offsetMS, RawLRC: raw, Timing: timing}, nil
}

func (s *Service) publish(songID string, doc *model.LyricsDocument) {
	if s.bus != nil {
		events.Publish(s.bus, events.LyricsUpdated, events.LyricsUpdatedEvent{SongID: songID, Lyrics: doc})
	}
}

func (s *Service) Lyrics(ctx context.Context, songID string, positionMS *uint64) (model.LyricsDocument, error) {
	_ = positionMS
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if entry != nil && entry.source != "absent" {
		source := ipcSource(entry.source)
		doc, err := documentFromRaw(songID, entry.raw, &source, entry.offsetMS)
		if err != nil {
			return model.LyricsDocument{}, err
		}
		if isOnlineLineTimedSource(source) && !wordTimedProbeFresh(entry) {
			if song, songErr := s.song(ctx, songID); songErr == nil {
				if upgraded, upgradeErr := s.upgradeWordTimed(ctx, song, entry); upgradeErr == nil && upgraded != nil {
					upgradedSource := ipcSource(upgraded.source)
					if upgradedDoc, docErr := documentFromRaw(songID, upgraded.raw, &upgradedSource, upgraded.offsetMS); docErr == nil {
						return upgradedDoc, nil
					}
				}
			}
		}
		return doc, nil
	}
	if entry != nil && entry.source == "absent" && unixNow()-entry.fetchedAt < 7*24*60*60 {
		return model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{}, OffsetMS: 0, Timing: model.LyricsTimingPlain}, nil
	}
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if local, source, ok := s.fetchLocal(song); ok {
		offset := OffsetMSForRaw(local)
		if err := s.upsert(ctx, songID, local, source, offset, nil); err != nil {
			return model.LyricsDocument{}, err
		}
		doc, err := documentFromRaw(songID, local, &source, offset)
		if err == nil {
			s.publish(songID, &doc)
		}
		return doc, err
	}
	query, ok := lookupQuery(song)
	if !ok {
		return model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{}, Timing: model.LyricsTimingPlain}, nil
	}
	result, err := fetchOnlineTimed(ctx, query, s.track, s.amll, s.lrclib, s.lrcapi)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if result.found {
		offset := OffsetMSForRaw(result.raw)
		if err := s.upsert(ctx, songID, result.raw, result.source, offset, result.wordTimedCheckedAt); err != nil {
			return model.LyricsDocument{}, err
		}
		doc, err := documentFromRaw(songID, result.raw, &result.source, offset)
		if err == nil {
			s.publish(songID, &doc)
		}
		return doc, err
	}
	if result.definiteMissing {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at) VALUES(?,?,?,?,?) ON CONFLICT(song_hash) DO UPDATE SET lrc='',source='absent',offset_ms=0,fetched_at=excluded.fetched_at`, songID, "", "absent", int64(0), unixNow())
	}
	return model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{}, Timing: model.LyricsTimingPlain}, nil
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

func (s *Service) fetchLocal(song songRow) (string, model.LyricsSource, bool) {
	if song.filePath == "" || song.container == "zip" || s.libraryRoot == "" {
		return "", "", false
	}
	path := filepath.Join(s.libraryRoot, filepath.FromSlash(song.filePath))
	if file, err := os.Open(path); err == nil {
		if metadata, err := tag.ReadFrom(file); err == nil {
			embedded := strings.TrimSpace(metadata.Lyrics())
			file.Close()
			if embedded != "" {
				return embedded, model.LyricsSourceEmbedded, true
			}
		} else {
			file.Close()
		}
	}
	type candidate struct {
		path   string
		source model.LyricsSource
		rank   int
	}
	var candidates []candidate
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return "", "", false
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.TrimSuffix(name, filepath.Ext(name)) != stem {
			continue
		}
		switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
		case "ttml":
			candidates = append(candidates, candidate{filepath.Join(filepath.Dir(path), name), model.LyricsSourceSidecarTTML, 0})
		case "lys":
			candidates = append(candidates, candidate{filepath.Join(filepath.Dir(path), name), model.LyricsSourceSidecarLYS, 1})
		case "lrc":
			candidates = append(candidates, candidate{filepath.Join(filepath.Dir(path), name), model.LyricsSourceSidecar, 2})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].rank < candidates[j].rank })
	for _, candidate := range candidates {
		bytes, err := os.ReadFile(candidate.path)
		if err != nil {
			continue
		}
		raw := strings.TrimSpace(string(bytes))
		if raw == "" {
			continue
		}
		if lines, err := ParseAuto(raw); err == nil && len(lines) > 0 {
			return raw, candidate.source, true
		}
	}
	return "", "", false
}

func (s *Service) FetchOnline(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	query, ok := lookupQuery(song)
	if !ok {
		return model.LyricsFetchResult{}, errors.New("song has no title/artist for lyrics lookup")
	}
	result, err := fetchOnlineTimed(ctx, query, s.track, s.amll, s.lrclib, s.lrcapi)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	if !result.found {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at) VALUES(?,?,?,?,?) ON CONFLICT(song_hash) DO UPDATE SET lrc='',source='absent',offset_ms=0,fetched_at=excluded.fetched_at`, songID, "", "absent", int64(0), unixNow())
		return model.LyricsFetchResult{}, errors.New("lyrics not found")
	}
	offset := OffsetMSForRaw(result.raw)
	if err := s.upsert(ctx, songID, result.raw, result.source, offset, result.wordTimedCheckedAt); err != nil {
		return model.LyricsFetchResult{}, err
	}
	doc, err := documentFromRaw(songID, result.raw, &result.source, offset)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	s.publish(songID, &doc)
	return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: result.wordTimedCheckedAt}, nil
}

func (s *Service) stampWordTimedProbe(ctx context.Context, songID string) (*int64, error) {
	now := unixNow()
	_, err := s.db.ExecContext(ctx, `UPDATE lyrics SET word_timed_checked_at=? WHERE song_hash=?`, now, songID)
	if err != nil {
		return nil, err
	}
	return &now, nil
}

func cachedDocument(songID string, entry *cachedLyrics) (model.LyricsDocument, error) {
	if entry == nil || entry.source == "absent" {
		return model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{}, Timing: model.LyricsTimingPlain}, nil
	}
	source := ipcSource(entry.source)
	return documentFromRaw(songID, entry.raw, &source, entry.offsetMS)
}

// fetchWordTimedUpgrade implements the automatic-upgrade chain: the track's own
// streaming source first unless it supplied the current lyrics, then AMLL. Only
// word-timed results may replace line-timed online lyrics.
func (s *Service) fetchWordTimedUpgrade(ctx context.Context, query LookupQuery, current model.LyricsSource) (string, model.LyricsSource, bool, error) {
	var trackErr error
	if s.track != nil && !strings.HasPrefix(string(current), "streaming:") {
		raw, ok, err := s.track.Fetch(ctx)
		if err != nil {
			trackErr = err
		} else if ok && isWordTimedRaw(raw) {
			return raw, model.StreamingLyricsSource(s.track.SourceID()), true, nil
		}
	}
	if s.amll != nil {
		raw, err := s.amll.FetchByTrack(ctx, query)
		if err != nil {
			return "", "", false, err
		}
		if raw != "" && isWordTimedRaw(raw) {
			return raw, model.LyricsSourceAMLL, true, nil
		}
	}
	if trackErr != nil {
		return "", "", false, trackErr
	}
	return "", "", false, nil
}

func (s *Service) upgradeWordTimed(ctx context.Context, song songRow, entry *cachedLyrics) (*cachedLyrics, error) {
	query, ok := lookupQuery(song)
	if !ok {
		return nil, nil
	}
	currentSource := ipcSource(entry.source)
	raw, source, found, err := s.fetchWordTimedUpgrade(ctx, query, currentSource)
	if err != nil {
		return nil, err
	}
	if !found {
		_, _ = s.stampWordTimedProbe(ctx, song.hash)
		return nil, nil
	}
	// Re-read before replacing: a manual/sidecar save that won the race is never
	// clobbered by an automatic probe.
	current, err := s.cacheEntry(ctx, song.hash)
	if err != nil {
		return nil, err
	}
	if current != nil && isProtectedLyricsSource(ipcSource(current.source)) {
		return current, nil
	}
	offset := OffsetMSForRaw(raw)
	if err := s.upsert(ctx, song.hash, raw, source, offset, nil); err != nil {
		return nil, err
	}
	upgraded := &cachedLyrics{raw: raw, source: dbSource(source), offsetMS: offset, fetchedAt: unixNow()}
	if doc, err := documentFromRaw(song.hash, raw, &source, offset); err == nil {
		s.publish(song.hash, &doc)
	}
	return upgraded, nil
}

func (s *Service) RetryWordTimed(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	if entry != nil {
		source := ipcSource(entry.source)
		if isProtectedLyricsSource(source) {
			doc, err := cachedDocument(songID, entry)
			return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: entry.wordTimedCheckedAt}, err
		}
		if isOnlineLineTimedSource(source) {
			if wordTimedProbeFresh(entry) {
				doc, err := cachedDocument(songID, entry)
				return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: entry.wordTimedCheckedAt}, err
			}
			song, err := s.song(ctx, songID)
			if err != nil {
				return model.LyricsFetchResult{}, err
			}
			upgraded, err := s.upgradeWordTimed(ctx, song, entry)
			if err != nil {
				return model.LyricsFetchResult{}, err
			}
			if upgraded != nil {
				doc, err := cachedDocument(songID, upgraded)
				return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: upgraded.wordTimedCheckedAt}, err
			}
			probe, _ := s.stampWordTimedProbe(ctx, songID)
			doc, docErr := cachedDocument(songID, entry)
			return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: probe}, docErr
		}
	}
	// Embedded, absent, and uncached songs use the full online chain. Persisting
	// below is still automatic-upgrade-safe: protected manual/sidecar lyrics win.
	result, err := s.FetchOnline(ctx, songID)
	if err != nil {
		return result, err
	}
	return result, nil
}

func (s *Service) Save(ctx context.Context, songID string, rawLRC string) error {
	rawLRC = strings.TrimSpace(rawLRC)
	if rawLRC == "" {
		return errors.New("lyrics must not be empty")
	}
	if _, err := ParseAuto(rawLRC); err != nil {
		return err
	}
	source := model.LyricsSourceManual
	if LooksLikeTTML(rawLRC) {
		source = model.LyricsSourceManualTTML
	} else if looksLikeLYS(rawLRC) {
		source = model.LyricsSourceManualLYS
	}
	offset := OffsetMSForRaw(rawLRC)
	if err := s.upsert(ctx, songID, rawLRC, source, offset, nil); err != nil {
		return err
	}
	if doc, err := documentFromRaw(songID, rawLRC, &source, offset); err == nil {
		s.publish(songID, &doc)
	}
	return nil
}

func (s *Service) Import(ctx context.Context, songID, sourcePath string) error {
	bytes, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	raw := strings.TrimSpace(string(bytes))
	if raw == "" {
		return errors.New("lyrics file is empty")
	}
	return s.Save(ctx, songID, raw)
}

func (s *Service) Delete(ctx context.Context, songID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, songID)
	if err == nil {
		s.publish(songID, nil)
	}
	return err
}

func (s *Service) SetOffset(ctx context.Context, songID string, offsetMS int64) error {
	result, err := s.db.ExecContext(ctx, `UPDATE lyrics SET offset_ms=? WHERE song_hash=?`, offsetMS, songID)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return fmt.Errorf("lyrics not found: %s", songID)
	}
	if entry, err := s.cacheEntry(ctx, songID); err == nil && entry != nil && entry.source != "absent" {
		source := ipcSource(entry.source)
		if doc, err := documentFromRaw(songID, entry.raw, &source, offsetMS); err == nil {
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
	}
	return nil
}

func EnsureSongForTest(ctx context.Context, db *sql.DB, songID, filePath, title, artist string, durationMS int64) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS songs(hash TEXT PRIMARY KEY, file_path TEXT, title TEXT, artist TEXT, album TEXT, duration_ms INTEGER, cover_art BLOB, imported_at INTEGER NOT NULL DEFAULT 0, media_g_container TEXT)`)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT OR REPLACE INTO songs(hash,file_path,title,artist,album,duration_ms,imported_at,media_g_container) VALUES(?,?,?,?,?,?,0,NULL)`, songID, filePath, title, artist, "", durationMS)
	return err
}

func OpenRawDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return sql.Open("sqlite", path)
}

func (s *Service) DB() *sql.DB { return s.db }

var _ = time.Now
