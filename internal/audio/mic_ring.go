package audio

import (
	"math"
	"sync/atomic"
)

// micRing is a single-producer, single-consumer ring of mono samples shared
// by capture and the monitor render thread. Nothing here allocates or locks.
type micRing struct {
	slots []uint32
	mask  uint64
	write atomic.Uint64
	read  atomic.Uint64
}

func newMicRing(capacity int) *micRing {
	capacity = max(2, capacity)
	rounded := 1
	for rounded < capacity {
		rounded <<= 1
	}
	return &micRing{slots: make([]uint32, rounded), mask: uint64(rounded - 1)}
}

func (r *micRing) available() int {
	write, read := r.write.Load(), r.read.Load()
	return int(write - read)
}

func (r *micRing) push(samples []float32) int {
	write, read := r.write.Load(), r.read.Load()
	free := uint64(len(r.slots)) - (write - read)
	n := min(len(samples), int(free))
	for i := range n {
		r.slots[(write+uint64(i))&r.mask] = math.Float32bits(samples[i])
	}
	r.write.Store(write + uint64(n))
	return n
}

func (r *micRing) pop() (float32, bool) {
	read, write := r.read.Load(), r.write.Load()
	if read == write {
		return 0, false
	}
	bits := r.slots[read&r.mask]
	r.read.Store(read + 1)
	return math.Float32frombits(bits), true
}

func (r *micRing) skip(count int) {
	read, write := r.read.Load(), r.write.Load()
	count = min(count, int(write-read))
	r.read.Store(read + uint64(count))
}

func (r *micRing) clear() { r.read.Store(r.write.Load()) }
