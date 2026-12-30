package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

type v25MockSource struct {
	mu              sync.Mutex
	allowedBackends map[string]map[string]bool
	registry        *nativemedia.Registry
	lyricsParams    map[string]any
	resolveParams   map[string]any
	events          chan []model.PlaybackEvent
	mediaResp       string
	trackResp       string
}

func (m *v25MockSource) SourceAllowsNativeBackend(sourceID, backend string) bool {
	return m.allowedBackends[sourceID][backend]
}

func (m *v25MockSource) OpenNativeMedia(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error) {
	if !m.SourceAllowsNativeBackend(req.SourceID, req.Backend) {
		return nil, errors.New("backend not allowed")
	}
	return m.registry.Open(ctx, req)
}

func (m *v25MockSource) CallSource(_ context.Context, _, method string, params, out any) error {
	raw, _ := json.Marshal(params)
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	m.mu.Lock()
	switch method {
	case "search":
		resp := m.trackResp
		m.mu.Unlock()
		return json.Unmarshal([]byte(resp), out)
	case "tracks.get":
		resp := m.trackResp
		m.mu.Unlock()
		return json.Unmarshal([]byte(resp), out)
	case "media.resolve":
		m.resolveParams = p
		resp := m.mediaResp
		m.mu.Unlock()
		return json.Unmarshal([]byte(resp), out)
	case "lyrics.get":
		m.lyricsParams = p
		m.mu.Unlock()
		return json.Unmarshal([]byte(`{"lyrics":{"format":"lrc","text":"[00:01.00]hello"}}`), out)
	case "playback.events":
		m.mu.Unlock()
		var body struct {
			Events []model.PlaybackEvent `json:"events"`
		}
		_ = json.Unmarshal(raw, &body)
		if m.events != nil {
			m.events <- body.Events
		}
		return json.Unmarshal([]byte(`{}`), out)
	default:
		m.mu.Unlock()
		return errors.New("unexpected method " + method)
	}
}

type bytesNativeBackend struct {
	name    string
	payload []byte
	meta    nativemedia.Meta
	err     error
}

func (b bytesNativeBackend) Name() string { return b.name }
func (b bytesNativeBackend) Open(ctx context.Context, _ nativemedia.OpenRequest) (nativemedia.Object, error) {
	if b.err != nil {
		return nil, b.err
	}
	return nativemedia.NewProgressiveReader(ctx, nativemedia.ProgressiveOptions{
		MemoryOnly: true,
		Meta:       b.meta,
	}, func(_ context.Context, write func([]byte) error) error {
		return write(b.payload)
	})
}

type recordingImporter struct {
	mu      sync.Mutex
	paths   []string
	content [][]byte
}

func (r *recordingImporter) ImportSongs(_ context.Context, paths []string, _ model.ImportSongsOptions) (model.ImportSongsResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var imported []model.Song
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return model.ImportSongsResult{}, err
		}
		r.paths = append(r.paths, p)
		r.content = append(r.content, data)
		imported = append(imported, model.Song{Hash: "imported-" + filepath.Base(p)})
	}
	return model.ImportSongsResult{Imported: imported}, nil
}

func (r *recordingImporter) ListSongs(context.Context) ([]model.Song, error) { return nil, nil }

