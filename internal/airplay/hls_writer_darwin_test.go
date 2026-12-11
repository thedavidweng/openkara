package airplay

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHLSWriterProducesInitializationAndMediaSegments(t *testing.T) {
	root := t.TempDir()
	writer, err := newHLSWriter(root, "http://127.0.0.1/audience-video.m3u8", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.close()
	frame := image.NewRGBA(image.Rect(0, 0, VideoWidth, VideoHeight))
	for i := range frame.Pix {
		frame.Pix[i] = byte(i/4 + 20)
		if i%4 == 3 {
			frame.Pix[i] = 255
		}
	}
	pcm := make([]float32, audioFramesPerTick*2)
	for tick := 0; tick < 70; tick++ {
		if err := writer.writeTick(frame, pcm); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		playlist, playlistErr := os.ReadFile(filepath.Join(root, "audience-video.m3u8"))
		entries, _ := os.ReadDir(root)
		mediaSegments := 0
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "-segment-") {
				mediaSegments++
			}
		}
		if playlistErr == nil && strings.Contains(string(playlist), "#EXTINF:") && mediaSegments > 0 {
			text := string(playlist)
			if !strings.Contains(text, `#EXT-X-MAP:URI="audience-video-init-1.mp4"`) {
				t.Fatalf("playlist has no generation init segment:\n%s", text)
			}
			if !strings.Contains(text, "#EXT-X-TARGETDURATION:1") && !strings.Contains(text, "#EXT-X-TARGETDURATION:2") {
				t.Fatalf("playlist has an invalid target duration:\n%s", text)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no HLS segment; playlist=%q err=%v files=%v", playlist, playlistErr, entries)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
