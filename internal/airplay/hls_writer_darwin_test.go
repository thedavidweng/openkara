package airplay

import (
	"image"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHLSWriterProducesInitializationAndMediaSegments(t *testing.T) {
	root := t.TempDir()
	ready := make(chan struct{})
	onReady := sync.OnceFunc(func() { close(ready) })
	writer, err := newHLSWriter(root, "http://127.0.0.1/audience-video.m3u8", 1, onReady)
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
	// writeTick returns nil without appending if either input is backpressured.
	// Count accepted frames, not attempts, and bound both input and output waits.
	const ticks = 70
	timeout := time.After(15 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for writer.videoFrames < ticks {
		select {
		case <-timeout:
			t.Fatalf("HLS input stalled: video frames=%d audio frames=%d", writer.videoFrames, writer.audioFrames)
		case <-ticker.C:
			if err := writer.writeTick(frame, pcm); err != nil {
				t.Fatal(err)
			}
		}
	}
	if writer.audioFrames != ticks*audioFramesPerTick {
		t.Fatalf("accepted %d audio frames, want %d", writer.audioFrames, ticks*audioFramesPerTick)
	}
	select {
	case <-ready:
	case <-timeout:
		entries, _ := os.ReadDir(root)
		t.Fatalf("no HLS segment after %d accepted ticks; files=%v", ticks, entries)
	}

	playlist, err := os.ReadFile(filepath.Join(root, "audience-video.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(playlist), "\n")
	if !slices.Contains(lines, `#EXT-X-MAP:URI="audience-video-init-1.mp4"`) {
		t.Fatalf("playlist has no generation init segment:\n%s", playlist)
	}
	if !slices.Contains(lines, "#EXT-X-TARGETDURATION:1") && !slices.Contains(lines, "#EXT-X-TARGETDURATION:2") {
		t.Fatalf("playlist has an invalid target duration:\n%s", playlist)
	}
	media := regexp.MustCompile(`(?m)^#EXTINF:[^\n]+,\n(audience-video-segment-1-[0-9]+\.m4s)$`).FindStringSubmatch(string(playlist))
	if media == nil {
		t.Fatalf("playlist has no generation media segment:\n%s", playlist)
	}
	for _, name := range []string{"audience-video-init-1.mp4", media[1]} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			t.Fatalf("expected non-empty HLS file: %s", name)
		}
	}
}