func TestTrackIdentitiesExtensionsAndNativeMediaRoundTrip(t *testing.T) {
	reg := nativemedia.NewRegistry()
	if err := reg.Register(bytesNativeBackend{
		name:    "fixture",
		payload: []byte("fake-m4a-bytes"),
		meta:    nativemedia.Meta{ContentType: "audio/mp4", FileExtension: "m4a", Codec: "aac", Quality: "high", SizeBytes: 14},
	}); err != nil {
		t.Fatal(err)
	}
	src := &v25MockSource{
		allowedBackends: map[string]map[string]bool{"applemusic": {"fixture": true}},
		registry:        reg,
		trackResp: `{"items":[{
			"id":"jp-i.lib123",
			"account_id":"dsid-42",
			"title":"Song",
			"artists":["Artist"],
			"duration_ms":180000,
			"identities":[
				{"kind":"library","value":"i.lib123","account_id":"dsid-42"},
				{"kind":"catalog","value":"1440857781","storefront":"jp"},
				{"kind":"isrc","value":"JP-AA0-24-00001"}
			],
			"extensions":{"org.openkara.applemusic":{"cloud_status":"matched"}}
		}]}`,
		mediaResp: `{"kind":"media","media":{"backend":"fixture","ref":"lib:i.lib123","codec":"aac","quality":"high","file_extension":"m4a","content_type":"audio/mp4"}}`,
	}
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lang := "ja"
	_ = cfg.Update(func(c *config.AppConfig) { c.Language = &lang })
	importer := &recordingImporter{}

	svc, err := New(Options{DataRoot: t.TempDir(), Source: src, NativeMedia: src, Config: cfg, Library: importer})
	if err != nil {
		t.Fatal(err)
	}

	listing, err := svc.Search(context.Background(), "applemusic", "Song", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Tracks) != 1 {
		t.Fatalf("tracks = %d", len(listing.Tracks))
	}
	tr := listing.Tracks[0]
	if tr.RemoteTrackID != "jp-i.lib123" || tr.AccountID == nil || *tr.AccountID != "dsid-42" {
		t.Fatalf("track identity not preserved: %+v", tr)
	}
	if tr.ISRC == nil || *tr.ISRC != "JPAA02400001" {
		t.Fatalf("ISRC not extracted from identities: %+v", tr.ISRC)
	}
	if len(tr.Identities) != 3 || string(tr.Extensions["org.openkara.applemusic"]) != `{"cloud_status":"matched"}` {
		t.Fatalf("identities/extensions lost: %+v %+v", tr.Identities, tr.Extensions)
	}

	preview, err := svc.Preview(context.Background(), "applemusic", "jp-i.lib123")
	if err != nil {
		t.Fatal(err)
	}
	if preview.StreamURL != "" || preview.Native == nil || preview.Native.Backend != "fixture" || preview.Native.Ref != "lib:i.lib123" {
		t.Fatalf("unexpected native preview: %+v", preview)
	}
	if preview.AccountID != "dsid-42" || preview.Native.AccountID == nil || *preview.Native.AccountID != "dsid-42" {
		t.Fatalf("account_id not propagated to preview: %+v", preview)
	}
	if string(preview.Extensions["org.openkara.applemusic"]) != `{"cloud_status":"matched"}` {
		t.Fatalf("extensions not round-tripped to preview: %+v", preview.Extensions)
	}
	if src.resolveParams["quality"] != "high" {
		t.Fatalf("media.resolve quality = %v, want high", src.resolveParams["quality"])
	}

	// Verify native media import copies exact bytes.
	job := &importJob{sourceID: "applemusic", states: map[string]model.StreamingImportTrackState{}, ctx: context.Background()}
	fetched := svc.fetchImportTrack(context.Background(), job, tr, false)
	if fetched.err != nil || fetched.refusal != nil {
		t.Fatalf("native import fetch failed: err=%v refusal=%+v", fetched.err, fetched.refusal)
	}
	defer os.Remove(fetched.path)
	data, err := os.ReadFile(fetched.path)
	if err != nil || !bytes.Equal(data, []byte("fake-m4a-bytes")) {
		t.Fatalf("downloaded native bytes = (%q, %v)", data, err)
	}

	// Verify lyrics preferences carry configured language and script.
	if _, err := svc.LyricsWithPreferences(context.Background(), "applemusic", "jp-i.lib123", LyricsPreferences{Language: "ja-JP", Script: "Latn"}); err != nil {
		t.Fatal(err)
	}
	if src.lyricsParams["language"] != "ja-JP" || src.lyricsParams["script"] != "Latn" {
		t.Fatalf("lyrics.get preferences = %+v", src.lyricsParams)
	}
}

func TestMediaResolveRejectsBothURLAndNativeOrUndeclaredBackend(t *testing.T) {
	reg := nativemedia.NewRegistry()
	_ = reg.Register(bytesNativeBackend{name: "fixture", payload: []byte("ok")})
	src := &v25MockSource{
		allowedBackends: map[string]map[string]bool{},
		registry:        reg,
		trackResp:       `{"items":[{"id":"t1","title":"Song","artists":["A"]}]}`,
	}
	svc, err := New(Options{DataRoot: t.TempDir(), Source: src, NativeMedia: src, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}

	src.mediaResp = `{"kind":"media","media":{"url":"https://example.com/a.m4a","backend":"fixture","ref":"t1"}}`
	if _, err := svc.Preview(context.Background(), "s1", "t1"); err == nil {
		t.Fatal("expected error when both url and native backend are set")
	}

	src.mediaResp = `{"kind":"media","media":{"backend":"fixture","ref":"t1"}}`
	if _, err := svc.Preview(context.Background(), "s1", "t1"); err == nil {
		t.Fatal("expected error when source did not declare native_media:fixture")
	}

	src.allowedBackends["s1"] = map[string]bool{"fixture": true}
	src.mediaResp = `{"kind":"media","media":{"backend":"fixture","ref":"t1","codec":"he-aac"}}`
	if _, err := svc.Preview(context.Background(), "s1", "t1"); err == nil {
		t.Fatal("expected unsupported codec he-aac to fail closed")
	}
}

func TestOrderedPlaybackEventsAndPrivacySetting(t *testing.T) {
	eventsCh := make(chan []model.PlaybackEvent, 4)
	src := &v25MockSource{events: eventsCh}
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Options{DataRoot: t.TempDir(), Source: src, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}

	svc.RecordPlaybackEvent("applemusic", model.PlaybackEvent{TrackID: "t1", Event: "start"})
	select {
	case got := <-eventsCh:
		if len(got) != 1 || got[0].TrackID != "t1" || got[0].Event != "start" {
			t.Fatalf("unexpected playback events: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("playback event was not delivered")
	}

	// Disable reporting in settings; subsequent events must not be sent.
	disabled := false
	_ = cfg.Update(func(c *config.AppConfig) { c.ReportPlaybackActivity = &disabled })
	svc.RecordPlaybackEvent("applemusic", model.PlaybackEvent{TrackID: "t2", Event: "end"})
	select {
	case got := <-eventsCh:
		t.Fatalf("playback event sent despite privacy toggle: %+v", got)
	case <-time.After(80 * time.Millisecond):
	}
}

// Keep io imported if needed in future subtests.
var _ io.Reader = (*bytes.Reader)(nil)
