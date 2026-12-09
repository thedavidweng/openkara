package airplay

import "sync"

type AudioChunk struct {
	Epoch        uint64
	SampleRateHz uint32
	Channels     uint16
	Samples      []float32
}

// AudioTap is a bounded, non-blocking PCM handoff from the real-time mixer to
// the AirPlay encoder. When the encoder falls behind, old chunks are dropped;
// when the queue lock is contended, the real-time side drops instead of blocking.
type AudioTap struct {
	mu       sync.Mutex
	epoch    uint64
	slots    []AudioChunk
	present  []bool
	head     int
	length   int
	capacity int
}

func NewAudioTap(capacity int) *AudioTap {
	if capacity < 1 {
		capacity = 1
	}
	return &AudioTap{epoch: 1, slots: make([]AudioChunk, capacity), present: make([]bool, capacity), capacity: capacity}
}

func (t *AudioTap) CurrentEpoch() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.epoch
}

func (t *AudioTap) BumpEpoch() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.epoch++
	return t.epoch
}

func (t *AudioTap) PushInterleaved(sampleRate uint32, channels uint16, samples []float32) {
	if len(samples) == 0 || channels == 0 {
		return
	}
	if !t.mu.TryLock() {
		return
	}
	defer t.mu.Unlock()
	insert := (t.head + t.length) % t.capacity
	if t.length == t.capacity {
		insert = t.head
		t.head = (t.head + 1) % t.capacity
	} else {
		t.length++
	}
	dst := append(t.slots[insert].Samples[:0], samples...)
	t.slots[insert] = AudioChunk{Epoch: t.epoch, SampleRateHz: sampleRate, Channels: channels, Samples: dst}
	t.present[insert] = true
}

func (t *AudioTap) DrainPending() []AudioChunk {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]AudioChunk, 0, t.length)
	for offset := 0; offset < t.length; offset++ {
		index := (t.head + offset) % t.capacity
		if t.present[index] {
			chunk := t.slots[index]
			chunk.Samples = append([]float32(nil), chunk.Samples...)
			out = append(out, chunk)
			t.present[index] = false
		}
	}
	t.head = 0
	t.length = 0
	return out
}

// SelectForwardableAudioChunks implements the epoch freshness rule: old-epoch
// PCM is dropped after seek/pause/track changes, but every chunk in the newest
// epoch is forwarded rather than just its first burst.
func SelectForwardableAudioChunks(currentEpoch uint64, chunks []AudioChunk) (uint64, []AudioChunk) {
	nextEpoch := currentEpoch
	for _, chunk := range chunks {
		if chunk.Epoch > nextEpoch {
			nextEpoch = chunk.Epoch
		}
	}
	forwardable := make([]AudioChunk, 0, len(chunks))
	for _, chunk := range chunks {
		if chunk.Epoch == nextEpoch {
			forwardable = append(forwardable, chunk)
		}
	}
	return nextEpoch, forwardable
}
