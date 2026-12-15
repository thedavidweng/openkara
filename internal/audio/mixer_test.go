package audio

import (
	"io"
	"math"
	"sync/atomic"
	"testing"
	"time"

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
		if len(m.Peaks.Peaks) != 128 {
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
	if mixer.SourcePositionMS() != 2 {
		t.Fatalf("position=%dms", mixer.SourcePositionMS())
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

func TestZeroQueueCoordinatorPublishes(t *testing.T) {
	var queue QueueCoordinator
	published := make(chan []model.QueueItem, 1)
	queue.SetOnChange(func(items []model.QueueItem, _ []string, _ model.RotationState) {
		published <- items
	})
	queue.Add(model.QueueItem{SongID: "first"})
	select {
	case items := <-published:
		if len(items) != 1 || items[0].SongID != "first" {
			t.Fatalf("first zero-value queue update: %+v", items)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first callback waited for a nonexistent predecessor")
	}
}

func TestQueueCoordinatorPublishesInMutationOrder(t *testing.T) {
	queue := NewQueueCoordinator()
	entered := make(chan int, 2)
	release := make(chan struct{})
	lengths := make(chan int, 2)
	var first atomic.Bool
	queue.SetOnChange(func(items []model.QueueItem, _ []string, _ model.RotationState) {
		entered <- len(items)
		if first.CompareAndSwap(false, true) {
			<-release
		}
		lengths <- len(items)
	})
	queue.Add(model.QueueItem{SongID: "one"})
	if got := <-entered; got != 1 {
		t.Fatalf("first queue callback saw %d items, want 1", got)
	}
	queue.Add(model.QueueItem{SongID: "two"})
	// The later callback must not start while the earlier one is still running.
	// Ordered publication never enters here, so the wait cannot fail correct code.
	select {
	case got := <-entered:
		t.Fatalf("queue callback for %d items started before the earlier one finished", got)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for _, want := range []int{1, 2} {
		select {
		case got := <-lengths:
			if got != want {
				t.Fatalf("queue callback length=%d, want %d", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for queue callback length %d", want)
		}
	}
}

func TestPitchTempoClampsUsePlaybackControlRange(t *testing.T) {
	if got := ClampSemitones(-12); got != -6 {
		t.Fatalf("low pitch clamp=%d, want -6", got)
	}
	if got := ClampSemitones(12); got != 6 {
		t.Fatalf("high pitch clamp=%d, want 6", got)
	}
	if got := ClampTempo(0.2); got != 0.5 {
		t.Fatalf("low tempo clamp=%v, want 0.5", got)
	}
	if got := ClampTempo(2); got != 1.5 {
		t.Fatalf("high tempo clamp=%v, want 1.5", got)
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

type shortReadDecoder struct {
	pcm       PCM
	frame     int64
	maxFrames int
	seeks     int
}

func (d *shortReadDecoder) SampleRate() int { return d.pcm.SampleRate }
func (d *shortReadDecoder) Channels() int   { return d.pcm.Channels }
func (d *shortReadDecoder) Len() int64      { return int64(d.pcm.Frames()) }
func (d *shortReadDecoder) SetPosition(frame int64) error {
	d.frame = frame
	d.seeks++
	return nil
}
func (d *shortReadDecoder) Read(buf []float32) (int, error) {
	frames := min(len(buf)/d.pcm.Channels, d.maxFrames, d.pcm.Frames()-int(d.frame))
	if frames <= 0 {
		return 0, io.EOF
	}
	start := int(d.frame) * d.pcm.Channels
	n := frames * d.pcm.Channels
	copy(buf, d.pcm.Samples[start:start+n])
	d.frame += int64(frames)
	return n, nil
}

func TestMixerReadsStreamingDecoderAcrossShortReads(t *testing.T) {
	pcm := constantPCM(4096, 0.2, 0.15)
	decoder := &shortReadDecoder{pcm: pcm, maxFrames: 257}
	track := StemTrack{Role: StemRoleOriginal, PCM: PCM{SampleRate: pcm.SampleRate, Channels: pcm.Channels, DeclaredFrames: int64(pcm.Frames())}, Stream: decoder, Volume: 1}
	mixer, err := NewMixer([]StemTrack{track})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 2048) // 1024 frames, larger than one decoder read.
	for read := 0; read < 4; read++ {
		n, err := mixer.Read(buf)
		if err != nil || n != len(buf) {
			t.Fatalf("read %d samples=%d err=%v", read, n, err)
		}
		for i, sample := range buf {
			want := float32(0.2)
			if i%2 == 1 {
				want = 0.15
			}
			if sample != want {
				t.Fatalf("read %d sample %d=%v, want %v", read, i, sample, want)
			}
		}
	}
	if decoder.seeks != 1 {
		t.Fatalf("decoder seeks=%d, want only the initial positioning", decoder.seeks)
	}
}

func TestQueueCoordinatorSetRotationStateUsesPersistedPosition(t *testing.T) {
	queue := NewQueueCoordinator()
	queue.SetRotationState(model.RotationState{SingerNames: []string{"A", "B"}, CurrentIndex: 1, Mode: model.RotationRoundRobin, Active: true})
	first := queue.Add(model.QueueItem{SongID: "one"})
	second := queue.Add(model.QueueItem{SongID: "two"})
	if first.Singer == nil || *first.Singer != "B" || second.Singer == nil || *second.Singer != "A" {
		t.Fatalf("persisted rotation position was not used: %+v %+v", first.Singer, second.Singer)
	}

	queue.SetRotationState(model.RotationState{SingerNames: []string{"A", "B"}, CurrentIndex: 1, Mode: model.RotationSingle, Active: true})
	third := queue.Add(model.QueueItem{SongID: "three"})
	fourth := queue.Add(model.QueueItem{SongID: "four"})
	if third.Singer == nil || *third.Singer != "B" || fourth.Singer == nil || *fourth.Singer != "B" {
		t.Fatalf("single-singer rotation advanced or misassigned: %+v %+v", third.Singer, fourth.Singer)
	}
}
