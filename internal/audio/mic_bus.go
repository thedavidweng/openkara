package audio

import (
	"math"
	"sync/atomic"
)

const micRingCapacity = 1 << 16

// MaxMicGain is +12 dB: microphone speech often arrives far below full scale.
const MaxMicGain = float32(4)

// micLatency bounds what waits in the ring beyond one render block.
type micLatency struct {
	TargetMS uint32 // margin to start from and return to
	MaxMS    uint32 // most the margin may grow to on an uneven input
	ExcessMS uint32 // audio waiting this long past the margin is skipped
}

var (
	micLatencyWired   = micLatency{TargetMS: 3, MaxMS: 20, ExcessMS: 20}
	micLatencyNetwork = micLatency{TargetMS: 6, MaxMS: 60, ExcessMS: 10}
)

// micBus is the realtime boundary between one microphone producer and the
// monitor render thread. Settings and ownership are atomics; samples use the
// lock-free ring.
type micBus struct {
	ring           *micRing
	inputRate      atomic.Uint32
	owner          atomic.Uint64
	nextOwner      atomic.Uint64
	targetMS       atomic.Uint32
	maxMS          atomic.Uint32
	excessMS       atomic.Uint32
	enabled        atomic.Bool
	popFilter      atomic.Bool
	gainBits       atomic.Uint32
	reverbBits     atomic.Uint32
	resetRequested atomic.Bool
	levelBits      atomic.Uint32
}

func newMicBus() *micBus {
	bus := &micBus{ring: newMicRing(micRingCapacity), nextOwner: atomic.Uint64{}}
	bus.nextOwner.Store(1)
	bus.targetMS.Store(micLatencyWired.TargetMS)
	bus.maxMS.Store(micLatencyWired.MaxMS)
	bus.excessMS.Store(micLatencyWired.ExcessMS)
	bus.popFilter.Store(true)
	bus.gainBits.Store(math.Float32bits(1))
	bus.reverbBits.Store(math.Float32bits(0.3))
	return bus
}

func (b *micBus) setEnabled(enabled bool) {
	b.resetRequested.Store(true)
	b.enabled.Store(enabled)
	if !enabled {
		b.levelBits.Store(0)
	}
}

func (b *micBus) setGain(gain float32) {
	if math.IsNaN(float64(gain)) || math.IsInf(float64(gain), 0) {
		gain = 1
	}
	b.gainBits.Store(math.Float32bits(min(MaxMicGain, max(0, gain))))
}

func (b *micBus) gain() float32 { return math.Float32frombits(b.gainBits.Load()) }

func (b *micBus) setReverb(amount float32) {
	if math.IsNaN(float64(amount)) || math.IsInf(float64(amount), 0) {
		amount = 0
	}
	b.reverbBits.Store(math.Float32bits(clamp01(amount)))
}

func (b *micBus) reverb() float32 { return math.Float32frombits(b.reverbBits.Load()) }

func (b *micBus) attachInput(sampleRate uint32, latency micLatency) uint64 {
	owner := b.nextOwner.Add(1) - 1
	b.owner.Store(owner)
	b.targetMS.Store(latency.TargetMS)
	b.maxMS.Store(latency.MaxMS)
	b.excessMS.Store(latency.ExcessMS)
	b.resetRequested.Store(true)
	b.inputRate.Store(sampleRate)
	return owner
}

func (b *micBus) detachInput(owner uint64) {
	if b.owner.CompareAndSwap(owner, 0) {
		b.inputRate.Store(0)
		b.resetRequested.Store(true)
	}
}

func (b *micBus) pushInput(owner uint64, samples []float32) int {
	if !b.enabled.Load() || b.owner.Load() != owner {
		return 0
	}
	return b.ring.push(samples)
}

func (b *micBus) latency() micLatency {
	return micLatency{TargetMS: b.targetMS.Load(), MaxMS: b.maxMS.Load(), ExcessMS: b.excessMS.Load()}
}

func (b *micBus) recordLevel(peak float32) {
	for {
		bits := b.levelBits.Load()
		if math.Float32frombits(bits) >= peak {
			return
		}
		if b.levelBits.CompareAndSwap(bits, math.Float32bits(peak)) {
			return
		}
	}
}

func (b *micBus) takeLevel() float32 {
	return math.Float32frombits(b.levelBits.Swap(0))
}
