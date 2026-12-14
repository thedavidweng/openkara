package remote

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type drivePerfRequests struct {
	mu             sync.Mutex
	metadata       int
	media          int
	list           int
	acceptEncoding []string
	ranges         []string
}

func (c *drivePerfRequests) handler(fake *fakeDrive, beforeMedia func(http.ResponseWriter, *http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isFile := strings.HasPrefix(r.URL.Path, "/drive/v3/files/")
		isMedia := isFile && r.URL.Query().Get("alt") == "media"
		c.mu.Lock()
		if isMedia {
			c.media++
			c.acceptEncoding = append(c.acceptEncoding, r.Header.Get("Accept-Encoding"))
			c.ranges = append(c.ranges, r.Header.Get("Range"))
		} else if isFile || r.URL.Path == "/drive/v3/files" {
			c.metadata++
			if r.URL.Path == "/drive/v3/files" {
				c.list++
			}
		}
		c.mu.Unlock()
		if isMedia && beforeMedia != nil && beforeMedia(w, r) {
			return
		}
		fake.serveHTTP(w, r)
	})
}

func (c *drivePerfRequests) wrap(fake *fakeDrive, beforeMedia func(http.ResponseWriter, *http.Request) bool) *httptest.Server {
	return httptest.NewServer(c.handler(fake, beforeMedia))
}

func (c *drivePerfRequests) counts() (metadata, media, list int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.metadata, c.media, c.list
}

func (c *drivePerfRequests) reset() {
	c.mu.Lock()
	c.metadata, c.media, c.list = 0, 0, 0
	c.acceptEncoding = nil
	c.ranges = nil
	c.mu.Unlock()
}

func (c *drivePerfRequests) mediaHeaders() (acceptEncoding, ranges []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.acceptEncoding...), append([]string(nil), c.ranges...)
}

func newPerfDriveProvider(t *testing.T, beforeMedia func(http.ResponseWriter, *http.Request) bool) (*fakeDrive, *GoogleDriveProvider, *drivePerfRequests) {
	t.Helper()
	fake := newFakeDrive()
	counts := &drivePerfRequests{}
	server := counts.wrap(fake, beforeMedia)
	t.Cleanup(server.Close)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
	return fake, NewGoogleDriveProvider("root", staticTokenProvider("token"), server.Client()), counts
}

