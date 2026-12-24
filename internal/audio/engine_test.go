package audio

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func writeTestWAV(t *testing.T, path string, pcm PCM) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	dataSize := uint32(len(pcm.Samples) * 2)
	write := func(v any) {
		if err := binary.Write(file, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = file.WriteString("RIFF")
	write(36 + dataSize)
	_, _ = file.WriteString("WAVEfmt ")
	write(uint32(16))
	write(uint16(1))
	write(uint16(pcm.Channels))
	write(uint32(pcm.SampleRate))
	write(uint32(pcm.SampleRate * pcm.Channels * 2))
	write(uint16(pcm.Channels * 2))
	write(uint16(16))
	_, _ = file.WriteString("data")
	write(dataSize)
	for _, sample := range pcm.Samples {
		sample = max(min(sample, 1), -1)
		write(int16(math.Round(float64(sample) * 32767)))
	}
}

func testSong(id, path string) model.Song {
	return model.Song{Hash: id, FilePath: &path, AudioSourceKind: model.AudioSourceOriginal}
}

func writeMediaGZip(t *testing.T, zipPath, audioPath string) {
	t.Helper()
	audioBytes, err := os.ReadFile(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	writeMember := func(name string, data []byte) {
		writer, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	writeMember("nested/song.wav", audioBytes)
	writeMember("nested/song.cdg", make([]byte, 24))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestEngineLoadsMediaGZipAudioMember(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "song.wav")
	writeTestWAV(t, wavPath, constantPCM(256, 0.2, 0.15))
	zipPath := filepath.Join(dir, "song.zip")
	writeMediaGZip(t, zipPath, wavPath)
	kind := model.MediaGZip
	resolver := MapSongResolver{"zip-song": {Hash: "zip-song", FilePath: &zipPath, MediaGContainer: &kind}}
	factory, players := NewHeadlessPlayerFactory()
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()

	snapshot, err := engine.Load(context.Background(), "zip-song", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.DurationMS == nil || *snapshot.DurationMS == 0 {
		t.Fatalf("zip playback duration missing: %+v", snapshot)
	}
	if len(players()) != 1 {
		t.Fatal("zip playback did not install a player")
	}
	written, _ := players()[0].Pump(64)
	if written == 0 {
		t.Fatal("zip playback produced no samples")
	}
}

func engineFixture(t *testing.T, frames int) (MapSongResolver, PlayerFactory, func() []*HeadlessPlayer) {
	t.Helper()
	dir := t.TempDir()
	resolver := MapSongResolver{}
	for _, id := range []string{"song1", "song2"} {
		path := filepath.Join(dir, id+".wav")
		writeTestWAV(t, path, constantPCM(frames, 0.2, 0.15))
		resolver[id] = testSong(id, path)
	}
	factory, players := NewHeadlessPlayerFactory()
	return resolver, factory, players
}

func TestEnginePlayStartsQueuedTrackWhenIdle(t *testing.T) {
	resolver, factory, players := engineFixture(t, 512)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Enqueue(context.Background(), []string{"song1"}, ""); err != nil {
		t.Fatal(err)
	}

	snapshot, err := engine.Play(context.Background())
	if err != nil {
		t.Fatalf("Play with an idle player and a queued track: %v", err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "song1" || !snapshot.IsPlaying {
		t.Fatalf("queued track did not start: %+v", snapshot)
	}
	if len(players()) != 1 {
		t.Fatalf("players=%d", len(players()))
	}
	if queue, _ := engine.QueueCoordinator.Snapshot(); len(queue) != 0 {
		t.Fatalf("started entry remained queued: %+v", queue)
	}
}

func TestEngineLoadPumpSeekWaveformAndLevels(t *testing.T) {
	resolver, factory, players := engineFixture(t, 200)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	snapshot, err := engine.Load(context.Background(), "song1", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "song1" || !snapshot.IsPlaying {
		t.Fatalf("unexpected load snapshot %+v", snapshot)
	}
	if len(players()) != 1 {
		t.Fatalf("players=%d", len(players()))
	}
	written, eof := players()[0].Pump(100)
	if written == 0 || eof {
		t.Fatalf("pump written=%d eof=%v", written, eof)
	}
	snapshot, _ = engine.Snapshot(context.Background())
	if snapshot.PositionMS == 0 {
		t.Fatal("position did not advance after pump")
	}
	if snapshot.DurationMS == nil || *snapshot.DurationMS == 0 {
		t.Fatalf("bad duration %+v", snapshot.DurationMS)
	}

	snapshot, err = engine.Seek(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PositionMS != 0 {
		t.Fatalf("seek position=%d", snapshot.PositionMS)
	}
	levels := model.DefaultStemLevels()
	levels.Master = 0.4
	levels.Vocals = 0.2
	snapshot, err = engine.SetStemLevels(context.Background(), levels)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.StemVolumes.Master != 0.4 {
		t.Fatalf("levels=%+v", snapshot.StemVolumes)
	}
	snapshot, err = engine.SetPitchSemitones(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PitchSemitones != 3 {
		t.Fatalf("pitch=%d", snapshot.PitchSemitones)
	}
	snapshot, err = engine.SetTempoRate(context.Background(), 1.25)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.TempoRate != 1.25 {
		t.Fatalf("tempo=%f", snapshot.TempoRate)
	}
	if _, err := engine.SetEqGains(context.Background(), [5]float32{1, 2, 3, 4, 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.SetEqEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	waveform, err := engine.Waveform(context.Background(), "song1", 24)
	if err != nil {
		t.Fatal(err)
	}
	if waveform.Buckets != 24 || len(waveform.Peaks) != 24 {
		t.Fatalf("waveform=%+v", waveform)
	}

	snapshot, err = engine.Stop(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.IsPlaying || snapshot.PositionMS != 0 {
		t.Fatalf("stop snapshot=%+v", snapshot)
	}
}

func TestEngineQueueAutoAdvance(t *testing.T) {
	resolver, factory, players := engineFixture(t, 64)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	engine.QueueCoordinator.Add(model.QueueItem{SongID: "song2"})
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(100)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snapshot, _ := engine.Snapshot(context.Background())
		if snapshot.SongID != nil && *snapshot.SongID == "song2" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	t.Fatalf("did not auto-advance to song2, snapshot=%+v", snapshot)
}

func TestEngineQueueServiceOperationsAndEvents(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	queueEvents := make(chan QueueUpdate, 32)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	engine.SetHooks(Hooks{Queue: func(event QueueUpdate) { queueEvents <- event }})
	defer engine.Close()

	items, err := engine.Enqueue(context.Background(), []string{"song1", "song2", "song1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].SongID != "song1" || items[1].SongID != "song2" {
		t.Fatalf("enqueue did not deduplicate repeated songs: %+v", items)
	}
	items, err = engine.Enqueue(context.Background(), []string{"song1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("enqueue added an already queued song: %+v", items)
	}
	engine.Clear()
	if _, err := engine.Enqueue(context.Background(), []string{"song1", "song2"}, ""); err != nil {
		t.Fatal(err)
	}
	items, err = engine.PlayNext(context.Background(), []string{"song1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].SongID != "song1" || items[1].SongID != "song2" {
		t.Fatalf("play-next did not move existing song to head: %+v", items)
	}
	singer := "Singer"
	if !engine.AssignSinger(items[0].ID, &singer) {
		t.Fatal("assign singer failed")
	}
	if err := engine.SetQueueOrder(context.Background(), []string{items[1].ID, items[0].ID}); err != nil {
		t.Fatal(err)
	}
	items, _ = engine.QueueCoordinator.Snapshot()
	if items[0].SongID != "song2" {
		t.Fatalf("set-order failed: %+v", items)
	}
	if !engine.Reorder(items[0].ID, 1) {
		t.Fatal("reorder failed")
	}
	if !engine.Remove(items[0].ID) {
		t.Fatal("remove failed")
	}
	items, _ = engine.QueueCoordinator.Snapshot()
	if len(items) != 1 || items[0].SongID != "song1" || items[0].Singer == nil || *items[0].Singer != "Singer" {
		t.Fatalf("remove/singer state wrong: %+v", items)
	}
	engine.Clear()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		select {
		case event := <-queueEvents:
			if len(event.Queue) == 0 {
				return
			}
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Fatal("queue-updated events did not reach the cleared state")
}

func TestEngineCrossfadeAutoAdvanceAndMeteringEvent(t *testing.T) {
	resolver, factory, players := engineFixture(t, 48000)
	peakEvents := make(chan model.PeakLevels, 1)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	engine.SetHooks(Hooks{Peaks: func(peaks model.PeakLevels) {
		select {
		case peakEvents <- peaks:
		default:
		}
	}})
	defer engine.Close()
	if err := engine.SetCrossfade(context.Background(), model.CrossfadeSettings{Enabled: true, DurationMS: 500}); err != nil {
		t.Fatal(err)
	}
	engine.QueueCoordinator.Add(model.QueueItem{SongID: "song2"})
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	// Move into the crossfade window without reaching EOF; the position monitor
	// should start song2 while song1 is still audible.
	players()[0].Pump(24000)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snapshot, _ := engine.Snapshot(context.Background())
		if snapshot.SongID != nil && *snapshot.SongID == "song2" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "song2" {
		t.Fatalf("crossfade did not advance, snapshot=%+v", snapshot)
	}
	if len(players()) < 2 {
		t.Fatalf("crossfade did not create an overlapping incoming player: %d", len(players()))
	}

	// Pump enough of the new song to force one metering block and verify peaks
	// leave the real-time callback through the engine's latest-value forwarder.
	players()[1].Play()
	players()[1].Pump(1024)
	select {
	case peaks := <-peakEvents:
		if len(peaks.Peaks) == 0 {
			t.Fatalf("bad peak metering %+v", peaks)
		}
	case <-time.After(time.Second):
		t.Fatal("peak metering event not emitted")
	}
}

func TestEngineAutomaticPreloadFeedsCrossfadeAndConsumesQueueEntry(t *testing.T) {
	resolver, factory, players := engineFixture(t, 48000)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if err := engine.SetCrossfade(context.Background(), model.CrossfadeSettings{Enabled: true, DurationMS: 500}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Enqueue(context.Background(), []string{"song2"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		engine.mu.Lock()
		ready := engine.prepared != nil && engine.prepared.requestSong == "song2"
		engine.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	engine.mu.Lock()
	prepared := engine.prepared
	engine.mu.Unlock()
	if prepared == nil || prepared.requestSong != "song2" {
		t.Fatal("queue head was not preloaded automatically")
	}

	players()[0].Pump(24000)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snapshot, _ := engine.Snapshot(context.Background())
		if snapshot.SongID != nil && *snapshot.SongID == "song2" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "song2" {
		t.Fatalf("preloaded crossfade did not advance: %+v", snapshot)
	}
	queue, _ := engine.QueueCoordinator.Snapshot()
	if len(queue) != 0 {
		t.Fatalf("preloaded queue entry was not consumed: %+v", queue)
	}
	if len(players()) < 2 {
		t.Fatal("crossfade did not overlap outgoing and incoming players")
	}
}

func TestEnginePlayStartsQueuedLibrarySongWhenIdle(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 128)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Enqueue(context.Background(), []string{"song1", "song2"}, ""); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.Play(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "song1" || !snapshot.IsPlaying {
		t.Fatalf("play did not start the queue head: %+v", snapshot)
	}
	queue, _ := engine.QueueCoordinator.Snapshot()
	if len(queue) != 1 || queue[0].SongID != "song2" {
		t.Fatalf("queue head was not consumed: %+v", queue)
	}
}

func TestEnginePreviousWithoutHistorySeeksToStart(t *testing.T) {
	resolver, factory, players := engineFixture(t, 48000)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Seek(context.Background(), 5000); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(128)
	if err := engine.Prev(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "song1" {
		t.Fatalf("previous without history unloaded the song: %+v", snapshot)
	}
	if snapshot.PositionMS != 0 {
		t.Fatalf("previous without history did not seek to the start: %+v", snapshot)
	}
}

func TestEngineReplacementLoadPushesCurrentSongToHistory(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 128)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Load(context.Background(), "song2", 0, true); err != nil {
		t.Fatal(err)
	}
	_, history := engine.QueueCoordinator.Snapshot()
	if len(history) != 1 || history[0] != "song1" {
		t.Fatalf("replacement load did not push current song to history: %+v", history)
	}
	if _, err := engine.Load(context.Background(), "song2", 0, true); err != nil {
		t.Fatal(err)
	}
	_, history = engine.QueueCoordinator.Snapshot()
	if len(history) != 2 || history[0] != "song1" || history[1] != "song2" {
		t.Fatalf("reloading the same song produced wrong history: %+v", history)
	}
	if _, err := engine.Load(context.Background(), "song2", 0, true); err != nil {
		t.Fatal(err)
	}
	_, history = engine.QueueCoordinator.Snapshot()
	if len(history) != 2 || history[0] != "song1" || history[1] != "song2" {
		t.Fatalf("reloading the same song duplicated history: %+v", history)
	}
}

func TestEnginePreviousKeepsHistoryOnFailureAndRequeuesInterruptedSong(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 128)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Enqueue(context.Background(), []string{"song2"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := engine.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.wav")
	resolver["song1"] = testSong("song1", missing)
	if err := engine.Prev(context.Background()); err == nil {
		t.Fatal("previous unexpectedly succeeded with a missing file")
	}
	_, history := engine.QueueCoordinator.Snapshot()
	if len(history) != 1 || history[0] != "song1" {
		t.Fatalf("failed previous popped history: %+v", history)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "song2" {
		t.Fatalf("failed previous replaced current song: %+v", snapshot)
	}

	goodPath := *resolver["song2"].FilePath
	resolver["song1"] = testSong("song1", goodPath)
	if err := engine.Prev(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "song1" {
		t.Fatalf("previous did not load song1: %+v", snapshot)
	}
	queue, history := engine.QueueCoordinator.Snapshot()
	if len(history) != 0 {
		t.Fatalf("successful previous left history: %+v", history)
	}
	if len(queue) == 0 || queue[0].SongID != "song2" {
		t.Fatalf("interrupted song was not requeued at the head: %+v", queue)
	}
	if err := engine.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "song2" {
		t.Fatalf("next after previous did not return to interrupted song: %+v", snapshot)
	}
}

type waveformBlockingResolver struct {
	base    MapSongResolver
	count   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (r *waveformBlockingResolver) ResolveSong(ctx context.Context, songID string) (model.Song, error) {
	if r.count.Add(1) == 1 {
		close(r.started)
		select {
		case <-ctx.Done():
			return model.Song{}, ctx.Err()
		case <-r.release:
		}
	}
	return r.base.ResolveSong(ctx, songID)
}

func TestEngineWaveformCacheAndSingleflightUseCompositeKeys(t *testing.T) {
	base, factory, _ := engineFixture(t, 1024)
	resolver := &waveformBlockingResolver{base: base, started: make(chan struct{}), release: make(chan struct{})}
	loads := atomic.Int32{}
	saves := atomic.Int32{}
	cached := make(map[int]model.WaveformData)
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithWaveformCache(
		func(_ context.Context, _ string, buckets int) (model.WaveformData, bool, error) {
			loads.Add(1)
			data, ok := cached[buckets]
			return data, ok, nil
		},
		func(_ context.Context, _ string, buckets int, waveform model.WaveformData) error {
			saves.Add(1)
			cached[buckets] = waveform
			return nil
		},
	))
	defer engine.Close()

	const callers = 8
	results := make(chan error, callers)
	peaks := make(chan []float32, callers)
	for i := 0; i < callers; i++ {
		go func() {
			data, err := engine.Waveform(context.Background(), "song1", 24)
			peaks <- data.Peaks
			results <- err
		}()
	}
	select {
	case <-resolver.started:
	case <-time.After(time.Second):
		t.Fatal("waveform resolver did not start")
	}
	time.Sleep(10 * time.Millisecond)
	close(resolver.release)
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
		if len(<-peaks) != 24 {
			t.Fatal("waveform returned wrong bucket count")
		}
	}
	if got := resolver.count.Load(); got != 2 {
		t.Fatalf("singleflight resolved/decode-resolved %d times, want 2", got)
	}
	if loads.Load() != 1 || saves.Load() != 1 {
		t.Fatalf("cache load/save counts = %d/%d, want 1/1", loads.Load(), saves.Load())
	}

	path := *base["song1"].FilePath
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Waveform(context.Background(), "song1", 24); err != nil {
		t.Fatalf("cached composite-key waveform did not hit after source removal: %v", err)
	}
	if _, err := engine.Waveform(context.Background(), "song1", 25); err == nil {
		t.Fatal("different bucket count reused/resampled the cached waveform")
	}
}

func TestEngineWaveformRefusesHTTPStreamedSongs(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	song := resolver["song1"]
	url := "https://example.com/song.mp3"
	song.FilePath = &url
	resolver["remote"] = song
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Waveform(context.Background(), "remote", 24); err == nil {
		t.Fatal("remote waveform unexpectedly decoded")
	}
}

func TestPCMDownmixesMultichannelToStereo(t *testing.T) {
	pcm := PCM{SampleRate: 48000, Channels: 6, Samples: []float32{0.1, 0.2, 0.3, 0.9, 0.4, 0.5}}
	stereo := pcm.Stereo()
	if stereo.Channels != 2 || len(stereo.Samples) != 2 {
		t.Fatalf("bad stereo shape %+v", stereo)
	}
	gain := float32(0.70710678)
	wantLeft := 0.1 + 0.3*gain + 0.4*gain
	wantRight := 0.2 + 0.3*gain + 0.5*gain
	if math.Abs(float64(stereo.Samples[0]-wantLeft)) > 0.0001 || math.Abs(float64(stereo.Samples[1]-wantRight)) > 0.0001 {
		t.Fatalf("downmix = %v, want approximately %v/%v", stereo.Samples, wantLeft, wantRight)
	}
	lfeOnly := PCM{SampleRate: 48000, Channels: 6, Samples: []float32{0, 0, 0, 1, 0, 0}}.Stereo()
	if lfeOnly.Samples[0] != 0 || lfeOnly.Samples[1] != 0 {
		t.Fatalf("LFE leaked into stereo downmix: %v", lfeOnly.Samples)
	}
}

func TestMixerSeekFadeRampsIn(t *testing.T) {
	mixer, err := NewMixer([]StemTrack{{Role: StemRoleOriginal, PCM: constantPCM(2048, 1, 1), Volume: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := mixer.SetPosition(0); err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 16)
	if _, err := mixer.Read(buf); err != nil {
		t.Fatal(err)
	}
	if buf[0] >= buf[2] || buf[0] == 1 {
		t.Fatalf("seek fade did not ramp: first=%f third=%f", buf[0], buf[2])
	}
}

func TestEngineInvalidateDeletedSongs(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, false); err != nil {
		t.Fatal(err)
	}
	if err := engine.InvalidateDeletedSongs(context.Background(), []string{"song1"}); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.SongID != nil || snapshot.State != model.PlaybackIdle {
		t.Fatalf("invalidated snapshot=%+v", snapshot)
	}
}

func TestEngineVolumeClampAndTrackBoundaryDSPReset(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 200)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, false); err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.SetVolume(context.Background(), 4)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Volume != 1 {
		t.Fatalf("volume=%f want clamped 1", snapshot.Volume)
	}
	if _, err := engine.SetPitchSemitones(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.SetTempoRate(context.Background(), 1.25); err != nil {
		t.Fatal(err)
	}
	snapshot, err = engine.Load(context.Background(), "song2", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PitchSemitones != 0 || snapshot.TempoRate != 1 {
		t.Fatalf("track boundary did not reset pitch/tempo: %+v", snapshot)
	}
}

func tempoEngineFixture(t *testing.T) (MapSongResolver, PlayerFactory, func() []*HeadlessPlayer) {
	t.Helper()
	dir := t.TempDir()
	pcm := constantPCM(16000, 0.2, 0.15)
	pcm.SampleRate = 8000
	path := filepath.Join(dir, "song1.wav")
	writeTestWAV(t, path, pcm)
	factory, players := NewHeadlessPlayerFactory()
	return MapSongResolver{"song1": testSong("song1", path)}, factory, players
}

func pumpOneOutputSecondAtHalfTempo(t *testing.T, engine *Engine, players func() []*HeadlessPlayer) {
	t.Helper()
	if _, err := engine.SetTempoRate(context.Background(), 0.5); err != nil {
		t.Fatal(err)
	}
	if len(players()) == 0 {
		t.Fatal("playback did not install a player")
	}
	players()[0].Pump(engine.mixer.SampleRate()) // one wall/output second; half a source second
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PositionMS < 450 || snapshot.PositionMS > 560 {
		t.Fatalf("half-tempo engine position=%dms, want about 500ms of song time", snapshot.PositionMS)
	}
}

func TestEnginePositionUsesPresentedOutputClockAtTempo(t *testing.T) {
	resolver, factory, players := tempoEngineFixture(t)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	positionEvents := make(chan uint64, 1)
	engine.SetHooks(Hooks{Position: func(ev model.PlaybackPositionEvent) {
		if ev.MS != 0 {
			select {
			case positionEvents <- ev.MS:
			default:
			}
		}
	}})
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	pumpOneOutputSecondAtHalfTempo(t, engine, players)

	// Lyrics and CD+G both consume this event's milliseconds, so it must be
	// source-media time rather than wall/output time.
	select {
	case ms := <-positionEvents:
		if ms < 450 || ms > 560 {
			t.Fatalf("half-tempo position event=%dms, want about 500ms of song time", ms)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for a nonzero position event")
	}
}

func TestEngineStemPlaybackPositionUsesSongTimeAtTempo(t *testing.T) {
	resolver, factory, players := tempoEngineFixture(t)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	stems := writeStemPair(t, t.TempDir(), 16000, 0.4, 0.2, 8000)
	if _, err := engine.AttachStems(context.Background(), "song1", stems); err != nil {
		t.Fatal(err)
	}
	pumpOneOutputSecondAtHalfTempo(t, engine, players)
}

func loopbackTestMediaClient(server *httptest.Server) EngineOption {
	return WithStreamingMediaClientProvider(StreamingMediaClientProviderFunc(func(string) (*http.Client, error) {
		return server.Client(), nil
	}))
}

func TestEngineStreamingPreviewPositionUsesSongTimeAtTempo(t *testing.T) {
	_, factory, players := tempoEngineFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "stream.wav")
	pcm := constantPCM(16000, 0.2, 0.15)
	pcm.SampleRate = 8000
	writeTestWAV(t, path, pcm)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}))
	defer server.Close()
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), loopbackTestMediaClient(server))
	defer engine.Close()
	err := engine.PlayStream(context.Background(), model.StreamingPreview{
		SourceID: "source", RemoteTrackID: "track", Title: "Streamed", StreamURL: server.URL + "/stream.wav", DurationMs: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	pumpOneOutputSecondAtHalfTempo(t, engine, players)
}

func TestEngineAttachDetachStemsSwitchesTimeline(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 480)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, false); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	vocalsPCM := constantPCM(441, 0.4, 0.4)
	vocalsPCM.SampleRate = 44100
	accompPCM := constantPCM(441, 0.2, 0.2)
	accompPCM.SampleRate = 44100
	vocalsPath := filepath.Join(dir, "vocals.wav")
	accompPath := filepath.Join(dir, "accomp.wav")
	writeTestWAV(t, vocalsPath, vocalsPCM)
	writeTestWAV(t, accompPath, accompPCM)
	snapshot, err := engine.AttachStems(context.Background(), "song1", model.StemPaths{Vocals: &vocalsPath, Accomp: &accompPath})
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.HasStems || snapshot.StemMode == nil || *snapshot.StemMode != model.StemModeTwo {
		t.Fatalf("stems not attached: %+v", snapshot)
	}
	if engine.mixer.SampleRate() != 48000 {
		t.Fatalf("mixer did not keep the original source rate: %d", engine.mixer.SampleRate())
	}
	snapshot, err = engine.DetachStems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.HasStems || engine.mixer.SampleRate() != 48000 {
		t.Fatalf("detach did not restore original timeline: %+v rate=%d", snapshot, engine.mixer.SampleRate())
	}
}

func writeStemPair(t *testing.T, dir string, frames int, vocalsLevel, accompLevel float32, rate int) model.StemPaths {
	t.Helper()
	vocalsPath := filepath.Join(dir, "vocals.wav")
	accompPath := filepath.Join(dir, "accomp.wav")
	vocals := constantPCM(frames, vocalsLevel, vocalsLevel)
	vocals.SampleRate = rate
	accomp := constantPCM(frames, accompLevel, accompLevel)
	accomp.SampleRate = rate
	writeTestWAV(t, vocalsPath, vocals)
	writeTestWAV(t, accompPath, accomp)
	return model.StemPaths{Vocals: &vocalsPath, Accomp: &accompPath}
}

func TestEngineStemResolverAttachesCachedStemsOnLoad(t *testing.T) {
	resolver, factory, players := engineFixture(t, 4800)
	dir := t.TempDir()
	stems := writeStemPair(t, dir, 4800, 0.4, 0.2, 48000)
	stemResolver := StemResolverFunc(func(_ context.Context, songID string) (model.StemPaths, bool, error) {
		if songID != "song1" {
			return model.StemPaths{}, false, nil
		}
		return stems, true, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStemResolver(stemResolver))
	defer engine.Close()

	snapshot, err := engine.Load(context.Background(), "song1", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.HasStems || snapshot.StemMode == nil || *snapshot.StemMode != model.StemModeTwo {
		t.Fatalf("cached stems not attached on load: %+v", snapshot)
	}
	players()[0].Pump(512)
	written := players()[0].Written()
	if len(written) == 0 {
		t.Fatal("load-time stem mix produced no samples")
	}
	if math.Abs(float64(written[len(written)-2]-0.6)) > 0.03 {
		t.Fatalf("load-time stem mix wrong, last left sample=%v", written[len(written)-2])
	}
}

func TestEngineLiveAttachStemsChangesOutputSamples(t *testing.T) {
	resolver, factory, players := engineFixture(t, 4800)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(512)
	before := players()[0].Written()
	if len(before) == 0 {
		t.Fatal("original playback produced no samples")
	}
	if math.Abs(float64(before[len(before)-2]-0.2)) > 0.03 {
		t.Fatalf("original mix before attach wrong, last left sample=%v", before[len(before)-2])
	}

	stems := writeStemPair(t, t.TempDir(), 4800, 0.4, 0.2, 48000)
	snapshot, err := engine.AttachStems(context.Background(), "song1", stems)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.HasStems {
		t.Fatalf("stems not attached: %+v", snapshot)
	}
	players()[0].Pump(512)
	written := players()[0].Written()
	if len(written) == 0 {
		t.Fatal("live stem mix produced no samples")
	}
	if math.Abs(float64(written[len(written)-2]-0.6)) > 0.03 {
		t.Fatalf("live stem mix wrong, last left sample=%v", written[len(written)-2])
	}
	if snapshot.PositionMS == 0 {
		t.Fatal("live stem attach reset playback position to zero")
	}
}

func TestEnginePlayStreamUsesPreviewHeaders(t *testing.T) {
	resolver, factory, players := engineFixture(t, 200)
	path := resolver["song1"].FilePath
	if path == nil {
		t.Fatal("fixture path missing")
	}
	headerSeen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case headerSeen <- r.Header.Get("X-Preview-Auth"):
		default:
		}
		http.ServeFile(w, r, *path)
	}))
	defer server.Close()
	engine := NewEngine(resolver, WithPlayerFactory(factory), loopbackTestMediaClient(server))
	defer engine.Close()

	err := engine.PlayStream(context.Background(), model.StreamingPreview{
		SourceID: "source", RemoteTrackID: "track", Title: "Streamed", StreamURL: server.URL + "/media.wav",
		Headers: map[string]string{"X-Preview-Auth": "token"}, DurationMs: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := <-headerSeen; got != "token" {
		t.Fatalf("preview header = %q", got)
	}
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != "stream:source:track" || !snapshot.IsPlaying {
		t.Fatalf("unexpected stream snapshot %+v", snapshot)
	}
	if len(players()) != 1 {
		t.Fatalf("stream did not install a player")
	}
}

func TestStreamedStereoMP3PlaysToItsEnd(t *testing.T) {
	server := httptest.NewServer(http.FileServer(http.Dir("testdata")))
	defer server.Close()
	engine := NewEngine(nil, loopbackTestMediaClient(server))
	defer engine.Close()
	media, err := engine.mediaForPreview(context.Background(), model.StreamingPreview{SourceID: "source", RemoteTrackID: "track", StreamURL: server.URL + "/stereo.mp3"})
	if err != nil {
		t.Fatal(err)
	}
	defer media.Close()
	mixer, err := NewMixer(media.stemTracks)
	if err != nil {
		t.Fatal(err)
	}
	frames, buf := int64(0), make([]float32, 4096)
	for err == nil {
		var n int
		n, err = mixer.Read(buf)
		frames += int64(n / 2)
	}
	if want := media.originalTrack.PCM.DeclaredFrames; !errors.Is(err, io.EOF) || frames != want {
		t.Fatalf("played %d of %d frames, then %v", frames, want, err)
	}
}

type streamingPreviewResolverFunc func(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error)

func (f streamingPreviewResolverFunc) Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	return f(ctx, sourceID, remoteTrackID)
}

func waitForEngineSong(t *testing.T, engine *Engine, want string) model.PlaybackSnapshot {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, _ := engine.Snapshot(context.Background())
		if snapshot.SongID != nil && *snapshot.SongID == want {
			return snapshot
		}
		time.Sleep(5 * time.Millisecond)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	t.Fatalf("did not reach %s, snapshot=%+v", want, snapshot)
	return snapshot
}

func TestEngineStreamingQueueAdvancesWithSingerPitchAndTempo(t *testing.T) {
	resolver, factory, players := engineFixture(t, 64)
	dir := t.TempDir()
	streamPath := filepath.Join(dir, "stream.wav")
	writeTestWAV(t, streamPath, constantPCM(64, 0.2, 0.15))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, streamPath)
	}))
	defer server.Close()
	previewResolver := streamingPreviewResolverFunc(func(_ context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
		return model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: "Stream " + remoteTrackID, Artist: "Remote Artist", StreamURL: server.URL + "/media.wav", DurationMs: 64}, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStreamingPreviewResolver(previewResolver), loopbackTestMediaClient(server))
	defer engine.Close()
	engine.QueueCoordinator.SetRotationSingers([]string{"Singer"})
	engine.QueueCoordinator.SetRotationActive(true)

	stream1 := model.StreamingQueueID("source", "remote 1")
	stream2 := model.StreamingQueueID("source", "remote 2")
	title1, artist1, sourceName := "Stream One", "Artist One", "Test Source"
	title2, artist2 := "Stream Two", "Artist Two"
	queue, err := engine.EnqueueItems(context.Background(), []model.QueueItem{
		{SongID: stream1, Title: &title1, Artist: &artist1, Source: &sourceName},
		{SongID: stream1, Title: &title1, Artist: &artist1, Source: &sourceName},
		{SongID: stream2, Title: &title2, Artist: &artist2, Source: &sourceName},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 3 || queue[0].ID == queue[1].ID || queue[0].Singer == nil || *queue[0].Singer != "Singer" || queue[1].Singer == nil || *queue[1].Singer != "Singer" {
		t.Fatalf("stream queue metadata/rotation wrong: %+v", queue)
	}
	if queue[0].Source == nil || *queue[0].Source != "Test Source" {
		t.Fatalf("stream source label missing: %+v", queue[0])
	}
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(100)
	snapshot := waitForEngineSong(t, engine, stream1)
	if snapshot.DurationMS == nil || *snapshot.DurationMS == 0 {
		t.Fatalf("stream duration missing: %+v", snapshot)
	}
	if snapshot.Title == nil || *snapshot.Title != "Stream remote 1" || snapshot.Artist == nil || *snapshot.Artist != "Remote Artist" {
		t.Fatalf("stream now-playing metadata missing: %+v", snapshot)
	}
	if snapshot, err = engine.SetPitchSemitones(context.Background(), 2); err != nil || snapshot.PitchSemitones != 2 {
		t.Fatalf("stream pitch failed: %+v %v", snapshot, err)
	}
	if snapshot, err = engine.SetTempoRate(context.Background(), 1.2); err != nil || snapshot.TempoRate != 1.2 {
		t.Fatalf("stream tempo failed: %+v %v", snapshot, err)
	}
	items, _ := engine.QueueCoordinator.Snapshot()
	if len(items) != 2 || items[0].SongID != stream1 || items[1].SongID != stream2 {
		t.Fatalf("first stream transition did not leave the repeated entries in order: %+v", items)
	}
	firstGeneration := snapshot.TransportGeneration
	currentPlayers := players()
	currentPlayers[len(currentPlayers)-1].Pump(100)
	deadline := time.Now().Add(2 * time.Second)
	for {
		snapshot, _ = engine.Snapshot(context.Background())
		if snapshot.SongID != nil && *snapshot.SongID == stream1 && snapshot.TransportGeneration > firstGeneration {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("repeated stream selection did not replay, snapshot=%+v", snapshot)
		}
		time.Sleep(5 * time.Millisecond)
	}
	items, _ = engine.QueueCoordinator.Snapshot()
	if len(items) != 1 || items[0].SongID != stream2 {
		t.Fatalf("repeated stream transition did not leave the final entry: %+v", items)
	}
	currentPlayers = players()
	currentPlayers[len(currentPlayers)-1].Pump(100)
	waitForEngineSong(t, engine, stream2)
	items, _ = engine.QueueCoordinator.Snapshot()
	if len(items) != 0 {
		t.Fatalf("stream queue entries were not consumed in order: %+v", items)
	}
}

func TestEngineEnqueueAcceptsStreamingQueueID(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	engine := NewEngine(resolver, WithPlayerFactory(factory))
	defer engine.Close()
	streamID := model.StreamingQueueID("source", "remote")
	queue, err := engine.Enqueue(context.Background(), []string{streamID}, "Singer")
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 1 || queue[0].SongID != streamID || queue[0].Singer == nil || *queue[0].Singer != "Singer" {
		t.Fatalf("stream queue item wrong: %+v", queue)
	}
}

func TestEngineStreamingURLRefreshesOnce(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	dir := t.TempDir()
	streamPath := filepath.Join(dir, "stream.wav")
	writeTestWAV(t, streamPath, constantPCM(64, 0.2, 0.15))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/expired.wav" {
			http.Error(w, "expired", http.StatusGone)
			return
		}
		http.ServeFile(w, r, streamPath)
	}))
	defer server.Close()
	calls := atomic.Int32{}
	previewResolver := streamingPreviewResolverFunc(func(_ context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
		url := server.URL + "/good.wav"
		if calls.Add(1) == 1 {
			url = server.URL + "/expired.wav"
		}
		return model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: "Refreshed", StreamURL: url, DurationMs: 64}, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStreamingPreviewResolver(previewResolver), loopbackTestMediaClient(server))
	defer engine.Close()
	streamID := model.StreamingQueueID("source", "remote")
	snapshot, err := engine.Load(context.Background(), streamID, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SongID == nil || *snapshot.SongID != streamID {
		t.Fatalf("unexpected refreshed stream snapshot: %+v", snapshot)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("preview resolutions = %d, want initial plus one refresh", got)
	}
}

func TestEngineStreamingExpiredDescriptorResolvesOnce(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	dir := t.TempDir()
	streamPath := filepath.Join(dir, "stream.wav")
	writeTestWAV(t, streamPath, constantPCM(64, 0.2, 0.15))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/expired.wav" {
			http.Error(w, "expired", http.StatusGone)
			return
		}
		http.ServeFile(w, r, streamPath)
	}))
	defer server.Close()
	calls := atomic.Int32{}
	previewResolver := streamingPreviewResolverFunc(func(_ context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
		call := calls.Add(1)
		preview := model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: "Fresh", StreamURL: server.URL + "/good.wav", DurationMs: 64}
		if call == 1 {
			preview.StreamURL = server.URL + "/expired.wav"
			preview.ExpiresAtMs = time.Now().Add(-time.Minute).UnixMilli()
		}
		return preview, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStreamingPreviewResolver(previewResolver), loopbackTestMediaClient(server))
	defer engine.Close()
	streamID := model.StreamingQueueID("source", "remote")
	if _, err := engine.Load(context.Background(), streamID, 0, true); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expired descriptor resolutions = %d, want initial plus one refresh", got)
	}
}

func TestEngineNextDoesNotCancelMatchingStreamPreload(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	dir := t.TempDir()
	streamPath := filepath.Join(dir, "stream.wav")
	writeTestWAV(t, streamPath, constantPCM(64, 0.2, 0.15))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, streamPath) }))
	defer server.Close()

	secondStarted := make(chan struct{})
	releaseSecond := make(chan struct{})
	var startedOnce sync.Once
	preloadCancelled := atomic.Bool{}
	previewResolver := streamingPreviewResolverFunc(func(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
		if remoteTrackID == "two" {
			startedOnce.Do(func() { close(secondStarted) })
			select {
			case <-releaseSecond:
			case <-ctx.Done():
				preloadCancelled.Store(true)
				return model.StreamingPreview{}, ctx.Err()
			}
		}
		return model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: remoteTrackID, StreamURL: server.URL + "/media.wav", DurationMs: 64}, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStreamingPreviewResolver(previewResolver), loopbackTestMediaClient(server))
	defer engine.Close()
	firstID := model.StreamingQueueID("source", "one")
	secondID := model.StreamingQueueID("source", "two")
	firstTitle, secondTitle := "One", "Two"
	if _, err := engine.EnqueueItems(context.Background(), []model.QueueItem{{SongID: firstID, Title: &firstTitle}, {SongID: secondID, Title: &secondTitle}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Play(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("queue-head preload did not start")
	}

	nextDone := make(chan error, 1)
	go func() { nextDone <- engine.Next(context.Background()) }()
	time.Sleep(25 * time.Millisecond)
	close(releaseSecond)
	if err := <-nextDone; err != nil {
		t.Fatalf("Next during matching preload: %v", err)
	}
	snapshot := waitForEngineSong(t, engine, secondID)
	if !snapshot.IsPlaying {
		t.Fatalf("second stream is not playing: %+v", snapshot)
	}
	if preloadCancelled.Load() {
		t.Fatal("Next cancelled the in-flight preload for the same stream, aborting the source call")
	}
}

func TestEngineFailedStreamSkippedToNextQueueEntry(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	dir := t.TempDir()
	streamPath := filepath.Join(dir, "stream.wav")
	writeTestWAV(t, streamPath, constantPCM(64, 0.2, 0.15))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad.wav" {
			http.Error(w, "gone", http.StatusGone)
			return
		}
		http.ServeFile(w, r, streamPath)
	}))
	defer server.Close()
	badCalls := atomic.Int32{}
	badPreviewStarted := make(chan struct{})
	releaseBadPreview := make(chan struct{})
	var badPreviewOnce sync.Once
	previewResolver := streamingPreviewResolverFunc(func(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
		url := server.URL + "/good.wav"
		if remoteTrackID == "bad" {
			badCalls.Add(1)
			badPreviewOnce.Do(func() { close(badPreviewStarted) })
			select {
			case <-releaseBadPreview:
			case <-ctx.Done():
				return model.StreamingPreview{}, ctx.Err()
			}
			url = server.URL + "/bad.wav"
		}
		return model.StreamingPreview{SourceID: sourceID, RemoteTrackID: remoteTrackID, Title: remoteTrackID, StreamURL: url, DurationMs: 64}, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStreamingPreviewResolver(previewResolver), loopbackTestMediaClient(server))
	defer engine.Close()
	errorsSeen := make(chan model.PlaybackErrorEvent, 4)
	remoteFailed := make(chan model.RemotePlaybackFailedEvent, 1)
	engine.SetHooks(Hooks{
		Error:                func(event model.PlaybackErrorEvent) { errorsSeen <- event },
		RemotePlaybackFailed: func(event model.RemotePlaybackFailedEvent) { remoteFailed <- event },
	})

	badID := model.StreamingQueueID("source", "bad")
	goodID := model.StreamingQueueID("source", "good")
	badTitle, goodTitle := "Bad Stream", "Good Stream"
	if _, err := engine.EnqueueItems(context.Background(), []model.QueueItem{{SongID: badID, Title: &badTitle}, {SongID: goodID, Title: &goodTitle}}, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-badPreviewStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("queue-head preload did not start")
	}
	nextDone := make(chan error, 1)
	go func() { nextDone <- engine.Next(context.Background()) }()
	waitForEngineTransition(t, engine)
	close(releaseBadPreview)
	select {
	case err := <-nextDone:
		if err != nil {
			t.Fatalf("Next past the failed stream: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out advancing past the failed stream")
	}
	snapshot := waitForEngineSong(t, engine, goodID)
	if !snapshot.IsPlaying {
		t.Fatalf("good stream is not playing: %+v", snapshot)
	}
	select {
	case event := <-errorsSeen:
		if event.Error == nil || event.Error.Code != model.ErrStreamUnavailable || event.Title != "Bad Stream" {
			t.Fatalf("unexpected skip event: %+v", event)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("failed stream did not publish a skip notification")
	}
	select {
	case event := <-remoteFailed:
		if event.SongID != badID || event.Reason == "" {
			t.Fatalf("unexpected remote failure event: %+v", event)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("failed stream did not publish a remote playback failure")
	}
	if got := badCalls.Load(); got != 2 {
		t.Fatalf("bad stream resolutions = %d, want initial plus one refresh", got)
	}
	items, _ := engine.QueueCoordinator.Snapshot()
	if len(items) != 0 {
		t.Fatalf("queue still has entries after skip/advance: %+v", items)
	}
}

func waitForEngineTransition(t *testing.T, engine *Engine) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		engine.mu.Lock()
		transitioning := engine.transitioning
		engine.mu.Unlock()
		if transitioning {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for queue advancement to start")
}

func buildKitMuxV1(entries map[uint8][]byte, chunkSize int) []byte {
	out := []byte{0x01, 0xce, 0xd7, byte(len(entries))}
	ids := make([]int, 0, len(entries))
	for id := range entries {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	for _, rawID := range ids {
		id, data := uint8(rawID), entries[uint8(rawID)]
		out = append(out, id, byte(len(data)>>24), byte(len(data)>>16), byte(len(data)>>8), byte(len(data)))
	}
	for offset := 0; ; offset += chunkSize {
		progressed := false
		for _, rawID := range ids {
			id := uint8(rawID)
			data := entries[id]
			if offset >= len(data) {
				continue
			}
			progressed = true
			end := min(offset+chunkSize, len(data))
			chunk := data[offset:end]
			out = append(out, id, byte(len(chunk)>>24), byte(len(chunk)>>16), byte(len(chunk)>>8), byte(len(chunk)))
			out = append(out, byte(offset>>24), byte(offset>>16), byte(offset>>8), byte(offset))
			out = append(out, chunk...)
		}
		if !progressed {
			break
		}
	}
	return out
}

func wavBytesForTest(t *testing.T, pcm PCM) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stem.wav")
	writeTestWAV(t, path, pcm)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestEngineMultitrackPreviewPlaysAndControlsDynamicStems(t *testing.T) {
	factory, players := NewHeadlessPlayerFactory()
	accompPCM := constantPCM(4800, 0.4, 0.4)
	accompPCM.SampleRate = 48000
	leadPCM := constantPCM(4800, 0.2, 0.2)
	leadPCM.SampleRate = 48000
	accomp := wavBytesForTest(t, accompPCM)
	lead := wavBytesForTest(t, leadPCM)
	container := buildKitMuxV1(map[uint8][]byte{2: accomp, 3: lead}, 97)
	headerSeen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case headerSeen <- r.Header.Get("X-Preview-Auth"):
		default:
		}
		_, _ = w.Write(container)
	}))
	defer server.Close()
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), loopbackTestMediaClient(server))
	defer engine.Close()
	label := "Singer 1"
	size2, size3 := uint64(len(accomp)), uint64(len(lead))
	preview := model.StreamingPreview{SourceID: "source", RemoteTrackID: "track", Title: "Multitrack", DurationMs: 100, Multitrack: &model.ResolvedMultitrack{
		Container: model.PreviewContainer{Format: "kit_mux_v1", URL: server.URL + "/song.mux", Headers: map[string]string{"X-Preview-Auth": "token"}},
		Stems: []model.PreviewStemSpec{
			{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: size2},
			{ID: "lead_vocal_0", EntryID: 3, Role: model.PreviewStemRoleLeadVocal, Label: &label, FileExtension: "wav", SizeBytes: size3},
		},
	}}
	if err := engine.PlayStream(context.Background(), preview); err != nil {
		t.Fatal(err)
	}
	if got := <-headerSeen; got != "token" {
		t.Fatalf("container header = %q", got)
	}
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.PreviewStems) != 2 || snapshot.PreviewStems[0].ID != "accompaniment" || snapshot.PreviewStems[1].Role != model.PreviewStemRoleLeadVocal || snapshot.PreviewStems[1].Label == nil {
		t.Fatalf("preview stems missing: %+v", snapshot.PreviewStems)
	}
	if len(players()) != 1 {
		t.Fatal("multitrack playback did not install a player")
	}
	players()[0].Pump(512)
	written := players()[0].Written()
	if len(written) == 0 || math.Abs(float64(written[len(written)-2]-0.4)) > 0.03 {
		t.Fatalf("the original singer should start muted, len=%d last=%v", len(written), written[len(written)-2:])
	}
	audible := false
	if _, err := engine.SetPreviewStemState(context.Background(), "lead_vocal_0", nil, &audible); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Seek(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(2600)
	written = players()[0].Written()
	if math.Abs(float64(written[len(written)-2]-0.6)) > 0.04 {
		t.Fatalf("unmuted lead missing from the mix: %v", written[len(written)-2:])
	}
	zero := float32(0)
	snapshot, err = engine.SetPreviewStemState(context.Background(), "lead_vocal_0", &zero, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PreviewStems[1].Volume != 0 {
		t.Fatalf("stem volume did not update: %+v", snapshot.PreviewStems)
	}
	if _, err := engine.Seek(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(2600)
	written = players()[0].Written()
	if len(written) == 0 || math.Abs(float64(written[len(written)-2]-0.4)) > 0.04 {
		t.Fatalf("muted-volume multitrack mix wrong last=%v", written[len(written)-2:])
	}
	muted := true
	snapshot, err = engine.SetPreviewStemState(context.Background(), "accompaniment", nil, &muted)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.PreviewStems[0].Muted {
		t.Fatalf("stem mute did not update: %+v", snapshot.PreviewStems)
	}
}

func TestLeadVocalMixCarriesToTheNextSongButNotFromADuet(t *testing.T) {
	factory, _ := NewHeadlessPlayerFactory()
	pcm := constantPCM(4800, 0.2, 0.2)
	pcm.SampleRate = 48000
	stem := wavBytesForTest(t, pcm)
	size := uint64(len(stem))
	container := buildKitMuxV1(map[uint8][]byte{2: stem, 3: stem, 4: stem}, 97)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(container) }))
	defer server.Close()
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), loopbackTestMediaClient(server))
	defer engine.Close()
	play := func(roles ...model.PreviewStemRole) []model.PreviewStemChannel {
		t.Helper()
		preview := model.StreamingPreview{SourceID: "source", RemoteTrackID: "track", ArtworkURL: "openkara-artwork://cover", DurationMs: 100,
			Multitrack: &model.ResolvedMultitrack{Container: model.PreviewContainer{Format: "kit_mux_v1", URL: server.URL}}}
		for i, role := range roles {
			preview.Multitrack.Stems = append(preview.Multitrack.Stems, model.PreviewStemSpec{ID: fmt.Sprint("stem", i), EntryID: uint8(i + 2), Role: role, FileExtension: "wav", SizeBytes: size})
		}
		if err := engine.PlayStream(context.Background(), preview); err != nil {
			t.Fatal(err)
		}
		snapshot, err := engine.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if snapshot.ArtworkURL == nil || *snapshot.ArtworkURL != preview.ArtworkURL {
			t.Fatalf("cover missing from the snapshot: %v", snapshot.ArtworkURL)
		}
		return snapshot.PreviewStems
	}
	set := func(id string, volume float32, muted bool) {
		t.Helper()
		if _, err := engine.SetPreviewStemState(context.Background(), id, &volume, &muted); err != nil {
			t.Fatal(err)
		}
	}
	const lead, other, backing = model.PreviewStemRoleLeadVocal, model.PreviewStemRoleAccompaniment, model.PreviewStemRoleBackingVocal
	if stems := play(other, lead, lead); !stems[1].Muted || !stems[2].Muted || stems[0].Muted {
		t.Fatalf("both leads of a duet should start muted: %+v", stems)
	}
	set("stem1", 1, false)
	if stems := play(other, lead, backing); !stems[1].Muted {
		t.Fatalf("one half of a duet changed the next song: %+v", stems)
	}
	set("stem1", 0.4, false)
	if stems := play(other, lead, backing); stems[1].Muted || stems[1].Volume != 0.4 || stems[2].Volume != 1 {
		t.Fatalf("lead vocal level did not carry over: %+v", stems)
	}
	snapshot, err := engine.SetVolume(context.Background(), 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.PreviewStems[1].Volume; got != 0.4 {
		t.Fatalf("master volume changed the lead vocal to %v", got)
	}
}

