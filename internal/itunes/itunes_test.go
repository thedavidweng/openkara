package itunes

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

func testLibraryXML(audioPath, protectedPath string) string {
	fileURL := func(p string) string {
		slash := filepath.ToSlash(p)
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		return (&url.URL{Scheme: "file", Host: "localhost", Path: slash}).String()
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>Tracks</key>
  <dict>
    <key>101</key>
    <dict>
      <key>Track ID</key><integer>101</integer>
      <key>Persistent ID</key><string>ABC101</string>
      <key>Name</key><string>Unencrypted Song</string>
      <key>Artist</key><string>Indie Artist</string>
      <key>Album</key><string>First Album</string>
      <key>Total Time</key><integer>210000</integer>
      <key>Year</key><integer>2024</integer>
      <key>Kind</key><string>Purchased AAC audio file</string>
      <key>Track Type</key><string>File</string>
      <key>Location</key><string>%s</string>
    </dict>
    <key>102</key>
    <dict>
      <key>Track ID</key><integer>102</integer>
      <key>Persistent ID</key><string>DRM102</string>
      <key>Name</key><string>Protected Old Track</string>
      <key>Artist</key><string>Label</string>
      <key>Kind</key><string>Protected AAC audio file</string>
      <key>Protected</key><true/>
      <key>Track Type</key><string>File</string>
      <key>Location</key><string>%s</string>
    </dict>
    <key>103</key>
    <dict>
      <key>Track ID</key><integer>103</integer>
      <key>Persistent ID</key><string>SUB103</string>
      <key>Name</key><string>Apple Music Sub Track</string>
      <key>Artist</key><string>Major</string>
      <key>Kind</key><string>Apple Music AAC audio file</string>
      <key>Apple Music</key><true/>
      <key>Track Type</key><string>File</string>
      <key>Location</key><string>%s</string>
    </dict>
  </dict>
  <key>Playlists</key>
  <array>
    <dict>
      <key>Name</key><string>Library</string>
      <key>Master</key><true/>
      <key>Playlist ID</key><integer>1</integer>
    </dict>
    <dict>
      <key>Name</key><string>Karaoke Favorites</string>
      <key>Playlist ID</key><integer>2</integer>
      <key>Playlist Persistent ID</key><string>PL2</string>
      <key>Playlist Items</key>
      <array>
        <dict><key>Track ID</key><integer>101</integer></dict>
        <dict><key>Track ID</key><integer>102</integer></dict>
      </array>
    </dict>
  </array>
</dict>
</plist>`, fileURL(audioPath), fileURL(protectedPath), fileURL(audioPath))
}

func TestLocalLibraryXMLFiltersDRMAndServesAudioAndSidecarLyrics(t *testing.T) {
	dir := t.TempDir()
	audioPath := filepath.Join(dir, "song.m4a")
	protectedPath := filepath.Join(dir, "protected.m4p")
	lrcPath := filepath.Join(dir, "song.lrc")
	if err := os.WriteFile(audioPath, []byte("plain-m4a-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protectedPath, []byte("drm-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lrcPath, []byte("[00:05.00]Hello karaoke"), 0o644); err != nil {
		t.Fatal(err)
	}
	xmlPath := filepath.Join(dir, "Library.xml")
	if err := os.WriteFile(xmlPath, []byte(testLibraryXML(audioPath, protectedPath)), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &xmlPath
	})

	src := New(Options{Config: cfg, Credentials: credentials.NewMemoryStore()})
	ctx := context.Background()

	var browse struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := src.Call(ctx, "liked_tracks", map[string]any{}, &browse); err != nil {
		t.Fatal(err)
	}
	if len(browse.Items) != 1 || browse.Items[0].ID != "local:ABC101" {
		t.Fatalf("expected only 1 unencrypted track, got %+v", browse.Items)
	}

	var playlists struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := src.Call(ctx, "playlists", map[string]any{}, &playlists); err != nil {
		t.Fatal(err)
	}
	if len(playlists.Items) != 2 || playlists.Items[1].Name != "Karaoke Favorites" {
		t.Fatalf("unexpected playlists: %+v", playlists.Items)
	}

	var lyrics struct {
		Lyrics *struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		} `json:"lyrics"`
	}
	if err := src.Call(ctx, "lyrics.get", map[string]any{"track_id": "local:ABC101"}, &lyrics); err != nil {
		t.Fatal(err)
	}
	if lyrics.Lyrics == nil || lyrics.Lyrics.Format != "lrc" || !strings.Contains(lyrics.Lyrics.Text, "Hello karaoke") {
		t.Fatalf("unexpected sidecar lyrics: %+v", lyrics.Lyrics)
	}

	var resolved struct {
		Kind  string `json:"kind"`
		Media *struct {
			Backend string `json:"backend"`
			Ref     string `json:"ref"`
		} `json:"media"`
	}
	if err := src.Call(ctx, "media.resolve", map[string]any{"track_id": "local:ABC101", "purpose": "preview"}, &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Kind != "media" || resolved.Media == nil || resolved.Media.Backend != BackendName || resolved.Media.Ref != "local:ABC101" {
		t.Fatalf("unexpected resolution: %+v", resolved)
	}

	obj, err := src.Open(ctx, nativemedia.OpenRequest{SourceID: SourceID, Backend: BackendName, Ref: resolved.Media.Ref, Purpose: "preview"})
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()
	data, err := io.ReadAll(obj)
	if err != nil || !bytes.Equal(data, []byte("plain-m4a-content")) {
		t.Fatalf("read local audio = (%q, %v)", data, err)
	}
}

func makeFakeDevJWT() string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	h := enc(map[string]any{"alg": "ES256"})
	p := enc(map[string]any{
		"iss":               "AMPWebPlay",
		"iat":               time.Now().Add(-time.Hour).Unix(),
		"exp":               time.Now().Add(24 * time.Hour).Unix(),
		"root_https_origin": []string{"apple.com"},
	})
	return h + "." + p + "." + strings.Repeat("a", 40)
}

func TestCloudUnencryptedHLSAndDRMRefusal(t *testing.T) {
	jwt := makeFakeDevJWT()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<html><script src="/assets/index-abc123.js"></script></html>`)
		case "/assets/index-abc123.js":
			fmt.Fprintf(w, `const tok = %q;`, jwt)
		case "/playback":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body["universalLibraryId"] {
			case "i.plainhls":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"songList": []any{map[string]any{
						"assets": []any{map[string]any{
							"flavor": "28:plain256",
							"URL":    server.URL + "/hls/plain.m3u8",
						}},
					}},
				})
			case "i.drm":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"songList": []any{map[string]any{
						"assets": []any{map[string]any{
							"flavor": "30:cbcp256",
							"URL":    server.URL + "/hls/drm.m3u8",
						}},
					}},
				})
			}
		case "/hls/plain.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4.0,\nseg1.m4s\n#EXTINF:4.0,\nseg2.m4s\n#EXT-X-ENDLIST\n")
		case "/hls/init.mp4":
			_, _ = w.Write([]byte("INIT"))
		case "/hls/seg1.m4s":
			_, _ = w.Write([]byte("SEG1"))
		case "/hls/seg2.m4s":
			_, _ = w.Write([]byte("SEG2"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	src := New(Options{
		HTTPClient:    server.Client(),
		AllowLoopback: true,
		WebBaseURL:    server.URL,
		APIBaseURL:    server.URL,
		AMPBaseURL:    server.URL,
		PlaybackURL:   server.URL + "/playback",
	})
	src.cloud = &cloudSession{Token: "user-token-value-1234567890", Storefront: "us", AccountID: "acc-1"}

	// Unencrypted multi-segment HLS streams cleanly as concatenated init + segments.
	obj, err := src.Open(context.Background(), nativemedia.OpenRequest{
		SourceID: SourceID,
		Backend:  BackendName,
		Ref:      "cloud:i.plainhls",
		Purpose:  "preview",
	})
	if err != nil {
		t.Fatalf("open unencrypted HLS: %v", err)
	}
	defer obj.Close()
	got, err := io.ReadAll(obj)
	if err != nil || string(got) != "INITSEG1SEG2" {
		t.Fatalf("concatenated HLS bytes = (%q, %v)", got, err)
	}

	// Encrypted FairPlay stream fails closed with no_play_rights refusal.
	_, err = src.Open(context.Background(), nativemedia.OpenRequest{
		SourceID: SourceID,
		Backend:  BackendName,
		Ref:      "cloud:i.drm",
		Purpose:  "preview",
	})
	var refusal *nativemedia.RefusalError
	if !errors.As(err, &refusal) || refusal.Reason != model.ImportRefusalNoPlayRights {
		t.Fatalf("expected no_play_rights refusal for DRM track, got %v", err)
	}
}

func TestLocalMediaFolderScanWorksWithoutXMLOrSignIn(t *testing.T) {
	mediaRoot := t.TempDir()
	albumDir := filepath.Join(mediaRoot, "Band Name", "Great Album")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "01 Anthem.m4a"), []byte("unencrypted-m4a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "02 Locked.m4p"), []byte("drm-m4p"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &mediaRoot
	})

	src := New(Options{Config: cfg, Credentials: credentials.NewMemoryStore()})
	var browse struct {
		Items []struct {
			ID      string   `json:"id"`
			Title   string   `json:"title"`
			Artists []string `json:"artists"`
			Album   string   `json:"album"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "liked_tracks", map[string]any{}, &browse); err != nil {
		t.Fatal(err)
	}
	if len(browse.Items) != 1 {
		t.Fatalf("expected 1 unencrypted scanned track, got %+v", browse.Items)
	}
	got := browse.Items[0]
	if got.Title != "01 Anthem" || len(got.Artists) != 1 || got.Artists[0] != "Band Name" || got.Album != "Great Album" {
		t.Fatalf("unexpected scanned metadata: %+v", got)
	}
}

func TestVerifyAppleTokenPreservesBase64PlusSign(t *testing.T) {
	const rawPlusToken = "AoTest+Token/With+PlusSigns=="
	var received string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<script src="/assets/index-test123.js"></script>`)
		case "/assets/index-test123.js":
			fmt.Fprintf(w, `const tok = %q;`, makeFakeDevJWT())
		case "/v1/me/storefront":
			received = r.Header.Get("Media-User-Token")
			if received != rawPlusToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"us","attributes":{"defaultLanguageTag":"en-US"}}]}`)
		case "/v1/me/social-profile":
			fmt.Fprint(w, `{"data":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := New(Options{
		Credentials:   credentials.NewMemoryStore(),
		HTTPClient:    srv.Client(),
		AllowLoopback: true,
		WebBaseURL:    srv.URL,
		APIBaseURL:    srv.URL,
		AMPBaseURL:    srv.URL,
	})
	sess, err := src.verifyAppleToken(context.Background(), rawPlusToken)
	if err != nil {
		t.Fatalf("verifyAppleToken failed with base64 '+' token: %v (received %q)", err, received)
	}
	if sess.Token != rawPlusToken || sess.Storefront != "us" {
		t.Fatalf("unexpected session: %+v", sess)
	}
}

