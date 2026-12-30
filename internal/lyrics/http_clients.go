package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/openkara/internal/model"
)

type LookupQuery struct {
	TrackName, ArtistName, AlbumName string
	DurationSeconds                  *uint64
}

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

const lyricsUserAgent = "OpenKara/0.23.0"

var sharedHTTP = &http.Client{
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   3 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: time.Second,
	},
	Timeout: 6 * time.Second,
}

func httpClient(client HTTPDoer) HTTPDoer {
	if client != nil {
		return client
	}
	return sharedHTTP
}

func getJSON(ctx context.Context, client HTTPDoer, rawURL string, query url.Values, out any) (int, error) {
	if len(query) > 0 {
		sep := "?"
		if strings.Contains(rawURL, "?") {
			sep = "&"
		}
		rawURL += sep + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", lyricsUserAgent)
	req.Header.Set("x-request-id", uuid.NewString())
	res, err := httpClient(client).Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode, err
	}
	return res.StatusCode, json.Unmarshal(body, out)
}

type LRCLIBClient struct {
	BaseURL string
	HTTP    HTTPDoer
}

type LRCLIBLyrics struct {
	TrackName    string   `json:"trackName"`
	ArtistName   string   `json:"artistName"`
	Duration     *float64 `json:"duration"`
	SyncedLyrics *string  `json:"syncedLyrics"`
	PlainLyrics  *string  `json:"plainLyrics"`
	Lyricsfile   *string  `json:"lyricsfile"`
}

// Best returns the most precisely timed lyrics of the record. A Lyricsfile that
// does not parse falls back to the older fields.
func (l *LRCLIBLyrics) Best() string {
	if l.Lyricsfile != nil {
		if ttml, err := lyricsfileToTTML(*l.Lyricsfile); err == nil && ttml != "" {
			return ttml
		}
	}
	if l.SyncedLyrics != nil && AcceptsAsTimed(model.LyricsSourceLRCLib, *l.SyncedLyrics) {
		return *l.SyncedLyrics
	}
	if l.PlainLyrics != nil {
		return strings.TrimSpace(*l.PlainLyrics)
	}
	return ""
}

func NewLRCLIBClient(baseURL string) *LRCLIBClient {
	if baseURL == "" {
		baseURL = "https://lrclib.net"
	}
	return &LRCLIBClient{BaseURL: strings.TrimSuffix(baseURL, "/")}
}

func (c *LRCLIBClient) FetchByTrack(ctx context.Context, query LookupQuery) (*LRCLIBLyrics, error) {
	v := url.Values{"track_name": {query.TrackName}, "artist_name": {query.ArtistName}}
	if query.AlbumName != "" {
		v.Set("album_name", query.AlbumName)
	}
	if query.DurationSeconds != nil {
		v.Set("duration", strconv.FormatUint(*query.DurationSeconds, 10))
	}
	var result LRCLIBLyrics
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/api/get", v, &result)
	if err != nil {
		return nil, fmt.Errorf("failed to request lyrics from LRCLIB: %w", err)
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("LRCLIB returned HTTP %d", status)
	}
	if !onlineMetadataAgrees(query, result.TrackName, result.ArtistName, result.Duration) {
		return nil, nil
	}
	return &result, nil
}

type LrcAPIClient struct {
	BaseURL string
	HTTP    HTTPDoer
}

type LrcAPILyrics struct {
	Title    string   `json:"title"`
	Artist   string   `json:"artist"`
	Duration *float64 `json:"duration"`
	Score    float64  `json:"score"`
	LRC      string   `json:"lrc"`
	LRCTTML  *string  `json:"lrc_ttml"`
}

func NewLrcAPIClient(baseURL string) *LrcAPIClient {
	if baseURL == "" {
		baseURL = "https://api.lrc.cx"
	}
	return &LrcAPIClient{BaseURL: strings.TrimSuffix(baseURL, "/")}
}

func (c *LrcAPIClient) FetchByTrack(ctx context.Context, query LookupQuery) (*LrcAPILyrics, error) {
	v := url.Values{"title": {query.TrackName}, "artist": {query.ArtistName}}
	if query.AlbumName != "" {
		v.Set("album", query.AlbumName)
	}
	var raw json.RawMessage
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/jsonapi", v, &raw)
	if err != nil {
		return nil, fmt.Errorf("failed to request lyrics from LrcAPI: %w", err)
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("LrcAPI returned HTTP %d", status)
	}
	var hits []LrcAPILyrics
	if json.Unmarshal(raw, &hits) == nil {
		best := -1
		for i := range hits {
			// Another version of the song has wrong times, however fine they are.
			if query.DurationSeconds != nil && hits[i].Duration != nil && math.Abs(*hits[i].Duration-float64(*query.DurationSeconds)) > 2 {
				continue
			}
			lrc := strings.TrimSpace(hits[i].LRC)
			if lrc == "" || IsPureMusicPlaceholderLyrics(lrc) {
				continue
			}
			if hits[i].Title != "" && !TitleSimilar(query.TrackName, hits[i].Title) {
				continue
			}
			if query.ArtistName != "" && hits[i].Artist != "" && !ArtistsOverlap(query.ArtistName, []string{hits[i].Artist}) {
				continue
			}
			if best < 0 || hits[i].Score > hits[best].Score {
				best = i
			}
		}
		if best >= 0 {
			return &hits[best], nil
		}
		return nil, nil
	}
	var miss struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &miss) == nil && strings.TrimSpace(miss.Message) == "未找到歌词" {
		return nil, nil
	}
	return nil, errors.New("LrcAPI returned an unexpected response")
}

