package catalog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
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

type mockSharedMediaProvider struct {
	client *http.Client
	calls  atomic.Int32
}

func (p *mockSharedMediaProvider) MediaClient(sourceID string) (*http.Client, error) {
	p.calls.Add(1)
	return p.client, nil
}

func (p *mockSharedMediaProvider) ValidateMediaRequest(sourceID, rawURL string, headers map[string]string) error {
	return nil
}

func TestCatalogMockMediaClientProviderSuccessAndInterruptedDownloads(t *testing.T) {
	t.Run("successful download imports track and cleans up temp file", func(t *testing.T) {
		tmpDir := filepath.Join(t.TempDir(), "tmp")
		if err := os.MkdirAll(tmpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", tmpDir)
		t.Setenv("TMP", tmpDir)
		t.Setenv("TEMP", tmpDir)

		const payload = "valid-stream-payload"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(payload))
		}))
		defer server.Close()

		sharedClient := &http.Client{Transport: server.Client().Transport}
		provider := &mockSharedMediaProvider{client: sharedClient}
		library := &fakeLibrary{}
		source := &fakeSource{handlers: map[string]func(any) (any, error){
			"tracks.get": func(params any) (any, error) {
				return map[string]any{
					"items":       []map[string]any{{"id": "ok-1", "title": "Track OK", "artists": []string{"Artist"}, "duration_ms": 1000}},
					"missing_ids": []string{},
				}, nil
			},
			"media.resolve": func(params any) (any, error) {
				return map[string]any{
					"kind": "media",
					"media": map[string]any{
						"url":            server.URL + "/ok.flac",
						"headers":        map[string]string{},
						"file_extension": ".FLAC",
					},
				}, nil
			},
		}}

		svc, err := New(Options{
			DataRoot:    t.TempDir(),
			Source:      source,
			MediaClient: provider,
			Library:     library,
		})
		if err != nil {
			t.Fatal(err)
		}

		progress, err := svc.ImportTracks(context.Background(), "mock-plugin", []string{"ok-1"})
		if err != nil {
			t.Fatalf("ImportTracks failed: %v", err)
		}
		if progress.Status != model.StreamingImportCompleted || len(progress.ImportedSongIDs) != 1 {
			t.Fatalf("unexpected progress: %+v", progress)
		}
		if got := provider.calls.Load(); got != 1 {
			t.Fatalf("expected mock MediaClientProvider to be called once, got %d", got)
		}
		if len(library.songs) != 1 || library.songs[0].Hash != hashBytes([]byte(payload)) {
			t.Fatalf("unexpected imported songs: %+v", library.songs)
		}
		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected temp dir to be empty after import, found %d entries", len(entries))
		}
	})

	t.Run("cancel interrupts in-flight download and cleans up temp file", func(t *testing.T) {
		tmpDir := filepath.Join(t.TempDir(), "tmp")
		if err := os.MkdirAll(tmpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", tmpDir)
		t.Setenv("TMP", tmpDir)
		t.Setenv("TEMP", tmpDir)

		started := make(chan struct{})
		releaseServer := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-audio-chunk"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(started)
			select {
			case <-r.Context().Done():
			case <-releaseServer:
			}
		}))
		defer func() {
			close(releaseServer)
			server.Close()
		}()

		sharedClient := &http.Client{Transport: server.Client().Transport}
		provider := &mockSharedMediaProvider{client: sharedClient}
		library := &fakeLibrary{}
		source := &fakeSource{handlers: map[string]func(any) (any, error){
			"tracks.get": func(params any) (any, error) {
				return map[string]any{
					"items":       []map[string]any{{"id": "stall-1", "title": "Stalled Track", "artists": []string{"Artist"}, "duration_ms": 1000}},
					"missing_ids": []string{},
				}, nil
			},
			"media.resolve": func(params any) (any, error) {
				return map[string]any{
					"kind": "media",
					"media": map[string]any{
						"url":            server.URL + "/stalled.mp3",
						"headers":        map[string]string{},
						"file_extension": "mp3",
					},
				}, nil
			},
		}}

		svc, err := New(Options{
			DataRoot:    t.TempDir(),
			Source:      source,
			MediaClient: provider,
			Library:     library,
		})
		if err != nil {
			t.Fatal(err)
		}

		type importResult struct {
			progress model.StreamingImportProgress
			err      error
		}
		done := make(chan importResult, 1)
		go func() {
			p, err := svc.ImportTracks(context.Background(), "mock-plugin", []string{"stall-1"})
			done <- importResult{progress: p, err: err}
		}()

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for in-flight download to start")
		}

		status, err := svc.CurrentImportStatus(context.Background())
		if err != nil || status == nil {
			t.Fatalf("CurrentImportStatus = %+v, err=%v", status, err)
		}
		if err := svc.CancelImport(context.Background(), "mock-plugin", status.JobID); err != nil {
			t.Fatalf("CancelImport failed: %v", err)
		}

		select {
		case res := <-done:
			if res.err != nil {
				t.Fatalf("expected cancelled import to finish cleanly without error, got %v", res.err)
			}
			if len(res.progress.ImportedSongIDs) != 0 || len(library.songs) != 0 {
				t.Fatalf("expected 0 imported songs after cancel, progress=%+v songs=%+v", res.progress, library.songs)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("CancelImport did not interrupt in-flight download")
		}

		finalStatus, err := svc.CurrentImportStatus(context.Background())
		if err != nil || finalStatus == nil || len(finalStatus.Tracks) != 1 {
			t.Fatalf("unexpected final import status: %+v err=%v", finalStatus, err)
		}
		trackState := finalStatus.Tracks[0].State
		if trackState.Kind != "failed" || trackState.Reason == nil || *trackState.Reason != model.StreamingImportFailureCancelled {
			t.Fatalf("expected cancelled track state, got %+v", trackState)
		}

		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected partial temp file to be cleaned up on cancel, found %d entries", len(entries))
		}
	})

	t.Run("import deadline aborts stalled download on shared client without client timeout", func(t *testing.T) {
		tmpDir := filepath.Join(t.TempDir(), "tmp")
		if err := os.MkdirAll(tmpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", tmpDir)
		t.Setenv("TMP", tmpDir)
		t.Setenv("TEMP", tmpDir)

		releaseServer := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-before-timeout"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-releaseServer:
			}
		}))
		defer func() {
			close(releaseServer)
			server.Close()
		}()

		// Shared media client has Timeout: 0, matching sourcehost.Host.MediaClient.
		sharedClient := &http.Client{Transport: server.Client().Transport}
		provider := &mockSharedMediaProvider{client: sharedClient}
		source := &fakeSource{handlers: map[string]func(any) (any, error){
			"tracks.get": func(params any) (any, error) {
				return map[string]any{
					"items":       []map[string]any{{"id": "timeout-1", "title": "Slow Track", "artists": []string{"Artist"}, "duration_ms": 1000}},
					"missing_ids": []string{},
				}, nil
			},
			"media.resolve": func(params any) (any, error) {
				return map[string]any{
					"kind": "media",
					"media": map[string]any{
						"url":            server.URL + "/slow.mp3",
						"headers":        map[string]string{},
						"file_extension": "mp3",
					},
				}, nil
			},
		}}

		svc, err := New(Options{
			DataRoot:    t.TempDir(),
			Source:      source,
			MediaClient: provider,
			Library:     &fakeLibrary{},
			HTTP:        &http.Client{Timeout: 120 * time.Millisecond},
		})
		if err != nil {
			t.Fatal(err)
		}

		start := time.Now()
		_, err = svc.ImportTracks(context.Background(), "mock-plugin", []string{"timeout-1"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("download did not respect import deadline, took %v", elapsed)
		}

		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected partial temp file to be cleaned up on deadline, found %d entries", len(entries))
		}
	})
}

func TestCatalogArtworkCacheUsesDedicatedSecureTransport(t *testing.T) {
	svc, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{}})
	if err != nil {
		t.Fatal(err)
	}
	if svc.artwork == nil || svc.artwork.client == nil || svc.artwork.client == http.DefaultClient {
		t.Fatal("artwork cache must use a dedicated *http.Client")
	}
	transport, ok := svc.artwork.client.Transport.(*http.Transport)
	if !ok || transport == nil || transport == http.DefaultTransport {
		t.Fatalf("artwork client Transport = %T, want dedicated *http.Transport", svc.artwork.client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("artwork transport Proxy must be nil")
	}
	if transport.DialContext == nil {
		t.Fatal("artwork transport DialContext must be set")
	}
}