func TestLocalArtworkFallsBackToITunesSearchForInstrumental(t *testing.T) {
	mediaRoot := t.TempDir()
	albumDir := filepath.Join(mediaRoot, "Michael Jackson", "Thriller")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "Thriller (instrumental).m4a"), []byte("not-a-tag"), 0o644); err != nil {
		t.Fatal(err)
	}

	var searchTerm string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searchTerm = r.URL.Query().Get("term")
			fmt.Fprintf(w, `{"results":[{"trackName":"Thriller","artistName":"Michael Jackson","artworkUrl100":"%s/cover/100x100bb.jpg"}]}`, srv.URL)
		case "/cover/600x600bb.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("fake-jpeg-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &mediaRoot
	})

	src := New(Options{
		Config:        cfg,
		Credentials:   credentials.NewMemoryStore(),
		HTTPClient:    srv.Client(),
		AllowLoopback: true,
		SearchBaseURL: srv.URL,
	})
	var browse struct {
		Items []struct {
			ID      string `json:"id"`
			Artwork *struct {
				URL string `json:"url"`
			} `json:"artwork"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "liked_tracks", map[string]any{}, &browse); err != nil {
		t.Fatal(err)
	}
	if len(browse.Items) != 1 || browse.Items[0].Artwork == nil {
		t.Fatalf("expected artwork descriptor, got %+v", browse.Items)
	}
	data, mime, err := src.LoadArtwork(context.Background(), browse.Items[0].Artwork.URL)
	if err != nil {
		t.Fatalf("LoadArtwork: %v", err)
	}
	if string(data) != "fake-jpeg-bytes" || mime != "image/jpeg" {
		t.Fatalf("got (%q, %q)", data, mime)
	}
	if searchTerm != "Michael Jackson Thriller" {
		t.Fatalf("expected stripped instrumental search term, got %q", searchTerm)
	}
}

func TestNativeCloudTracksWorkWithoutAppleMusicSubscription(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	emptyDir := t.TempDir()
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &emptyDir
	})

	calls := 0
	src := New(Options{
		Config:      cfg,
		Credentials: credentials.NewMemoryStore(),
		CloudTracksProvider: func(_ context.Context, forceRefresh bool) ([]NativeCloudTrack, error) {
			calls++
			return []NativeCloudTrack{
				{
					AccountID:   "acct-tr",
					AccountName: "user@example.com",
					Region:      "tr",
					CloudID:     12345,
					Title:       "Purchased Song",
					Artist:      "Test Artist",
					Album:       "Test Album",
					Year:        2024,
					DurationMS:  200000,
					Format:      "m4a",
				},
			}, nil
		},
		CloudTrackOpener: func(_ context.Context, accountID string, cloudID uint32, format string) (nativemedia.Object, error) {
			if accountID != "acct-tr" || cloudID != 12345 || format != "m4a" {
				return nil, errors.New("unexpected opener args")
			}
			return nativemedia.NewProgressiveReader(context.Background(), nativemedia.ProgressiveOptions{
				Meta: nativemedia.Meta{ContentType: "audio/mp4", FileExtension: "m4a", SizeBytes: 4},
			}, func(_ context.Context, write func([]byte) error) error {
				return write([]byte("M4A!"))
			})
		},
	})

	sess, err := src.Session(context.Background())
	if err != nil || !sess.SignedIn || sess.AccountID != "acct-tr" {
		t.Fatalf("expected signed-in session from native cloud library, got (%+v, %v)", sess, err)
	}

	var pls struct {
		Items []struct {
			ID         string `json:"id"`
			TrackCount int    `json:"track_count"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "playlists", map[string]any{}, &pls); err != nil {
		t.Fatal(err)
	}
	if len(pls.Items) != 1 || pls.Items[0].ID != "icloud:daap" || pls.Items[0].TrackCount != 1 {
		t.Fatalf("unexpected playlists: %+v", pls.Items)
	}

	var resolved struct {
		Kind  string `json:"kind"`
		Media struct {
			Backend string `json:"backend"`
			Ref     string `json:"ref"`
		} `json:"media"`
	}
	if err := src.Call(context.Background(), "media.resolve", map[string]any{"track_id": "daap:acct-tr:12345", "purpose": "preview"}, &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Kind != "media" || resolved.Media.Backend != BackendName || resolved.Media.Ref != "daap:acct-tr:12345" {
		t.Fatalf("unexpected resolve: %+v", resolved)
	}

	obj, err := src.Open(context.Background(), nativemedia.OpenRequest{SourceID: SourceID, Backend: BackendName, Ref: resolved.Media.Ref, Purpose: "preview"})
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()
	data, err := io.ReadAll(obj)
	if err != nil || string(data) != "M4A!" {
		t.Fatalf("got (%q, %v)", data, err)
	}

	if err := src.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Session(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls < 2 {
		t.Fatalf("expected Refresh to force reload, provider calls = %d", calls)
	}
}

func TestCloudPlaylistsAndHybridLocalSmartPlaylistResolution(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) { c.ITunesSourceEnabled = &enabled })

	src := New(Options{
		Config:      cfg,
		Credentials: credentials.NewMemoryStore(),
		CloudTracksProvider: func(context.Context, bool) ([]NativeCloudTrack, error) {
			return []NativeCloudTrack{
				{AccountID: "acc-1", AccountName: "demo@example.com", CloudID: 101, Title: "Uploaded Cut", Artist: "Indie", MatchStatus: 3},
				{AccountID: "acc-1", AccountName: "demo@example.com", CloudID: 102, Title: "Matched Hit", Artist: "Band", Album: "Album A", MatchStatus: 2},
			}, nil
		},
		CloudPlaylistsProvider: func(context.Context, bool) ([]NativeCloudPlaylist, error) {
			return []NativeCloudPlaylist{
				{AccountID: "acc-1", ContainerID: 2, Name: "Favourite Songs", SpecialKind: 52},
				{AccountID: "acc-1", ContainerID: 10, Name: "Karaoke"},
				{AccountID: "acc-1", ContainerID: 11, Name: "Empty Folder"},
			}, nil
		},
		CloudPlaylistTracksProvider: func(_ context.Context, _ string, containerID uint32) ([]uint32, error) {
			switch containerID {
			case 2:
				return []uint32{102}, nil
			case 10:
				return []uint32{101, 102}, nil
			default:
				return nil, nil
			}
		},
	})
	src.mu.Lock()
	src.local = &LocalLibrary{
		CloudItems: []LocalTrack{{ID: "cloud-ref-1", Title: "Matched Hit", Artist: "Band", Album: "Album A"}},
		Playlists: []LocalPlaylist{
			{ID: "smart-1", Name: "Instrumental", TrackIDs: []string{"cloud-ref-1"}},
			{ID: "dup-karaoke", Name: "Karaoke", TrackIDs: []string{"cloud-ref-1"}},
		},
	}
	src.localCloudIndex = map[string]LocalTrack{"cloud-ref-1": src.local.CloudItems[0]}
	src.localLoaded = time.Now()
	src.mu.Unlock()

	var pls struct {
		Items []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			TrackCount int    `json:"track_count"`
			Artwork    *struct {
				URL string `json:"url"`
			} `json:"artwork"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "playlists", map[string]any{}, &pls); err != nil {
		t.Fatal(err)
	}
	gotNames := map[string]int{}
	for _, p := range pls.Items {
		gotNames[p.Name] = p.TrackCount
	}
	if gotNames["iCloud Music Library"] != 2 || gotNames["Favourite Songs"] != 1 || gotNames["Karaoke"] != 2 || gotNames["Instrumental"] != 1 {
		t.Fatalf("unexpected merged playlists: %+v", pls.Items)
	}
	if _, hasEmpty := gotNames["Empty Folder"]; hasEmpty {
		t.Fatalf("empty folder playlist should be filtered out: %+v", pls.Items)
	}
	if pls.Items[0].Artwork == nil || !strings.Contains(pls.Items[0].Artwork.URL, "102") {
		t.Fatalf("expected Matched track 102 artwork on iCloud Music Library, got %+v", pls.Items[0].Artwork)
	}

	var smartTracks struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "playlist.tracks", map[string]any{"playlist_id": "local:pl:smart-1"}, &smartTracks); err != nil {
		t.Fatal(err)
	}
	if len(smartTracks.Items) != 1 || smartTracks.Items[0].ID != "daap:acc-1:102" {
		t.Fatalf("unexpected smart playlist resolved tracks: %+v", smartTracks.Items)
	}

	var daapTracks struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "playlist.tracks", map[string]any{"playlist_id": "daap:pl:acc-1:10"}, &daapTracks); err != nil {
		t.Fatal(err)
	}
	if len(daapTracks.Items) != 2 {
		t.Fatalf("unexpected daap playlist tracks: %+v", daapTracks.Items)
	}
}

func TestDAAPTrackPrefersLocalUnencryptedFile(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) { c.ITunesSourceEnabled = &enabled })

	audioDir := t.TempDir()
	localPath := filepath.Join(audioDir, "matched.m4a")
	if err := os.WriteFile(localPath, []byte("plain-m4a-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	cloudOpened := false
	src := New(Options{
		Config:      cfg,
		Credentials: credentials.NewMemoryStore(),
		CloudTracksProvider: func(context.Context, bool) ([]NativeCloudTrack, error) {
			return []NativeCloudTrack{
				{AccountID: "acc-1", CloudID: 55, Title: "Matched Hit", Artist: "Band", Album: "Album A", Format: "m4a", MatchStatus: 2},
			}, nil
		},
		CloudTrackOpener: func(context.Context, string, uint32, string) (nativemedia.Object, error) {
			cloudOpened = true
			return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "protected")
		},
	})
	localTrack := LocalTrack{
		ID:        "loc-1",
		Title:     "Matched Hit",
		Artist:    "Band",
		Album:     "Album A",
		FilePath:  localPath,
		Extension: "m4a",
		SizeBytes: 14,
	}
	src.mu.Lock()
	src.local = &LocalLibrary{Tracks: []LocalTrack{localTrack}}
	src.localIndex = map[string]LocalTrack{"loc-1": localTrack}
	src.localByFullMeta = map[string]LocalTrack{trackFullMetaKey(localTrack.Title, localTrack.Artist, localTrack.Album): localTrack}
	src.localByTitleArt = map[string]LocalTrack{trackTitleArtKey(localTrack.Title, localTrack.Artist): localTrack}
	src.localLoaded = time.Now()
	src.mu.Unlock()

	var resolved struct {
		Kind  string `json:"kind"`
		Media struct {
			Ref string `json:"ref"`
		} `json:"media"`
	}
	if err := src.Call(context.Background(), "media.resolve", map[string]any{
		"track_id": "daap:acc-1:55",
		"purpose":  "preview",
	}, &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Kind != "media" || resolved.Media.Ref != "local:loc-1" {
		t.Fatalf("expected local ref override, got %+v", resolved)
	}

	obj, err := src.Open(context.Background(), nativemedia.OpenRequest{
		Backend: BackendName,
		Ref:     "daap:acc-1:55",
		Purpose: "preview",
	})
	if err != nil {
		t.Fatalf("Open daap with local match: %v", err)
	}
	_ = obj.Close()
	if cloudOpened {
		t.Fatal("expected local unencrypted file to be opened instead of cloud opener")
	}
}

func TestDistinctSameNamePlaylistsAndTransientDAAPFailureRetry(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) { c.ITunesSourceEnabled = &enabled })

	attempts := 0
	src := New(Options{
		Config:      cfg,
		Credentials: credentials.NewMemoryStore(),
		CloudTracksProvider: func(context.Context, bool) ([]NativeCloudTrack, error) {
			return []NativeCloudTrack{
				{AccountID: "acc-1", CloudID: 1, Title: "Song One", Artist: "Artist"},
			}, nil
		},
		CloudPlaylistsProvider: func(context.Context, bool) ([]NativeCloudPlaylist, error) {
			return []NativeCloudPlaylist{
				{AccountID: "acc-1", ContainerID: 7, Name: "Cloud Mix"},
			}, nil
		},
		CloudPlaylistTracksProvider: func(context.Context, string, uint32) ([]uint32, error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("transient error")
			}
			return []uint32{1}, nil
		},
	})
	src.mu.Lock()
	src.local = &LocalLibrary{
		Tracks: []LocalTrack{{ID: "t1", Title: "Local Song", Artist: "Artist", Extension: "m4a"}},
		Playlists: []LocalPlaylist{
			{ID: "A", Name: "Mix", TrackIDs: []string{"t1"}},
			{ID: "B", Name: "Mix", TrackIDs: []string{"t1"}},
		},
	}
	src.localIndex = map[string]LocalTrack{"t1": src.local.Tracks[0]}
	src.localLoaded = time.Now()
	src.mu.Unlock()

	var first, second struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "playlists", map[string]any{}, &first); err != nil {
		t.Fatal(err)
	}
	mixCount := 0
	for _, it := range first.Items {
		if it.Name == "Mix" {
			mixCount++
		}
	}
	if mixCount != 2 {
		t.Fatalf("expected both distinct local playlists named Mix to be kept, got %+v", first.Items)
	}
	if err := src.Call(context.Background(), "playlists", map[string]any{}, &second); err != nil {
		t.Fatal(err)
	}
	foundRecovered := false
	for _, it := range second.Items {
		if it.ID == "daap:pl:acc-1:7" {
			foundRecovered = true
		}
	}
	if !foundRecovered || attempts < 2 {
		t.Fatalf("expected transient DAAP playlist failure to retry and recover, attempts=%d items=%+v", attempts, second.Items)
	}
}

func TestRefreshForcesBothTracksAndPlaylists(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) { c.ITunesSourceEnabled = &enabled })

	var trackForce, playlistForce bool
	src := New(Options{
		Config:      cfg,
		Credentials: credentials.NewMemoryStore(),
		CloudTracksProvider: func(_ context.Context, force bool) ([]NativeCloudTrack, error) {
			if force {
				trackForce = true
			}
			return []NativeCloudTrack{{AccountID: "acc-1", CloudID: 1, Title: "Song", Artist: "Artist"}}, nil
		},
		CloudPlaylistsProvider: func(_ context.Context, force bool) ([]NativeCloudPlaylist, error) {
			if force {
				playlistForce = true
			}
			return []NativeCloudPlaylist{{AccountID: "acc-1", ContainerID: 5, Name: "List"}}, nil
		},
		CloudPlaylistTracksProvider: func(context.Context, string, uint32) ([]uint32, error) {
			return []uint32{1}, nil
		},
	})
	src.mu.Lock()
	src.local = &LocalLibrary{}
	src.localLoaded = time.Now()
	src.mu.Unlock()

	var out map[string]any
	if err := src.Call(context.Background(), "playlists", map[string]any{}, &out); err != nil {
		t.Fatal(err)
	}
	if err := src.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.local = &LocalLibrary{}
	src.localLoaded = time.Now()
	src.mu.Unlock()
	if err := src.Call(context.Background(), "playlists", map[string]any{}, &out); err != nil {
		t.Fatal(err)
	}
	if !trackForce || !playlistForce {
		t.Fatalf("expected Refresh to force both tracks and playlists: trackForce=%v playlistForce=%v", trackForce, playlistForce)
	}
}

func TestDAAPAlbumArtworkDeduplicationAndCacheSharing(t *testing.T) {
	var searchCalls atomic.Int32
	var firstEntity atomic.Value
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			if searchCalls.Add(1) == 1 {
				firstEntity.Store(r.URL.Query().Get("entity"))
			}
			fmt.Fprintf(w, `{"results":[{"collectionName":"Midnight Album","artistName":"Synth Band","artworkUrl100":"%s/art/100x100bb.jpg"}]}`, srv.URL)
		case "/art/600x600bb.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("shared-album-jpeg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	emptyDir := t.TempDir()
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &emptyDir
	})

	src := New(Options{
		Config:        cfg,
		Credentials:   credentials.NewMemoryStore(),
		HTTPClient:    srv.Client(),
		AllowLoopback: true,
		SearchBaseURL: srv.URL,
		SearchLimiter: rate.NewLimiter(rate.Inf, 1),
		CloudTracksProvider: func(context.Context, bool) ([]NativeCloudTrack, error) {
			return []NativeCloudTrack{
				{AccountID: "acc-1", CloudID: 1, Title: "Track One", Artist: "Synth Band", Album: "Midnight Album"},
				{AccountID: "acc-1", CloudID: 2, Title: "Track Two", Artist: "  synth band ", Album: "MIDNIGHT ALBUM"},
				{AccountID: "acc-1", CloudID: 3, Title: "No Album Single", Artist: "Synth Band", Album: ""},
				{AccountID: "acc-1", CloudID: 4, Title: "Slash Track", Artist: "AC/DC", Album: "Back / Black"},
			}, nil
		},
	})

	var browse struct {
		Items []struct {
			ID      string `json:"id"`
			Artwork *struct {
				URL string `json:"url"`
			} `json:"artwork"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "liked_tracks", map[string]any{}, &browse); err != nil {
		t.Fatal(err)
	}
	if len(browse.Items) != 4 {
		t.Fatalf("expected 4 tracks, got %d", len(browse.Items))
	}
	u1 := browse.Items[0].Artwork.URL
	u2 := browse.Items[1].Artwork.URL
	u3 := browse.Items[2].Artwork.URL
	u4 := browse.Items[3].Artwork.URL

	if !strings.HasPrefix(u1, albumArtworkPref) {
		t.Fatalf("expected album-keyed URL for track 1, got %q", u1)
	}
	if u1 != u2 {
		t.Fatalf("expected tracks on same album to share artwork URL: %q != %q", u1, u2)
	}
	if !strings.HasPrefix(u3, daapArtworkPref) {
		t.Fatalf("expected track-keyed daap URL when album is missing, got %q", u3)
	}
	if !strings.HasPrefix(u4, albumArtworkPref) {
		t.Fatalf("expected album-keyed URL for slash artist/album, got %q", u4)
	}

	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:          filepath.Join(t.TempDir(), "host"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.RegisterBuiltin(src); err != nil {
		t.Fatal(err)
	}
	svc, err := catalog.New(catalog.Options{
		DataRoot:          t.TempDir(),
		Source:            host,
		Host:              host,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	listing, err := svc.Browse(context.Background(), SourceID, nil)
	if err != nil {
		t.Fatalf("catalog.Browse: %v", err)
	}
	if len(listing.Tracks) < 2 || listing.Tracks[0].CoverURL == nil || listing.Tracks[1].CoverURL == nil {
		t.Fatalf("expected registered CoverURLs, got %+v", listing.Tracks)
	}
	if *listing.Tracks[0].CoverURL != *listing.Tracks[1].CoverURL {
		t.Fatalf("expected same openkara-artwork:// key for same album: %q != %q", *listing.Tracks[0].CoverURL, *listing.Tracks[1].CoverURL)
	}

	data1, err := svc.Artwork(context.Background(), *listing.Tracks[0].CoverURL)
	if err != nil || string(data1) != "shared-album-jpeg" {
		t.Fatalf("Artwork(track 1) = (%q, %v)", data1, err)
	}
	data2, err := svc.Artwork(context.Background(), *listing.Tracks[1].CoverURL)
	if err != nil || string(data2) != "shared-album-jpeg" {
		t.Fatalf("Artwork(track 2) = (%q, %v)", data2, err)
	}
	if got := searchCalls.Load(); got != 1 {
		t.Fatalf("expected 1 search lookup for shared album, got %d", got)
	}
	if got, _ := firstEntity.Load().(string); got != "album" {
		t.Fatalf("expected album entity to be queried first, got %q", got)
	}
}

func TestLocalArtworkConcurrentSingleflightAndRefresh(t *testing.T) {
	mediaRoot := t.TempDir()
	albumDir := filepath.Join(mediaRoot, "Daft Punk", "Discovery")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const trackCount = 8
	for i := range trackCount {
		name := fmt.Sprintf("%02d Track %d.m4a", i+1, i+1)
		if err := os.WriteFile(filepath.Join(albumDir, name), []byte("no-embedded-art"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var searchCalls atomic.Int32
	searchStarted := make(chan struct{}, 1)
	releaseSearch := make(chan struct{})
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			if searchCalls.Add(1) == 1 {
				select {
				case searchStarted <- struct{}{}:
				default:
				}
				<-releaseSearch
			}
			fmt.Fprintf(w, `{"results":[{"collectionName":"Discovery","artistName":"Daft Punk","artworkUrl100":"%s/art/100x100bb.jpg"}]}`, srv.URL)
		case "/art/600x600bb.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("discovery-cover"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &mediaRoot
	})

	src := New(Options{
		Config:        cfg,
		Credentials:   credentials.NewMemoryStore(),
		HTTPClient:    srv.Client(),
		AllowLoopback: true,
		SearchBaseURL: srv.URL,
		SearchLimiter: rate.NewLimiter(rate.Inf, 1),
	})

	var browse struct {
		Items []struct {
			Artwork *struct {
				URL string `json:"url"`
			} `json:"artwork"`
		} `json:"items"`
	}
	if err := src.Call(context.Background(), "liked_tracks", map[string]any{}, &browse); err != nil {
		t.Fatal(err)
	}
	if len(browse.Items) != trackCount {
		t.Fatalf("expected %d local tracks, got %d", trackCount, len(browse.Items))
	}
	for _, it := range browse.Items {
		if it.Artwork == nil || !strings.HasPrefix(it.Artwork.URL, localArtworkPref) {
			t.Fatalf("expected local track-keyed artwork URL, got %+v", it.Artwork)
		}
	}

	var wg sync.WaitGroup
	errs := make(chan error, trackCount)
	for _, it := range browse.Items {
		u := it.Artwork.URL
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, _, loadErr := src.LoadArtwork(context.Background(), u)
			if loadErr != nil {
				errs <- loadErr
				return
			}
			if string(data) != "discovery-cover" {
				errs <- fmt.Errorf("unexpected artwork bytes %q", data)
			}
		}()
	}

	select {
	case <-searchStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first search request")
	}
	// Give sibling goroutines time to join the in-flight singleflight call.
	time.Sleep(30 * time.Millisecond)
	close(releaseSearch)
	wg.Wait()
	close(errs)
	for loadErr := range errs {
		t.Fatalf("concurrent LoadArtwork error: %v", loadErr)
	}
	if got := searchCalls.Load(); got != 1 {
		t.Fatalf("expected concurrent local album lookups to collapse into 1 search call, got %d", got)
	}

	// Refresh must clear the in-memory album URL cache so a subsequent lookup queries again.
	if err := src.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := src.LoadArtwork(context.Background(), browse.Items[0].Artwork.URL); err != nil {
		t.Fatalf("LoadArtwork after Refresh: %v", err)
	}
	if got := searchCalls.Load(); got != 2 {
		t.Fatalf("expected search call after Refresh, got %d", got)
	}
}

func TestArtworkTransientErrorsAbortAndRecover(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			var failMode atomic.Bool
			failMode.Store(true)
			var searchCalls atomic.Int32

			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/search":
					searchCalls.Add(1)
					if failMode.Load() {
						http.Error(w, "rate limited", status)
						return
					}
					fmt.Fprintf(w, `{"results":[{"collectionName":"范特西","artistName":"周杰倫","artworkUrl100":"%s/art/100x100bb.jpg"}]}`, srv.URL)
				case "/art/600x600bb.jpg":
					w.Header().Set("Content-Type", "image/jpeg")
					_, _ = w.Write([]byte("jay-cover"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			src := New(Options{
				Credentials:   credentials.NewMemoryStore(),
				HTTPClient:    srv.Client(),
				AllowLoopback: true,
				SearchBaseURL: srv.URL,
				SearchLimiter: rate.NewLimiter(rate.Inf, 1),
			})

			artURL := albumArtworkResource("周杰倫", "范特西")["url"].(string)
			if _, _, err := src.LoadArtwork(context.Background(), artURL); err == nil {
				t.Fatalf("expected transient error on HTTP %d", status)
			}
			// Han metadata has 3 storefronts (tw, cn, ""); transient error must abort on the very first request.
			if got := searchCalls.Load(); got != 1 {
				t.Fatalf("expected transient HTTP %d to abort remaining storefronts after 1 request, got %d", status, got)
			}
			src.mu.Lock()
			missCount := len(src.artworkMiss)
			src.mu.Unlock()
			if missCount != 0 {
				t.Fatalf("transient HTTP %d poisoned artworkMiss (%d entries)", status, missCount)
			}

			// Recover server to HTTP 200 and verify subsequent call succeeds.
			failMode.Store(false)
			data, mime, err := src.LoadArtwork(context.Background(), artURL)
			if err != nil {
				t.Fatalf("expected recovery after HTTP %d, got error: %v", status, err)
			}
			if string(data) != "jay-cover" || mime != "image/jpeg" {
				t.Fatalf("unexpected recovered artwork: (%q, %q)", data, mime)
			}
		})
	}

	t.Run("definitive_empty_records_miss", func(t *testing.T) {
		var searchCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			searchCalls.Add(1)
			fmt.Fprint(w, `{"results":[]}`)
		}))
		defer srv.Close()

		src := New(Options{
			Credentials:   credentials.NewMemoryStore(),
			HTTPClient:    srv.Client(),
			AllowLoopback: true,
			SearchBaseURL: srv.URL,
			SearchLimiter: rate.NewLimiter(rate.Inf, 1),
		})
		artURL := albumArtworkResource("Unknown Artist", "Missing Album")["url"].(string)
		if _, _, err := src.LoadArtwork(context.Background(), artURL); err == nil {
			t.Fatal("expected error for definitive empty search result")
		}
		firstCalls := searchCalls.Load()
		if firstCalls == 0 {
			t.Fatal("expected search call for uncached album")
		}
		if _, _, err := src.LoadArtwork(context.Background(), artURL); err == nil {
			t.Fatal("expected cached miss error on second call")
		}
		if got := searchCalls.Load(); got != firstCalls {
			t.Fatalf("definitive empty miss was not cached: calls went from %d to %d", firstCalls, got)
		}
	})
}

