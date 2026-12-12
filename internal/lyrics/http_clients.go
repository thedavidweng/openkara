package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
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
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("LrcAPI returned HTTP %d", status)
	}
	var hits []LrcAPILyrics
	if json.Unmarshal(raw, &hits) == nil {
		best := -1
		for i := range hits {
			if strings.TrimSpace(hits[i].LRC) != "" && (best < 0 || hits[i].Score > hits[best].Score) {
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
	withAlbum := strings.TrimSpace(query.AlbumName) != ""
	items, err := c.searchPage(ctx, query, withAlbum)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 && withAlbum {
		if items, err = c.searchPage(ctx, query, false); err != nil {
			return nil, err
		}
	}
	if index := selectConfidentAMLLIndex(query, items); index >= 0 {
		return &items[index], nil
	}
	return nil, nil
}

// onlineMetadataAgrees is the trust boundary for public lyric lookup results:
// normalized title and artist sets must match exactly, and durations must be
// within two seconds. Without all three, the lookup is a miss rather than a
// silent wrong-song attachment.
func onlineMetadataAgrees(query LookupQuery, title, artist string, durationSeconds *float64) bool {
	if query.DurationSeconds == nil || durationSeconds == nil || normalizeAMLLName(title) != normalizeAMLLName(query.TrackName) {
		return false
	}
	if !sameStringSet(splitAMLLArtists(artist), splitAMLLArtists(query.ArtistName)) {
		return false
	}
	diff := *durationSeconds - float64(*query.DurationSeconds)
	return diff >= -2 && diff <= 2
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	seen := map[string]int{}
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		if seen[v] == 0 {
			return false
		}
		seen[v]--
	}
	return true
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

var (
	featNoise    = regexp.MustCompile(`(?i)([\(\[][^\)\]]*\b(?:feat\.?|ft\.?|featuring|with)\b[^\)\]]*[\)\]]|\s+(?:feat\.?|ft\.?|featuring)\b.*$)`)
	versionNoise = regexp.MustCompile(`(?i)[\(\[]\s*(?:official(?:\s+(?:music\s+)?video)?|lyric\s+video|audio|mv|karaoke|instrumental|off[\s-]?vocal|live|radio\s+edit|remaster(?:ed)?(?:\s+\d{4})?|deluxe|explicit|clean|bonus(?:\s+track)?|version|edit|mono|stereo|re-?record(?:ed)?)\s*[\)\]]`)
	artistSplit  = regexp.MustCompile(`\s*[,/&;+]\s*|\s+[x×]\s+|\s+(?i:feat\.?|ft\.?|featuring|with)\s+`)
)

func normalizeAMLLName(s string) string {
	s = strings.ToLower(norm.NFKC.String(s))
	s = versionNoise.ReplaceAllString(featNoise.ReplaceAllString(s, ""), "")
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func splitAMLLArtists(s string) []string {
	var out []string
	for _, part := range artistSplit.Split(strings.ToLower(norm.NFKC.String(s)), -1) {
		if part = normalizeAMLLName(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func similarTokens(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	shorter, longer := a, b
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	if strings.Contains(longer, shorter) && len(shorter)*5 >= len(longer)*4 {
		return true
	}
	left, right := map[string]bool{}, map[string]bool{}
	for _, token := range strings.Fields(a) {
		left[token] = true
	}
	for _, token := range strings.Fields(b) {
		right[token] = true
	}
	intersection, union := 0, len(left)
	for token := range right {
		if left[token] {
			intersection++
		} else {
			union++
		}
	}
	return len(left) > 0 && intersection*5 >= union*4
}

func amllTitleSimilar(songTitle, candidateTitle string) bool {
	return similarTokens(normalizeAMLLName(songTitle), normalizeAMLLName(candidateTitle))
}

func TitleSimilar(songTitle, candidateTitle string) bool {
	return amllTitleSimilar(songTitle, candidateTitle)
}

func ArtistsOverlap(songArtist string, candidateArtists []string) bool {
	return amllArtistsOverlap(songArtist, candidateArtists)
}

func ExactTitleArtist(trackName, artistName string, musicNames, artistNames []string) bool {
	title := normalizeAMLLName(trackName)
	exact := false
	for _, candidate := range musicNames {
		exact = exact || title != "" && normalizeAMLLName(candidate) == title
	}
	left, right := artistSet([]string{artistName}), artistSet(artistNames)
	if !exact || len(left) != len(right) {
		return false
	}
	for token := range left {
		if !right[token] {
			return false
		}
	}
	return true
}

func amllArtistsOverlap(songArtist string, candidateArtists []string) bool {
	var candidates []string
	for _, artist := range candidateArtists {
		candidates = append(candidates, splitAMLLArtists(artist)...)
	}
	for _, song := range splitAMLLArtists(songArtist) {
		for _, candidate := range candidates {
			a, b := song, candidate
			if len(a) > len(b) {
				a, b = b, a
			}
			if song == candidate || len(a) >= 2 && strings.Contains(b, a) {
				return true
			}
		}
	}
	return false
}

func artistSet(parts []string) map[string]bool {
	out := map[string]bool{}
	for _, part := range parts {
		for _, token := range splitAMLLArtists(part) {
			out[token] = true
		}
	}
	return out
}

func exactAMLLTitleArtist(query LookupQuery, item amllSongItem) bool {
	return ExactTitleArtist(query.TrackName, query.ArtistName, item.MusicNames, item.ArtistNames)
}

func selectConfidentAMLLIndex(query LookupQuery, items []amllSongItem) int {
	var filtered []int
	for i, item := range items {
		title := false
		for _, name := range item.MusicNames {
			title = title || amllTitleSimilar(query.TrackName, name)
		}
		if title && amllArtistsOverlap(query.ArtistName, item.ArtistNames) {
			filtered = append(filtered, i)
		}
	}
	if len(filtered) == 1 {
		return filtered[0]
	}
	exact := -1
	for _, index := range filtered {
		if exactAMLLTitleArtist(query, items[index]) {
			if exact >= 0 {
				return -1
			}
			exact = index
		}
	}
	return exact
}
