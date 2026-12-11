package lyrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dhowden/tag"
	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
	_ "modernc.org/sqlite"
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

type Service struct {
	db          *cache.DB
	libraryRoot string
	amll        *AMLLClient
	lrclib      *LRCLIBClient
	lrcapi      *LrcAPIClient
	track       TrackFetcher
	onUpdate    func(Update)
	onMutation  func()
}

func New(opts Options) (*Service, error) {
	if opts.DBPath == "" {
		return nil, errors.New("lyrics: DBPath is required")
	}
	db, err := cache.Open(opts.DBPath)
	if err != nil {
		return nil, err
	}
	s := &Service{db: db, libraryRoot: opts.LibraryRoot, track: opts.TrackFetcher, onUpdate: opts.OnUpdate, onMutation: opts.OnMutation}
	s.amll, s.lrclib, s.lrcapi = NewAMLLClient(opts.AMLLBaseURL), NewLRCLIBClient(opts.LRCLIBURL), NewLrcAPIClient(opts.LrcAPIURL)
	s.amll.HTTP, s.lrclib.HTTP, s.lrcapi.HTTP = opts.HTTP, opts.HTTP, opts.HTTP
	return s, nil
}

func (s *Service) Close() error { return s.db.Close() }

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

func wordTimedProbeFresh(entry *cachedLyrics) bool {
	return entry != nil && entry.wordTimedCheckedAt != nil && unixNow()-*entry.wordTimedCheckedAt <= 7*24*60*60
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
	s.notifyMutation()
	return nil
}

