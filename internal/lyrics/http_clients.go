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
	TrackName       string
	ArtistName      string
	AlbumName       string
	DurationSeconds *uint64
}

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

const openKaraVersion = "0.23.0"
const lyricsUserAgent = "OpenKara/" + openKaraVersion

func httpClient(client HTTPDoer) HTTPDoer {
	if client != nil {
		return client
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 3 * time.Second}).DialContext
	return &http.Client{Transport: transport, Timeout: 6 * time.Second}
}

func lyricsRequestID() string { return uuid.NewString() }

func getJSON(ctx context.Context, client HTTPDoer, rawURL string, query url.Values, out any) (int, error) {
	if len(query) > 0 {
		separator := "?"
		if strings.Contains(rawURL, "?") {
			separator = "&"
		}
		rawURL += separator + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("User-Agent", lyricsUserAgent)
	request.Header.Set("x-request-id", lyricsRequestID())
	response, err := httpClient(client).Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return response.StatusCode, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.StatusCode, nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return response.StatusCode, err
	}
	return response.StatusCode, nil
}

type LRCLIBClient struct {
	BaseURL string
	HTTP    HTTPDoer
}

type LRCLIBLyrics struct {
	ID           int64   `json:"id"`
	Name         *string `json:"name"`
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	AlbumName    *string `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  *string `json:"plainLyrics"`
	SyncedLyrics *string `json:"syncedLyrics"`
}

func NewLRCLIBClient(baseURL string) *LRCLIBClient {
	if baseURL == "" {
		baseURL = "https://lrclib.net"
	}
	return &LRCLIBClient{BaseURL: strings.TrimSuffix(baseURL, "/")}
}

func (c *LRCLIBClient) FetchByTrack(ctx context.Context, query LookupQuery) (*LRCLIBLyrics, error) {
	values := url.Values{}
	values.Set("track_name", query.TrackName)
	values.Set("artist_name", query.ArtistName)
	if query.AlbumName != "" {
		values.Set("album_name", query.AlbumName)
	}
	if query.DurationSeconds != nil {
		values.Set("duration", strconv.FormatUint(*query.DurationSeconds, 10))
	}
	var result LRCLIBLyrics
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/api/get", values, &result)
	if err != nil {
		return nil, fmt.Errorf("failed to request lyrics from LRCLIB: %w", err)
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("LRCLIB returned HTTP %d", status)
	}
	return &result, nil
}

type LrcAPIClient struct {
	BaseURL string
	HTTP    HTTPDoer
}

type LrcAPILyrics struct {
	ID        string  `json:"id"`
	Title     *string `json:"title"`
	Artist    *string `json:"artist"`
	Album     *string `json:"album"`
	Score     float64 `json:"score"`
	LRC       string  `json:"lrc"`
	LRCTTML   *string `json:"lrc_ttml"`
	LyricPath *string `json:"lyric_path"`
}

func NewLrcAPIClient(baseURL string) *LrcAPIClient {
	if baseURL == "" {
		baseURL = "https://api.lrc.cx"
	}
	return &LrcAPIClient{BaseURL: strings.TrimSuffix(baseURL, "/")}
}

func (c *LrcAPIClient) FetchByTrack(ctx context.Context, query LookupQuery) (*LrcAPILyrics, error) {
	values := url.Values{}
	values.Set("title", query.TrackName)
	values.Set("artist", query.ArtistName)
	if query.AlbumName != "" {
		values.Set("album", query.AlbumName)
	}
	var raw json.RawMessage
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/jsonapi", values, &raw)
	if err != nil {
		return nil, fmt.Errorf("failed to request lyrics from LrcAPI: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("LrcAPI returned HTTP %d", status)
	}
	var hits []LrcAPILyrics
	if err := json.Unmarshal(raw, &hits); err == nil {
		var best *LrcAPILyrics
		for i := range hits {
			if strings.TrimSpace(hits[i].LRC) == "" {
				continue
			}
			if best == nil || hits[i].Score > best.Score {
				copy := hits[i]
				best = &copy
			}
		}
		return best, nil
	}
	var miss struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &miss); err == nil && strings.TrimSpace(miss.Message) == "未找到歌词" {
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
	AlbumNames  []string `json:"albumNames"`
	Lyrics      *string  `json:"lyrics"`
	Format      *string  `json:"format"`
}

type amllSearchData struct {
	Items []amllSongItem `json:"items"`
}

type amllEnvelope struct {
	Status  int             `json:"status"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Message string          `json:"message"`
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
	includeAlbum := strings.TrimSpace(query.AlbumName) != ""
	items, err := c.searchPage(ctx, query, includeAlbum)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 && includeAlbum {
		items, err = c.searchPage(ctx, query, false)
		if err != nil {
			return nil, err
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	index := selectConfidentAMLLIndex(query, items)
	if index < 0 {
		return nil, nil
	}
	return &items[index], nil
}

func (c *AMLLClient) searchPage(ctx context.Context, query LookupQuery, includeAlbum bool) ([]amllSongItem, error) {
	values := url.Values{}
	values.Set("musicName", query.TrackName)
	values.Set("artistName", query.ArtistName)
	values.Set("page", "1")
	values.Set("pageSize", "5")
	if includeAlbum {
		values.Set("albumName", strings.TrimSpace(query.AlbumName))
	}
	var envelope amllEnvelope
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/v1/lyrics/search", values, &envelope)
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
	var data amllSearchData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return nil, fmt.Errorf("failed to deserialize AMLL search response: %w", err)
	}
	return data.Items, nil
}

func (c *AMLLClient) getWordTimedLyrics(ctx context.Context, id int64) (string, error) {
	values := url.Values{}
	values.Set("id", strconv.FormatInt(id, 10))
	var envelope amllEnvelope
	status, err := getJSON(ctx, c.HTTP, c.BaseURL+"/v1/lyrics/get", values, &envelope)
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
	if item.Lyrics == nil || strings.TrimSpace(*item.Lyrics) == "" {
		return "", nil
	}
	raw := strings.TrimSpace(*item.Lyrics)
	lines, err := ParseTTML(raw)
	if err != nil || !HasWordTokens(lines) {
		return "", nil
	}
	return raw, nil
}

var (
	featParens   = regexp.MustCompile(`(?i)\((?:feat\.?|ft\.?|featuring|with)\b[^)]*\)`)
	featBrackets = regexp.MustCompile(`(?i)\[(?:feat\.?|ft\.?|featuring|with)\b[^\]]*\]`)
	featTrailing = regexp.MustCompile(`(?i)\s+(?:feat\.?|ft\.?|featuring)\b.*$`)
	versionNoise = regexp.MustCompile(`(?i)[\(\[]\s*(?:official(?:\s+(?:music\s+)?video)?|lyric\s+video|audio|mv|karaoke|instrumental|off[\s-]?vocal|live|radio\s+edit|remaster(?:ed)?(?:\s+\d{4})?|deluxe|explicit|clean|bonus(?:\s+track)?|version|edit|mono|stereo|re-?record(?:ed)?)\s*[\)\]]`)
	artistSplit  = regexp.MustCompile(`\s*[,/&;+]\s*|\s+[x×]\s+|\s+(?i:feat\.?|ft\.?|featuring|with)\s+`)
)

func normalizeAMLLName(input string) string {
	nfkc := norm.NFKC.String(input)
	return collapseSpace(versionNoise.ReplaceAllString(featTrailing.ReplaceAllString(featBrackets.ReplaceAllString(featParens.ReplaceAllString(strings.ToLower(nfkc), ""), ""), ""), ""))
}

func collapseSpace(input string) string {
	return strings.Join(strings.FieldsFunc(input, unicode.IsSpace), " ")
}

func splitAMLLArtists(input string) []string {
	nfkc := strings.ToLower(norm.NFKC.String(input))
	parts := artistSplit.Split(nfkc, -1)
	out := parts[:0]
	for _, part := range parts {
		part = collapseSpace(versionNoise.ReplaceAllString(featTrailing.ReplaceAllString(featBrackets.ReplaceAllString(featParens.ReplaceAllString(part, ""), ""), ""), ""))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func amllTitleSimilar(songTitle, candidateTitle string) bool {
	song := normalizeAMLLName(songTitle)
	candidate := normalizeAMLLName(candidateTitle)
	if song == "" || candidate == "" {
		return false
	}
	if song == candidate {
		return true
	}
	shorter, longer := song, candidate
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	if strings.Contains(longer, shorter) && float64(len(shorter))/float64(len(longer)) >= 0.8 {
		return true
	}
	left := map[string]bool{}
	for _, token := range strings.Fields(song) {
		left[token] = true
	}
	right := map[string]bool{}
	for _, token := range strings.Fields(candidate) {
		right[token] = true
	}
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	intersection, union := 0, len(left)
	for token := range right {
		if left[token] {
			intersection++
		} else {
			union++
		}
	}
	return float64(intersection)/float64(union) >= 0.8
}

func amllArtistsOverlap(songArtist string, candidateArtists []string) bool {
	songTokens := splitAMLLArtists(songArtist)
	var candidateTokens []string
	for _, artist := range candidateArtists {
		candidateTokens = append(candidateTokens, splitAMLLArtists(artist)...)
	}
	for _, songToken := range songTokens {
		for _, candidateToken := range candidateTokens {
			if songToken == candidateToken {
				return true
			}
			contained, container := songToken, candidateToken
			if len(contained) > len(container) {
				contained, container = container, contained
			}
			if len(contained) >= 2 && strings.Contains(container, contained) {
				return true
			}
		}
	}
	return false
}

func exactAMLLTitleArtist(query LookupQuery, item amllSongItem) bool {
	title := normalizeAMLLName(query.TrackName)
	titleExact := false
	for _, candidate := range item.MusicNames {
		if normalizeAMLLName(candidate) == title && title != "" {
			titleExact = true
			break
		}
	}
	if !titleExact {
		return false
	}
	left := map[string]bool{}
	for _, token := range splitAMLLArtists(query.ArtistName) {
		left[token] = true
	}
	right := map[string]bool{}
	for _, artist := range item.ArtistNames {
		for _, token := range splitAMLLArtists(artist) {
			right[token] = true
		}
	}
	if len(left) != len(right) {
		return false
	}
	for token := range left {
		if !right[token] {
			return false
		}
	}
	return true
}

func selectConfidentAMLLIndex(query LookupQuery, items []amllSongItem) int {
	var filtered []int
	for i, item := range items {
		title := false
		for _, name := range item.MusicNames {
			if amllTitleSimilar(query.TrackName, name) {
				title = true
				break
			}
		}
		if title && amllArtistsOverlap(query.ArtistName, item.ArtistNames) {
			filtered = append(filtered, i)
		}
	}
	if len(filtered) == 1 {
		return filtered[0]
	}
	if len(filtered) == 0 {
		return -1
	}
	var exact []int
	for _, index := range filtered {
		if exactAMLLTitleArtist(query, items[index]) {
			exact = append(exact, index)
		}
	}
	if len(exact) == 1 {
		return exact[0]
	}
	return -1
}
