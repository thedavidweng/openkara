package lyrics

import (
	"context"
	"errors"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

type onlineResult struct {
	raw                string
	source             model.LyricsSource
	wordTimedCheckedAt *int64
	found              bool
	definiteMissing    bool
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
	if err == nil {
		s.stampMemProbe(songID, now)
	}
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

func (s *Service) upgradeWordTimed(ctx context.Context, song songRow, entry *cachedLyrics) (*cachedLyrics, *int64, error) {
	query, ok := lookupQuery(song)
	if !ok {
		return nil, nil, nil
	}
	raw, source, found, err := s.fetchWordTimedUpgrade(ctx, query, ipcSource(entry.source))
	if err != nil {
		return nil, nil, err
	}
	if !found {
		probe, _ := s.stampWordTimedProbe(ctx, song.hash)
		return nil, probe, nil
	}
	// Re-read before replacing: a manual/sidecar save that won the race is never
	// clobbered by an automatic probe.
	current, err := s.cacheEntry(ctx, song.hash)
	if err != nil {
		return nil, nil, err
	}
	if current != nil && isProtectedLyricsSource(ipcSource(current.source)) {
		return current, current.wordTimedCheckedAt, nil
	}
	offset := OffsetMSForRaw(raw)
	if err := s.upsert(ctx, song.hash, raw, source, offset, nil); err != nil {
		return nil, nil, err
	}
	if doc, err := documentFromRaw(song.hash, raw, &source, offset); err == nil {
		s.publish(song.hash, &doc)
	}
	return &cachedLyrics{raw: raw, source: dbSource(source), offsetMS: offset, fetchedAt: unixNow()}, nil, nil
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
			upgraded, probe, err := s.upgradeWordTimed(ctx, song, entry)
			if err != nil {
				return model.LyricsFetchResult{}, err
			}
			if upgraded != nil {
				doc, err := cachedDocument(songID, upgraded)
				return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: upgraded.wordTimedCheckedAt}, err
			}
			if probe == nil {
				probe, _ = s.stampWordTimedProbe(ctx, songID)
			}
			doc, docErr := cachedDocument(songID, entry)
			return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: probe}, docErr
		}
	}
	return s.FetchOnline(ctx, songID)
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