func TestDemuxKitMuxReconstructsChunkedStems(t *testing.T) {
	accomp := wavBytesForTest(t, constantPCM(128, 0.4, 0.4))
	lead := wavBytesForTest(t, constantPCM(128, 0.2, 0.2))
	container := buildKitMuxV1(map[uint8][]byte{2: accomp, 3: lead}, 17)
	demuxed, err := demuxKitMuxV1(bytes.NewReader(container), []model.PreviewStemSpec{{EntryID: 2, SizeBytes: uint64(len(accomp))}, {EntryID: 3, SizeBytes: uint64(len(lead))}})
	if err != nil {
		t.Fatal(err)
	}
	defer demuxed.cleanup()
	for id, want := range map[uint8][]byte{2: accomp, 3: lead} {
		got, err := os.ReadFile(demuxed.paths[id])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("entry %d differs: got %d bytes want %d", id, len(got), len(want))
		}
	}
	first, err := decodeStemFile(demuxed.paths[2], StemRolePreview)
	if err != nil {
		t.Fatal(err)
	}
	second, err := decodeStemFile(demuxed.paths[3], StemRolePreview)
	if err != nil {
		t.Fatal(err)
	}
	aligned, err := alignMultitrackStemTracks([]StemTrack{first, second})
	if err != nil {
		t.Fatal(err)
	}
	mixer, err := NewMixer(aligned)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 32)
	if _, err := mixer.Read(buf); err != nil {
		t.Fatal(err)
	}
	if math.Abs(float64(buf[len(buf)-2]-0.6)) > 0.03 {
		t.Fatalf("demuxed stem mix = %v", buf[len(buf)-2:])
	}
}

