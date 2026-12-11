package airplay

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestServiceContractStateAndEvents(t *testing.T) {
	service := NewService()
	stateEvents := make(chan model.AirPlayState, 2)
	service.SetStateHook(func(state model.AirPlayState) { stateEvents <- state })

	state, err := service.SetMode(context.Background(), model.AirPlayAudienceLyrics, nil)
	if err != nil {
		t.Fatal(err)
	}
	if state.Active || state.Mode != model.AirPlayAudienceLyrics || state.Phase != model.AirPlayPhaseIdle || state.StreamGeneration != 0 {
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

	monitors, err := service.ListMonitors(context.Background())
	if err != nil || len(monitors) != 0 {
		t.Fatalf("monitors = %+v, %v", monitors, err)
	}
}