func addPerfSong(fake *fakeDrive) (mediaFolder, fileID string) {
	mediaFolder = fake.addFolder("root", "media", "2024-01-01T00:00:00.000Z")
	fileID = fake.addFile(mediaFolder, "song.mp3", []byte("song-data"), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	return mediaFolder, fileID
}

func TestGoogleDriveReadRangeRememberedIDSkipsMetadata(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, id := addPerfSong(fake)
	provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": id})

	reader, err := provider.ReadRange(context.Background(), "media/song.mp3", 1, 4)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "song-data" {
		t.Fatalf("fake drive does not implement range truncation, body %q", data)
	}
	metadata, media, list := counts.counts()
	if metadata != 0 || list != 0 || media != 1 {
		t.Fatalf("requests metadata=%d list=%d media=%d, want 0/0/1", metadata, list, media)
	}
	acceptEncoding, ranges := counts.mediaHeaders()
	if len(acceptEncoding) != 1 || acceptEncoding[0] != "identity" || len(ranges) != 1 || ranges[0] != "bytes=1-4" {
		t.Fatalf("media headers accept=%v range=%v", acceptEncoding, ranges)
	}
}

func TestGoogleDriveReadRangeRememberedIDFallsBackAfter404(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	media, remaining := addPerfSong(fake)
	_ = media
	provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": "missing-file"})

	reader, err := provider.ReadRange(context.Background(), "media/song.mp3", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "song-data" {
		t.Fatalf("fallback body %q", data)
	}
	_, mediaRequests, list := counts.counts()
	if mediaRequests != 2 || list == 0 {
		t.Fatalf("fallback requests media=%d list=%d, want direct 404 plus fallback media and traversal", mediaRequests, list)
	}
	if got := provider.RememberedObjectIDs()["media/song.mp3"]; got != remaining {
		t.Fatalf("remembered fallback id %q, want %q", got, remaining)
	}
}

func TestGoogleDriveStatRememberedIDIsOneRequest(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, id := addPerfSong(fake)
	provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": id})

	rev, size, err := provider.Stat(context.Background(), "media/song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if rev != "rev-"+id || size != int64(len("song-data")) {
		t.Fatalf("stat rev=%q size=%d", rev, size)
	}
	metadata, media, list := counts.counts()
	if metadata != 1 || media != 0 || list != 0 {
		t.Fatalf("requests metadata=%d media=%d list=%d, want exactly one direct metadata request", metadata, media, list)
	}
	cachedRev, cachedSize, ok := provider.CachedStat("media/song.mp3")
	if !ok || cachedRev != rev || cachedSize != size {
		t.Fatalf("cached stat rev=%q size=%d ok=%v", cachedRev, cachedSize, ok)
	}
}

func TestGoogleDriveStatRememberedIDFallsBackAfter404(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, remaining := addPerfSong(fake)
	provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": "missing-file"})

	rev, _, err := provider.Stat(context.Background(), "media/song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if rev != "rev-"+remaining {
		t.Fatalf("fallback rev %q, want %q", rev, "rev-"+remaining)
	}
	_, _, list := counts.counts()
	if list == 0 {
		t.Fatal("404 stat fallback did not traverse folders")
	}
	if got := provider.RememberedObjectIDs()["media/song.mp3"]; got != remaining {
		t.Fatalf("remembered fallback id %q, want %q", got, remaining)
	}
}

func TestGoogleDriveStatRememberedIDFallsBackWhenTrashed(t *testing.T) {
	fake := newFakeDrive()
	media := fake.addFolder("root", "media", "2024-01-01T00:00:00.000Z")
	trashed := fake.addFile(media, "song.mp3", []byte("old"), "2024-01-01T00:00:00.000Z", "2024-01-01T00:00:00.000Z")
	remaining := fake.addFile(media, "song.mp3", []byte("new"), "2024-01-02T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	counts := &drivePerfRequests{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/"+trashed && r.URL.Query().Get("alt") != "media" {
			counts.mu.Lock()
			counts.metadata++
			counts.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": trashed, "name": "song.mp3", "size": "3", "trashed": true})
			return
		}
		counts.handler(fake, nil).ServeHTTP(w, r)
	}))
	defer server.Close()
	t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
	provider := NewGoogleDriveProvider("root", staticTokenProvider("token"), server.Client())
	provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": trashed})

	rev, _, err := provider.Stat(context.Background(), "media/song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if rev != "rev-"+remaining {
		t.Fatalf("trashed fallback rev %q, want %q", rev, "rev-"+remaining)
	}
	counts.mu.Lock()
	list := counts.list
	counts.mu.Unlock()
	if list == 0 {
		t.Fatal("trashed stat fallback did not traverse folders")
	}
}

func TestGoogleDriveWarmMediaIndexEnablesZeroMetadataReadRange(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, id := addPerfSong(fake)

	provider.WarmMediaIndex(context.Background())
	rev, size, ok := provider.CachedStat("media/song.mp3")
	if !ok || rev != "rev-"+id || size != int64(len("song-data")) {
		t.Fatalf("warm cached stat rev=%q size=%d ok=%v", rev, size, ok)
	}
	if got := provider.RememberedObjectIDs()["media/song.mp3"]; got != id {
		t.Fatalf("warm remembered id %q, want %q", got, id)
	}

	counts.reset()
	reader, err := provider.ReadRange(context.Background(), "media/song.mp3", 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	metadata, media, list := counts.counts()
	if metadata != 0 || list != 0 || media != 1 {
		t.Fatalf("post-warm requests metadata=%d list=%d media=%d, want 0/0/1", metadata, list, media)
	}
}

func TestGoogleDriveReadRangeRetriesTransientStatus(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fake := newFakeDrive()
			_, id := addPerfSong(fake)
			counts := &drivePerfRequests{}
			var failures atomic.Int32
			failures.Store(1)
			server := counts.wrap(fake, func(w http.ResponseWriter, r *http.Request) bool {
				if failures.Add(-1) >= 0 {
					w.WriteHeader(status)
					return true
				}
				return false
			})
			defer server.Close()
			t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
			t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
			provider := NewGoogleDriveProvider("root", staticTokenProvider("token"), server.Client())
			provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": id})

			reader, err := provider.ReadRange(context.Background(), "media/song.mp3", 0, 4)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(reader)
			_ = reader.Close()
			if err != nil || string(data) != "song-data" {
				t.Fatalf("retry body %q err=%v", data, err)
			}
			metadata, media, list := counts.counts()
			if metadata != 0 || list != 0 || media != 2 {
				t.Fatalf("requests metadata=%d list=%d media=%d, want one transient response plus one success", metadata, list, media)
			}
		})
	}
}

