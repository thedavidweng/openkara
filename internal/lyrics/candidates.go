package lyrics

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

// saveCandidates is best effort: the switcher can fetch a lost result again.
func (s *Service) saveCandidates(ctx context.Context, songID string, found []timedLyrics) {
	for _, lyrics := range found {
		_ = s.db.UpsertLyricsCandidate(ctx, cache.LyricsCandidate{
			SongHash: songID, Source: dbSource(lyrics.source), LRC: lyrics.raw, Timing: string(lyrics.timing),
			OffsetMS: OffsetMSForRaw(lyrics.raw), FetchedAt: unixNow(),
		})
	}
}

// keepCurrentCandidate copies the lyrics in use, with the user's offset, to
// their candidate row, so a change of source does not lose them. Unless they
// were just stored, a row with other text is a newer result and stays.
func (s *Service) keepCurrentCandidate(ctx context.Context, songID string, justStored bool) error {
	doc, entry, err := s.currentDocument(ctx, songID)
	if err != nil || entry == nil || len(doc.Lines) == 0 {
		return err
	}
	conflict := `DO UPDATE SET offset_ms=excluded.offset_ms WHERE lrc=excluded.lrc`
	if justStored {
		conflict = `DO UPDATE SET lrc=excluded.lrc,timing=excluded.timing,offset_ms=excluded.offset_ms,fetched_at=excluded.fetched_at`
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO lyrics_candidates (song_hash,source,lrc,timing,offset_ms,fetched_at) VALUES (?,?,?,?,?,?) ON CONFLICT(song_hash,source) `+conflict,
		songID, entry.source, entry.raw, string(doc.Timing), entry.offsetMS, entry.fetchedAt)
	return err
}

// currentDocument returns a nil entry when the song has no lyrics in use, or
// has lyrics that no longer parse.
func (s *Service) currentDocument(ctx context.Context, songID string) (model.LyricsDocument, *cachedLyrics, error) {
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil || entry == nil || entry.source == "absent" {
		return emptyDocument(songID), nil, err
	}
	doc, err := cachedDocument(songID, entry)
	if err != nil {
		return emptyDocument(songID), nil, nil
	}
	return doc, entry, nil
}

func (s *Service) deleteStored(ctx context.Context, songID string) error {
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM lyrics_candidates WHERE song_hash=?`, songID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, songID)
		return err
	})
}

func (s *Service) candidates(ctx context.Context, songID string) ([]cache.LyricsCandidate, error) {
	stored, err := s.db.LyricsCandidates(ctx, songID)
	if err != nil {
		return nil, err
	}
	order := s.sourceOrder()
	slices.SortStableFunc(stored, func(a, b cache.LyricsCandidate) int {
		return comparePreference(candidateLyrics(a), candidateLyrics(b), order)
	})
	return stored, nil
}

func candidateLyrics(c cache.LyricsCandidate) timedLyrics {
	return timedLyrics{raw: c.LRC, source: ipcSource(c.Source), timing: model.LyricsTimingKind(c.Timing)}
}

// SourceOptions lists the lyrics already found for a song, best first.
func (s *Service) SourceOptions(ctx context.Context, songID string) (model.LyricsOptions, error) {
	_, entry, err := s.currentDocument(ctx, songID)
	if err != nil {
		return model.LyricsOptions{}, err
	}
	if err := s.keepCurrentCandidate(ctx, songID, false); err != nil {
		return model.LyricsOptions{}, err
	}
	stored, err := s.candidates(ctx, songID)
	if err != nil {
		return model.LyricsOptions{}, err
	}
	out := model.LyricsOptions{Automatic: entry == nil || !entry.pinned && !isManualSource(ipcSource(entry.source))}
	for _, c := range stored {
		out.Options = append(out.Options, model.LyricsOption{
			Source: ipcSource(c.Source), Timing: model.LyricsTimingKind(c.Timing), Current: entry != nil && entry.source == c.Source,
		})
	}
	return out, nil
}

// RefreshSourceOptions asks every source again and lists the results. The
// lyrics in use change only when their own source now has a finer timing level.
func (s *Service) RefreshSourceOptions(ctx context.Context, songID string) (model.LyricsOptions, error) {
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsOptions{}, err
	}
	s.saveCandidates(ctx, songID, s.fetchLocal(song))
	var failed []string
	if query, ok := lookupQuery(song); ok {
		result := fetchOnline(ctx, query, s.onlineSources(), 0)
		if err := ctx.Err(); err != nil {
			return model.LyricsOptions{}, err
		}
		s.saveCandidates(ctx, songID, result.found)
		failed = result.failed
	}
	if err := s.refineCurrent(ctx, songID); err != nil {
		return model.LyricsOptions{}, err
	}
	options, err := s.SourceOptions(ctx, songID)
	options.Failed = failed
	return options, err
}

