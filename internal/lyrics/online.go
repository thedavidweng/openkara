package lyrics

import (
	"context"
	"errors"

	"github.com/thedavidweng/openkara/internal/model"
)

func newProviders(opts Options) providers {
	p := providers{
		track:      opts.TrackFetcher,
		amll:       NewAMLLClient(opts.AMLLBaseURL),
		lrclib:     NewLRCLIBClient(opts.LRCLIBURL),
		musixmatch: NewMusixmatchClient(opts.MusixmatchURL, opts.MusixmatchKey),
		lrcapi:     NewLrcAPIClient(opts.LrcAPIURL),
	}
	p.amll.HTTP, p.lrclib.HTTP, p.musixmatch.HTTP, p.lrcapi.HTTP = opts.HTTP, opts.HTTP, opts.HTTP, opts.HTTP
	return p
}

func (s *Service) sourceOrder() []string {
	if s.sources == nil {
		return DefaultSourceOrder
	}
	return s.sources()
}

func (s *Service) onlineSources() []onlineSource { return s.providers.sources(s.sourceOrder()) }

// probeStamp dates a lookup in which every source gave a definite answer.
func probeStamp(result onlineResult) *int64 {
	if !result.settled() {
		return nil
	}
	now := unixNow()
	return &now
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
	result := fetchOnline(ctx, query, s.onlineSources(), betterSourceGrace)
	if err := ctx.Err(); err != nil {
		return model.LyricsFetchResult{}, err
	}
	s.saveCandidates(ctx, songID, result.found)
	if result.best == nil {
		if result.err != nil {
			return model.LyricsFetchResult{}, result.err
		}
		s.markAbsent(ctx, songID)
		return model.LyricsFetchResult{}, errors.New("lyrics not found")
	}
	probe := probeStamp(result)
	doc, err := s.storeDocument(ctx, songID, result.best.raw, result.best.source, probe)
	return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: probe}, err
}

func (s *Service) stampWordTimedProbeIfCurrent(ctx context.Context, songID string, expected *cachedLyrics) (*int64, bool, error) {
	if expected == nil {
		return nil, false, nil
	}
	now := unixNow()
	var expectedProbe any
	if expected.wordTimedCheckedAt != nil {
		expectedProbe = *expected.wordTimedCheckedAt
	}
	result, err := s.db.ExecContext(
		ctx,
		`UPDATE lyrics SET word_timed_checked_at=?
		 WHERE song_hash=? AND lrc=? AND source=? AND offset_ms=? AND fetched_at=? AND word_timed_checked_at IS ?`,
		now,
		songID, expected.raw, expected.source, expected.offsetMS, expected.fetchedAt, expectedProbe,
	)
	if err != nil {
		return nil, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if affected == 0 {
		return nil, false, nil
	}
	s.stampMemProbe(songID, now)
	return &now, true, nil
}

func cachedDocument(songID string, entry *cachedLyrics) (model.LyricsDocument, error) {
	if entry == nil || entry.source == "absent" {
		return emptyDocument(songID), nil
	}
	source := ipcSource(entry.source)
	return documentFromRaw(songID, entry.raw, &source, entry.offsetMS)
}

func (s *Service) upgradeWordTimed(ctx context.Context, song songRow, entry *cachedLyrics) (*cachedLyrics, *int64, error) {
	query, ok := lookupQuery(song)
	if !ok {
		return nil, nil, nil
	}
	current, err := cachedDocument(song.hash, entry)
	if err != nil {
		return nil, nil, err
	}
	result := fetchOnline(ctx, query, s.onlineSources(), 0)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	s.saveCandidates(ctx, song.hash, result.found)
	if result.best == nil || result.best.timing.Level() <= current.Timing.Level() {
		if result.err != nil {
			return nil, nil, result.err
		}
		probe, stamped, _ := s.stampWordTimedProbeIfCurrent(ctx, song.hash, entry)
		if stamped {
			return nil, probe, nil
		}
		return nil, nil, nil
	}
	// Only overwrite if the exact cache entry that triggered this upgrade is
	// still current. If the user cleared or replaced lyrics while the lookup
	// was in flight, discard the write and skip publishing an update.
	if err := s.keepCurrentCandidate(ctx, song.hash, false); err != nil {
		return nil, nil, err
	}
	raw, source := result.best.raw, result.best.source
	offset, probe := OffsetMSForRaw(raw), probeStamp(result)
	updated, fetchedAt, err := s.replaceCachedLyrics(ctx, song.hash, entry, raw, source, offset, probe)
	if err != nil {
		return nil, nil, err
	}
	if !updated {
		return nil, nil, nil
	}
	// Fill the cache and publish what SQLite actually holds now rather than
	// the pre-write document: a timing edit landing between the write and
	// this step must not be overwritten on consumers by the older offset.
	if current, readErr := s.cacheEntry(ctx, song.hash); readErr == nil && current != nil {
		currentSource := ipcSource(current.source)
		if doc, err := documentFromRaw(song.hash, current.raw, &currentSource, current.offsetMS); err == nil {
			s.setMemCache(song.hash, memEntry(doc, current))
			s.publish(song.hash, &doc)
		}
	}
	return &cachedLyrics{raw: raw, source: dbSource(source), offsetMS: offset, fetchedAt: fetchedAt, wordTimedCheckedAt: probe}, nil, nil
}

func (s *Service) RetryWordTimed(ctx context.Context, songID string) (model.LyricsFetchResult, error) {
	entry, err := s.cacheEntry(ctx, songID)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	if entry == nil || entry.source == "absent" {
		return s.FetchOnline(ctx, songID)
	}
	doc, err := cachedDocument(songID, entry)
	if err != nil {
		return model.LyricsFetchResult{}, err
	}
	if canUpgrade(*doc.Source, doc.Timing, entry.pinned) && !wordTimedProbeFresh(entry) {
		song, err := s.song(ctx, songID)
		if err != nil {
			return model.LyricsFetchResult{}, err
		}
		if _, _, err := s.upgradeWordTimed(ctx, song, entry); err != nil {
			return model.LyricsFetchResult{}, err
		}
		if entry, err = s.cacheEntry(ctx, songID); err != nil {
			return model.LyricsFetchResult{}, err
		}
		if doc, err = cachedDocument(songID, entry); err != nil || entry == nil {
			return model.LyricsFetchResult{Document: doc}, err
		}
	}
	return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: entry.wordTimedCheckedAt}, nil
}

// FetchPreviewDocument runs the online provider chain for a streaming preview.
// Preview lyrics are ephemeral: a miss or provider failure is an empty document,
// never a library-row mutation or negative-cache entry.
func FetchPreviewDocument(ctx context.Context, songID string, query LookupQuery, opts Options) model.LyricsDocument {
	order := DefaultSourceOrder
	if opts.Sources != nil {
		order = opts.Sources()
	}
	result := fetchOnline(ctx, query, newProviders(opts).sources(order), betterSourceGrace)
	if result.best == nil {
		return emptyDocument(songID)
	}
	doc, err := documentFromRaw(songID, result.best.raw, &result.best.source, OffsetMSForRaw(result.best.raw))
	if err != nil {
		return emptyDocument(songID)
	}
	return doc
}
