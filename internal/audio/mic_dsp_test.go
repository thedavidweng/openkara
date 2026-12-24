package audio

import (
	"math"
	"math/rand/v2"
	"testing"
)

func TestMicRingPushPopSkipClearAndWrap(t *testing.T) {
	ring := newMicRing(4)
	if got := ring.push([]float32{0.1, 0.2, 0.3}); got != 3 {
		t.Fatalf("push = %d", got)
	}
	for _, want := range []float32{0.1, 0.2, 0.3} {
		got, ok := ring.pop()
		if !ok || got != want {
			t.Fatalf("pop = %v, %v; want %v", got, ok, want)
		}
	}
	if got := ring.push([]float32{1, 1, 1, 1, 1, 1}); got != 4 {
		t.Fatalf("full push = %d", got)
	}
	ring.skip(3)
	got, ok := ring.pop()
	if !ok || got != 1 {
		t.Fatalf("pop after skip = %v, %v", got, ok)
	}
	ring.clear()
	if ring.available() != 0 {
		t.Fatalf("available after clear = %d", ring.available())
	}
	for round := range 10 {
		base := float32(round * 10)
		ring.push([]float32{base, base + 1, base + 2})
		for i := range 3 {
			got, ok := ring.pop()
			if !ok || got != base+float32(i) {
				t.Fatalf("round %d pop %d = %v, %v", round, i, got, ok)
			}
		}
	}
}

func micTestBus(rate int, latency micLatency) (*micBus, uint64) {
	bus := newMicBus()
	bus.setReverb(0)
	bus.popFilter.Store(false)
	owner := bus.attachInput(uint32(rate), latency)
	return bus, owner
}

func constantSamples(value float32, count int) []float32 {
	samples := make([]float32, count)
	for i := range samples {
		samples[i] = value
	}
	return samples
}

func TestMicMixerWithoutASingerLeavesMusicUntouched(t *testing.T) {
	bus := newMicBus()
	owner := bus.attachInput(48000, micLatencyWired)
	bus.pushInput(owner, constantSamples(0.5, 4800))
	bus.detachInput(owner)
	mixer := newMicMixer(48000)
	output := constantSamples(0.1, 256)
	mixer.mixInto(bus, output, 2)
	for i, sample := range output {
		if sample != 0.1 {
			t.Fatalf("output[%d] = %v", i, sample)
		}
	}
}

func TestMicMixerAddsVoiceToEveryChannelAfterPrefill(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyWired)
	mixer := newMicMixer(48000)
	mixer.mixInto(bus, make([]float32, 4), 2)
	bus.pushInput(owner, constantSamples(0.25, 1500))
	output := make([]float32, 512)
	mixer.mixInto(bus, output, 2)
	for i, sample := range output[256:] {
		if math.Abs(float64(sample-0.25)) > 1e-4 {
			t.Fatalf("output[%d] = %v", i+256, sample)
		}
	}
	for frame := 0; frame < len(output); frame += 2 {
		if output[frame] != output[frame+1] {
			t.Fatalf("channels differ at frame %d", frame/2)
		}
	}
}

func TestMicMixerWaitsForPrefill(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyWired)
	mixer := newMicMixer(48000)
	mixer.mixInto(bus, make([]float32, 2), 2)
	bus.pushInput(owner, constantSamples(0.5, 100))
	output := make([]float32, 64)
	mixer.mixInto(bus, output, 2)
	for i, sample := range output {
		if sample != 0 {
			t.Fatalf("output[%d] = %v", i, sample)
		}
	}
}

func TestMicMixerTrimsBacklogAndResamples(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyWired)
	mixer := newMicMixer(48000)
	mixer.mixInto(bus, make([]float32, 2), 2)
	bus.pushInput(owner, constantSamples(0.1, 20000))
	mixer.mixInto(bus, make([]float32, 2), 2)
	if got := bus.ring.available(); got > 48000*40/1000 {
		t.Fatalf("backlog = %d", got)
	}

	lowRate, lowOwner := micTestBus(16000, micLatencyWired)
	lowMixer := newMicMixer(48000)
	lowMixer.mixInto(lowRate, make([]float32, 1), 1)
	lowRate.pushInput(lowOwner, constantSamples(0.2, 250))
	output := make([]float32, 600)
	lowMixer.mixInto(lowRate, output, 1)
	consumed := 250 - lowRate.ring.available()
	if consumed < 195 || consumed > 210 {
		t.Fatalf("consumed = %d", consumed)
	}
}

