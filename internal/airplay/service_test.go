package airplay

import (
	"context"
	"image"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type fakeDriver struct {
	mu        sync.Mutex
	started   []uint64
	restarted []uint64
	stopped   int
	ticks     [][]float32
	status    driverStatus
}

func (f *fakeDriver) Start(_, _ string, generation uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, generation)
	return nil
}
func (f *fakeDriver) Restart(generation uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarted = append(f.restarted, generation)
	return nil
}
func (f *fakeDriver) Stop() { f.mu.Lock(); f.stopped++; f.mu.Unlock() }
func (f *fakeDriver) WriteTick(_ *image.RGBA, pcm []float32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ticks = append(f.ticks, append([]float32(nil), pcm...))
	return nil
}
func (f *fakeDriver) Status() driverStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}
func (f *fakeDriver) SyncRoutePicker(uintptr, PickerFrame, bool) {}
func (f *fakeDriver) Close()                                     {}
func (f *fakeDriver) counts() (starts, restarts, stops, ticks int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.started), len(f.restarted), f.stopped, len(f.ticks)
}
func (f *fakeDriver) generations() (start, restart []uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uint64(nil), f.started...), append([]uint64(nil), f.restarted...)
}

func serviceWithFake(t *testing.T) (*Service, *fakeDriver) {
	t.Helper()
	driver := &fakeDriver{}
	service := NewService(withDriver(driver), WithAudioTap(NewAudioTap(4)), WithHLSServer(&HLSServer{rootDir: t.TempDir(), baseURL: "http://localhost"}))
	t.Cleanup(service.Close)
	return service, driver
}

func playback(position uint64, playing bool) model.PlaybackSnapshot {
	return model.PlaybackSnapshot{TransportGeneration: 7, IsPlaying: playing, PositionMS: position, TempoRate: 1}
}

func mountPicker(t *testing.T, service *Service) model.AirPlayState {
	t.Helper()
	service.SyncRoutePicker(1, PickerFrame{X: 1, Y: 1, W: 28, H: 28}, true)
	state, err := service.OutputState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestPlaybackOperationsKeepOneStreamGeneration(t *testing.T) {
	service, driver := serviceWithFake(t)
	state := mountPicker(t, service)
	if state.StreamGeneration != 1 {
		t.Fatalf("generation=%d, want 1", state.StreamGeneration)
	}
	if _, err := service.SetMode(context.Background(), model.AirPlayAudienceLyrics, nil); err != nil {
		t.Fatal(err)
	}

	service.ObserveState(playback(1000, true))
	service.ObserveState(playback(1030, false)) // pause
	service.ObserveState(playback(5000, false)) // seek while paused
	service.ObserveState(playback(5000, false)) // volume-only state publish
	service.ObserveState(playback(5000, true))  // resume
	for range 4 {
		if err := service.WriteTick(image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
			t.Fatal(err)
		}
	}

	current, err := service.OutputState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if current.StreamGeneration != 1 {
		t.Fatalf("generation=%d, want 1", current.StreamGeneration)
	}
	starts, restarts, _, ticks := driver.counts()
	if starts != 1 || restarts != 0 {
		startGens, restartGens := driver.generations()
		t.Fatalf("starts=%d %v restarts=%d %v", starts, startGens, restarts, restartGens)
	}
	if ticks != 4 {
		t.Fatalf("ticks=%d, want 4", ticks)
	}
	driver.mu.Lock()
	if len(driver.ticks[0]) != audioFramesPerTick*2 {
		t.Fatalf("pcm len=%d, want %d", len(driver.ticks[0]), audioFramesPerTick*2)
	}
	driver.mu.Unlock()
}

func TestAudienceModeChangeKeepsGeneration(t *testing.T) {
	service, driver := serviceWithFake(t)
	mountPicker(t, service)
	if _, err := service.SetMode(context.Background(), model.AirPlayAudienceLyrics, nil); err != nil {
		t.Fatal(err)
	}
	state, err := service.SetMode(context.Background(), model.AirPlayAudienceCDG, nil)
	if err != nil {
		t.Fatal(err)
	}
	if state.StreamGeneration != 1 {
		t.Fatalf("generation=%d, want 1", state.StreamGeneration)
	}
	starts, restarts, stops, _ := driver.counts()
	if starts != 1 || restarts != 0 || stops != 0 {
		t.Fatalf("starts=%d restarts=%d stops=%d", starts, restarts, stops)
	}
}

func TestPickerMountStartsTheStreamOnce(t *testing.T) {
	service, driver := serviceWithFake(t)
	state := mountPicker(t, service)
	if state.StreamGeneration != 1 || state.Active || state.Phase != model.AirPlayPhaseBuffering {
		t.Fatalf("state=%+v", state)
	}
	service.SyncRoutePicker(1, PickerFrame{X: 1, Y: 1, W: 28, H: 28}, true)
	state, _ = service.OutputState(context.Background())
	if state.StreamGeneration != 1 {
		t.Fatalf("generation=%d, want stable 1", state.StreamGeneration)
	}
	starts, restarts, stops, _ := driver.counts()
	if starts != 1 || restarts != 0 || stops != 0 {
		t.Fatalf("starts=%d restarts=%d stops=%d", starts, restarts, stops)
	}
}

func TestRouteActivationIsDebouncedAndRearmed(t *testing.T) {
	var tracker routeActivationTracker
	step := 100 * time.Millisecond
	for range 2 {
		if tracker.Observe(true, step) {
			t.Fatal("activated before 300ms")
		}
	}
	if tracker.Observe(false, step) || tracker.Observe(true, step) || tracker.Observe(true, step) {
		t.Fatal("flapping true activated the route")
	}
	if !tracker.Observe(true, step) {
		t.Fatal("continuous true for 300ms did not activate")
	}
	for range 3 {
		if tracker.Observe(true, step) {
			t.Fatal("activation repeated while the route stayed active")
		}
	}
	tracker.Observe(false, step)
	for range 3 {
		if tracker.Observe(true, step) {
			t.Fatal("short dropout reactivated the route")
		}
	}
	for range 15 {
		tracker.Observe(false, step)
	}
	activated := false
	for range 3 {
		activated = tracker.Observe(true, step) || activated
	}
	if !activated {
		t.Fatal("route did not re-arm after a stable dropout")
	}
}

func TestStableRouteActivationRestartsOnce(t *testing.T) {
	service, driver := serviceWithFake(t)
	mountPicker(t, service)
	if _, err := service.SetMode(context.Background(), model.AirPlayAudienceLyrics, nil); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		service.applyDriverStatus(driverStatus{ExternalActive: true, ItemReady: true, Playing: true})
	}
	state, err := service.OutputState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.StreamGeneration != 2 || state.Phase != model.AirPlayPhasePlaying || !state.AudioActive {
		t.Fatalf("state=%+v", state)
	}
	for range 3 {
		service.applyDriverStatus(driverStatus{ExternalActive: true, ItemReady: true, Playing: true})
	}
	state, _ = service.OutputState(context.Background())
	if state.StreamGeneration != 2 {
		t.Fatalf("generation=%d, want stable 2", state.StreamGeneration)
	}
	_, restarts, _, _ := driver.counts()
	if restarts != 1 {
		t.Fatalf("restarts=%d, want 1", restarts)
	}
}
