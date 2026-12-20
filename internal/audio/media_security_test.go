package audio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestEngineRejectsSSRFAndForbiddenHeadersOnStreamingAndMultitrack(t *testing.T) {
	var hits atomic.Int32
	ssrfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ssrfServer.Close()

	factory, _ := NewHeadlessPlayerFactory()
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory))
	defer engine.Close()
	ctx := context.Background()

	// Path 2: progressive preview streaming (HTTPRangeReader)
	streamCases := []model.StreamingPreview{
		{
			SourceID: "untrusted", RemoteTrackID: "loopback", Title: "Loopback",
			StreamURL: ssrfServer.URL + "/stream-ssrf",
			Headers:   map[string]string{"X-Test-Marker": "1", "Sec-Test-Forbidden": "bad"},
		},
		{
			SourceID: "untrusted", RemoteTrackID: "private", Title: "Private",
			StreamURL: "https://192.168.1.10/stream.wav",
		},
		{
			SourceID: "untrusted", RemoteTrackID: "linklocal", Title: "LinkLocal",
			StreamURL: "https://169.254.169.254/latest/meta-data",
		},
		{
			SourceID: "untrusted", RemoteTrackID: "forbidden-hdr", Title: "Header",
			StreamURL: "https://cdn.example.com/stream.wav",
			Headers:   map[string]string{"Proxy-Authorization": "Basic secret"},
		},
		{
			SourceID: "untrusted", RemoteTrackID: "host-hdr", Title: "Host",
			StreamURL: "https://cdn.example.com/stream.wav",
			Headers:   map[string]string{"Host": "internal.service"},
		},
	}
	for _, preview := range streamCases {
		if err := engine.PlayStream(ctx, preview); err == nil {
			t.Fatalf("PlayStream(%s) succeeded, want validation error", preview.RemoteTrackID)
		}
	}

	// Path 3: multitrack preview container fetch (decodeMultitrackPreviewOnce)
	multitrackCases := []model.StreamingPreview{
		{
			SourceID: "untrusted", RemoteTrackID: "mt-loopback", Title: "MT Loopback",
			Multitrack: &model.ResolvedMultitrack{
				Container: model.PreviewContainer{
					Format:  "kit_mux_v1",
					URL:     ssrfServer.URL + "/multitrack-ssrf",
					Headers: map[string]string{"X-Test-Marker": "1", "Sec-Test-Forbidden": "bad"},
				},
				Stems: []model.PreviewStemSpec{
					{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: 128},
				},
			},
		},
		{
			SourceID: "untrusted", RemoteTrackID: "mt-private", Title: "MT Private",
			Multitrack: &model.ResolvedMultitrack{
				Container: model.PreviewContainer{Format: "kit_mux_v1", URL: "https://10.0.0.2/song.mux"},
				Stems: []model.PreviewStemSpec{
					{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: 128},
				},
			},
		},
		{
			SourceID: "untrusted", RemoteTrackID: "mt-header", Title: "MT Header",
			Multitrack: &model.ResolvedMultitrack{
				Container: model.PreviewContainer{
					Format:  "kit_mux_v1",
					URL:     "https://cdn.example.com/song.mux",
					Headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
				},
				Stems: []model.PreviewStemSpec{
					{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: 128},
				},
			},
		},
	}
	for _, preview := range multitrackCases {
		if err := engine.PlayStream(ctx, preview); err == nil {
			t.Fatalf("PlayStream(%s) succeeded, want validation error", preview.RemoteTrackID)
		}
	}

	if got := hits.Load(); got != 0 {
		t.Fatalf("127.0.0.1 SSRF server received %d requests, want 0", got)
	}
}

func TestEngineRefreshStreamingPreviewRevalidatesURLAndHeaders(t *testing.T) {
	var ssrfHits atomic.Int32
	ssrfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ssrfHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ssrfServer.Close()

	factory, _ := NewHeadlessPlayerFactory()
	resolver := streamingPreviewResolverFunc(func(_ context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
		if remoteTrackID == "bad-header" {
			return model.StreamingPreview{
				SourceID: sourceID, RemoteTrackID: remoteTrackID,
				StreamURL: "https://cdn.example.com/refreshed.wav",
				Headers:   map[string]string{"Sec-Test-Forbidden": "1"},
			}, nil
		}
		return model.StreamingPreview{
			SourceID: sourceID, RemoteTrackID: remoteTrackID,
			StreamURL: ssrfServer.URL + "/refreshed-ssrf",
		}, nil
	})
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), WithStreamingPreviewResolver(resolver))
	defer engine.Close()

	if _, err := engine.refreshStreamingPreview(context.Background(), "untrusted", "bad-url"); err == nil {
		t.Fatal("expected refreshStreamingPreview to reject refreshed loopback URL")
	}
	if _, err := engine.refreshStreamingPreview(context.Background(), "untrusted", "bad-header"); err == nil {
		t.Fatal("expected refreshStreamingPreview to reject refreshed forbidden header")
	}
	if got := ssrfHits.Load(); got != 0 {
		t.Fatalf("refreshed loopback server received %d requests, want 0", got)
	}
}

func TestEngineRejectsRedirectToLoopbackOnStreamingAndMultitrack(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	dir := t.TempDir()
	wavPath := filepath.Join(dir, "stream.wav")
	writeTestWAV(t, wavPath, constantPCM(64, 0.2, 0.2))

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/internal", http.StatusFound)
	}))
	defer redirector.Close()

	// Provider returns a client that only permits redirector's origin and rejects
	// redirects elsewhere (mirroring sourcehost.Host.MediaClient).
	provider := StreamingMediaClientProviderFunc(func(sourceID string) (*http.Client, error) {
		return &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme+"://"+req.URL.Host != redirector.URL {
					return errors.New("Source resource must use an approved public HTTPS origin and permitted headers.")
				}
				return nil
			},
		}, nil
	})
	factory, _ := NewHeadlessPlayerFactory()
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), WithStreamingMediaClientProvider(provider))
	defer engine.Close()

	if err := engine.PlayStream(context.Background(), model.StreamingPreview{
		SourceID: "plugin", RemoteTrackID: "stream", Title: "Redirect Stream",
		StreamURL: redirector.URL + "/stream.wav",
	}); err == nil {
		t.Fatal("expected streaming preview redirect to loopback target to fail")
	}

	if err := engine.PlayStream(context.Background(), model.StreamingPreview{
		SourceID: "plugin", RemoteTrackID: "mt", Title: "Redirect Multitrack",
		Multitrack: &model.ResolvedMultitrack{
			Container: model.PreviewContainer{Format: "kit_mux_v1", URL: redirector.URL + "/song.mux"},
			Stems: []model.PreviewStemSpec{
				{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: 128},
			},
		},
	}); err == nil {
		t.Fatal("expected multitrack preview redirect to loopback target to fail")
	}

	if got := targetHits.Load(); got != 0 {
		t.Fatalf("redirect target received %d requests, want 0", got)
	}
}
