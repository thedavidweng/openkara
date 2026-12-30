package lyrics

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

type musixmatchDoerFunc func(*http.Request) (*http.Response, error)

func (f musixmatchDoerFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

type musixmatchTestResponse struct {
	httpStatus   int
	headerStatus int
	body         string
}

func (r musixmatchTestResponse) response() *http.Response {
	httpStatus := r.httpStatus
	if httpStatus == 0 {
		httpStatus = http.StatusOK
	}
	headerStatus := r.headerStatus
	if headerStatus == 0 {
		headerStatus = http.StatusOK
	}
	body := r.body
	if body == "" {
		body = `""`
	}
	payload := fmt.Sprintf(`{"message":{"header":{"status_code":%d},"body":%s}}`, headerStatus, body)
	return &http.Response{
		StatusCode: httpStatus,
		Status:     fmt.Sprintf("%d test", httpStatus),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
}

type musixmatchScript struct {
	paths   []string
	queries []url.Values
}

func musixmatchMatcherResponse(richsync, subtitles, lyrics, instrumental int) musixmatchTestResponse {
	body := fmt.Sprintf(`{"track":{"commontrack_id":42,"track_name":"Yellow","artist_name":"Coldplay","track_length":200,"has_richsync":%d,"has_subtitles":%d,"has_lyrics":%d,"instrumental":%d}}`, richsync, subtitles, lyrics, instrumental)
	return musixmatchTestResponse{body: body}
}

func newMusixmatchTestClient(key string, responses map[string]musixmatchTestResponse) (*MusixmatchClient, *musixmatchScript) {
	if _, ok := responses["/matcher.track.get"]; !ok {
		responses["/matcher.track.get"] = musixmatchMatcherResponse(1, 1, 1, 0)
	}
	script := &musixmatchScript{}
	doer := musixmatchDoerFunc(func(req *http.Request) (*http.Response, error) {
		script.paths = append(script.paths, req.URL.Path)
		script.queries = append(script.queries, req.URL.Query())
		response, ok := responses[req.URL.Path]
		if !ok {
			response = musixmatchTestResponse{headerStatus: http.StatusNotFound, body: `""`}
		}
		return response.response(), nil
	})
	client := NewMusixmatchClient("http://musixmatch.test", func() string { return key })
	client.HTTP = doer
	return client, script
}

func musixmatchLookupQuery() LookupQuery {
	duration := uint64(200)
	return LookupQuery{TrackName: "Yellow", ArtistName: "Coldplay", AlbumName: "A Head Full of Dreams", DurationSeconds: &duration}
}

func musixmatchRichsyncBody(raw string) string {
	return `{"richsync":{"richsync_body":` + strconv.Quote(raw) + `}}`
}

func musixmatchSubtitleBody(raw string) string {
	return `{"subtitle":{"subtitle_body":` + strconv.Quote(raw) + `}}`
}

func musixmatchLyricsBody(raw string) string {
	return `{"lyrics":{"lyrics_body":` + strconv.Quote(raw) + `}}`
}

func TestMusixmatchEmptyKeyMakesNoRequests(t *testing.T) {
	if got := NewMusixmatchClient("", nil).BaseURL; got != "https://api.musixmatch.com/ws/1.1" {
		t.Fatalf("default base URL = %q", got)
	}
	for _, key := range []func() string{nil, func() string { return "" }, func() string { return "  \t" }} {
		requests := 0
		client := NewMusixmatchClient("http://musixmatch.test", key)
		client.HTTP = musixmatchDoerFunc(func(*http.Request) (*http.Response, error) {
			requests++
			return nil, errors.New("unexpected request")
		})
		raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
		if err != nil || raw != "" || requests != 0 {
			t.Fatalf("raw = %q, err = %v, requests = %d", raw, err, requests)
		}
	}
}

func TestMusixmatchRichsyncSuccess(t *testing.T) {
	richsync := `[{"ts":29.26,"te":31.597,"l":[{"c":"When","o":0},{"c":" ","o":0.215},{"c":"you","o":0.24}],"x":"When you"}]`
	client, script := newMusixmatchTestClient("secret-key", map[string]musixmatchTestResponse{
		"/track.richsync.get": {body: musixmatchRichsyncBody(richsync)},
	})
	raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
	if err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		t.Fatal("expected TTML")
	}
	if len(script.paths) != 2 || script.paths[0] != "/matcher.track.get" || script.paths[1] != "/track.richsync.get" {
		t.Fatalf("bad request sequence: %v", script.paths)
	}
	query := script.queries[0]
	if query.Get("q_track") != "Yellow" || query.Get("q_artist") != "Coldplay" || query.Get("q_album") != "A Head Full of Dreams" || query.Get("apikey") != "secret-key" {
		t.Fatalf("bad matcher query: %v", query)
	}
	if script.queries[1].Get("commontrack_id") != "42" {
		t.Fatalf("bad richsync query: %v", script.queries[1])
	}
	lines, err := ParseTTML(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].TimeMS != 29260 || lines[0].EndMS != 31597 || lines[0].Text != "When you" {
		t.Fatalf("bad richsync line: %+v", lines)
	}
	if len(lines[0].Words) != 2 {
		t.Fatalf("bad richsync words: %+v", lines[0].Words)
	}
	when, you := lines[0].Words[0], lines[0].Words[1]
	if when.Text != "When" || when.TimeMS != 29260 || when.EndMS != 29475 || when.JoinsNext {
		t.Fatalf("bad first richsync word: %+v", when)
	}
	if you.Text != "you" || you.TimeMS != 29500 || you.EndMS != 31597 {
		t.Fatalf("bad second richsync word: %+v", you)
	}
}

func TestMusixmatchRichsyncFallbacksToSubtitle(t *testing.T) {
	lrc := "[00:01.00]subtitle line"
	validSubtitle := musixmatchTestResponse{body: musixmatchSubtitleBody(lrc)}
	cases := map[string]musixmatchTestResponse{
		"forbidden":       {headerStatus: http.StatusForbidden, body: `""`},
		"not found":       {headerStatus: http.StatusNotFound, body: `[]`},
		"malformed inner": {body: musixmatchRichsyncBody("not json")},
		"no usable lines": {body: musixmatchRichsyncBody(`[{"ts":1,"te":2,"l":[],"x":""}]`)},
	}
	for name, richsyncResponse := range cases {
		t.Run(name, func(t *testing.T) {
			client, script := newMusixmatchTestClient("secret-key", map[string]musixmatchTestResponse{
				"/track.richsync.get": richsyncResponse,
				"/track.subtitle.get": validSubtitle,
			})
			raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
			if err != nil || raw != lrc {
				t.Fatalf("raw = %q, err = %v", raw, err)
			}
			if len(script.paths) != 3 || script.paths[2] != "/track.subtitle.get" {
				t.Fatalf("bad fallback sequence: %v", script.paths)
			}
			if script.queries[2].Get("subtitle_format") != "lrc" {
				t.Fatalf("bad subtitle query: %v", script.queries[2])
			}
		})
	}
}

func TestMusixmatchSubtitleFallbacksToPlainLyrics(t *testing.T) {
	plain := "first line\nsecond line"
	cases := map[string]musixmatchTestResponse{
		"forbidden":      {headerStatus: http.StatusForbidden, body: `""`},
		"not found":      {headerStatus: http.StatusNotFound, body: `[]`},
		"not lrc":        {body: musixmatchSubtitleBody("plain text without timestamps")},
		"empty subtitle": {body: musixmatchSubtitleBody("")},
	}
	for name, subtitleResponse := range cases {
		t.Run(name, func(t *testing.T) {
			client, script := newMusixmatchTestClient("secret-key", map[string]musixmatchTestResponse{
				"/track.richsync.get": {headerStatus: http.StatusNotFound, body: `""`},
				"/track.subtitle.get": subtitleResponse,
				"/track.lyrics.get":   {body: musixmatchLyricsBody(plain)},
			})
			raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
			if err != nil || raw != plain {
				t.Fatalf("raw = %q, err = %v", raw, err)
			}
			if len(script.paths) != 4 || script.paths[3] != "/track.lyrics.get" {
				t.Fatalf("bad fallback sequence: %v", script.paths)
			}
		})
	}
}

func TestMusixmatchRejectsTruncatedCommercialPreview(t *testing.T) {
	preview := "first line\n******* This Lyrics is nOt FoR commercial use *******"
	client, _ := newMusixmatchTestClient("secret-key", map[string]musixmatchTestResponse{
		"/matcher.track.get": musixmatchMatcherResponse(0, 0, 1, 0),
		"/track.lyrics.get":  {body: musixmatchLyricsBody(preview)},
	})
	raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
	if err != nil || raw != "" {
		t.Fatalf("raw = %q, err = %v", raw, err)
	}
}

func TestMusixmatchMatcherMisses(t *testing.T) {
	cases := map[string]musixmatchTestResponse{
		"not found":    {headerStatus: http.StatusNotFound, body: `""`},
		"wrong title":  {body: strings.Replace(musixmatchMatcherResponse(1, 1, 1, 0).body, `"Yellow"`, `"Other"`, 1)},
		"wrong length": {body: strings.Replace(musixmatchMatcherResponse(1, 1, 1, 0).body, `"track_length":200`, `"track_length":220`, 1)},
		"instrumental": musixmatchMatcherResponse(1, 1, 1, 1),
	}
	for name, matcher := range cases {
		t.Run(name, func(t *testing.T) {
			client, script := newMusixmatchTestClient("secret-key", map[string]musixmatchTestResponse{
				"/matcher.track.get": matcher,
			})
			raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
			if err != nil || raw != "" {
				t.Fatalf("raw = %q, err = %v", raw, err)
			}
			if len(script.paths) != 1 {
				t.Fatalf("follow-up requests were made: %v", script.paths)
			}
		})
	}
}

func TestMusixmatchStatusErrors(t *testing.T) {
	cases := map[string]struct {
		response musixmatchTestResponse
		keyError bool
		want     string
	}{
		"header unauthorized": {response: musixmatchTestResponse{headerStatus: http.StatusUnauthorized, body: `[]`}, keyError: true},
		"http unauthorized":   {response: musixmatchTestResponse{httpStatus: http.StatusUnauthorized, body: `""`}, keyError: true},
		"limit":               {response: musixmatchTestResponse{headerStatus: http.StatusPaymentRequired, body: `""`}, want: "Musixmatch request limit reached"},
		"server error":        {response: musixmatchTestResponse{headerStatus: http.StatusInternalServerError, body: `""`}, want: "500"},
		"matcher forbidden":   {response: musixmatchTestResponse{headerStatus: http.StatusForbidden, body: `""`}, want: "403"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			client, _ := newMusixmatchTestClient("secret-key", map[string]musixmatchTestResponse{
				"/matcher.track.get": test.response,
			})
			raw, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
			if err == nil || raw != "" {
				t.Fatalf("raw = %q, err = %v", raw, err)
			}
			if test.keyError && !errors.Is(err, ErrMusixmatchKey) {
				t.Fatalf("error does not wrap ErrMusixmatchKey: %v", err)
			}
			if test.want != "" && !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not contain %q", err, test.want)
			}
		})
	}
}

