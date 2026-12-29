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
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

func testLibraryXML(audioPath, protectedPath string) string {
	fileURL := func(p string) string {
		return (&url.URL{Scheme: "file", Path: filepath.ToSlash(p)}).String()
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
