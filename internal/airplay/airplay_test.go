package airplay

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestHLSServerRangeHEADMIMEAndPathSafety(t *testing.T) {
	root := t.TempDir()
	payload := make([]byte, 1000)
	for i := range payload {
		payload[i] = byte(i)
	}
	if err := os.WriteFile(filepath.Join(root, "test.m4s"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "audience-video.m3u8"), []byte("#EXTM3U\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	server, err := BindHLSServerWithIP(root, net.ParseIP("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	request, err := http.NewRequest(http.MethodGet, server.BaseURL()+"/test.m4s", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Range", "bytes=100-199")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusPartialContent {
		t.Fatalf("range status = %d", response.StatusCode)
	}
	if len(body) != 100 || string(body) != string(payload[100:200]) {
		t.Fatalf("bad range body len=%d", len(body))
	}
	if got := response.Header.Get("Content-Range"); got != "bytes 100-199/1000" {
		t.Fatalf("Content-Range = %q", got)
	}
	if got := response.Header.Get("Content-Type"); got != "video/iso.segment" {
		t.Fatalf("segment MIME = %q", got)
	}

	request, err = http.NewRequest(http.MethodGet, server.BaseURL()+"/test.m4s", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Range", "bytes=-100")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusPartialContent || len(body) != 100 || string(body) != string(payload[900:]) {
		t.Fatalf("bad suffix range status=%d len=%d", response.StatusCode, len(body))
	}

	head, err := http.Head(server.BaseURL() + "/audience-video.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	head.Body.Close()
	if head.StatusCode != http.StatusOK || head.Header.Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Fatalf("bad HEAD status/mime: %d %q", head.StatusCode, head.Header.Get("Content-Type"))
	}

	for _, path := range []string{"/../secret", "/a//b", "/%2e%2e/secret"} {
		response, err := http.Get(server.BaseURL() + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest && response.StatusCode != http.StatusNotFound {
			t.Fatalf("path %s status = %d", path, response.StatusCode)
		}
	}

	request, _ = http.NewRequest(http.MethodPost, server.BaseURL()+"/test.m4s", strings.NewReader("x"))
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", response.StatusCode)
	}
}

func TestAudioTapEpochAndDropOldest(t *testing.T) {
	tap := NewAudioTap(2)
	tap.PushInterleaved(48000, 2, []float32{0.1, 0.1})
	tap.PushInterleaved(48000, 2, []float32{0.2, 0.2})
	tap.PushInterleaved(48000, 2, []float32{0.3, 0.3})
	chunks := tap.DrainPending()
	if len(chunks) != 2 || chunks[0].Samples[0] != 0.2 || chunks[1].Samples[0] != 0.3 {
		t.Fatalf("ring did not drop oldest chunk: %+v", chunks)
	}

	tap.PushInterleaved(48000, 2, []float32{1})
	oldEpoch := tap.BumpEpoch()
	tap.PushInterleaved(48000, 2, []float32{2})
	chunks = tap.DrainPending()
	next, forwardable := SelectForwardableAudioChunks(oldEpoch, chunks)
	if next != oldEpoch || len(forwardable) != 1 || forwardable[0].Samples[0] != 2 {
		t.Fatalf("bad epoch selection next=%d chunks=%+v", next, forwardable)
	}
}

func TestBuildAudienceRuntimeTimedLyricsAndStalePayload(t *testing.T) {
	song := "song-1"
	state := &model.AudienceState{
		Mode:   model.AirPlayAudienceLyrics,
		SongID: &song,
		Lines: []model.LyricLine{
			{TimeMS: 1000, Text: "one"},
			{TimeMS: 2000, Text: "two"},
		},
		OffsetMS: 100,
	}
	playback := model.PlaybackSnapshot{SongID: &song, PositionMS: 2150, IsPlaying: true}
	runtime := BuildAudienceRuntime(state, playback, 3, 0)
	if runtime.ActiveLineIndex != 1 || runtime.AdjustedMS != 2050 || !runtime.IsPlaying || !runtime.LyricsMatchCurrentSong {
		t.Fatalf("unexpected runtime %+v", runtime)
	}

	other := "other"
	playback.SongID = &other
	runtime = BuildAudienceRuntime(state, playback, 3, 0)
	if runtime.LyricsMatchCurrentSong || !runtime.IsLoading || runtime.ActiveLineIndex != -1 {
		t.Fatalf("stale lyrics not suppressed: %+v", runtime)
	}
}

func TestPlainTextPaginationAndStep(t *testing.T) {
	lines := make([]model.LyricLine, 10)
	for i := range lines {
		lines[i].Text = fmt.Sprint(i)
	}
	state := model.AudienceState{
		Mode:     model.AirPlayAudienceLyrics,
		Lines:    lines,
		Viewport: model.AirPlayViewport{WidthPX: 1280, HeightPX: 500},
		PresentationSpec: model.AudiencePresentationSpec{
			FontSizePX: 40, LineHeightMultiple: 1, LineGapPX: 10, VerticalPaddingPX: 25,
		},
	}
	pagination := PlainTextPagination(state, 1)
	if pagination.PageCount != 2 || len(pagination.VisibleLines) == 0 {
		t.Fatalf("unexpected pagination %+v", pagination)
	}
	service := NewService(nil)
	if err := service.SyncAudience(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if !service.StepPlainTextPage(1) {
		t.Fatal("expected page step to succeed")
	}
	if service.plainTextPage != 1 {
		t.Fatalf("page = %d", service.plainTextPage)
	}
	if service.StepPlainTextPage(1) {
		t.Fatal("page step should clamp at end")
	}
}

type routeRecordingBridge struct {
	noopNativeBridge
	configs chan RoutePickerConfig
}

func (b routeRecordingBridge) SyncRoutePicker(config RoutePickerConfig) error {
	b.configs <- config
	return nil
}

func (b routeRecordingBridge) ListMonitors() []model.MonitorInfo {
	return []model.MonitorInfo{{ID: "test-monitor", Label: "Test Monitor", Width: 1280, Height: 720, ScaleFactor: 1, Primary: true}}
}

func TestSetModeSyncsRoutePickerWithHLSEndpoint(t *testing.T) {
	root := t.TempDir()
	server, err := BindHLSServerWithIP(root, net.ParseIP("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	bridge := routeRecordingBridge{configs: make(chan RoutePickerConfig, 1)}
	RegisterNativeBridge(bridge)
	defer RegisterNativeBridge(nil)
	service := NewService(nil, WithHLSServer(server))
	if _, err := service.SetMode(context.Background(), model.AirPlayAudienceCDG, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case config := <-bridge.configs:
		if config.PlaylistURL != server.PlaylistURL() || config.StreamRoot != server.RootDir() {
			t.Fatalf("bad route picker config %+v", config)
		}
	case <-time.After(time.Second):
		t.Fatal("route picker was not synced")
	}
}

func TestServiceContractStateAndEvents(t *testing.T) {
	bus := events.NewBus()
	defer bus.Close()
	service := NewService(bus)
	stateEvents := make(chan model.AirPlayState, 2)
	unsubscribe := events.Subscribe(bus, events.AirPlayOutputState, func(state model.AirPlayState) {
		stateEvents <- state
	})
	defer unsubscribe()

	state, err := service.SetMode(context.Background(), model.AirPlayAudienceLyrics, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Active || state.Mode != model.AirPlayAudienceLyrics || state.Phase != model.AirPlayPhaseRouteSelected {
		t.Fatalf("unexpected state %+v", state)
	}
	select {
	case published := <-stateEvents:
		if published.Mode != model.AirPlayAudienceLyrics {
			t.Fatalf("published mode %s", published.Mode)
		}
	case <-time.After(time.Second):
		t.Fatal("state event was not published")
	}

	service.PushPCMSamples(48000, 2, []float32{0.1, -0.1})
	chunks := service.DrainAudioChunks()
	if len(chunks) != 1 || chunks[0].SampleRateHz != 48000 {
		t.Fatalf("audio tap did not receive samples %+v", chunks)
	}
	output, _ := service.OutputState(context.Background())
	if !output.AudioActive {
		t.Fatal("audioActive was not set")
	}
	monitors, err := service.ListMonitors(context.Background())
	if err != nil || len(monitors) != 0 {
		t.Fatalf("no-op bridge monitors = %+v, %v", monitors, err)
	}
}
