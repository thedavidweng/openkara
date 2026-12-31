package itunes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

const (
	defaultSearchBase = "https://itunes.apple.com"
	localArtworkPref  = sourcehost.BuiltinArtworkScheme + "://" + SourceID + "/local/"
	daapArtworkPref   = sourcehost.BuiltinArtworkScheme + "://" + SourceID + "/daap/"
	albumArtworkPref  = sourcehost.BuiltinArtworkScheme + "://" + SourceID + "/album/"
)

var errNoArtworkFound = errors.New("itunes: no artwork found")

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

func albumLookupKey(artist, album string) string {
	normArtist := normMetaPart(artist)
	normAlbum := normMetaPart(album)
	if normArtist == "" || normAlbum == "" {
		return ""
	}
	return "album:" + normArtist + "\x00" + normAlbum
}

func albumArtworkResource(artist, album string) map[string]any {
	normArtist := normMetaPart(artist)
	normAlbum := normMetaPart(album)
	if normArtist == "" || normAlbum == "" {
		return nil
	}
	return map[string]any{
		"url":        albumArtworkPref + url.PathEscape(normArtist) + "/" + url.PathEscape(normAlbum),
		"headers":    map[string]string{},
		"expires_at": nil,
	}
}

func daapTrackArtworkResource(tr NativeCloudTrack) map[string]any {
	if res := albumArtworkResource(tr.Artist, tr.Album); res != nil {
		return res
	}
	return daapArtworkResource(daapTrackKey(tr.AccountID, tr.CloudID))
}

// LoadArtwork resolves embedded cover art from a local audio file first and
// falls back to Apple's public iTunes Search API when no embedded art exists.
func (s *Source) LoadArtwork(ctx context.Context, rawURL string) ([]byte, string, error) {
	var tr LocalTrack
	var lookupKey string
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
		s.mu.Unlock()
		if !ok {
			return nil, "", errors.New("itunes: local track not found")
		}
		if data, mime := readEmbeddedCoverArt(found.FilePath); len(data) > 0 {
			return data, mime, nil
		}
		tr = found
		lookupKey = albumLookupKey(found.Artist, found.Album)
		if lookupKey == "" {
			lookupKey = "local:" + trackID
		}
	case strings.HasPrefix(rawURL, albumArtworkPref):
		rawPair := strings.TrimPrefix(rawURL, albumArtworkPref)
		rawArtist, rawAlbum, ok := strings.Cut(rawPair, "/")
		if !ok || strings.Contains(rawAlbum, "/") {
			return nil, "", errors.New("itunes: invalid album artwork key")
		}
		artist, err1 := url.PathUnescape(rawArtist)
		album, err2 := url.PathUnescape(rawAlbum)
		artist = normMetaPart(artist)
		album = normMetaPart(album)
		if err1 != nil || err2 != nil || artist == "" || album == "" {
			return nil, "", errors.New("itunes: invalid album artwork key")
		}
		tr = LocalTrack{Artist: artist, Album: album}
		lookupKey = albumLookupKey(artist, album)
	case strings.HasPrefix(rawURL, daapArtworkPref):
		rawKey := strings.TrimPrefix(rawURL, daapArtworkPref)
		trackKey, err := url.PathUnescape(rawKey)
		if err != nil || trackKey == "" {
			return nil, "", errors.New("itunes: invalid cloud artwork track id")
		}
		_ = s.ensureNativeCloudTracks(ctx)
		s.mu.Lock()
		found, ok := s.daapIndex[trackKey]
		s.mu.Unlock()
		if !ok {
			return nil, "", errors.New("itunes: cloud track not found")
		}
		tr = LocalTrack{Title: found.Title, Artist: found.Artist, Album: found.Album}
		lookupKey = albumLookupKey(found.Artist, found.Album)
		if lookupKey == "" {
			lookupKey = "daap:" + trackKey
		}
	default:
		return nil, "", errors.New("itunes: unsupported artwork URL")
	}

	artURL, err := s.resolveArtworkURL(ctx, lookupKey, tr)
	if err != nil {
		return nil, "", err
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
		return nil, "", fmt.Errorf("itunes: artwork fetch failed with status %d", res.StatusCode)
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

func (s *Source) resolveArtworkURL(ctx context.Context, lookupKey string, tr LocalTrack) (string, error) {
	s.mu.Lock()
	if cached, ok := s.artworkURLCache[lookupKey]; ok && cached != "" {
		s.mu.Unlock()
		return cached, nil
	}
	if s.artworkMiss[lookupKey] {
		s.mu.Unlock()
		return "", errors.New("itunes: no artwork available")
	}
	gen := s.refreshGen
	s.mu.Unlock()

	val, err := s.singleflight(ctx, fmt.Sprintf("artwork:%d:%s", gen, lookupKey), func(flightCtx context.Context) (any, error) {
		s.mu.Lock()
		if s.refreshGen == gen {
			if cached, ok := s.artworkURLCache[lookupKey]; ok && cached != "" {
				s.mu.Unlock()
				return cached, nil
			}
			if s.artworkMiss[lookupKey] {
				s.mu.Unlock()
				return "", errors.New("itunes: no artwork available")
			}
		}
		s.mu.Unlock()

		artURL, err := s.lookupITunesSearchArtwork(flightCtx, tr)
		if err != nil {
			// Transient error: do not poison artworkMiss so later visits can retry.
			return "", err
		}
		if artURL == "" {
			s.mu.Lock()
			if s.refreshGen == gen {
				if s.artworkMiss == nil {
					s.artworkMiss = map[string]bool{}
				}
				s.artworkMiss[lookupKey] = true
			}
			s.mu.Unlock()
			return "", errNoArtworkFound
		}
		s.mu.Lock()
		if s.refreshGen == gen {
			if s.artworkURLCache == nil {
				s.artworkURLCache = map[string]string{}
			}
			s.artworkURLCache[lookupKey] = artURL
		}
		s.mu.Unlock()
		return artURL, nil
	})
	if err != nil {
		return "", err
	}
	artURL, _ := val.(string)
	if artURL == "" {
		return "", errNoArtworkFound
	}
	return artURL, nil
}

func (s *Source) lookupITunesSearchArtwork(ctx context.Context, tr LocalTrack) (string, error) {
	countries := artworkSearchCountries(tr.Title + " " + tr.Artist + " " + tr.Album)
	cleanAlbum := strings.TrimSpace(tr.Album)
	cleanTitle := lyrics.CleanLookupTitle(tr.Title)
	cleanArtist := strings.TrimSpace(tr.Artist)
	for _, country := range countries {
		if cleanAlbum != "" {
			term := cleanAlbum
			if cleanArtist != "" {
				term = cleanArtist + " " + term
			}
			art, err := s.queryITunesArtwork(ctx, term, "album", country, cleanAlbum, cleanArtist)
			if err != nil {
				return "", err
			}
			if art != "" {
				return art, nil
			}
		}
		if cleanTitle != "" {
			term := cleanTitle
			if cleanArtist != "" {
				term = cleanArtist + " " + cleanTitle
			}
			art, err := s.queryITunesArtwork(ctx, term, "song", country, cleanTitle, cleanArtist)
			if err != nil {
				return "", err
			}
			if art != "" {
				return art, nil
			}
		}
	}
	return "", nil
}

func artworkSearchCountries(text string) []string {
	var hasKana, hasHan bool
	for _, r := range text {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana) {
			hasKana = true
		} else if unicode.Is(unicode.Han, r) {
			hasHan = true
		}
	}
	switch {
	case hasKana:
		return []string{"jp", ""}
	case hasHan:
		return []string{"tw", "cn", ""}
	default:
		return []string{""}
	}
}

