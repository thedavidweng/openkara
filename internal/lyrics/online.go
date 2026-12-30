package lyrics

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

var onlineFetchTimeout = 10 * time.Second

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
	var amllCancel context.CancelFunc
	pending := 0

	if runTrack {
		pending++
		track := s.track
		go func() {
			raw, ok, err := track.Fetch(fetchCtx)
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

	deadline := time.NewTimer(onlineFetchTimeout)
	defer deadline.Stop()

	for !(trackDone && amllDone) {
		select {
		case res := <-results:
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
		case <-deadline.C:
			if !trackDone {
				trackDone = true
				if amllDone && amllRes.found {
					return amllRes.raw, amllRes.source, true, nil
				}
			}
		}
	}

	if amllRes.err != nil {
		return "", "", false, amllRes.err
	}
	return "", "", false, trackRes.err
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
		probe, stamped, _ := s.stampWordTimedProbeIfCurrent(ctx, song.hash, entry)
		if stamped {
			return nil, probe, nil
		}
		return nil, nil, nil
	}
	// Only overwrite if the exact cache entry that triggered this upgrade is
	// still current. If the user cleared or replaced lyrics while the lookup
	// was in flight, discard the write and skip publishing an update.
	offset := OffsetMSForRaw(raw)
	updated, fetchedAt, err := s.replaceCachedLyrics(ctx, song.hash, entry, raw, source, offset, nil)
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
			s.setMemCache(song.hash, memLyricsEntry{
				doc:                doc,
				fetchedAt:          current.fetchedAt,
				source:             currentSource,
				wordTimedCheckedAt: current.wordTimedCheckedAt,
			})
			s.publish(song.hash, &doc)
		}

	}
	return &cachedLyrics{raw: raw, source: dbSource(source), offsetMS: offset, fetchedAt: fetchedAt}, nil, nil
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
			upgraded, _, err := s.upgradeWordTimed(ctx, song, entry)
			if err != nil {
				return model.LyricsFetchResult{}, err
			}
			if upgraded != nil {
				doc, err := cachedDocument(songID, upgraded)
				return model.LyricsFetchResult{Document: doc, WordTimedCheckedAt: upgraded.wordTimedCheckedAt}, err
			}
			current, err := s.cacheEntry(ctx, songID)
			if err != nil {
				return model.LyricsFetchResult{}, err
			}
			doc, docErr := cachedDocument(songID, current)
			var probe *int64
			if current != nil {
				probe = current.wordTimedCheckedAt
			}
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
	query.TrackName = CleanLookupTitle(query.TrackName)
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
			switch {
			case err != nil:
				return slotOutcome{err: err}
			default:
				if source := model.StreamingLyricsSource(track.SourceID()); ok && strings.TrimSpace(raw) != "" && AcceptsAsTimed(source, raw) {
					return slotOutcome{raw: raw, source: source, found: true}
				}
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

	deadline := time.NewTimer(onlineFetchTimeout)
	defer deadline.Stop()

	allSettled := func() bool {
		for slot := 0; slot < slotCount; slot++ {
			if configured[slot] && !done[slot] {
				return false
			}
		}
		return true
	}

	for !allSettled() {
		select {
		case out := <-results:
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
		case <-deadline.C:
			if configured[slotTrack] && !done[slotTrack] {
				done[slotTrack] = true
				outcomes[slotTrack].err = context.DeadlineExceeded
				if winner, ok := selectWinner(); ok {
					return winner, nil
				}
			}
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