func TestMicMixerDropoutsGrowMarginAndQuietRelaxesIt(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyNetwork)
	mixer := newMicMixer(48000)
	mixer.mixInto(bus, make([]float32, 2), 2)
	if mixer.marginMS != micLatencyNetwork.TargetMS {
		t.Fatalf("initial margin = %d", mixer.marginMS)
	}
	for range 3 {
		bus.pushInput(owner, constantSamples(0.1, 48000*40/1000))
		for range 5 {
			mixer.mixInto(bus, make([]float32, 480*2), 2)
		}
	}
	grown := mixer.marginMS
	if grown != micLatencyNetwork.TargetMS+3*micMarginBumpMS {
		t.Fatalf("grown margin = %d", grown)
	}
	const block = 480
	for range 5 * 48000 / block {
		bus.pushInput(owner, constantSamples(0.1, block))
		mixer.mixInto(bus, make([]float32, block*2), 2)
	}
	if mixer.marginMS != micLatencyNetwork.TargetMS {
		t.Fatalf("relaxed margin = %d, want %d", mixer.marginMS, micLatencyNetwork.TargetMS)
	}
}

// A stalled network delivers what it held back all at once. The singer must
// hear the present afterwards, not that backlog.
func TestMicMixerDropsTheBacklogAfterAStall(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyNetwork)
	mixer := newMicMixer(48000)
	const block = 256
	output := make([]float32, block*2)
	play := func(blocks int) {
		for range blocks {
			bus.pushInput(owner, constantSamples(0.5, block))
			clear(output)
			mixer.mixInto(bus, output, 2)
		}
	}
	play(100)
	const stalled = 20 // about 107 ms
	last := output[len(output)-1]
	for range stalled {
		clear(output)
		mixer.mixInto(bus, output, 2)
		for i := 0; i < len(output); i += 2 {
			if step := abs32(output[i] - last); step > 0.03 {
				t.Fatalf("the voice jumped by %v at the stall", step)
			}
			last = output[i]
		}
	}
	bus.pushInput(owner, constantSamples(0.5, stalled*block))
	play(1)
	limit := micFramesFor(48000, micLatencyNetwork.TargetMS+micMarginBumpMS+micLatencyNetwork.ExcessMS)
	if waiting := bus.ring.available(); waiting > limit {
		t.Fatalf("%d frames still wait after the stall, want at most %d", waiting, limit)
	}
}

// The microphone hears the speaker 75 ms late and louder than what it sent, so
// every trip around the room adds 6 dB.
func TestMicMixerEndsAHowl(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyNetwork)
	mixer := newMicMixer(48000)
	const block, delay, seconds = 128, 3600, 8
	speaker := make([]float32, delay+seconds*48000)
	noise := rand.New(rand.NewPCG(1, 2))
	heard, output := make([]float32, block), make([]float32, block)
	for at := delay; at+block <= len(speaker); at += block {
		for i := range heard {
			heard[i] = 0.05*float32(noise.NormFloat64()) + 2*speaker[at+i-delay]
		}
		bus.pushInput(owner, heard)
		clear(output)
		mixer.mixInto(bus, output, 1)
		copy(speaker[at:], output)
	}
	energy := 0.0
	for _, sample := range speaker[len(speaker)-4*48000:] {
		energy += float64(sample * sample)
	}
	if rms := math.Sqrt(energy / (4 * 48000)); rms > micGuardCeiling/2 {
		t.Fatalf("still howling at %.2f RMS", rms)
	}
}

func TestMicGuardLeavesANormalVoiceAlone(t *testing.T) {
	guard := newMicGuard(48000)
	for i := range 2 * 48000 {
		voice := 0.3 * float32(math.Sin(float64(i)*0.03))
		if got := guard.process(voice); got != voice {
			t.Fatalf("sample %d changed from %v to %v", i, voice, got)
		}
	}
}

