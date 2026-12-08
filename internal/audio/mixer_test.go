package audio

import (
	"io"
	"math"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func constantPCM(frames int, left, right float32) PCM {
	samples := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		samples[i*2] = left
		samples[i*2+1] = right
	}
	return PCM{SampleRate: 48000, Channels: 2, Samples: samples}
}

func TestMultiStemMixerMixesUniformRepresentation(t *testing.T) {
	vocals := StemTrack{Role: StemRoleVocals, PCM: constantPCM(2048, 0.4, 0.2), Volume: 1}
	accomp := StemTrack{Role: StemRoleAccompaniment, PCM: constantPCM(2048, 0.2, 0.1), Volume: 0.5}
	mixer, err := NewMixer([]StemTrack{vocals, accomp})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 64)
	n, err := mixer.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(buf) {
		t.Fatalf("samples=%d", n)
	}
	if math.Abs(float64(buf[0]-0.5)) > 0.02 || math.Abs(float64(buf[1]-0.25)) > 0.02 {
		t.Fatalf("mixed first frame=(%f,%f)", buf[0], buf[1])
	}
}

func TestMixerZeroVolumeMuteLimiterAndMeter(t *testing.T) {
	vocals := StemTrack{Role: StemRoleVocals, PCM: constantPCM(2048, 0.8, 0.8), Volume: 0}
	accomp := StemTrack{Role: StemRoleAccompaniment, PCM: constantPCM(2048, 0.4, 0.4), Volume: 1}
	mixer, err := NewMixer([]StemTrack{vocals, accomp})
	if err != nil {
		t.Fatal(err)
	}
	metered := make(chan Metering, 2)
	tapped := make(chan int, 2)
	mixer.SetMeterCallback(func(m Metering) { metered <- m })
	mixer.SetPCMTap(func(_ uint32, _ uint16, samples []float32) { tapped <- len(samples) })
	buf := make([]float32, 2048)
	n, err := mixer.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(buf) {
		t.Fatalf("samples=%d", n)
	}
	if math.Abs(float64(buf[0]-0.4)) > 0.03 {
		t.Fatalf("zero-volume stem was audible: %f", buf[0])
	}
	select {
	case m := <-metered:
		if m.RMS[0] <= 0 || len(m.Peaks.Peaks) != 128 {
			t.Fatalf("bad metering %+v", m)
		}
	default:
		t.Fatal("meter callback did not fire")
	}
	select {
	case got := <-tapped:
		if got != len(buf) {
			t.Fatalf("tap samples=%d", got)
		}
	default:
		t.Fatal("PCM tap did not fire")
	}

	mixer.SetMuted(true)
	_, _ = mixer.Read(buf)
	mixer.SetStemLevels(model.StemLevels{Vocals: 1, Accompaniment: 4, Master: 1})
	buf = make([]float32, 4096)
	_, _ = mixer.Read(buf)
	for i, sample := range buf {
		if math.Abs(float64(sample)) > 1 {
			t.Fatalf("limited sample %d outside unit range: %f", i, sample)
		}
	}
}

func TestMixerSeekPositionAndEOF(t *testing.T) {
	mixer, err := NewMixer([]StemTrack{{Role: StemRoleOriginal, PCM: constantPCM(100, 0.1, 0.1), Volume: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := mixer.SetPosition(50); err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 200) // 100 frames, beyond the 50 remaining
	n, err := mixer.Read(buf)
	if err != io.EOF {
		t.Fatalf("err=%v, want EOF", err)
	}
	if n != 100 {
		t.Fatalf("samples=%d, want 100", n)
	}
	if mixer.SourcePositionFrame() != 100 {
		t.Fatalf("position=%d", mixer.SourcePositionFrame())
	}
}

func TestQueueCoordinatorRotationAndOrdering(t *testing.T) {
	queue := NewQueueCoordinator()
	queue.SetRotationSingers([]string{"A", "B"})
	queue.SetRotationActive(true)
	first := queue.Add(model.QueueItem{SongID: "one"})
	second := queue.Add(model.QueueItem{SongID: "two"})
	if first.Singer == nil || *first.Singer != "A" || second.Singer == nil || *second.Singer != "B" {
		t.Fatalf("rotation assignment failed: %+v %+v", first.Singer, second.Singer)
	}
	if !queue.Reorder(second.ID, 0) {
		t.Fatal("reorder failed")
	}
	items, _ := queue.Snapshot()
	if items[0].SongID != "two" {
		t.Fatalf("order=%+v", items)
	}
	if !queue.AssignSinger(second.ID, nil) {
		t.Fatal("assign failed")
	}
	if !queue.Remove(first.ID) {
		t.Fatal("remove failed")
	}
	if next := queue.Pop(); next == nil || next.SongID != "two" {
		t.Fatalf("pop=%+v", next)
	}
	queue.Clear()
	items, _ = queue.Snapshot()
	if len(items) != 0 {
		t.Fatalf("clear left %+v", items)
	}
}

func TestMixerSourceClockTracksTempoAndReachesEnd(t *testing.T) {
	rate := 8000
	pcm := constantPCM(rate*2, 0.2, 0.2)
	pcm.SampleRate = rate
	mixer, err := NewMixer([]StemTrack{{Role: StemRoleOriginal, PCM: pcm, Volume: 1}})
	if err != nil {
		t.Fatal(err)
	}
	mixer.SetTempoRate(0.5)
	buf := make([]float32, rate*2) // one output second at the source rate
	n, err := mixer.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(buf) {
		t.Fatalf("read samples=%d want %d", n, len(buf))
	}
	position := mixer.SourcePositionMS()
	if position < 450 || position > 550 {
		t.Fatalf("half-tempo source position=%dms, want about 500ms", position)
	}
	total := n
	for err == nil {
		n, err = mixer.Read(buf)
		total += n
	}
	outputFrames := total / 2
	if outputFrames < rate*4-600 || outputFrames > rate*4+600 {
		t.Fatalf("two-second song at half tempo rendered %d frames, want about %d", outputFrames, rate*4)
	}
	finalPosition := mixer.SourcePositionMS()
	if finalPosition < 1900 || finalPosition > 2000 {
		t.Fatalf("final source position=%dms", finalPosition)
	}
}

func TestMixerVolumeControlsClampToUnity(t *testing.T) {
	mixer := MustMixer([]StemTrack{{Role: StemRoleVocals, PCM: constantPCM(32, 1, 1), Volume: 1}})
	mixer.SetStemLevels(model.StemLevels{Master: 4, Vocals: 2, Accompaniment: 2, Drums: 2, Bass: 2, Other: 2})
	levels := mixer.StemLevels()
	if levels.Master != 1 || levels.Vocals != 1 {
		t.Fatalf("volumes not clamped: %+v", levels)
	}
	mixer.SetStemLevels(model.StemLevels{Master: -1, Vocals: -1})
	levels = mixer.StemLevels()
	if levels.Master != 0 || levels.Vocals != 0 {
		t.Fatalf("negative volumes not clamped: %+v", levels)
	}
}
