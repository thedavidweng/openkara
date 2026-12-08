package audio

import (
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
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
	return model.Song{Hash: id, FilePath: &path}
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

func TestEngineLoadPumpSeekWaveformAndLevels(t *testing.T) {
	resolver, factory, players := engineFixture(t, 200)
	engine := NewEngine(resolver, nil, WithPlayerFactory(factory))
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
	engine := NewEngine(resolver, nil, WithPlayerFactory(factory))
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

func TestEnginePrepareCancelAndEvents(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 64)
	bus := events.NewBus()
	defer bus.Close()
	engine := NewEngine(resolver, bus, WithPlayerFactory(factory))
	defer engine.Close()
	if err := engine.PrepareNext(context.Background(), &contracts.PlaybackPrepareOptions{SongID: "song2", Autoplay: true}); err != nil {
		t.Fatal(err)
	}
	generation := engine.PreparedGeneration()
	if generation == 0 {
		t.Fatal("prepared generation not assigned")
	}
	if err := engine.CancelPreparedNext(context.Background(), generation); err != nil {
		t.Fatal(err)
	}
	if err := engine.PrepareNext(context.Background(), &contracts.PlaybackPrepareOptions{SongID: "song2", Autoplay: true}); err != nil {
		t.Fatal(err)
	}
	engine.QueueCoordinator.Add(model.QueueItem{SongID: "song1"})
	if _, err := engine.Load(context.Background(), "song1", 0, false); err != nil {
		t.Fatal(err)
	}
	if err := engine.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := engine.Snapshot(context.Background())
	if snapshot.SongID == nil || *snapshot.SongID != "song2" {
		t.Fatalf("prepared next snapshot=%+v", snapshot)
	}
}

func TestEngineCrossfadeAutoAdvanceAndMeteringEvent(t *testing.T) {
	resolver, factory, players := engineFixture(t, 48000)
	bus := events.NewBus()
	defer bus.Close()
	meteringEvents := make(chan Metering, 1)
	unsubscribe := events.Subscribe(bus, MeteringTopic, func(m Metering) { meteringEvents <- m })
	defer unsubscribe()
	engine := NewEngine(resolver, bus, WithPlayerFactory(factory))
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

	// Pump enough of the new song to force one metering block and verify the
	// full RMS/peak event is emitted on the bus.
	players()[1].Play()
	players()[1].Pump(1024)
	select {
	case metering := <-meteringEvents:
		if metering.RMS[0] <= 0 || metering.RMS[1] <= 0 {
			t.Fatalf("bad RMS metering %+v", metering)
		}
	case <-time.After(time.Second):
		t.Fatal("metering event not emitted")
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
	engine := NewEngine(resolver, nil, WithPlayerFactory(factory))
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
	engine := NewEngine(resolver, events.NewBus(), WithPlayerFactory(factory))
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

func TestEnginePositionUsesPresentedOutputClockAtTempo(t *testing.T) {
	resolver, factory, players := engineFixture(t, 48000)
	engine := NewEngine(resolver, nil, WithPlayerFactory(factory))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "song1", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.SetTempoRate(context.Background(), 0.5); err != nil {
		t.Fatal(err)
	}
	players()[0].Pump(48000) // one wall/output second; half a source second
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PositionMS < 450 || snapshot.PositionMS > 560 {
		t.Fatalf("half-tempo engine position=%dms, want about 500ms", snapshot.PositionMS)
	}
}

func TestEngineAttachDetachStemsSwitchesTimeline(t *testing.T) {
	resolver, factory, _ := engineFixture(t, 480)
	engine := NewEngine(resolver, nil, WithPlayerFactory(factory))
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
	if engine.Mixer().SampleRate() != 44100 {
		t.Fatalf("mixer did not switch to stem rate: %d", engine.Mixer().SampleRate())
	}
	snapshot, err = engine.DetachStems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.HasStems || engine.Mixer().SampleRate() != 48000 {
		t.Fatalf("detach did not restore original timeline: %+v rate=%d", snapshot, engine.Mixer().SampleRate())
	}
}

func TestEnginePlayStreamUsesPreviewHeaders(t *testing.T) {
	resolver, factory, players := engineFixture(t, 200)
	engine := NewEngine(resolver, nil, WithPlayerFactory(factory))
	defer engine.Close()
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
