package audio

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type fakeVideoTransport struct {
	mu       sync.Mutex
	commands []string
	state    model.VideoMediaState
	ended    bool
}

func (f *fakeVideoTransport) record(command string) {
	f.mu.Lock()
	f.commands = append(f.commands, command)
	f.mu.Unlock()
}

func (f *fakeVideoTransport) snapshot() model.VideoMediaState {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.state
	state.Ended = state.Ended || f.ended
	return state
}

func (f *fakeVideoTransport) setEnded() {
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
}

func (f *fakeVideoTransport) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

func (f *fakeVideoTransport) Play(_ context.Context, songID string) (model.VideoMediaState, error) {
	f.record("play:" + songID)
	f.mu.Lock()
	f.state.Paused = false
	f.state.Ended = false
	f.ended = false
	f.mu.Unlock()
	return f.snapshot(), nil
}

func (f *fakeVideoTransport) Resume(context.Context) (model.VideoMediaState, error) {
	f.record("resume")
	f.mu.Lock()
	f.state.Paused = false
	f.mu.Unlock()
	return f.snapshot(), nil
}

func (f *fakeVideoTransport) Pause(context.Context) (model.VideoMediaState, error) {
	f.record("pause")
	f.mu.Lock()
	f.state.Paused = true
	f.mu.Unlock()
	return f.snapshot(), nil
}

func (f *fakeVideoTransport) Seek(_ context.Context, positionMS uint64) (model.VideoMediaState, error) {
	f.record(fmt.Sprintf("seek:%d", positionMS))
	f.mu.Lock()
	f.state.CurrentTimeMS = positionMS
	f.mu.Unlock()
	return f.snapshot(), nil
}

func (f *fakeVideoTransport) SetVolume(_ context.Context, volume float32) (model.VideoMediaState, error) {
	f.record(fmt.Sprintf("volume:%.2f", volume))
	return f.snapshot(), nil
}

func (f *fakeVideoTransport) Query(context.Context) (model.VideoMediaState, error) {
	f.record("query")
	return f.snapshot(), nil
}

func (f *fakeVideoTransport) Teardown(context.Context) error {
	f.record("teardown")
	return nil
}

func newYouTubeTestEngine(t *testing.T, resolver MapSongResolver) (*Engine, *fakeVideoTransport) {
	t.Helper()
	factory, _ := NewHeadlessPlayerFactory()
	transport := &fakeVideoTransport{state: model.VideoMediaState{Paused: true}}
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithVideoTransport(transport))
	t.Cleanup(engine.Close)
	return engine, transport
}

func TestEngineYouTubeTransportControls(t *testing.T) {
	engine, transport := newYouTubeTestEngine(t, MapSongResolver{})

	snapshot, err := engine.Load(context.Background(), "yt:abc", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "yt:abc" || !snapshot.IsPlaying {
		t.Fatalf("YouTube load snapshot = %+v", snapshot)
	}
	if snapshot.HasStems || snapshot.StemMode != nil || snapshot.PitchSemitones != 0 || snapshot.TempoRate != 1 {
		t.Fatalf("YouTube snapshot exposes local-audio controls: %+v", snapshot)
	}

	if _, err = engine.Pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshot, _ = engine.Snapshot(context.Background()); snapshot.IsPlaying {
		t.Fatal("YouTube pause did not update playback state")
	}
	if _, err = engine.Play(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Seek(context.Background(), 1500); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.SetVolume(context.Background(), 0.4); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = engine.Snapshot(context.Background())
	if snapshot.PositionMS != 1500 || snapshot.Volume != 0.4 {
		t.Fatalf("YouTube controlled snapshot = %+v", snapshot)
	}
	for _, command := range []string{"play:yt:abc", "pause", "resume", "seek:1500", "volume:0.40"} {
		if !slices.Contains(transport.calls(), command) {
			t.Fatalf("missing video command %q in %v", command, transport.calls())
		}
	}
}

func TestEngineYouTubeEndAdvancesQueue(t *testing.T) {
	engine, transport := newYouTubeTestEngine(t, MapSongResolver{})
	secondTitle := "Second"
	if _, err := engine.EnqueueItems(context.Background(), []model.QueueItem{{SongID: "yt:next", Title: &secondTitle}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Load(context.Background(), "yt:first", 0, true); err != nil {
		t.Fatal(err)
	}
	transport.setEnded()
	waitForEngineCondition(t, "YouTube end did not advance the queue", func() bool {
		snapshot, _ := engine.Snapshot(context.Background())
		return snapshot.SongID != nil && *snapshot.SongID == "yt:next"
	})
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.Title == nil || *snapshot.Title != secondTitle {
		t.Fatalf("advanced YouTube metadata missing: %+v", snapshot)
	}
	_, history := engine.QueueCoordinator.Snapshot()
	if !slices.Contains(history, "yt:first") {
		t.Fatalf("ended YouTube song missing from history: %v", history)
	}
}

func TestEngineLocalAfterYouTubeTearsDownPlayer(t *testing.T) {
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "song.wav")
	writeTestWAV(t, mediaPath, constantPCM(64, 0.2, 0.15))
	engine, transport := newYouTubeTestEngine(t, MapSongResolver{"song": testSong("song", mediaPath)})
	if _, err := engine.Load(context.Background(), "yt:abc", 0, true); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.Load(context.Background(), "song", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "song" {
		t.Fatalf("local song did not load after YouTube: %+v", snapshot)
	}
	if !slices.Contains(transport.calls(), "teardown") {
		t.Fatalf("local playback did not tear down YouTube: %v", transport.calls())
	}
}

func TestEngineNextFromLocalStartsYouTubeQueueEntry(t *testing.T) {
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "song.wav")
	writeTestWAV(t, mediaPath, constantPCM(64, 0.2, 0.15))
	engine, transport := newYouTubeTestEngine(t, MapSongResolver{"song": testSong("song", mediaPath)})
	if _, err := engine.Load(context.Background(), "song", 0, true); err != nil {
		t.Fatal(err)
	}
	title := "Video"
	if _, err := engine.EnqueueItems(context.Background(), []model.QueueItem{{SongID: "yt:next", Title: &title}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := engine.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "yt:next" || snapshot.Title == nil || *snapshot.Title != title {
		t.Fatalf("Next did not start queued YouTube item: %+v", snapshot)
	}
	if !slices.Contains(transport.calls(), "play:yt:next") {
		t.Fatalf("queued YouTube item was not played: %v", transport.calls())
	}
}

func waitForEngineCondition(t *testing.T, message string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(message)
}
