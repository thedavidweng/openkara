package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

var ErrMusixmatchKey = errors.New("Musixmatch rejected the API key")

type MusixmatchClient struct {
	BaseURL string
	HTTP    HTTPDoer
	Key     func() string
}

func NewMusixmatchClient(baseURL string, key func() string) *MusixmatchClient {
	if baseURL == "" {
		baseURL = "https://api.musixmatch.com/ws/1.1"
	}
	return &MusixmatchClient{BaseURL: strings.TrimSuffix(baseURL, "/"), Key: key}
}

type musixmatchEnvelope struct {
	Message struct {
		Header struct {
			StatusCode int `json:"status_code"`
		} `json:"header"`
		Body json.RawMessage `json:"body"`
	} `json:"message"`
}

func musixmatchEffectiveStatus(httpStatus, headerStatus int) int {
	if httpStatus == http.StatusUnauthorized || headerStatus == http.StatusUnauthorized {
		return http.StatusUnauthorized
	}
	if httpStatus == http.StatusPaymentRequired || headerStatus == http.StatusPaymentRequired {
		return http.StatusPaymentRequired
	}
	if headerStatus != 0 && headerStatus != http.StatusOK {
		return headerStatus
	}
	if httpStatus < 200 || httpStatus >= 300 {
		return httpStatus
	}
	if headerStatus != 0 {
		return headerStatus
	}
	return httpStatus
}

func musixmatchStatusError(endpoint string, status int) error {
	if status == http.StatusUnauthorized {
		return fmt.Errorf("Musixmatch %s failed: %w", endpoint, ErrMusixmatchKey)
	}
	if status == http.StatusPaymentRequired {
		return errors.New("Musixmatch request limit reached")
	}
	return fmt.Errorf("Musixmatch %s returned status %d", endpoint, status)
}

func musixmatchUnexpected(endpoint string) error {
	return fmt.Errorf("Musixmatch %s returned an unexpected response", endpoint)
}

func musixmatchRequestFailure(endpoint, key string, err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("failed to request Musixmatch %s: %w", endpoint, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("failed to request Musixmatch %s: %w", endpoint, context.DeadlineExceeded)
	}
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		cause = urlErr.Err
	}
	text := cause.Error()
	leaksKey := key != "" && (strings.Contains(text, key) || strings.Contains(text, url.QueryEscape(key)))
	if !leaksKey && !strings.Contains(text, "apikey=") {
		return fmt.Errorf("failed to request Musixmatch %s: %w", endpoint, cause)
	}
	return fmt.Errorf("failed to request Musixmatch %s", endpoint)
}

func (c *MusixmatchClient) baseURL() string {
	if c.BaseURL == "" {
		return "https://api.musixmatch.com/ws/1.1"
	}
	return strings.TrimSuffix(c.BaseURL, "/")
}

func (c *MusixmatchClient) get(ctx context.Context, endpoint string, query url.Values, key string) (int, json.RawMessage, error) {
	values := make(url.Values, len(query)+1)
	for name, items := range query {
		values[name] = append([]string(nil), items...)
	}
	values.Set("apikey", key)
	rawURL := c.baseURL() + "/" + endpoint + "?" + values.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to build Musixmatch %s request", endpoint)
	}
	req.Header.Set("User-Agent", lyricsUserAgent)
	req.Header.Set("x-request-id", uuid.NewString())
	res, err := httpClient(c.HTTP).Do(req)
	if err != nil {
		return 0, nil, musixmatchRequestFailure(endpoint, key, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("failed to read Musixmatch %s response", endpoint)
	}
	var envelope musixmatchEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return res.StatusCode, nil, nil
		}
		return 0, nil, musixmatchUnexpected(endpoint)
	}
	status := musixmatchEffectiveStatus(res.StatusCode, envelope.Message.Header.StatusCode)
	if status != http.StatusOK {
		return status, nil, nil
	}
	return status, envelope.Message.Body, nil
}

func decodeMusixmatchBody(raw json.RawMessage, out any) bool {
	return len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, out) == nil
}

type musixmatchTrack struct {
	CommontrackID int64   `json:"commontrack_id"`
	TrackName     string  `json:"track_name"`
	ArtistName    string  `json:"artist_name"`
	TrackLength   float64 `json:"track_length"`
	HasRichsync   int     `json:"has_richsync"`
	HasSubtitles  int     `json:"has_subtitles"`
	HasLyrics     int     `json:"has_lyrics"`
	Instrumental  int     `json:"instrumental"`
}

func (c *MusixmatchClient) matchTrack(ctx context.Context, query LookupQuery, key string) (*musixmatchTrack, error) {
	values := url.Values{"q_track": {query.TrackName}, "q_artist": {query.ArtistName}}
	if query.AlbumName != "" {
		values.Set("q_album", query.AlbumName)
	}
	status, raw, err := c.get(ctx, "matcher.track.get", values, key)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, musixmatchStatusError("matcher.track.get", status)
	}
	var body struct {
		Track musixmatchTrack `json:"track"`
	}
	if !decodeMusixmatchBody(raw, &body) {
		return nil, musixmatchUnexpected("matcher.track.get")
	}
	track := &body.Track
	if track.CommontrackID == 0 {
		return nil, nil
	}
	var duration *float64
	if track.TrackLength != 0 {
		seconds := track.TrackLength
		duration = &seconds
	}
	if !onlineMetadataAgrees(query, track.TrackName, track.ArtistName, duration) || track.Instrumental != 0 {
		return nil, nil
	}
	return track, nil
}

func musixmatchSecondsToMS(seconds float64) (uint64, bool) {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return 0, false
	}
	return uint64(math.Round(seconds * 1000)), true
}