func (s *Source) queryITunesArtwork(ctx context.Context, term, entity, country, wantTitle, wantArtist string) (string, error) {
	if s.searchLimiter != nil {
		if err := s.searchLimiter.Wait(ctx); err != nil {
			return "", err
		}
	}
	q := url.Values{
		"term":   {term},
		"entity": {entity},
		"limit":  {"5"},
	}
	if country != "" {
		q.Set("country", country)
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
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return "", fmt.Errorf("itunes: search transient status %d", res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", nil
	}
	var payload struct {
		Results []struct {
			TrackName      string `json:"trackName"`
			CollectionName string `json:"collectionName"`
			ArtistName     string `json:"artistName"`
			ArtworkURL100  string `json:"artworkUrl100"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&payload); err != nil {
		return "", err
	}
	for _, item := range payload.Results {
		if item.ArtworkURL100 == "" {
			continue
		}
		if wantArtist != "" && !lyrics.ArtistsOverlap(wantArtist, []string{item.ArtistName}) {
			continue
		}
		candidateTitle := item.TrackName
		if entity == "album" {
			candidateTitle = item.CollectionName
		}
		if !lyrics.TitleSimilar(wantTitle, candidateTitle) {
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

func bestDAAPCoverTrack(tracks []NativeCloudTrack) (NativeCloudTrack, bool) {
	if len(tracks) == 0 {
		return NativeCloudTrack{}, false
	}
	// Prefer Purchased (1) or Matched (2) tracks with artist metadata so the
	// public iTunes Search API reliably resolves official 600x600 cover art.
	for _, tr := range tracks {
		if (tr.MatchStatus == 1 || tr.MatchStatus == 2) && tr.Artist != "" && tr.Title != "" {
			return tr, true
		}
	}
	for _, tr := range tracks {
		if tr.Artist != "" && tr.Title != "" {
			return tr, true
		}
	}
	return tracks[0], true
}
