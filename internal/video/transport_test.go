package video

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

type fakePage struct {
	mu         sync.Mutex
	url        string
	loads      []string
	evals      []string
	videoReady bool
}

func (f *fakePage) EvalContext(_ context.Context, code string) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evals = append(f.evals, code)
	if !f.videoReady {
		return `{"ended":false,"paused":true,"current_time_ms":0,"duration_ms":null}`, nil
	}
	return `{"ended":false,"paused":false,"current_time_ms":1200,"duration_ms":60000}`, nil
}

func (f *fakePage) LoadURL(rawURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.url = rawURL
	f.loads = append(f.loads, rawURL)
	return nil
}

func (f *fakePage) URL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url
}

func TestTransportPlayNavigatesOnceAndReportsState(t *testing.T) {
	page := &fakePage{url: "about:blank", videoReady: true}
	transport := NewYouTubeTransport(func() Page { return page }, nil)
	state, err := transport.Play(context.Background(), "yt:dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	if state.Paused || state.CurrentTimeMS != 1200 || state.DurationMS == nil || *state.DurationMS != 60000 {
		t.Fatalf("play state = %+v", state)
	}
	if len(page.loads) != 1 || page.loads[0] != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("page loads = %v", page.loads)
	}
	// A second play of the same video must not navigate again.
	if _, err := transport.Play(context.Background(), "yt:dQw4w9WgXcQ"); err != nil {
		t.Fatal(err)
	}
	if len(page.loads) != 1 {
		t.Fatalf("same video navigated twice: %v", page.loads)
	}
}

func TestTransportSkipsNavigationWhenPageAlreadyShowsVideo(t *testing.T) {
	page := &fakePage{url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s", videoReady: true}
	transport := NewYouTubeTransport(func() Page { return page }, nil)
	if _, err := transport.Play(context.Background(), "yt:dQw4w9WgXcQ"); err != nil {
		t.Fatal(err)
	}
	if len(page.loads) != 0 {
		t.Fatalf("position-carrying recreation was reloaded: %v", page.loads)
	}
}

func TestTransportRejectsInvalidQueueIDs(t *testing.T) {
	page := &fakePage{url: "about:blank"}
	transport := NewYouTubeTransport(func() Page { return page }, nil)
	for _, id := range []string{"yt:", "yt:bad id", "local-song", "yt:evil&cmd"} {
		if _, err := transport.Play(context.Background(), id); err == nil {
			t.Fatalf("%q accepted", id)
		}
	}
	if len(page.loads) != 0 {
		t.Fatalf("invalid ids navigated: %v", page.loads)
	}
}

func TestTransportControlsAndTeardown(t *testing.T) {
	page := &fakePage{url: "about:blank", videoReady: true}
	transport := NewYouTubeTransport(func() Page { return page }, nil)
	ctx := context.Background()
	if _, err := transport.Play(ctx, "yt:dQw4w9WgXcQ"); err != nil {
		t.Fatal(err)
	}
	for _, call := range []func() error{
		func() error { _, err := transport.Pause(ctx); return err },
		func() error { _, err := transport.Resume(ctx); return err },
		func() error { _, err := transport.Seek(ctx, 5000); return err },
		func() error { _, err := transport.SetVolume(ctx, 0.5); return err },
		func() error { _, err := transport.Query(ctx); return err },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	joined := strings.Join(page.evals, "\n")
	for _, want := range []string{"video.pause()", "video.play()", "video.currentTime = 5", "video.volume = 0.5"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing control %q in evals", want)
		}
	}
	if err := transport.Teardown(ctx); err != nil {
		t.Fatal(err)
	}
	if last := page.loads[len(page.loads)-1]; last != "about:blank" {
		t.Fatalf("teardown loaded %q", last)
	}
}

func TestTransportWithoutPageReportsResetState(t *testing.T) {
	transport := NewYouTubeTransport(func() Page { return nil }, nil)
	state, err := transport.Play(context.Background(), "yt:dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	if state != (model.VideoMediaState{Paused: true}) {
		t.Fatalf("missing page state = %+v", state)
	}
}
