package lyrics

import (
	"context"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type TrackFetcher interface {
	SourceID() string
	Fetch(ctx context.Context) (string, bool, error)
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
	var amllProbe *int64
	if track != nil {
		raw, ok, err := track.Fetch(ctx)
		if err != nil {
			lastErr = err
		} else if ok && strings.TrimSpace(raw) != "" {
			source := model.StreamingLyricsSource(track.SourceID())
			if AcceptsAsTimed(source, raw) {
				return onlineResult{raw: raw, source: source, found: true}, nil
			}
		}
	}
	if amll != nil {
		raw, err := amll.FetchByTrack(ctx, query)
		if err != nil {
			lastErr = err
		} else if raw != "" {
			return onlineResult{raw: raw, source: model.LyricsSourceAMLL, found: true}, nil
		} else {
			now := unixNow()
			amllProbe = &now
		}
	}
	if lrclib != nil {
		lyrics, err := lrclib.FetchByTrack(ctx, query)
		if err != nil {
			lastErr = err
		} else if lyrics != nil && lyrics.SyncedLyrics != nil && strings.TrimSpace(*lyrics.SyncedLyrics) != "" {
			raw := *lyrics.SyncedLyrics
			if AcceptsAsTimed(model.LyricsSourceLRCLib, raw) {
				return onlineResult{raw: raw, source: model.LyricsSourceLRCLib, wordTimedCheckedAt: amllProbe, found: true}, nil
			}
		}
	}
	if lrcapi != nil {
		lyrics, err := lrcapi.FetchByTrack(ctx, query)
		if err != nil {
			lastErr = err
		} else if lyrics != nil {
			raw := strings.TrimSpace(lyrics.LRC)
			source := model.LyricsSourceLRCAPI
			if raw != "" && LooksLikeTTML(raw) {
				source = model.LyricsSourceLRCAPITTML
			}
			if raw == "" && lyrics.LRCTTML != nil {
				raw = strings.TrimSpace(*lyrics.LRCTTML)
				source = model.LyricsSourceLRCAPITTML
			}
			if raw != "" && AcceptsAsTimed(source, raw) {
				return onlineResult{raw: raw, source: source, wordTimedCheckedAt: amllProbe, found: true}, nil
			}
		}
	}
	if lastErr != nil {
		return onlineResult{}, lastErr
	}
	return onlineResult{definiteMissing: true}, nil
}
