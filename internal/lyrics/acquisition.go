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
		} else if now := unixNow(); true {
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
