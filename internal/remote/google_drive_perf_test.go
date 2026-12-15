package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type drivePerfRequests struct {
	mu             sync.Mutex
	metadata       int
	media          int
	list           int
	acceptEncoding []string
	ranges         []string
	listDelayNanos atomic.Int64
	activeLists    atomic.Int64
	maxActiveLists atomic.Int64
}

func (c *drivePerfRequests) setListDelay(delay time.Duration) {
	c.listDelayNanos.Store(int64(delay))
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
		if r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files" {
			active := c.activeLists.Add(1)
			defer c.activeLists.Add(-1)
			for {
				peak := c.maxActiveLists.Load()
				if active <= peak || c.maxActiveLists.CompareAndSwap(peak, active) {
					break
				}
			}
			if delay := time.Duration(c.listDelayNanos.Load()); delay != 0 {
				timer := time.NewTimer(delay)
				select {
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					return
				}
			}
			recorder := httptest.NewRecorder()
			fake.serveHTTP(recorder, r)
			if recorder.Code == http.StatusOK {
				var payload map[string]any
				if json.Unmarshal(recorder.Body.Bytes(), &payload) == nil {
					if files, ok := payload["files"].([]any); ok {
						fake.mu.Lock()
						for _, value := range files {
							file, _ := value.(map[string]any)
							id, _ := file["id"].(string)
							if source := fake.files[id]; source != nil {
								file["mimeType"] = source.mimeType
							}
						}
						fake.mu.Unlock()
					}
					_ = json.NewEncoder(w).Encode(payload)
					return
				}
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(recorder.Body.Bytes())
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

func TestGoogleDriveMediaIndexExportImportRoundTrip(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, id := addPerfSong(fake)
	provider.WarmMediaIndex(context.Background())
	entries := provider.ExportMediaIndex()
	entry, ok := entries["media/song.mp3"]
	if !ok || entry.ID != id || entry.Rev != "rev-"+id || entry.Size != int64(len("song-data")) {
		t.Fatalf("exported entry %+v ok=%v, want id %s", entry, ok, id)
	}

	restarted := NewGoogleDriveProvider("root", staticTokenProvider("token"), provider.client)
	restarted.ImportMediaIndex(entries)
	counts.reset()
	rev, size, ok := restarted.CachedStat("media/song.mp3")
	if !ok || rev != entry.Rev || size != entry.Size {
		t.Fatalf("imported cached stat rev=%q size=%d ok=%v", rev, size, ok)
	}
	reader, err := restarted.ReadRange(context.Background(), "media/song.mp3", 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	metadata, media, list := counts.counts()
	if metadata != 0 || list != 0 || media != 1 {
		t.Fatalf("post-import requests metadata=%d list=%d media=%d, want 0/0/1", metadata, list, media)
	}
}

func addPerfStems(fake *fakeDrive, count int) []string {
	stems := fake.addFolder("root", "stems", "2024-01-01T00:00:00.000Z")
	paths := make([]string, 0, count)
	for index := 0; index < count; index++ {
		hash := fmt.Sprintf("song%02d", index)
		folder := fake.addFolder(stems, hash, "2024-01-02T00:00:00.000Z")
		fake.addFile(folder, "vocals.ogg", []byte("stem-"+hash), "2024-01-03T00:00:00.000Z", "2024-01-03T00:00:00.000Z")
		paths = append(paths, "stems/"+hash+"/vocals.ogg")
	}
	return paths
}

func TestGoogleDriveWarmMediaIndexParallelStems(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, mediaID := addPerfSong(fake)
	stemPaths := addPerfStems(fake, 24)
	counts.setListDelay(20 * time.Millisecond)

	provider.WarmMediaIndex(context.Background())
	// Assert overlap directly: wall-clock limits flake on busy runners even when
	// the folder listings still run in parallel.
	if peak := counts.maxActiveLists.Load(); peak < 2 {
		t.Fatalf("warm index ran at most %d folder listing at a time, want parallel listings", peak)
	}
	if rev, _, ok := provider.CachedStat("media/song.mp3"); !ok || rev != "rev-"+mediaID {
		t.Fatalf("media cached stat rev=%q ok=%v", rev, ok)
	}
	for _, objectPath := range stemPaths {
		if _, _, ok := provider.CachedStat(objectPath); !ok {
			t.Fatalf("missing warmed cached stat for %s", objectPath)
		}
		if provider.RememberedObjectIDs()[objectPath] == "" {
			t.Fatalf("missing warmed object id for %s", objectPath)
		}
	}
}

func TestGoogleDriveWarmMediaIndexCancellation(t *testing.T) {
	fake, provider, counts := newPerfDriveProvider(t, nil)
	addPerfStems(fake, 24)
	counts.setListDelay(20 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		provider.WarmMediaIndex(ctx)
		close(done)
	}()
	time.Sleep(5 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("cancelled warm did not exit promptly")
	}
}

func waitForDriveIndex(t *testing.T, path string, wantID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			entries := map[string]DriveIndexEntry{}
			if json.Unmarshal(data, &entries) == nil && entries["media/song.mp3"].ID == wantID {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("drive index %s did not contain media/song.mp3 id %s", path, wantID)
}

type noWarmGoogleDriveProvider struct {
	*GoogleDriveProvider
}

func (p noWarmGoogleDriveProvider) WarmMediaIndex(context.Context) {}

func TestServiceRestoresDriveMediaIndexAcrossRestart(t *testing.T) {
	ctx := context.Background()
	fake, provider, counts := newPerfDriveProvider(t, nil)
	_, id := addPerfSong(fake)
	counts.setListDelay(20 * time.Millisecond)
	appData := t.TempDir()
	cfg, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	first, err := NewService(appData, cfg, newMemoryCreds())
	if err != nil {
		t.Fatal(err)
	}
	first.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, first, "drive-index-restart")
	if _, err := first.runtimeFor(ctx, lib); err != nil {
		t.Fatal(err)
	}
	indexPath := first.driveIndexPath(lib.ID)
	waitForDriveIndex(t, indexPath, id)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	restartedProvider := NewGoogleDriveProvider("root", staticTokenProvider("token"), provider.client)
	restartedConfig, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewService(appData, restartedConfig, newMemoryCreds())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.factory = func(context.Context, model.RegisteredLibrary) (Store, error) {
		return noWarmGoogleDriveProvider{restartedProvider}, nil
	}
	if _, err := second.runtimeFor(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := restartedProvider.CachedStat("media/song.mp3"); !ok {
		t.Fatal("restart did not import cached media metadata")
	}
	if got := restartedProvider.RememberedObjectIDs()["media/song.mp3"]; got != id {
		t.Fatalf("restart imported object id %q, want %q", got, id)
	}

	counts.reset()
	reader, err := second.OpenObject(ctx, "media/song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "song-data" {
		t.Fatalf("restarted media body %q", data)
	}
	metadata, media, list := counts.counts()
	if metadata != 0 || list != 0 || media == 0 {
		t.Fatalf("restarted open requests metadata=%d list=%d media=%d, want 0/0/>0", metadata, list, media)
	}
}