type rotatingTokenProvider struct {
	mu          sync.Mutex
	tokens      []string
	invalidated int
}

func (p *rotatingTokenProvider) token(context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.tokens) == 0 {
		return "", ErrAuthRequired
	}
	return p.tokens[0], nil
}

func (p *rotatingTokenProvider) invalidate(failedToken string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.tokens) != 0 && p.tokens[0] == failedToken {
		p.invalidated++
		p.tokens = p.tokens[1:]
	}
}

func TestGoogleDriveReadRangeUnauthorizedInvalidatesAndRetriesOnce(t *testing.T) {
	fake := newFakeDrive()
	_, id := addPerfSong(fake)
	counts := &drivePerfRequests{}
	server := counts.wrap(fake, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "Bearer old-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		return false
	})
	defer server.Close()
	t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
	tokens := &rotatingTokenProvider{tokens: []string{"old-token", "new-token"}}
	provider := NewGoogleDriveProvider("root", tokens, server.Client())
	provider.SetRememberedObjectIDs(map[string]string{"media/song.mp3": id})

	reader, err := provider.ReadRange(context.Background(), "media/song.mp3", 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	tokens.mu.Lock()
	invalidated := tokens.invalidated
	tokens.mu.Unlock()
	if invalidated != 1 {
		t.Fatalf("invalidations %d, want 1", invalidated)
	}
	_, media, _ := counts.counts()
	if media != 2 {
		t.Fatalf("media requests %d, want 401 plus one retry", media)
	}
}

func TestOAuthConcurrentReadsAndProactiveRefreshRace(t *testing.T) {
	var refreshRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshRequests.Add(1)
		_, _ = io.WriteString(w, `{"access_token":"proactive-access","expires_in":3600,"scope":"openid email https://www.googleapis.com/auth/drive"}`)
	}))
	defer server.Close()
	creds := newMemoryCreds()
	expires := time.Now().Add(3 * time.Minute).UnixMilli()
	secret := oauthSecret{AccessToken: "old-access", RefreshToken: "refresh", AccessTokenExpiresAtMS: &expires}
	manager := newOAuthTokenManager(creds, "library", "client", nil, server.URL, server.Client(), secret)

	var wg sync.WaitGroup
	for worker := 0; worker < 24; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				token, err := manager.token(context.Background())
				if err != nil || token == "" {
					t.Errorf("token=%q err=%v", token, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if refreshRequests.Load() == 1 && !manager.refreshInflight.Load() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := refreshRequests.Load(); got != 1 {
		t.Fatalf("proactive refresh requests %d, want 1", got)
	}
	if manager.refreshInflight.Load() {
		t.Fatal("proactive refresh did not finish")
	}
	token, err := manager.token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if token != "proactive-access" {
		t.Fatalf("refreshed token %q", token)
	}
}

func TestNewRemoteHTTPClientTransportTune(t *testing.T) {
	client := newRemoteHTTPClient()
	if client.Timeout != 0 {
		t.Fatalf("client timeout %v, want none for streamed range bodies", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport %T", client.Transport)
	}
	if transport.MaxIdleConns != 64 || transport.MaxIdleConnsPerHost != 32 || transport.MaxConnsPerHost != 32 || transport.IdleConnTimeout != 90*time.Second || !transport.ForceAttemptHTTP2 || transport.TLSHandshakeTimeout != 10*time.Second || transport.ResponseHeaderTimeout != 20*time.Second {
		t.Fatalf("untuned transport %+v", transport)
	}
}
