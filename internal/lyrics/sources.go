package lyrics

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

// Online source IDs as the settings store them.
const (
	SourceStreaming  = "streaming"
	SourceAMLL       = "amll"
	SourceLRCLIB     = "lrclib"
	SourceMusixmatch = "musixmatch"
	SourceLrcAPI     = "lrcapi"
)

// DefaultSourceOrder settles a tie between sources with the same timing level.
var DefaultSourceOrder = []string{SourceStreaming, SourceAMLL, SourceLRCLIB, SourceMusixmatch, SourceLrcAPI}

// SourceID maps the source of stored lyrics to its settings ID, or "" when the
// lyrics are not from an online source.
func SourceID(source model.LyricsSource) string {
	switch source {
	case model.LyricsSourceAMLL:
		return SourceAMLL
	case model.LyricsSourceLRCLib:
		return SourceLRCLIB
	case model.LyricsSourceMusixmatch:
		return SourceMusixmatch
	case model.LyricsSourceLRCAPI, model.LyricsSourceLRCAPITTML:
		return SourceLrcAPI
	}
	if strings.HasPrefix(string(source), "streaming:") {
		return SourceStreaming
	}
	return ""
}

func isManualSource(source model.LyricsSource) bool {
	return strings.HasPrefix(string(source), "manual")
}

// timedLyrics is one source's lyrics with the level they were found to have.
type timedLyrics struct {
	raw    string
	source model.LyricsSource
	timing model.LyricsTimingKind
}

func newTimedLyrics(raw string, source model.LyricsSource) *timedLyrics {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	doc, err := documentFromRaw("", raw, &source, 0)
	if err != nil || len(doc.Lines) == 0 {
		return nil
	}
	return &timedLyrics{raw: raw, source: source, timing: doc.Timing}
}

// sourceRank places the user's own lyrics first, then files stored with the
// song, then online sources in the order the user set.
func sourceRank(source model.LyricsSource, order []string) int {
	switch {
	case isManualSource(source):
		return 0
	case source == model.LyricsSourceEmbedded:
		return 1
	case source == model.LyricsSourceSidecarTTML:
		return 2
	case source == model.LyricsSourceSidecarLYS:
		return 3
	case source == model.LyricsSourceSidecar:
		return 4
	}
	if at := slices.Index(order, SourceID(source)); at >= 0 {
		return 5 + at
	}
	return 5 + len(order)
}

// comparePreference sorts better lyrics first: a finer timing level always
// wins, and the source order only breaks ties.
func comparePreference(a, b timedLyrics, order []string) int {
	return cmp.Or(
		cmp.Compare(b.timing.Level(), a.timing.Level()),
		cmp.Compare(sourceRank(a.source, order), sourceRank(b.source, order)),
	)
}

func bestLyrics(found []timedLyrics, order []string) *timedLyrics {
	if len(found) == 0 {
		return nil
	}
	best := slices.MinFunc(found, func(a, b timedLyrics) int { return comparePreference(a, b, order) })
	return &best
}

type onlineSource struct {
	id    string
	fetch func(context.Context, LookupQuery) (*timedLyrics, error)
}

type providers struct {
	track      TrackFetcher
	amll       *AMLLClient
	lrclib     *LRCLIBClient
	musixmatch *MusixmatchClient
	lrcapi     *LrcAPIClient
}

// sources returns the providers named by enabled, in that order.
func (p providers) sources(enabled []string) []onlineSource {
	var out []onlineSource
	for _, id := range enabled {
		var fetch func(context.Context, LookupQuery) (*timedLyrics, error)
		switch {
		case id == SourceStreaming && p.track != nil:
			fetch = func(ctx context.Context, _ LookupQuery) (*timedLyrics, error) {
				raw, ok, err := p.track.Fetch(ctx)
				source := model.StreamingLyricsSource(p.track.SourceID())
				if err != nil || !ok || !AcceptsAsTimed(source, raw) {
					return nil, err
				}
				return newTimedLyrics(raw, source), nil
			}
		case id == SourceAMLL && p.amll != nil:
			fetch = func(ctx context.Context, query LookupQuery) (*timedLyrics, error) {
				raw, err := p.amll.FetchByTrack(ctx, query)
				if err != nil {
					return nil, err
				}
				return newTimedLyrics(raw, model.LyricsSourceAMLL), nil
			}
		case id == SourceLRCLIB && p.lrclib != nil:
			fetch = func(ctx context.Context, query LookupQuery) (*timedLyrics, error) {
				record, err := p.lrclib.FetchByTrack(ctx, query)
				if err != nil || record == nil {
					return nil, err
				}
				return newTimedLyrics(record.Best(), model.LyricsSourceLRCLib), nil
			}
		case id == SourceMusixmatch && p.musixmatch != nil:
			fetch = func(ctx context.Context, query LookupQuery) (*timedLyrics, error) {
				raw, err := p.musixmatch.FetchByTrack(ctx, query)
				if err != nil {
					return nil, err
				}
				return newTimedLyrics(raw, model.LyricsSourceMusixmatch), nil
			}
		case id == SourceLrcAPI && p.lrcapi != nil:
			fetch = func(ctx context.Context, query LookupQuery) (*timedLyrics, error) {
				record, err := p.lrcapi.FetchByTrack(ctx, query)
				if err != nil || record == nil {
					return nil, err
				}
				return record.best(), nil
			}
		}
		if fetch != nil {
			out = append(out, onlineSource{id: id, fetch: fetch})
		}
	}
	return out
}

