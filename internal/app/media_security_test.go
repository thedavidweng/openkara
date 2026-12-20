package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/model"
)

type ssrfStubSourceCaller struct {
	serverURL string
}

func (s ssrfStubSourceCaller) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	var resp any
	switch method {
	case "tracks.get":
		resp = map[string]any{
			"items": []map[string]any{
				{"id": "import-1", "title": "Import", "artists": []string{"Artist"}, "duration_ms": 1000},
				{"id": "stream-1", "title": "Stream", "artists": []string{"Artist"}, "duration_ms": 1000},
				{"id": "multitrack-1", "title": "Multitrack", "artists": []string{"Artist"}, "duration_ms": 1000},
			},
			"missing_ids": []string{},
		}
	case "media.resolve":
		m, _ := params.(map[string]any)
		headers := map[string]string{"X-Test-Marker": "ssrf-proof", "Sec-Test-Forbidden": "forbidden"}
		switch m["track_id"] {
		case "import-1":
			resp = map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            s.serverURL + "/import-ssrf",
					"headers":        headers,
					"file_extension": "wav",
				},
			}
		case "stream-1":
			resp = map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            s.serverURL + "/stream-ssrf",
					"headers":        headers,
					"file_extension": "wav",
				},
			}
		case "multitrack-1":
			resp = map[string]any{
				"kind": "multitrack",
				"container": map[string]any{
					"format":  "kit_mux_v1",
					"url":     s.serverURL + "/multitrack-ssrf",
					"headers": headers,
				},
				"stems": []map[string]any{
					{"id": "accompaniment", "entry_id": 2, "role": "accompaniment", "file_extension": "wav", "size_bytes": 128},
				},
			}
		default:
			return errors.New("unknown track_id")
		}
	default:
		return errors.New("unexpected method " + method)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func TestAllThreePluginMediaFetchPathsBlockLoopbackSSRF(t *testing.T) {
	var mu sync.Mutex
	var observed []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		observed = append(observed, r.Method+" "+r.URL.Path+" marker="+r.Header.Get("X-Test-Marker")+" sec="+r.Header.Get("Sec-Test-Forbidden"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx := context.Background()
	svc, err := catalog.New(catalog.Options{
		DataRoot: t.TempDir(),
		Source:   ssrfStubSourceCaller{serverURL: srv.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(
		audio.MapSongResolver{},
		audio.WithPlayerFactory(factory),
		audio.WithStreamingPreviewResolver(svc),
	)
	defer engine.Close()

	// Path 1: downloadMedia via ImportTracks
	if _, err := svc.ImportTracks(ctx, "untrusted-plugin", []string{"import-1"}); err == nil {
		t.Fatal("Path 1 (downloadMedia) succeeded against 127.0.0.1, want validation error")
	}

	// Path 2: Preview + HTTPRangeReader via PlayStream (both through catalog.Preview and directly)
	if _, err := svc.Preview(ctx, "untrusted-plugin", "stream-1"); err == nil {
		t.Fatal("Path 2 (catalog.Preview stream) succeeded against 127.0.0.1, want validation error")
	}
	if err := engine.PlayStream(ctx, model.StreamingPreview{
		SourceID: "untrusted-plugin", RemoteTrackID: "stream-1", Title: "Stream",
		StreamURL: srv.URL + "/stream-ssrf",
		Headers:   map[string]string{"X-Test-Marker": "ssrf-proof", "Sec-Test-Forbidden": "forbidden"},
	}); err == nil {
		t.Fatal("Path 2 (HTTPRangeReader) succeeded against 127.0.0.1, want validation error")
	}

	// Path 3: Preview + decodeMultitrackPreviewOnce via PlayStream (both through catalog.Preview and directly)
	if _, err := svc.Preview(ctx, "untrusted-plugin", "multitrack-1"); err == nil {
		t.Fatal("Path 3 (catalog.Preview multitrack) succeeded against 127.0.0.1, want validation error")
	}
	if err := engine.PlayStream(ctx, model.StreamingPreview{
		SourceID: "untrusted-plugin", RemoteTrackID: "multitrack-1", Title: "Multitrack",
		Multitrack: &model.ResolvedMultitrack{
			Container: model.PreviewContainer{
				Format:  "kit_mux_v1",
				URL:     srv.URL + "/multitrack-ssrf",
				Headers: map[string]string{"X-Test-Marker": "ssrf-proof", "Sec-Test-Forbidden": "forbidden"},
			},
			Stems: []model.PreviewStemSpec{
				{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: 128},
			},
		},
	}); err == nil {
		t.Fatal("Path 3 (decodeMultitrackPreviewOnce) succeeded against 127.0.0.1, want validation error")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(observed) != 0 {
		t.Fatalf("expected 0 requests to 127.0.0.1 server, observed %d: %v", len(observed), observed)
	}
}