func TestEngineLoadStemsResolvesCachedStemsForCurrentSong(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 4800)
	dir := t.TempDir()
	stems := writeStemPair(t, dir, 4800, 0.4, 0.2, 48000)
	available := false
	stemResolver := StemResolverFunc(func(_ context.Context, songID string) (model.StemPaths, bool, error) {
		if songID != "song1" || !available {
			return model.StemPaths{}, false, nil
		}
		return stems, true, nil
	})
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithStemResolver(stemResolver))
	defer engine.Close()
	snapshot, err := engine.Load(context.Background(), "song1", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.HasStems {
		t.Fatalf("stems attached before they were cached: %+v", snapshot)
	}
	available = true
	snapshot, err = engine.LoadStems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.HasStems || snapshot.StemMode == nil || *snapshot.StemMode != model.StemModeTwo {
		t.Fatalf("cached stems not attached by LoadStems: %+v", snapshot)
	}
}

func TestEngineMultitrackPreviewRefreshesExpiredContainerOnce(t *testing.T) {
	factory, _ := NewHeadlessPlayerFactory()
	accomp := wavBytesForTest(t, constantPCM(256, 0.4, 0.4))
	lead := wavBytesForTest(t, constantPCM(256, 0.2, 0.2))
	container := buildKitMuxV1(map[uint8][]byte{2: accomp, 3: lead}, 31)
	requests := make(chan int, 2)
	attempt := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt++
		requests <- attempt
		if attempt == 1 {
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		_, _ = w.Write(container)
	}))
	defer server.Close()
	size2, size3 := uint64(len(accomp)), uint64(len(lead))
	makePreview := func() model.StreamingPreview {
		return model.StreamingPreview{SourceID: "source", RemoteTrackID: "track", Title: "Multitrack", Multitrack: &model.ResolvedMultitrack{
			Container: model.PreviewContainer{Format: "kit_mux_v1", URL: server.URL + "/song.mux"},
			Stems: []model.PreviewStemSpec{
				{ID: "accompaniment", EntryID: 2, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: size2},
				{ID: "lead_vocal_0", EntryID: 3, Role: model.PreviewStemRoleLeadVocal, FileExtension: "wav", SizeBytes: size3},
			},
		}}
	}
	resolver := streamingPreviewResolverFunc(func(context.Context, string, string) (model.StreamingPreview, error) { return makePreview(), nil })
	engine := NewEngine(MapSongResolver{}, WithPlayerFactory(factory), WithStreamingPreviewResolver(resolver), loopbackTestMediaClient(server))
	defer engine.Close()
	if err := engine.PlayStream(context.Background(), makePreview()); err != nil {
		t.Fatal(err)
	}
	if got := <-requests; got != 1 {
		t.Fatalf("first request = %d", got)
	}
	if got := <-requests; got != 2 {
		t.Fatalf("refresh request = %d", got)
	}
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil || len(snapshot.PreviewStems) != 2 {
		t.Fatalf("refreshed multitrack snapshot %+v err=%v", snapshot, err)
	}
}

func TestEngineCurrentPeaksReturnsLatestMeteringSnapshot(t *testing.T) {
	engine := NewEngine(MapSongResolver{})
	if got := engine.CurrentPeaks(); got.WriteIndex != 0 {
		t.Fatalf("unexpected initial peaks %+v", got)
	}
	want := model.PeakLevels{WriteIndex: 3, Peaks: [][2]float32{{0.5, 0.25}, {1, 0.75}}}
	engine.latestPeaks.Store(want)
	if got := engine.CurrentPeaks(); got.WriteIndex != 3 || got.Peaks[0] != want.Peaks[0] || got.Peaks[1] != want.Peaks[1] {
		t.Fatalf("current peaks %+v, want %+v", got, want)
	}
}
