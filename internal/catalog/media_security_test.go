package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestCatalogRejectsSSRFAndForbiddenHeadersOnImportAndPreview(t *testing.T) {
	var hits atomic.Int32
	ssrfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret-internal-data"))
	}))
	defer ssrfServer.Close()

	tracks := []map[string]any{
		{"id": "import-1", "title": "Import SSRF", "artists": []string{"Artist"}, "duration_ms": 1000},
		{"id": "stream-1", "title": "Stream SSRF", "artists": []string{"Artist"}, "duration_ms": 1000},
		{"id": "multitrack-1", "title": "Multitrack SSRF", "artists": []string{"Artist"}, "duration_ms": 1000},
		{"id": "header-1", "title": "Forbidden Header", "artists": []string{"Artist"}, "duration_ms": 1000},
	}
	source := &fakeSource{handlers: map[string]func(any) (any, error){
		"tracks.get": func(params any) (any, error) {
			return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
		},
		"media.resolve": func(params any) (any, error) {
			m := params.(map[string]any)
			switch m["track_id"] {
			case "import-1":
				return map[string]any{
					"kind": "media",
					"media": map[string]any{
						"url":            ssrfServer.URL + "/import-ssrf",
						"headers":        map[string]string{"X-Test-Marker": "1", "Sec-Test-Forbidden": "bad"},
						"file_extension": "bin",
					},
				}, nil
			case "stream-1":
				return map[string]any{
					"kind": "media",
					"media": map[string]any{
						"url":            ssrfServer.URL + "/stream-ssrf",
						"headers":        map[string]string{"X-Test-Marker": "1", "Sec-Test-Forbidden": "bad"},
						"file_extension": "wav",
					},
				}, nil
			case "multitrack-1":
				res := multitrackResolution(ssrfServer.URL + "/multitrack-ssrf")
				res["container"].(map[string]any)["headers"] = map[string]string{"X-Test-Marker": "1", "Sec-Test-Forbidden": "bad"}
				return res, nil
			default:
				return map[string]any{
					"kind": "media",
					"media": map[string]any{
						"url":            "https://cdn.example.com/audio.flac",
						"headers":        map[string]string{"Sec-Test-Forbidden": "bad"},
						"file_extension": "flac",
					},
				}, nil
			}
		},
	}}

	svc, err := New(Options{DataRoot: t.TempDir(), Source: source, Library: &fakeLibrary{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := svc.ImportTracks(ctx, "untrusted-plugin", []string{"import-1"}); err == nil {
		t.Fatal("expected ImportTracks to reject loopback SSRF URL")
	}
	if _, err := svc.Preview(ctx, "untrusted-plugin", "stream-1"); err == nil {
		t.Fatal("expected Preview to reject loopback stream URL")
	}
	if _, err := svc.Preview(ctx, "untrusted-plugin", "multitrack-1"); err == nil {
		t.Fatal("expected Preview to reject loopback multitrack URL")
	}
	if _, err := svc.Preview(ctx, "untrusted-plugin", "header-1"); err == nil {
		t.Fatal("expected Preview to reject forbidden Sec-* header")
	}
	if _, err := svc.ImportTracks(ctx, "untrusted-plugin", []string{"header-1"}); err == nil {
		t.Fatal("expected ImportTracks to reject forbidden Sec-* header")
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("127.0.0.1 SSRF server received %d requests, want 0", got)
	}
}

func TestCatalogDownloadMediaRejectsRedirectToLoopback(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("internal-secret"))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	// Use a per-source client that allows only redirector's origin, not target's.
	provider := &testMediaOriginProvider{allowedOrigin: redirector.URL}
	source := &fakeSource{handlers: map[string]func(any) (any, error){
		"tracks.get": func(params any) (any, error) {
			return map[string]any{
				"items":       []map[string]any{{"id": "1", "title": "Redirect", "artists": []string{"Artist"}, "duration_ms": 1000}},
				"missing_ids": []string{},
			}, nil
		},
		"media.resolve": func(params any) (any, error) {
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            redirector.URL + "/media.bin",
					"headers":        map[string]string{},
					"file_extension": "bin",
				},
			}, nil
		},
	}}
	svc, err := New(Options{DataRoot: t.TempDir(), Source: source, MediaClient: provider, Library: &fakeLibrary{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportTracks(context.Background(), "plugin", []string{"1"}); err == nil {
		t.Fatal("expected ImportTracks to reject redirect to unapproved loopback target")
	}
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("redirect target received %d requests, want 0", got)
	}
}

type testMediaOriginProvider struct {
	allowedOrigin string
}

func (p *testMediaOriginProvider) MediaClient(sourceID string) (*http.Client, error) {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme+"://"+req.URL.Host != p.allowedOrigin {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}, nil
}

func (p *testMediaOriginProvider) ValidateMediaRequest(sourceID, rawURL string, headers map[string]string) error {
	return nil
}
