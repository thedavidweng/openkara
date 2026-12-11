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
	pending   []float32 // stereo input frames at pendingRate
	rate      uint32
	position  float64 // fractional input frame of the next output sample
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
// silence while playback is paused or the input is underrun. The fractional
// input position survives chunk boundaries, so resampling does not drift.
func (t *AudioTap) Drain44100(frames int) []float32 {
	out := make([]float32, frames*2)
	if frames <= 0 {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, chunk := range t.chunks {
		t.appendInputLocked(chunk)
	}
	t.chunks = nil
	if t.rate == 0 {
		return out
	}
	// Keep at most one second of input queued. Larger amounts mean the receiver
	// would hear the past after a seek or pause.
	if maxPending := int(t.rate) * 2; len(t.pending) > maxPending {
		drop := (len(t.pending) - maxPending) / 2
		t.pending = append([]float32(nil), t.pending[drop*2:]...)
	}
	ratio := float64(t.rate) / outputSampleRate
	for frame := range frames {
		for t.position >= 1 && len(t.pending) >= 2 {
			drop := min(int(t.position), len(t.pending)/2)
			t.pending = t.pending[drop*2:]
			t.position -= float64(drop)
		}
		if len(t.pending) < 2 || len(t.pending) < 4 && t.position != 0 {
			break
		}
		left, right := t.pending[0], t.pending[1]
		if len(t.pending) >= 4 {
			fraction := float32(t.position)
			left += (t.pending[2] - left) * fraction
			right += (t.pending[3] - right) * fraction
		}
		out[frame*2], out[frame*2+1] = left, right
		t.position += ratio
	}
	return out
}

func (t *AudioTap) appendInputLocked(chunk pcmChunk) {
	channels := int(chunk.channels)
	frames := len(chunk.samples) / channels
	if frames == 0 {
		return
	}
	if t.rate != chunk.rate {
		// A source-rate change is a discontinuity. Keep the continuous position
		// rule simple instead of resampling across two clocks.
		t.pending, t.rate, t.position = nil, chunk.rate, 0
	}
	stereo := make([]float32, frames*2)
	for frame := range frames {
		at := frame * channels
		if channels == 1 {
			stereo[frame*2], stereo[frame*2+1] = chunk.samples[at], chunk.samples[at]
		} else {
			stereo[frame*2], stereo[frame*2+1] = chunk.samples[at], chunk.samples[at+1]
		}
	}
	t.pending = append(t.pending, stereo...)
}
