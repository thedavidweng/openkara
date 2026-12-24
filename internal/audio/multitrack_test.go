package audio

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func multitrackPreviewForTest(t *testing.T, url string) (model.StreamingPreview, []byte) {
	t.Helper()
	accompanimentPCM, leadPCM := constantPCM(4800, 0.4, 0.4), constantPCM(4800, 0.2, 0.2)
	accompanimentPCM.SampleRate, leadPCM.SampleRate = 48000, 48000
	accompaniment, lead := wavBytesForTest(t, accompanimentPCM), wavBytesForTest(t, leadPCM)
	return model.StreamingPreview{SourceID: "source", RemoteTrackID: "track", Title: "Duet", DurationMs: 100, Multitrack: &model.ResolvedMultitrack{
		Container: model.PreviewContainer{Format: "kit_mux_v1", URL: url},
		Stems: []model.PreviewStemSpec{
			{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: uint64(len(accompaniment))},
			{ID: "lead_vocal_0", EntryID: 3, Role: model.PreviewStemRoleLeadVocal, FileExtension: "wav", SizeBytes: uint64(len(lead))},
		},
	}}, buildKitMuxV1(map[uint8][]byte{2: accompaniment, 3: lead}, 97)
}

func TestQueuedMultitrackPreviewPlaysEveryStem(t *testing.T) {
	var container []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(container) }))
	defer server.Close()
	preview, body := multitrackPreviewForTest(t, server.URL)
	container = body
	resolver := streamingPreviewResolverFunc(func(context.Context, string, string) (model.StreamingPreview, error) { return preview, nil })
	factory, players := NewHeadlessPlayerFactory()
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), loopbackTestMediaClient(server), WithStreamingPreviewResolver(resolver))
	defer engine.Close()
	ctx := context.Background()
	if _, err := engine.EnqueueItems(ctx, []model.QueueItem{{SongID: model.StreamingQueueID("source", "track")}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := engine.Next(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.Snapshot(ctx)
	if err != nil || len(snapshot.PreviewStems) != 2 {
		t.Fatalf("preview stems = %+v, err = %v", snapshot.PreviewStems, err)
	}
	players()[0].Pump(512)
	written := players()[0].Written()
	if last := written[len(written)-2]; last < 0.37 || last > 0.43 {
		t.Fatalf("mixed sample = %v, want the accompaniment without the lead vocal (0.4)", last)
	}
}

func TestStalledMultitrackDownloadFails(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(kitMuxMagic)
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	preview, _ := multitrackPreviewForTest(t, server.URL)
	engine := NewEngine(MapSongResolver{}, loopbackTestMediaClient(server))
	defer engine.Close()
	engine.mediaStallTimeout = 50 * time.Millisecond
	if err := engine.PlayStream(context.Background(), preview); !errors.Is(err, errMediaStalled) {
		t.Fatalf("err = %v, want a stalled download", err)
	}
}

func TestDroppedMultitrackDownloadContinuesWhereItStopped(t *testing.T) {
	var container []byte
	var mu sync.Mutex // the dropped request can still be ending when the next one arrives
	var offsets []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			mu.Lock()
			offsets = append(offsets, r.Header.Get("Range"))
			second := len(offsets) == 2
			mu.Unlock()
			if second {
				w.Header().Set("Content-Length", "1000")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(container[:10])
				panic(http.ErrAbortHandler)
			}
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(container))
	}))
	defer server.Close()
	preview, body := multitrackPreviewForTest(t, server.URL)
	container = body
	client := server.Client()
	reader, err := NewHTTPRangeReader(context.Background(), server.URL, HTTPRangeOptions{Client: client, ChunkSize: 1000})
	if err != nil {
		t.Fatal(err)
	}
	demuxed, err := demuxKitMuxV1(reader, preview.Multitrack.Stems)
	if err != nil {
		t.Fatal(err)
	}
	defer demuxed.cleanup()
	mu.Lock()
	defer mu.Unlock()
	if offsets[1] != offsets[2] || offsets[2] == offsets[0] {
		t.Fatalf("ranges = %v, want the dropped range again", offsets[:3])
	}
}
