package audio

import (
	"encoding/binary"
	"math"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type micCapturedChunk struct {
	samples []float32
}

const (
	micLatencyClickFrames = 240
	micLatencyClicks      = 8
	micLatencyClickGap    = 16384
)

// TestMicRoundTripLatency plays short noise bursts after the monitor mix. The
// direct burst reaches the microphone acoustically, returns through the monitor
// and is mixed into the output a second time. Since both events are copied from
// the same output render stream, their frame distance is the user-facing input
// to output round trip plus the small speaker-to-microphone air path.
func TestMicRoundTripLatency(t *testing.T) {
	requireMicHardwareTest(t, "OPENKARA_MIC_LATENCY_TEST")
	if !micCaptureSupported() {
		t.Skip("microphone capture is unsupported on this platform")
	}

	bus := newMicBus()
	bus.setEnabled(true)
	bus.setGain(0.8)
	bus.setReverb(0)
	mixer := newMicMixer(micMonitorSampleRate)

	var captureMu sync.Mutex
	var chunks []micCapturedChunk
	var owner atomic.Uint64
	input, inputRate, inputName, err := openMicInput("", false, func(pcm []float32) {
		copied := append([]float32(nil), pcm...)
		captureMu.Lock()
		chunks = append(chunks, micCapturedChunk{samples: copied})
		captureMu.Unlock()
		current := owner.Load()
		if current == 0 {
			return
		}
		bus.pushInput(current, pcm)
	})
	if err != nil {
		t.Skipf("open microphone: %v", err)
	}
	defer input.Close()
	owner.Store(bus.attachInput(uint32(inputRate), micLatencyWired))

	clickStarts := make([]int64, micLatencyClicks)
	for i := range clickStarts {
		clickStarts[i] = 49152 + int64(i)*micLatencyClickGap
	}
	var frame int64
	var renderedMu sync.Mutex
	rendered := make([]float32, 0, 4*micMonitorSampleRate)
	renderedBlock := make([]float32, 0, 4096)
	render := func(output []float32) {
		mixer.mixInto(bus, output, 2)
		for index := 0; index < len(output); index += 2 {
			age := int64(-1)
			for _, start := range clickStarts {
				if frame >= start && frame < start+micLatencyClickFrames {
					age = frame - start
					break
				}
			}
			if age >= 0 {
				sample := micLatencyClickSample(age)
				output[index] += sample
				output[index+1] += sample
			}
			renderedBlock = append(renderedBlock, output[index])
			frame++
		}
		renderedMu.Lock()
		rendered = append(rendered, renderedBlock...)
		renderedMu.Unlock()
		renderedBlock = renderedBlock[:0]
	}
	output, err := openMicOutput(render, false)
	if err != nil {
		t.Skipf("open microphone monitor output: %v", err)
	}
	time.Sleep(3900 * time.Millisecond)
	if err := output.Close(); err != nil {
		t.Fatalf("close monitor output: %v", err)
	}
	if err := input.Close(); err != nil {
		t.Fatalf("close microphone input: %v", err)
	}

	renderedMu.Lock()
	rendered = append([]float32(nil), rendered...)
	renderedMu.Unlock()
	if len(rendered) == 0 {
		t.Fatal("no monitor output rendered")
	}
	if path := os.Getenv("OPENKARA_MIC_LATENCY_OUTPUT"); path != "" {
		writeFloat32Artifact(t, path, rendered)
	}
	if path := os.Getenv("OPENKARA_MIC_LATENCY_CAPTURE"); path != "" {
		writeFloat32Artifact(t, path, flattenMicCapture(chunks))
	}
	lastClickEnd := clickStarts[len(clickStarts)-1] + micLatencyClickFrames
	if int64(len(rendered)) <= lastClickEnd {
		t.Fatalf("rendered %d frames, missing click tail at %d", len(rendered), lastClickEnd)
	}

	template := make([]float32, micLatencyClickFrames)
	for age := range template {
		template[age] = micLatencyClickSample(int64(age))
	}
	templateEnergy := float64(0)
	for _, coefficient := range template {
		templateEnergy += float64(coefficient * coefficient)
	}

	latencies := make([]float64, 0, micLatencyClicks)
	for click, start := range clickStarts {
		searchStart := start + micLatencyClickFrames + int64(micMonitorSampleRate/500) // 2 ms
		searchEnd := start + int64(150*micMonitorSampleRate/1000)
		noiseStart := max(int64(micMonitorSampleRate/2), start-int64(110*micMonitorSampleRate/1000))
		noiseEnd := start - int64(10*micMonitorSampleRate/1000)
		noise := micRawCorrelationPeak(rendered, template, templateEnergy, noiseStart, noiseEnd)
		echoFrame, echoScore := micRawCorrelationPeakAt(rendered, template, templateEnergy, searchStart, searchEnd)
		if echoFrame < 0 || echoScore < max(0.0015, noise*2) {
			t.Logf("click %d: no monitored echo in rendered output (echo %.5f, noise %.5f)", click, echoScore, noise)
			continue
		}
		latency := float64(echoFrame-start) * 1000 / micMonitorSampleRate
		latencies = append(latencies, latency)
		t.Logf("click %d: echo correlation %.5f, noise %.5f, output-frame round trip %.2f ms", click, echoScore, noise, latency)
	}
	if len(latencies) < 3 {
		t.Fatalf("measured %d clicks; need at least 3 (input %s)", len(latencies), inputName)
	}
	sort.Float64s(latencies)
	median := latencies[len(latencies)/2]
	t.Logf("median monitor round-trip latency: %.2f ms over %d clicks using %s (includes speaker-to-microphone air path)", median, len(latencies), inputName)
	// The 40 ms wired budget bounds the monitor jitter ring, not USB input,
	// CoreAudio output and the acoustic fixture. Treat 100 ms as the sanity
	// ceiling for this manual hardware measurement instead.
	if median > 100 {
		t.Fatalf("median latency %.2f ms exceeds the 100 ms sanity ceiling", median)
	}
}

func writeFloat32Artifact(t *testing.T, path string, samples []float32) {
	t.Helper()
	raw := make([]byte, 4*len(samples))
	for i, sample := range samples {
		binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(sample))
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write latency artifact: %v", err)
	}
}