func TestArtworkSearchRateLimiterPacing(t *testing.T) {
	defaultSrc := New(Options{Credentials: credentials.NewMemoryStore()})
	if defaultSrc.searchLimiter == nil {
		t.Fatal("expected default searchLimiter to be configured")
	}
	if got := defaultSrc.searchLimiter.Burst(); got != 1 {
		t.Fatalf("default searchLimiter burst = %d, want 1 (zero bursts)", got)
	}
	maxRate := rate.Every(3 * time.Second)
	if got := defaultSrc.searchLimiter.Limit(); got > maxRate {
		t.Fatalf("default searchLimiter rate = %v, want <= %v (~20 req/min)", got, maxRate)
	}

	const spacing = 25 * time.Millisecond
	var mu sync.Mutex
	var timestamps []time.Time
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			mu.Lock()
			timestamps = append(timestamps, time.Now())
			mu.Unlock()
			album := r.URL.Query().Get("term")
			fmt.Fprintf(w, `{"results":[{"collectionName":%q,"artistName":"Artist","artworkUrl100":"%s/art/100x100bb.jpg"}]}`, strings.TrimPrefix(album, "Artist "), srv.URL)
		case "/art/600x600bb.jpg":
			_, _ = w.Write([]byte("img"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := New(Options{
		Credentials:   credentials.NewMemoryStore(),
		HTTPClient:    srv.Client(),
		AllowLoopback: true,
		SearchBaseURL: srv.URL,
		SearchLimiter: rate.NewLimiter(rate.Every(spacing), 1),
	})

	var wg sync.WaitGroup
	for i := range 3 {
		u := albumArtworkResource("Artist", fmt.Sprintf("Album %d", i))["url"].(string)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = src.LoadArtwork(context.Background(), u)
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(timestamps) != 3 {
		t.Fatalf("expected 3 search requests, got %d", len(timestamps))
	}
	totalSpan := timestamps[2].Sub(timestamps[0])
	if totalSpan < spacing {
		t.Fatalf("expected requests to be paced without bursting: span=%v spacing=%v", totalSpan, spacing)
	}
}

func TestArtworkAlbumDeduplicationRequestCount100Tracks(t *testing.T) {
	const (
		totalTracks    = 100
		distinctAlbums = 10
	)
	var searchCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searchCalls.Add(1)
			term := r.URL.Query().Get("term")
			parts := strings.SplitN(term, " ", 2)
			artist, album := parts[0], term
			if len(parts) == 2 {
				album = parts[1]
			}
			fmt.Fprintf(w, `{"results":[{"collectionName":%q,"artistName":%q,"artworkUrl100":"%s/art/100x100bb.jpg"}]}`, album, artist, srv.URL)
		case "/art/600x600bb.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("album-art-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	emptyDir := t.TempDir()
	_ = cfg.Update(func(c *config.AppConfig) {
		c.ITunesSourceEnabled = &enabled
		c.ITunesLibraryPath = &emptyDir
	})

	tracks := make([]NativeCloudTrack, totalTracks)
	for i := range totalTracks {
		albumIdx := i % distinctAlbums
		tracks[i] = NativeCloudTrack{
			AccountID: "acc-1",
			CloudID:   uint32(1000 + i),
			Title:     fmt.Sprintf("歌曲 %d", i),
			Artist:    fmt.Sprintf("歌手%d", albumIdx),
			Album:     fmt.Sprintf("專輯%d", albumIdx),
		}
	}

	src := New(Options{
		Config:        cfg,
		Credentials:   credentials.NewMemoryStore(),
		HTTPClient:    srv.Client(),
		AllowLoopback: true,
		SearchBaseURL: srv.URL,
		SearchLimiter: rate.NewLimiter(rate.Inf, 1),
		CloudTracksProvider: func(context.Context, bool) ([]NativeCloudTrack, error) {
			return tracks, nil
		},
	})

	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:          filepath.Join(t.TempDir(), "host"),
		Credentials:       credentials.NewMemoryStore(),
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.RegisterBuiltin(src); err != nil {
		t.Fatal(err)
	}
	svc, err := catalog.New(catalog.Options{
		DataRoot:          t.TempDir(),
		Source:            host,
		Host:              host,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	listing, err := svc.Browse(context.Background(), SourceID, nil)
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(listing.Tracks) != totalTracks {
		t.Fatalf("expected %d tracks, got %d", totalTracks, len(listing.Tracks))
	}

	uniqueKeys := map[string]struct{}{}
	for _, tr := range listing.Tracks {
		if tr.CoverURL == nil {
			t.Fatalf("missing CoverURL for track %s", tr.RemoteTrackID)
		}
		uniqueKeys[*tr.CoverURL] = struct{}{}
		data, err := svc.Artwork(context.Background(), *tr.CoverURL)
		if err != nil || string(data) != "album-art-bytes" {
			t.Fatalf("Artwork(%s) = (%q, %v)", tr.RemoteTrackID, data, err)
		}
	}

	if len(uniqueKeys) != distinctAlbums {
		t.Fatalf("expected %d unique openkara-artwork:// keys for %d tracks across %d albums, got %d", distinctAlbums, totalTracks, distinctAlbums, len(uniqueKeys))
	}
	if got := int(searchCalls.Load()); got != distinctAlbums {
		t.Fatalf("expected %d search requests (baseline per-track would be >= %d), got %d", distinctAlbums, totalTracks, got)
	}
}
