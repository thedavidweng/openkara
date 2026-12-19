package lyrics

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const onlineFetchTimeout = 10 * time.Second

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
	runTrack := s.track != nil && !strings.HasPrefix(string(current), "streaming:")
	runAMLL := s.amll != nil
	if !runTrack && !runAMLL {
		return "", "", false, nil
	}

	fetchCtx, fetchCancel := context.WithTimeout(ctx, onlineFetchTimeout)
	defer fetchCancel()

	type upgradeOutcome struct {
		isTrack bool
		raw     string
		source  model.LyricsSource
		found   bool
		err     error
	}

	results := make(chan upgradeOutcome, 2)
	var trackCancel, amllCancel context.CancelFunc
	pending := 0

	if runTrack {
		var trackCtx context.Context
		trackCtx, trackCancel = context.WithCancel(fetchCtx)
		defer trackCancel()
		pending++
		track := s.track
		go func() {
			raw, ok, err := track.Fetch(trackCtx)
			if err != nil {
				results <- upgradeOutcome{isTrack: true, err: err}
				return
			}
			if ok && isWordTimedRaw(raw) {
				results <- upgradeOutcome{isTrack: true, raw: raw, source: model.StreamingLyricsSource(track.SourceID()), found: true}
				return
			}
			results <- upgradeOutcome{isTrack: true}
		}()
	}

	if runAMLL {
		var amllCtx context.Context
		amllCtx, amllCancel = context.WithCancel(fetchCtx)
		defer amllCancel()
		pending++
		amll := s.amll
		go func() {
			raw, err := amll.FetchByTrack(amllCtx, query)
			if err != nil {
				results <- upgradeOutcome{isTrack: false, err: err}
				return
			}
			if raw != "" && isWordTimedRaw(raw) {
				results <- upgradeOutcome{isTrack: false, raw: raw, source: model.LyricsSourceAMLL, found: true}
				return
			}
			results <- upgradeOutcome{isTrack: false}
		}()
	}

	var trackRes, amllRes upgradeOutcome
	trackDone := !runTrack
	amllDone := !runAMLL

	for i := 0; i < pending; i++ {
		res := <-results
		if res.isTrack {
			trackRes, trackDone = res, true
			if res.found {
				if amllCancel != nil {
					amllCancel()
				}
				return res.raw, res.source, true, nil
			}
			if amllDone && amllRes.found {
				return amllRes.raw, amllRes.source, true, nil
			}
		} else {
			amllRes, amllDone = res, true
			if res.found && trackDone {
				return res.raw, res.source, true, nil
			}
		}
	}

	if amllRes.err != nil {
		return "", "", false, amllRes.err
	}
	return "", "", false, trackRes.err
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
	const (
		slotTrack = iota
		slotAMLL
		slotLRCLIB
		slotLRCAPI
		slotCount
	)

	fetchCtx, fetchCancel := context.WithTimeout(ctx, onlineFetchTimeout)
	defer fetchCancel()

	type slotOutcome struct {
		slot   int
		raw    string
		source model.LyricsSource
		found  bool
		err    error
	}

	var configured [slotCount]bool
	var done [slotCount]bool
	var outcomes [slotCount]slotOutcome
	var cancels [slotCount]context.CancelFunc

	results := make(chan slotOutcome, slotCount)
	pending := 0

	start := func(slot int, fn func(context.Context) slotOutcome) {
		configured[slot] = true
		slotCtx, cancel := context.WithCancel(fetchCtx)
		cancels[slot] = cancel
		pending++
		go func() {
			out := fn(slotCtx)
			out.slot = slot
			results <- out
		}()
	}

	defer func() {
		for _, cancel := range cancels {
			if cancel != nil {
				cancel()
			}
		}
	}()

	if track != nil {
		start(slotTrack, func(slotCtx context.Context) slotOutcome {
			raw, ok, err := track.Fetch(slotCtx)
			if err != nil {
				return slotOutcome{err: err}
			}
			if source := model.StreamingLyricsSource(track.SourceID()); ok && strings.TrimSpace(raw) != "" && AcceptsAsTimed(source, raw) {
				return slotOutcome{raw: raw, source: source, found: true}
			}
			return slotOutcome{}
		})
	}

	if amll != nil {
		start(slotAMLL, func(slotCtx context.Context) slotOutcome {
			raw, err := amll.FetchByTrack(slotCtx, query)
			if err != nil {
				return slotOutcome{err: err}
			}
			if raw != "" {
				return slotOutcome{raw: raw, source: model.LyricsSourceAMLL, found: true}
			}
			return slotOutcome{}
		})
	}

	if lrclib != nil {
		start(slotLRCLIB, func(slotCtx context.Context) slotOutcome {
			lyrics, err := lrclib.FetchByTrack(slotCtx, query)
			if err != nil {
				return slotOutcome{err: err}
			}
			if lyrics != nil && lyrics.SyncedLyrics != nil && strings.TrimSpace(*lyrics.SyncedLyrics) != "" && AcceptsAsTimed(model.LyricsSourceLRCLib, *lyrics.SyncedLyrics) {
				return slotOutcome{raw: *lyrics.SyncedLyrics, source: model.LyricsSourceLRCLib, found: true}
			}
			return slotOutcome{}
		})
	}

	if lrcapi != nil {
		start(slotLRCAPI, func(slotCtx context.Context) slotOutcome {
			lyrics, err := lrcapi.FetchByTrack(slotCtx, query)
			if err != nil {
				return slotOutcome{err: err}
			}
			if lyrics != nil {
				raw, source := strings.TrimSpace(lyrics.LRC), model.LyricsSourceLRCAPI
				if raw != "" && LooksLikeTTML(raw) {
					source = model.LyricsSourceLRCAPITTML
				}
				if raw == "" && lyrics.LRCTTML != nil {
					raw, source = strings.TrimSpace(*lyrics.LRCTTML), model.LyricsSourceLRCAPITTML
				}
				if raw != "" && AcceptsAsTimed(source, raw) {
					return slotOutcome{raw: raw, source: source, found: true}
				}
			}
			return slotOutcome{}
		})
	}

	if pending == 0 {
		return onlineResult{definiteMissing: true}, nil
	}

	selectWinner := func() (onlineResult, bool) {
		for slot := 0; slot < slotCount; slot++ {
			if !configured[slot] {
				continue
			}
			if !done[slot] {
				return onlineResult{}, false
			}
			if outcomes[slot].found {
				var probe *int64
				if slot > slotAMLL && configured[slotAMLL] && done[slotAMLL] && !outcomes[slotAMLL].found && outcomes[slotAMLL].err == nil {
					now := unixNow()
					probe = &now
				}
				return onlineResult{
					raw:                outcomes[slot].raw,
					source:             outcomes[slot].source,
					wordTimedCheckedAt: probe,
					found:              true,
				}, true
			}
		}
		return onlineResult{}, false
	}

	for received := 0; received < pending; received++ {
		out := <-results
		done[out.slot] = true
		outcomes[out.slot] = out

		if out.found {
			for lower := out.slot + 1; lower < slotCount; lower++ {
				if cancels[lower] != nil {
					cancels[lower]()
				}
			}
		}

		if winner, ok := selectWinner(); ok {
			return winner, nil
		}
	}

	var lastErr error
	for slot := 0; slot < slotCount; slot++ {
		if configured[slot] && outcomes[slot].err != nil {
			lastErr = outcomes[slot].err
		}
	}
	if lastErr != nil {
		return onlineResult{}, lastErr
	}
	return onlineResult{definiteMissing: true}, nil
}