func (l *LrcAPILyrics) best() *timedLyrics {
	raws := []string{l.LRC}
	if l.LRCTTML != nil {
		raws = append(raws, *l.LRCTTML)
	}
	var found []timedLyrics
	for _, raw := range raws {
		source := model.LyricsSourceLRCAPI
		if LooksLikeTTML(raw) {
			source = model.LyricsSourceLRCAPITTML
		}
		if AcceptsAsTimed(source, raw) {
			if lyrics := newTimedLyrics(raw, source); lyrics != nil {
				found = append(found, *lyrics)
			}
		}
	}
	return bestLyrics(found, nil)
}

var (
	onlineFetchTimeout = 10 * time.Second
	// betterSourceGrace is how long a usable result waits for a slower source
	// that could still beat it. The rest is left to the background upgrade.
	betterSourceGrace = 1200 * time.Millisecond
)

type onlineResult struct {
	best *timedLyrics
	// found holds every source's lyrics that arrived in time, best included.
	found  []timedLyrics
	failed []string
	err    error
	// unfinished means that a source was still running at the return.
	unfinished bool
}

// settled reports that every source gave a definite answer.
func (r onlineResult) settled() bool { return r.err == nil && !r.unfinished }

// fetchOnline asks all sources at the same time. With a zero grace it waits for
// each of them; otherwise it returns as soon as the best result is certain, or
// the grace after the first result ends.
func fetchOnline(ctx context.Context, query LookupQuery, sources []onlineSource, grace time.Duration) onlineResult {
	query.TrackName = CleanLookupTitle(query.TrackName)
	ctx, cancel := context.WithTimeout(ctx, onlineFetchTimeout)
	defer cancel()
	type outcome struct {
		index  int
		lyrics *timedLyrics
		err    error
	}
	results := make(chan outcome, len(sources))
	order := make([]string, len(sources))
	pending := map[int]bool{}
	for i, source := range sources {
		order[i], pending[i] = source.id, true
		go func() {
			lyrics, err := source.fetch(ctx, query)
			results <- outcome{index: i, lyrics: lyrics, err: err}
		}()
	}

	var result onlineResult
	var graceOver <-chan time.Time
	certain := func() bool {
		if grace == 0 || result.best == nil || result.best.timing != model.LyricsTimingWord {
			return false
		}
		at := slices.Index(order, SourceID(result.best.source))
		for i := range pending {
			if i < at {
				return false
			}
		}
		return true
	}
	for len(pending) > 0 && !certain() {
		select {
		case out := <-results:
			delete(pending, out.index)
			if out.err != nil {
				result.failed = append(result.failed, sources[out.index].id)
				result.err = errors.Join(result.err, out.err)
			}
			if out.lyrics != nil {
				result.found = append(result.found, *out.lyrics)
				result.best = bestLyrics(result.found, order)
				if grace > 0 && graceOver == nil {
					timer := time.NewTimer(grace)
					defer timer.Stop()
					graceOver = timer.C
				}
			}
		case <-graceOver:
			result.unfinished = true
			return result
		case <-ctx.Done():
			// A source may ignore its context, so do not wait for it.
			for i := range pending {
				result.failed = append(result.failed, sources[i].id)
			}
			result.err = errors.Join(result.err, ctx.Err())
			return result
		}
	}
	result.unfinished = len(pending) > 0
	return result
}
