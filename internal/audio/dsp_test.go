package audio

import (
	"math"
	"testing"
)

func TestPitchTempoPassthroughAndIndependentDuration(t *testing.T) {
	frames := 4096
	input := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		v := float32(math.Sin(2 * math.Pi * float64(i) / 128))
		input[i*2] = v
		input[i*2+1] = v
	}
	pass := ProcessStereoPitchTempo(input, 0, 1)
	if len(pass) != len(input) {
		t.Fatalf("passthrough frames=%d, want %d", len(pass)/2, frames)
	}
	for i := 0; i < 32; i++ {
		if math.Abs(float64(pass[i]-input[i])) > 1e-6 {
			t.Fatalf("passthrough sample %d changed %f -> %f", i, input[i], pass[i])
		}
	}

	fast := ProcessStereoPitchTempo(input, 0, 2)
	gotFrames := len(fast) / 2
	expected := frames / 2
	if gotFrames < expected-600 || gotFrames > expected+600 {
		t.Fatalf("tempo 2 output frames=%d, expected around %d", gotFrames, expected)
	}
	pitched := ProcessStereoPitchTempo(input, 12, 1)
	pitchedFrames := len(pitched) / 2
	if pitchedFrames < frames-900 || pitchedFrames > frames+900 {
		t.Fatalf("pitch output frames=%d, expected duration near %d", pitchedFrames, frames)
	}
}

func TestSoftLimit(t *testing.T) {
	if SoftLimit(0.5) != 0.5 {
		t.Fatal("below-threshold sample changed")
	}
	for _, x := range []float32{2, 100, -100} {
		if y := SoftLimit(x); math.Abs(float64(y)) > 1 {
			t.Fatalf("soft limit %f -> %f outside unit range", x, y)
		}
	}
	if SoftLimit(float32(math.Inf(1))) != 0 || SoftLimit(float32(math.NaN())) != 0 {
		t.Fatal("non-finite samples were not sanitized")
	}
	below := SoftLimit(LimiterThreshold - 1e-4)
	above := SoftLimit(LimiterThreshold + 1e-4)
	slope := (above - below) / 2e-4
	if math.Abs(float64(slope-1)) > 0.05 {
		t.Fatalf("limiter slope at threshold=%f, want near 1", slope)
	}
}

func measureSineRMS(samples []float32, channels int) float64 {
	var sum float64
	var count int
	for i := 0; i+1 < len(samples); i += channels {
		sum += float64(samples[i]) * float64(samples[i])
		count++
	}
	return math.Sqrt(sum / float64(count))
}

func TestEQFrequencyResponseAndBypass(t *testing.T) {
	rate := 48000
	frames := rate / 2
	samples := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		v := float32(0.2 * math.Sin(2*math.Pi*230*float64(i)/float64(rate)))
		samples[i*2] = v
		samples[i*2+1] = v
	}
	bypass := append([]float32(nil), samples...)
	eq := NewOpenKaraEQ(float32(rate), 2)
	eq.Process(bypass)
	for i := range samples {
		if math.Abs(float64(bypass[i]-samples[i])) > 1e-6 {
			t.Fatalf("disabled flat EQ changed sample %d", i)
		}
	}

	gains := [5]float32{0, 6, 0, 0, 0}
	if err := eq.SetGains(gains[:]); err != nil {
		t.Fatal(err)
	}
	eq.SetEnabled(true)
	wet := append([]float32(nil), samples...)
	eq.Process(wet)
	inRMS := measureSineRMS(samples[rate/10*2:], 2)
	outRMS := measureSineRMS(wet[rate/10*2:], 2)
	if outRMS < inRMS*1.45 {
		t.Fatalf("230Hz +6dB boost RMS ratio=%f, want clearly boosted", outRMS/inRMS)
	}
}

func TestTenBandShelfCoefficientsAreStable(t *testing.T) {
	specs := make([]EQBandSpec, 0, len(TenBandEQFrequenciesHz))
	for i, frequency := range TenBandEQFrequenciesHz {
		kind := BiquadPeaking
		if i == 0 {
			kind = BiquadLowShelf
		}
		if i == len(TenBandEQFrequenciesHz)-1 {
			kind = BiquadHighShelf
		}
		specs = append(specs, EQBandSpec{FrequencyHz: frequency, Q: EQQ, Kind: kind, GainDB: 3})
	}
	eq := NewParametricEQ(48000, 2, specs)
	eq.SetEnabled(true)
	buf := make([]float32, 2048)
	for i := range buf {
		buf[i] = 0.1
	}
	eq.Process(buf)
	for i, sample := range buf {
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
			t.Fatalf("ten-band EQ produced non-finite sample at %d", i)
		}
	}
}

func TestResampleLinear(t *testing.T) {
	in := []float32{0, 0, 1, 1}
	out, err := ResampleLinear(in, 2, 2, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 8 {
		t.Fatalf("len=%d, want 8", len(out))
	}
	if math.Abs(float64(out[2]-0.5)) > 1e-6 {
		t.Fatalf("interpolated sample=%f, want 0.5", out[2])
	}
}

func TestWaveformPeaks(t *testing.T) {
	pcm := PCM{SampleRate: 48000, Channels: 1, Samples: []float32{0.1, 0.2, 0.9, -0.4}}
	peaks, err := ComputeWaveformPeaks(pcm, 24)
	if err != nil {
		t.Fatal(err)
	}
	if len(peaks) != 24 {
		t.Fatalf("len=%d", len(peaks))
	}
	for i := 0; i < 6; i++ {
		if math.Abs(float64(peaks[i]-0.1)) > 1e-6 {
			t.Fatalf("bucket %d=%f", i, peaks[i])
		}
	}
	maximum := float32(0)
	for _, peak := range peaks {
		if peak > maximum {
			maximum = peak
		}
	}
	if maximum != 0.9 {
		t.Fatalf("maximum=%f", maximum)
	}
	if _, err := ComputeWaveformPeaks(pcm, 23); err == nil {
		t.Fatal("invalid bucket count accepted")
	}
}

func TestEqualPowerAndEffectiveCrossfadeBounds(t *testing.T) {
	outgoing, incoming := EqualPowerGains(0, 101)
	if outgoing != 1 || incoming != 0 {
		t.Fatalf("start gains=(%f,%f)", outgoing, incoming)
	}
	outgoing, incoming = EqualPowerGains(100, 101)
	if math.Abs(float64(outgoing)) > 1e-6 || math.Abs(float64(incoming-1)) > 1e-6 {
		t.Fatalf("end gains=(%f,%f)", outgoing, incoming)
	}
	outgoing, incoming = EqualPowerGains(50, 101)
	if math.Abs(float64(outgoing-incoming)) > 0.01 || math.Abs(float64(outgoing*outgoing+incoming*incoming-1)) > 0.01 {
		t.Fatalf("middle gains are not equal-power: (%f,%f)", outgoing, incoming)
	}
	frames, ok := EffectiveOverlapFrames(1000, 48000, 96000, 96000, 48000)
	if !ok || frames != 48000 {
		t.Fatalf("effective frames=%d ok=%v", frames, ok)
	}
	if _, ok := EffectiveOverlapFrames(100, 48000, 96000, 96000, 48000); ok {
		t.Fatal("sub-500ms overlap should fall back to gapless")
	}
	if _, ok := EffectiveOverlapFrames(1000, 48000, 47999, 96000, 47999); ok {
		t.Fatal("overlap longer than half the outgoing song should fall back when below floor")
	}
}