func (s *Service) markAbsent(ctx context.Context, songID string) {
	_ = s.upsert(ctx, songID, "", model.LyricsSource("absent"), 0, nil)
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

func (s *Service) SetUpdateHook(hook func(Update)) { s.onUpdate = hook }

func (s *Service) publish(songID string, doc *model.LyricsDocument) {
	if s.onUpdate != nil {
		s.onUpdate(Update{SongID: songID, Lyrics: doc})
	}
}

func (s *Service) storeDocument(ctx context.Context, songID, raw string, source model.LyricsSource, probe *int64) (model.LyricsDocument, error) {
	offset := OffsetMSForRaw(raw)
	if err := s.upsert(ctx, songID, raw, source, offset, probe); err != nil {
		return model.LyricsDocument{}, err
	}
	doc, err := documentFromRaw(songID, raw, &source, offset)
	if err == nil {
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

func (s *Service) Lyrics(ctx context.Context, songID string, positionMS *uint64) (model.LyricsDocument, error) {
	_ = positionMS
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if doc, ok, err := s.cachedOrAbsent(ctx, songID, entry); ok || err != nil {
		if err == nil && entry != nil && entry.source != "absent" && isOnlineLineTimedSource(ipcSource(entry.source)) && !wordTimedProbeFresh(entry) {
			if song, songErr := s.song(ctx, songID); songErr == nil {
				if upgraded, upgradeErr := s.upgradeWordTimed(ctx, song, entry); upgradeErr == nil && upgraded != nil {
					source := ipcSource(upgraded.source)
					if upgradedDoc, docErr := documentFromRaw(songID, upgraded.raw, &source, upgraded.offsetMS); docErr == nil {
						return upgradedDoc, nil
					}
				}
			}
		}
		return doc, err
	}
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

func (s *Service) fetchLocal(song songRow) (string, model.LyricsSource, bool) {
	if song.filePath == "" || song.container == "zip" || s.libraryRoot == "" {
		return "", "", false
	}
	path := filepath.Join(s.libraryRoot, filepath.FromSlash(song.filePath))
	if file, err := os.Open(path); err == nil {
		metadata, readErr := tag.ReadFrom(file)
		file.Close()
		if readErr == nil {
			if embedded := strings.TrimSpace(metadata.Lyrics()); embedded != "" {
				return embedded, model.LyricsSourceEmbedded, true
			}
		}
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return "", "", false
	}
	bestRank, bestPath, bestSource := 99, "", model.LyricsSource("")
	for _, entry := range entries {
		name := entry.Name()
		if strings.TrimSuffix(name, filepath.Ext(name)) != stem {
			continue
		}
		var source model.LyricsSource
		rank := 99
		switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
		case "ttml":
			source, rank = model.LyricsSourceSidecarTTML, 0
		case "lys":
			source, rank = model.LyricsSourceSidecarLYS, 1
		case "lrc":
			source, rank = model.LyricsSourceSidecar, 2
		}
		if rank < bestRank {
			bestRank, bestPath, bestSource = rank, filepath.Join(filepath.Dir(path), name), source
		}
	}
	if bestPath == "" {
		return "", "", false
	}
	data, err := os.ReadFile(bestPath)
	if err != nil {
		return "", "", false
	}
	raw := strings.TrimSpace(string(data))
	if lines, err := ParseAuto(raw); raw != "" && err == nil && len(lines) > 0 {
		return raw, bestSource, true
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
		s.markAbsent(ctx, songID)
		return model.LyricsFetchResult{}, errors.New("lyrics not found")
	}
	doc, err := s.storeDocument(ctx, songID, result.raw, result.source, result.wordTimedCheckedAt)
	return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: result.wordTimedCheckedAt}, err
}

func (s *Service) stampWordTimedProbe(ctx context.Context, songID string) (*int64, error) {
	now := unixNow()
	_, err := s.db.ExecContext(ctx, `UPDATE lyrics SET word_timed_checked_at=? WHERE song_hash=?`, now, songID)
	return &now, err
}

func cachedDocument(songID string, entry *cachedLyrics) (model.LyricsDocument, error) {
	if entry == nil || entry.source == "absent" {
		return emptyDocument(songID), nil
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
	return "", "", false, trackErr
}

func (s *Service) upgradeWordTimed(ctx context.Context, song songRow, entry *cachedLyrics) (*cachedLyrics, error) {
	query, ok := lookupQuery(song)
	if !ok {
		return nil, nil
	}
	raw, source, found, err := s.fetchWordTimedUpgrade(ctx, query, ipcSource(entry.source))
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
	if doc, err := documentFromRaw(song.hash, raw, &source, offset); err == nil {
		s.publish(song.hash, &doc)
	}
	return &cachedLyrics{raw: raw, source: dbSource(source), offsetMS: offset, fetchedAt: unixNow()}, nil
}

func (s *Service) RetryWordTimed(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	if entry != nil {
		source := ipcSource(entry.source)
		if isProtectedLyricsSource(source) || isOnlineLineTimedSource(source) && wordTimedProbeFresh(entry) {
			doc, err := cachedDocument(songID, entry)
			return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: entry.wordTimedCheckedAt}, err
		}
		if isOnlineLineTimedSource(source) {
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
	return s.FetchOnline(ctx, songID)
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func fileStemLower(path string) string {
	base := filepath.Base(filepath.FromSlash(path))
	return strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
}
func (s *Service) ImportFiles(ctx context.Context, paths []string) (model.ImportLyricsResult, error) {
	songs, err := s.db.ListSongs(ctx)
	if err != nil {
		return model.ImportLyricsResult{}, err
	}
	result := model.ImportLyricsResult{Matched: []model.LyricsMatch{}, Unmatched: []string{}}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		content := string(data)
		stem := fileStemLower(path)
		var found *model.Song
		for i := range songs {
			song := &songs[i]
			if song.FilePath != nil && fileStemLower(*song.FilePath) == stem {
				found = song
				break
			}
		}
		if found == nil {
			metadata := ParseLRCMetadata(content)
			if metadata.Artist != "" && metadata.Title != "" {
				artist, title := strings.ToLower(metadata.Artist), strings.ToLower(metadata.Title)
				for i := range songs {
					song := &songs[i]
					songArtist, songTitle := "", ""
					if song.Artist != nil {
						songArtist = strings.ToLower(*song.Artist)
					}
					if song.Title != nil {
						songTitle = strings.ToLower(*song.Title)
					}
					if songArtist == artist && songTitle == title {
						found = song
						break
					}
				}
			}
		}
		if found == nil {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		if err := s.upsert(ctx, found.Hash, content, model.LyricsSourceManual, OffsetMSForRaw(content), nil); err != nil {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		source := model.LyricsSourceManual
		if doc, err := documentFromRaw(found.Hash, content, &source, OffsetMSForRaw(content)); err == nil {
			s.publish(found.Hash, &doc)
		}
		result.Matched = append(result.Matched, model.LyricsMatch{SongID: found.Hash, LRCPath: path, SongTitle: found.Title, SongArtist: found.Artist})
	}
	return result, nil
}

func (s *Service) ExtractEmbedded(ctx context.Context, songID string) (model.LyricsDocument, error) {
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if song.filePath == "" || song.container == "zip" || s.libraryRoot == "" {
		return model.LyricsDocument{}, errors.New("embedded lyrics are unavailable for this song")
	}
	path := filepath.Join(s.libraryRoot, filepath.FromSlash(song.filePath))
	file, err := os.Open(path)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	metadata, readErr := tag.ReadFrom(file)
	closeErr := file.Close()
	if readErr != nil {
		return model.LyricsDocument{}, readErr
	}
	if closeErr != nil {
		return model.LyricsDocument{}, closeErr
	}
	raw := strings.TrimSpace(metadata.Lyrics())
	if raw == "" {
		return model.LyricsDocument{}, errors.New("no embedded lyrics found")
	}
	return s.storeDocument(ctx, songID, raw, model.LyricsSourceEmbedded, nil)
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
	_, err := s.storeDocument(ctx, songID, rawLRC, source, nil)
	return err
}

func (s *Service) Import(ctx context.Context, songID, sourcePath string) error {
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) == "" {
		return errors.New("lyrics file is empty")
	}
	return s.Save(ctx, songID, string(data))
}

func (s *Service) Delete(ctx context.Context, songID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, songID)
	if err == nil {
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
	s.notifyMutation()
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
	if len(songIDs) > 0 {
		s.notifyMutation()
	}
	return nil
}

type TrackFetcher interface {
	SourceID() string
	Fetch(ctx context.Context) (string, bool, error)
}

// FetchPreviewDocument runs the online provider chain for a streaming preview.
// Preview lyrics are ephemeral: a miss or provider failure is an empty document,
// never a library-row mutation or negative-cache entry.
func FetchPreviewDocument(ctx context.Context, songID string, query LookupQuery, track TrackFetcher) model.LyricsDocument {
	result, err := fetchOnlineTimed(ctx, query, track, NewAMLLClient(""), NewLRCLIBClient(""), NewLrcAPIClient(""))
	if err != nil || !result.found {
		return emptyDocument(songID)
	}
	source := result.source
	doc, err := documentFromRaw(songID, result.raw, &source, OffsetMSForRaw(result.raw))
	if err != nil {
		return emptyDocument(songID)
	}
	return doc
}

type onlineResult struct {
	raw                string
	source             model.LyricsSource
	wordTimedCheckedAt *int64
	found              bool
	definiteMissing    bool
}

func unixNow() int64 { return time.Now().Unix() }

func fetchOnlineTimed(ctx context.Context, query LookupQuery, track TrackFetcher, amll *AMLLClient, lrclib *LRCLIBClient, lrcapi *LrcAPIClient) (onlineResult, error) {
	var lastErr error
	if track != nil {
		raw, ok, err := track.Fetch(ctx)
		if err != nil {
			lastErr = err
		} else if source := model.StreamingLyricsSource(track.SourceID()); ok && strings.TrimSpace(raw) != "" && AcceptsAsTimed(source, raw) {
			return onlineResult{raw: raw, source: source, found: true}, nil
		}
	}
	var probe *int64
	if amll != nil {
		raw, err := amll.FetchByTrack(ctx, query)
		if err != nil {
			lastErr = err
		} else if raw != "" {
			return onlineResult{raw: raw, source: model.LyricsSourceAMLL, found: true}, nil
		} else {
			now := unixNow()
			probe = &now
		}
	}
	if lrclib != nil {
		lyrics, err := lrclib.FetchByTrack(ctx, query)
		if err != nil {
			lastErr = err
		} else if lyrics != nil && lyrics.SyncedLyrics != nil && strings.TrimSpace(*lyrics.SyncedLyrics) != "" && AcceptsAsTimed(model.LyricsSourceLRCLib, *lyrics.SyncedLyrics) {
			return onlineResult{raw: *lyrics.SyncedLyrics, source: model.LyricsSourceLRCLib, wordTimedCheckedAt: probe, found: true}, nil
		}
	}
	if lrcapi != nil {
		lyrics, err := lrcapi.FetchByTrack(ctx, query)
		if err != nil {
			lastErr = err
		} else if lyrics != nil {
			raw, source := strings.TrimSpace(lyrics.LRC), model.LyricsSourceLRCAPI
			if raw != "" && LooksLikeTTML(raw) {
				source = model.LyricsSourceLRCAPITTML
			}
			if raw == "" && lyrics.LRCTTML != nil {
				raw, source = strings.TrimSpace(*lyrics.LRCTTML), model.LyricsSourceLRCAPITTML
			}
			if raw != "" && AcceptsAsTimed(source, raw) {
				return onlineResult{raw: raw, source: source, wordTimedCheckedAt: probe, found: true}, nil
			}
		}
	}
	if lastErr != nil {
		return onlineResult{}, lastErr
	}
	return onlineResult{definiteMissing: true}, nil
}