type musixmatchRichsyncLine struct {
	TS    float64                  `json:"ts"`
	TE    float64                  `json:"te"`
	Parts []musixmatchRichsyncPart `json:"l"`
	Text  string                   `json:"x"`
}

type musixmatchRichsyncPart struct {
	Text   string  `json:"c"`
	Offset float64 `json:"o"`
}

func musixmatchRichsyncTimedLines(raw string) ([]timedLine, bool) {
	var source []musixmatchRichsyncLine
	if json.Unmarshal([]byte(raw), &source) != nil {
		return nil, false
	}
	lines := make([]timedLine, 0, len(source))
	for _, sourceLine := range source {
		start, ok := musixmatchSecondsToMS(sourceLine.TS)
		if !ok {
			continue
		}
		line := timedLine{StartMS: start, Text: sourceLine.Text}
		if sourceLine.TE != 0 {
			if end, ok := musixmatchSecondsToMS(sourceLine.TE); ok {
				line.EndMS = end
			}
		}
		leading := ""
		wordOpen := false
		for _, part := range sourceLine.Parts {
			if part.Text == "" {
				continue
			}
			if strings.TrimSpace(part.Text) == "" {
				if len(line.Words) == 0 {
					leading += part.Text
					continue
				}
				last := &line.Words[len(line.Words)-1]
				last.Text += part.Text
				if wordOpen {
					if at, ok := musixmatchSecondsToMS(sourceLine.TS + part.Offset); ok {
						last.EndMS = at
					}
					wordOpen = false
				}
				continue
			}
			at, ok := musixmatchSecondsToMS(sourceLine.TS + part.Offset)
			if !ok {
				continue
			}
			line.Words = append(line.Words, timedWord{StartMS: at, Text: leading + part.Text})
			leading = ""
			wordOpen = true
		}
		if len(line.Words) > 0 {
			lines = append(lines, line)
		}
	}
	return lines, len(lines) > 0
}

func (c *MusixmatchClient) fetchRichsync(ctx context.Context, id int64, key string) (string, bool, error) {
	status, raw, err := c.get(ctx, "track.richsync.get", url.Values{"commontrack_id": {fmt.Sprint(id)}}, key)
	if err != nil {
		return "", false, err
	}
	if status == http.StatusForbidden || status == http.StatusNotFound {
		return "", false, nil
	}
	if status != http.StatusOK {
		return "", false, musixmatchStatusError("track.richsync.get", status)
	}
	var body struct {
		Richsync struct {
			Body string `json:"richsync_body"`
		} `json:"richsync"`
	}
	if !decodeMusixmatchBody(raw, &body) || strings.TrimSpace(body.Richsync.Body) == "" {
		return "", false, nil
	}
	lines, ok := musixmatchRichsyncTimedLines(body.Richsync.Body)
	if !ok {
		return "", false, nil
	}
	return encodeTimedTTML(lines), true, nil
}

func (c *MusixmatchClient) fetchSubtitle(ctx context.Context, id int64, key string) (string, bool, error) {
	status, raw, err := c.get(ctx, "track.subtitle.get", url.Values{"commontrack_id": {fmt.Sprint(id)}, "subtitle_format": {"lrc"}}, key)
	if err != nil {
		return "", false, err
	}
	if status == http.StatusForbidden || status == http.StatusNotFound {
		return "", false, nil
	}
	if status != http.StatusOK {
		return "", false, musixmatchStatusError("track.subtitle.get", status)
	}
	var body struct {
		Subtitle struct {
			Body string `json:"subtitle_body"`
		} `json:"subtitle"`
	}
	if !decodeMusixmatchBody(raw, &body) {
		return "", false, nil
	}
	lines, err := ParseLRC(body.Subtitle.Body)
	if err != nil || len(lines) == 0 {
		return "", false, nil
	}
	return body.Subtitle.Body, true, nil
}

func (c *MusixmatchClient) fetchPlainLyrics(ctx context.Context, id int64, key string) (string, error) {
	status, raw, err := c.get(ctx, "track.lyrics.get", url.Values{"commontrack_id": {fmt.Sprint(id)}}, key)
	if err != nil {
		return "", err
	}
	if status == http.StatusForbidden || status == http.StatusNotFound {
		return "", nil
	}
	if status != http.StatusOK {
		return "", musixmatchStatusError("track.lyrics.get", status)
	}
	var body struct {
		Lyrics struct {
			Body string `json:"lyrics_body"`
		} `json:"lyrics"`
	}
	if !decodeMusixmatchBody(raw, &body) {
		return "", musixmatchUnexpected("track.lyrics.get")
	}
	lyrics := body.Lyrics.Body
	// Free plans return the first part of the lyrics with this notice.
	if strings.Contains(strings.ToLower(lyrics), "not for commercial use") {
		return "", nil
	}
	return lyrics, nil
}

func (c *MusixmatchClient) FetchByTrack(ctx context.Context, query LookupQuery) (string, error) {
	key := ""
	if c.Key != nil {
		key = c.Key()
	}
	if strings.TrimSpace(key) == "" {
		return "", nil
	}
	track, err := c.matchTrack(ctx, query, key)
	if err != nil || track == nil {
		return "", err
	}
	if track.HasRichsync != 0 {
		raw, ok, err := c.fetchRichsync(ctx, track.CommontrackID, key)
		if err != nil {
			return "", err
		}
		if ok {
			return raw, nil
		}
	}
	if track.HasSubtitles != 0 {
		raw, ok, err := c.fetchSubtitle(ctx, track.CommontrackID, key)
		if err != nil {
			return "", err
		}
		if ok {
			return raw, nil
		}
	}
	if track.HasLyrics != 0 {
		return c.fetchPlainLyrics(ctx, track.CommontrackID, key)
	}
	return "", nil
}