func flattenMicCapture(chunks []micCapturedChunk) []float32 {
	total := 0
	for _, chunk := range chunks {
		total += len(chunk.samples)
	}
	out := make([]float32, 0, total)
	for _, chunk := range chunks {
		out = append(out, chunk.samples...)
	}
	return out
}

func micLatencyClickSample(age int64) float32 {
	// A deterministic noise burst: its correlation peak is sharp even when
	// the microphone and room color the acoustic signal.
	state := uint32(1) + uint32(age)*747796405
	state = state*747796405 + 2891336453
	return 0.9 * (2*float32(state>>9)/float32(1<<23) - 1)
}

func micRawCorrelationPeak(samples, template []float32, templateEnergy float64, start, end int64) float64 {
	_, peak := micRawCorrelationPeakAt(samples, template, templateEnergy, start, end)
	return peak
}

func micRawCorrelationPeakAt(samples, template []float32, templateEnergy float64, start, end int64) (int64, float64) {
	if start < 0 {
		start = 0
	}
	best := int64(-1)
	bestScore := float64(0)
	for frame := start; frame+int64(len(template)) < int64(len(samples)) && frame < end; frame++ {
		sum := float64(0)
		for j, coefficient := range template {
			sum += float64(samples[frame+int64(j)] * coefficient)
		}
		if score := math.Abs(sum) / templateEnergy; score > bestScore {
			best, bestScore = frame, score
		}
	}
	return best, bestScore
}