func TestMicMixerGainLimitsOutput(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyWired)
	bus.setGain(2)
	mixer := newMicMixer(48000)
	mixer.mixInto(bus, make([]float32, 2), 2)
	bus.pushInput(owner, constantSamples(0.9, 4000))
	output := constantSamples(0.9, 1024)
	mixer.mixInto(bus, output, 2)
	for i, sample := range output {
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) || math.Abs(float64(sample)) > 1 {
			t.Fatalf("output[%d] = %v", i, sample)
		}
	}
}

func TestMicReverbSilenceImpulseAndReset(t *testing.T) {
	reverb := newMicReverb(48000)
	for range 4800 {
		if got := reverb.process(0); got != 0 {
			t.Fatalf("silence produced %v", got)
		}
	}
	reverb.process(1)
	early, late := float64(0), float64(0)
	for i := range 96000 {
		sample := reverb.process(0)
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) || math.Abs(float64(sample)) >= 1 {
			t.Fatalf("tail sample %d = %v", i, sample)
		}
		if i < 4800 {
			early += math.Abs(float64(sample))
		}
		if i >= 91200 {
			late += math.Abs(float64(sample))
		}
	}
	if early == 0 || late >= early*0.05 {
		t.Fatalf("tail early %v late %v", early, late)
	}
	reverb.reset()
	for range 2000 {
		if got := reverb.process(0); got != 0 {
			t.Fatalf("reset tail produced %v", got)
		}
	}
}

func micSettledPeak(filter *micPopFilter, hz, amplitude float32) float32 {
	const rate = 48000
	peak := float32(0)
	for n := range rate {
		sample := filter.process(amplitude * float32(math.Sin(2*math.Pi*float64(hz)*float64(n)/rate)))
		if n >= rate/2 {
			peak = max(peak, abs32(sample))
		}
	}
	return peak
}

func TestMicPopFilterPassesVoiceAndCutsRumble(t *testing.T) {
	const rate = 48000
	if peak := micSettledPeak(newMicPopFilter(rate), 220, 0.5); peak <= 0.47 {
		t.Fatalf("220 Hz peak = %v", peak)
	}
	if peak := micSettledPeak(newMicPopFilter(rate), 1000, 0.5); peak <= 0.49 {
		t.Fatalf("1 kHz peak = %v", peak)
	}
	if peak := micSettledPeak(newMicPopFilter(rate), 40, 0.8); peak >= 0.08 {
		t.Fatalf("40 Hz peak = %v", peak)
	}
}

func TestMicMixerReportsInputLevel(t *testing.T) {
	bus, owner := micTestBus(48000, micLatencyWired)
	mixer := newMicMixer(48000)
	mixer.mixInto(bus, make([]float32, 2), 2)
	bus.pushInput(owner, constantSamples(0.4, 2000))
	mixer.mixInto(bus, make([]float32, 512), 2)
	if got := bus.takeLevel(); got < 0.39 || got > 0.41 {
		t.Fatalf("level = %v", got)
	}
	if got := bus.takeLevel(); got != 0 {
		t.Fatalf("level did not reset: %v", got)
	}
}

func TestMicPopFilterCutoffRecoversAfterPop(t *testing.T) {
	const rate = 48000
	filter := newMicPopFilter(rate)
	for n := range rate / 20 {
		filter.process(0.8 * float32(math.Sin(2*math.Pi*40*float64(n)/rate)))
	}
	peak := float32(0)
	for n := range rate {
		sample := filter.process(0.5 * float32(math.Sin(2*math.Pi*220*float64(n)/rate)))
		if n >= rate/2 {
			peak = max(peak, abs32(sample))
		}
	}
	if peak <= 0.47 {
		t.Fatalf("recovered 220 Hz peak = %v", peak)
	}
}

func TestMicPopFilterDucksThumpAndLetsHeldLowNoteThrough(t *testing.T) {
	const rate = 48000
	filter := newMicPopFilter(rate)
	peak := float32(0)
	for n := range rate / 5 {
		time := float64(n) / rate
		sample := filter.process(0.8 * float32(math.Exp(-time/0.025)) * float32(math.Sin(2*math.Pi*90*time)))
		peak = max(peak, abs32(sample))
	}
	if peak >= 0.32 {
		t.Fatalf("thump peak = %v", peak)
	}
	if peak := micSettledPeak(newMicPopFilter(rate), 110, 0.5); peak <= 0.28 {
		t.Fatalf("110 Hz peak = %v", peak)
	}
}