func (s *Service) refineCurrent(ctx context.Context, songID string) error {
	doc, entry, err := s.currentDocument(ctx, songID)
	if err != nil || entry == nil || isManualSource(ipcSource(entry.source)) {
		return err
	}
	stored, err := s.db.LyricsCandidates(ctx, songID)
	if err != nil {
		return err
	}
	for _, c := range stored {
		if c.Source == entry.source && model.LyricsTimingKind(c.Timing).Level() > doc.Timing.Level() {
			_, err := s.storeEntry(ctx, cache.LyricsCacheEntry{
				SongHash: songID, LRC: c.LRC, Source: c.Source, OffsetMS: c.OffsetMS, FetchedAt: unixNow(), Pinned: entry.pinned,
			})
			return err
		}
	}
	return nil
}

// UseSource puts one source's stored lyrics in use and keeps automatic lookups
// from replacing them. An empty source returns the choice to OpenKara.
func (s *Service) UseSource(ctx context.Context, songID string, source model.LyricsSource) (model.LyricsDocument, error) {
	if err := s.keepCurrentCandidate(ctx, songID, false); err != nil {
		return model.LyricsDocument{}, err
	}
	stored, err := s.candidates(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	matches := func(c cache.LyricsCandidate) bool { return c.Source == dbSource(source) }
	if source == "" {
		matches = func(c cache.LyricsCandidate) bool { return !isManualSource(ipcSource(c.Source)) }
	}
	at := -1
	if source == "" {
		// Lyrics from a source that is off now are the last resort.
		order := s.sourceOrder()
		at = slices.IndexFunc(stored, func(c cache.LyricsCandidate) bool {
			id := SourceID(ipcSource(c.Source))
			return matches(c) && (id == "" || slices.Contains(order, id))
		})
	}
	if at < 0 {
		at = slices.IndexFunc(stored, matches)
	}
	if at < 0 {
		return model.LyricsDocument{}, errors.New("no lyrics from this source: " + strings.TrimSpace(string(source)))
	}
	chosen := stored[at]
	return s.storeEntry(ctx, cache.LyricsCacheEntry{
		SongHash: songID, LRC: chosen.LRC, Source: chosen.Source, OffsetMS: chosen.OffsetMS, FetchedAt: unixNow(), Pinned: source != "",
	})
}

// SourcesChanged lets songs that lack word-timed lyrics be looked up again,
// after the user turned on a source.
func (s *Service) SourcesChanged(ctx context.Context) error {
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM lyrics WHERE source='absent'`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE lyrics SET word_timed_checked_at=NULL WHERE word_timed_checked_at IS NOT NULL`)
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	clear(s.retryAfter)
	s.mu.Unlock()
	s.clearMemCache()
	return nil
}

// StoreAligned keeps the lines, whose words were timed from the base lyrics,
// and uses them. If the lyrics changed in the meantime, they stay in use.
func (s *Service) StoreAligned(ctx context.Context, base model.LyricsDocument, lines []model.LyricLine) error {
	timed := make([]timedLine, len(lines))
	for i, line := range lines {
		timed[i] = timedLine{StartMS: line.TimeMS, EndMS: line.EndMS, Text: line.Text}
		for _, word := range line.Words {
			timed[i].Words = append(timed[i].Words, timedWord{StartMS: word.TimeMS, EndMS: word.EndMS, Text: word.Text})
		}
	}
	raw := encodeTimedTTML(timed)
	doc, err := documentFromRaw(base.SongID, raw, nil, base.OffsetMS)
	if err != nil {
		return err
	}
	if doc.Timing != model.LyricsTimingWord {
		return errors.New("no word of the lyrics got a time")
	}
	if err := s.db.UpsertLyricsCandidate(ctx, cache.LyricsCandidate{
		SongHash: base.SongID, Source: string(model.LyricsSourceAligned), LRC: raw, Timing: string(doc.Timing), OffsetMS: base.OffsetMS, FetchedAt: unixNow(),
	}); err != nil {
		return err
	}
	current, entry, err := s.currentDocument(ctx, base.SongID)
	if err != nil || entry == nil || current.RawLRC != base.RawLRC {
		return err
	}
	_, err = s.UseSource(ctx, base.SongID, model.LyricsSourceAligned)
	return err
}
