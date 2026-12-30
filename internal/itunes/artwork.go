package itunes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

const (
	defaultSearchBase = "https://itunes.apple.com"
	localArtworkPref  = sourcehost.BuiltinArtworkScheme + "://" + SourceID + "/local/"
	daapArtworkPref   = sourcehost.BuiltinArtworkScheme + "://" + SourceID + "/daap/"
)

func localArtworkResource(trackID string) map[string]any {
	if trackID == "" {
		return nil
	}
	return map[string]any{
		"url":        localArtworkPref + url.PathEscape(trackID),
		"headers":    map[string]string{},
		"expires_at": nil,
	}
}

func daapArtworkResource(trackKey string) map[string]any {
	if trackKey == "" {
		return nil
	}
	return map[string]any{
		"url":        daapArtworkPref + url.PathEscape(trackKey),
		"headers":    map[string]string{},
		"expires_at": nil,
	}
}

// LoadArtwork resolves embedded cover art from a local audio file first and
// falls back to Apple's public iTunes Search API when no embedded art exists.
func (s *Source) LoadArtwork(ctx context.Context, rawURL string) ([]byte, string, error) {
	var tr LocalTrack
	var missKey string
	switch {
	case strings.HasPrefix(rawURL, localArtworkPref):
		rawID := strings.TrimPrefix(rawURL, localArtworkPref)
		trackID, err := url.PathUnescape(rawID)
		if err != nil || trackID == "" {
			return nil, "", errors.New("itunes: invalid local artwork track id")
		}
		if _, err := s.ensureLocalLibrary(ctx); err != nil {
			return nil, "", err
		}
		s.mu.Lock()
		found, ok := s.localIndex[trackID]
		missed := s.artworkMiss["local:"+trackID]
		s.mu.Unlock()
		if !ok {
			return nil, "", errors.New("itunes: local track not found")
		}
		if data, mime := readEmbeddedCoverArt(found.FilePath); len(data) > 0 {
			return data, mime, nil
		}
		if missed {
			return nil, "", errors.New("itunes: no artwork available")
		}
		tr, missKey = found, "local:"+trackID
	case strings.HasPrefix(rawURL, daapArtworkPref):
		rawKey := strings.TrimPrefix(rawURL, daapArtworkPref)
		trackKey, err := url.PathUnescape(rawKey)
		if err != nil || trackKey == "" {
			return nil, "", errors.New("itunes: invalid cloud artwork track id")
		}
		_ = s.ensureNativeCloudTracks(ctx)
		s.mu.Lock()
		found, ok := s.daapIndex[trackKey]
		missed := s.artworkMiss["daap:"+trackKey]
		s.mu.Unlock()
		if !ok {
			return nil, "", errors.New("itunes: cloud track not found")
		}
		if missed {
			return nil, "", errors.New("itunes: no artwork available")
		}
		tr, missKey = LocalTrack{Title: found.Title, Artist: found.Artist, Album: found.Album}, "daap:"+trackKey
	default:
		return nil, "", errors.New("itunes: unsupported artwork URL")
	}

	artURL, err := s.lookupITunesSearchArtwork(ctx, tr)
	if err != nil || artURL == "" {
		s.mu.Lock()
		s.artworkMiss[missKey] = true
		s.mu.Unlock()
		if err != nil {
			return nil, "", err
		}
		return nil, "", errors.New("itunes: no artwork found")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", appleWebUserAgent)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, "", errors.New("itunes: artwork fetch failed")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil || len(data) == 0 {
		return nil, "", errors.New("itunes: empty artwork response")
	}
	mime := res.Header.Get("content-type")
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	return data, mime, nil
}

func (s *Source) lookupITunesSearchArtwork(ctx context.Context, tr LocalTrack) (string, error) {
	cleanTitle := lyrics.CleanLookupTitle(tr.Title)
	if cleanTitle == "" {
		return "", nil
	}
	term := cleanTitle
	if tr.Artist != "" {
		term = tr.Artist + " " + cleanTitle
	}
	q := url.Values{
		"term":   {term},
		"entity": {"song"},
		"limit":  {"5"},
	}
	searchURL := strings.TrimSuffix(s.searchBase, "/") + "/search?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", appleWebUserAgent)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", nil
	}
	var payload struct {
		Results []struct {
			TrackName     string `json:"trackName"`
			ArtistName    string `json:"artistName"`
			ArtworkURL100 string `json:"artworkUrl100"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&payload); err != nil {
		return "", err
	}
	for _, item := range payload.Results {
		if item.ArtworkURL100 == "" {
			continue
		}
		if tr.Artist != "" && !lyrics.ArtistsOverlap(tr.Artist, []string{item.ArtistName}) {
			continue
		}
		if !lyrics.TitleSimilar(cleanTitle, item.TrackName) {
			continue
		}
		hiRes := strings.Replace(item.ArtworkURL100, "100x100bb", "600x600bb", 1)
		if !allowedAppleMediaHost(hiRes, s.allowLoopback) {
			continue
		}
		return hiRes, nil
	}
	return "", nil
}