func TestMusixmatchRequestErrorDoesNotLeakKey(t *testing.T) {
	const key = "secret key"
	for name, fail := range map[string]func(requestURL string) error{
		"URL in the wrapper": func(u string) error { return &url.Error{Op: "Get", URL: u, Err: errors.New("dial failed")} },
		"URL in the cause":   func(u string) error { return &url.Error{Op: "Get", URL: u, Err: errors.New("proxy refused " + u)} },
		"plain error":        func(u string) error { return errors.New("proxy refused " + u) },
		"escaped key only":   func(string) error { return errors.New("proxy refused " + url.QueryEscape(key)) },
	} {
		client := NewMusixmatchClient("http://musixmatch.test", func() string { return key })
		client.HTTP = musixmatchDoerFunc(func(req *http.Request) (*http.Response, error) { return nil, fail(req.URL.String()) })
		_, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
		if err == nil {
			t.Fatalf("%s: expected request error", name)
		}
		for _, secret := range []string{key, url.QueryEscape(key), "apikey="} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: error leaks the API key: %v", name, err)
			}
		}
	}
}

func TestMusixmatchContextErrorsMatchErrorsIs(t *testing.T) {
	for _, target := range []error{context.Canceled, context.DeadlineExceeded} {
		client := NewMusixmatchClient("http://musixmatch.test", func() string { return "secret-key" })
		client.HTTP = musixmatchDoerFunc(func(*http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("wrapped request failure: %w", target)
		})
		_, err := client.FetchByTrack(context.Background(), musixmatchLookupQuery())
		if !errors.Is(err, target) {
			t.Fatalf("error %v does not match %v", err, target)
		}
	}
}