type AMLLClient struct {
	BaseURL string
	HTTP    HTTPDoer
}

type amllSongItem struct {
	ID          int64    `json:"id"`
	Filename    string   `json:"filename"`
	MusicNames  []string `json:"musicNames"`
	ArtistNames []string `json:"artistNames"`
	Lyrics      *string  `json:"lyrics"`
}

type amllEnvelope struct {
	Status int             `json:"status"`
	Data   json.RawMessage `json:"data"`
}

func NewAMLLClient(baseURL string) *AMLLClient {
	if baseURL == "" {
		baseURL = "https://api.amll.dev"
	}
	return &AMLLClient{BaseURL: strings.TrimSuffix(baseURL, "/")}
}

func (c *AMLLClient) FetchByTrack(ctx context.Context, query LookupQuery) (string, error) {
	item, err := c.searchConfidentItem(ctx, query)
	if err != nil || item == nil {
		return "", err
	}
	return c.getWordTimedLyrics(ctx, item.ID)
}

func (c *AMLLClient) searchConfidentItem(ctx context.Context, query LookupQuery) (*amllSongItem, error) {
	if strings.TrimSpace(query.AlbumName) == "" {
		items, err := c.searchPage(ctx, query, false)
		if err != nil {
			return nil, err
		}
		if index := selectConfidentAMLLIndex(query, items); index >= 0 {
			return &items[index], nil
		}
		return nil, nil
	}

	type searchOutcome struct {
		withAlbum bool
		items     []amllSongItem
		err       error
	}

	albumCtx, albumCancel := context.WithCancel(ctx)
	plainCtx, plainCancel := context.WithCancel(ctx)
	defer albumCancel()
	defer plainCancel()

	results := make(chan searchOutcome, 2)
	go func() {
		items, err := c.searchPage(albumCtx, query, true)
		results <- searchOutcome{withAlbum: true, items: items, err: err}
	}()
	go func() {
		items, err := c.searchPage(plainCtx, query, false)
		results <- searchOutcome{withAlbum: false, items: items, err: err}
	}()

	var albumRes, plainRes searchOutcome
	var haveAlbum, havePlain bool
	for i := 0; i < 2; i++ {
		res := <-results
		if res.withAlbum {
			albumRes, haveAlbum = res, true
			if res.err == nil {
				if index := selectConfidentAMLLIndex(query, res.items); index >= 0 {
					plainCancel()
					return &res.items[index], nil
				}
			}
			if havePlain {
				break
			}
		} else {
			plainRes, havePlain = res, true
			if haveAlbum {
				break
			}
		}
	}

	// The album-less fallback is only trustworthy after a clean empty
	// album-scoped response: when the album search itself came back ambiguous,
	// an unfiltered single match carries no evidence its timing fits this
	// release, so it must stay a miss rather than override the ambiguity.
	if plainRes.err == nil && albumRes.err == nil && len(albumRes.items) == 0 {
		if index := selectConfidentAMLLIndex(query, plainRes.items); index >= 0 {
			return &plainRes.items[index], nil
		}
	}
	if albumRes.err != nil {
		return nil, albumRes.err
	}
	if plainRes.err != nil {
		return nil, plainRes.err
	}
	return nil, nil
}

func (c *AMLLClient) searchPage(ctx context.Context, query LookupQuery, includeAlbum bool) ([]amllSongItem, error) {
	v := url.Values{"musicName": {query.TrackName}, "artistName": {query.ArtistName}, "page": {"1"}, "pageSize": {"5"}}
	if includeAlbum {
		v.Set("albumName", strings.TrimSpace(query.AlbumName))
	}
	var envelope amllEnvelope
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/v1/lyrics/search", v, &envelope)
	if err != nil {
		return nil, fmt.Errorf("failed to request lyrics from AMLL: %w", err)
	}
	if status == http.StatusNotFound || envelope.Status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("AMLL search returned HTTP %d", status)
	}
	if envelope.Status != http.StatusOK {
		return nil, fmt.Errorf("AMLL search returned status %d", envelope.Status)
	}
	var data struct {
		Items []amllSongItem `json:"items"`
	}
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return nil, fmt.Errorf("failed to deserialize AMLL search response: %w", err)
	}
	return data.Items, nil
}

func (c *AMLLClient) getWordTimedLyrics(ctx context.Context, id int64) (string, error) {
	var envelope amllEnvelope
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/v1/lyrics/get", url.Values{"id": {strconv.FormatInt(id, 10)}}, &envelope)
	if err != nil {
		return "", fmt.Errorf("failed to request AMLL lyrics get: %w", err)
	}
	if status == http.StatusNotFound || envelope.Status == http.StatusNotFound {
		return "", nil
	}
	if status != http.StatusOK || envelope.Status != http.StatusOK {
		return "", fmt.Errorf("AMLL get returned HTTP %d status %d", status, envelope.Status)
	}
	var item amllSongItem
	if err := json.Unmarshal(envelope.Data, &item); err != nil {
		return "", fmt.Errorf("failed to deserialize AMLL get response: %w", err)
	}
	if item.Lyrics == nil {
		return "", nil
	}
	raw := strings.TrimSpace(*item.Lyrics)
	lines, err := ParseTTML(raw)
	if raw == "" || err != nil || !HasWordTokens(lines) {
		return "", nil
	}
	return raw, nil
}
