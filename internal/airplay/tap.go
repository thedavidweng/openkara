package airplay

import "sync"

const outputSampleRate = 44100

type pcmChunk struct {
	rate     uint32
	channels uint16
	samples  []float32
}

// AudioTap is the non-blocking PCM handoff seam used by the engine wiring.
// PushInterleaved only copies and queues samples. The encoder goroutine does
// format conversion and resampling in Drain44100.
type AudioTap struct {
	mu        sync.Mutex
	maxChunks int
	chunks    []pcmChunk
	pending   []float32
}

func NewAudioTap(maxChunks int) *AudioTap {
	if maxChunks <= 0 {
		maxChunks = 1
	}
	return &AudioTap{maxChunks: maxChunks}
}

func (t *AudioTap) PushInterleaved(rate uint32, channels uint16, samples []float32) {
	if rate == 0 || channels == 0 || len(samples) < int(channels) {
		return
	}
	if !t.mu.TryLock() {
		return
	}
	copied := append([]float32(nil), samples...)
	t.chunks = append(t.chunks, pcmChunk{rate: rate, channels: channels, samples: copied})
	for len(t.chunks) > t.maxChunks {
		t.chunks = t.chunks[1:]
	}
	t.mu.Unlock()
}

// Reset discards audio captured before a pause, seek, or transport change.
func (t *AudioTap) Reset() {
	t.mu.Lock()
	t.chunks = nil
	t.pending = nil
	t.mu.Unlock()
}

// Drain44100 returns exactly frames stereo frames at 44.1 kHz, padded with
// silence while playback is paused or the input is underrun.
func (t *AudioTap) Drain44100(frames int) []float32 {
	out := make([]float32, frames*2)
	if frames <= 0 {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, chunk := range t.chunks {
		t.pending = append(t.pending, resampleStereo44100(chunk)...)
	}
	t.chunks = nil
	// Keep at most one second queued. Larger amounts mean the receiver would
	// hear the past after a seek or pause.
	if maxPending := outputSampleRate * 2; len(t.pending) > maxPending {
		t.pending = append([]float32(nil), t.pending[len(t.pending)-maxPending:]...)
	}
	copied := copy(out, t.pending)
	t.pending = t.pending[copied:]
	return out
}

func resampleStereo44100(chunk pcmChunk) []float32 {
	channels := int(chunk.channels)
	frames := len(chunk.samples) / channels
	if frames == 0 {
		return nil
	}
	stereoAt := func(frame int) (float32, float32) {
		at := frame * channels
		if channels == 1 {
			return chunk.samples[at], chunk.samples[at]
		}
		return chunk.samples[at], chunk.samples[at+1]
	}
	if chunk.rate == outputSampleRate {
		out := make([]float32, frames*2)
		for frame := range frames {
			out[frame*2], out[frame*2+1] = stereoAt(frame)
		}
		return out
	}
	ratio := float64(chunk.rate) / outputSampleRate
	outFrames := max(1, int(float64(frames)/ratio+0.5))
	out := make([]float32, outFrames*2)
	for frame := range outFrames {
		position := float64(frame) * ratio
		low := min(int(position), frames-1)
		high := min(low+1, frames-1)
		fraction := float32(position - float64(low))
		ll, lr := stereoAt(low)
		hl, hr := stereoAt(high)
		out[frame*2] = ll + (hl-ll)*fraction
		out[frame*2+1] = lr + (hr-lr)*fraction
	}
	return out
}
