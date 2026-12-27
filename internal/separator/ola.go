package separator

import (
	"errors"
	"fmt"
	"math"
	"unsafe"
)

const SegmentFrames = 343980

// ChunkSchedule reproduces the production inference schedule. Inputs at or
// below one window run as a single chunk; longer inputs use exact 50% overlap.
func ChunkSchedule(inputFrameCount, chunkSize int) (hopSize, totalChunks int) {
	if inputFrameCount <= 0 {
		return 1, 0
	}
	if inputFrameCount <= chunkSize {
		hopSize = max(inputFrameCount, 1)
	} else {
		hopSize = max(chunkSize/2, 1)
	}
	return hopSize, (inputFrameCount + hopSize - 1) / hopSize
}

// OLAHannWindow is the square-root Hann (sine) window. Applying it before
// accumulation and squaring it inside the ring gives exact COLA at 50% overlap.
func OLAHannWindow(size int) []float32 {
	w := make([]float32, size)
	for i := range w {
		phase := 2 * math.Pi * float64(i) / float64(size)
		w[i] = float32(math.Sqrt(0.5 * (1 - math.Cos(phase))))
	}
	return w
}

// OlaRing is a bounded overlap-add accumulator for one interleaved stem. It
// owns at most one chunk of PCM plus one normalization coefficient per frame,
// independent of song duration.
type OlaRing struct {
	channels     int
	chunkSize    int
	hopSize      int
	accum        []float32
	norm         []float32
	baseFrame    int
	totalFrames  int
	flushedFrame int
	staging      []float32
	windowSq     []float32
	windowSqPtr  unsafe.Pointer
}

func NewOlaRing(channels, chunkSize, hopSize, totalFrames int) *OlaRing {
	return &OlaRing{
		channels:    channels,
		chunkSize:   chunkSize,
		hopSize:     hopSize,
		accum:       make([]float32, chunkSize*channels),
		norm:        make([]float32, chunkSize),
		totalFrames: totalFrames,
		staging:     make([]float32, 0, chunkSize*channels),
		windowSq:    make([]float32, chunkSize),
	}
}

func (r *OlaRing) AddChunk(chunkStartFrame, chunkFrameCount int, stemSamples, window []float32, sink func([]float32) error) error {
	if r.channels != Channels || chunkFrameCount < 0 || len(stemSamples) < chunkFrameCount*r.channels || len(window) < chunkFrameCount {
		return errors.New("OLA chunk buffers are smaller than the declared frame count")
	}
	ringEnd := r.baseFrame + r.chunkSize
	if chunkStartFrame >= ringEnd {
		if err := r.FlushAll(sink); err != nil {
			return err
		}
		clear(r.accum)
		clear(r.norm)
		r.baseFrame = chunkStartFrame
	} else {
		ringOffset := chunkStartFrame - r.baseFrame
		if ringOffset < 0 {
			return fmt.Errorf("OLA chunk start %d is before ring base %d", chunkStartFrame, r.baseFrame)
		}
		if ringOffset+chunkFrameCount > r.chunkSize {
			if err := r.ShiftTo(chunkStartFrame, sink); err != nil {
				return err
			}
		}
	}

	ringOffset := chunkStartFrame - r.baseFrame
	if ringOffset+chunkFrameCount > r.chunkSize {
		return fmt.Errorf("OLA ring overflow: chunk end frame %d exceeds capacity %d", ringOffset+chunkFrameCount, r.chunkSize)
	}
	// shortcut: window coefficients are treated as immutable; if callers ever
	// mutate a reused window slice, key the cache by content instead of pointer.
	if unsafe.Pointer(unsafe.SliceData(window)) != r.windowSqPtr {
		for i := 0; i < chunkFrameCount; i++ {
			w := window[i]
			r.windowSq[i] = w * w
		}
		r.windowSqPtr = unsafe.Pointer(unsafe.SliceData(window))
	}
	if chunkFrameCount > 0 {
		_ = r.windowSq[chunkFrameCount-1]
		_ = r.norm[ringOffset+chunkFrameCount-1]
		_ = r.accum[(ringOffset+chunkFrameCount)*2-1]
	}
	windowSq := r.windowSq[:chunkFrameCount]
	norm := r.norm[ringOffset : ringOffset+chunkFrameCount]
	accum := r.accum[ringOffset*2 : (ringOffset+chunkFrameCount)*2]
	stemSamples = stemSamples[:chunkFrameCount*2]
	for frame, w2 := range windowSq {
		norm[frame] += w2
		sampleBase := frame * 2
		accum[sampleBase] += stemSamples[sampleBase] * w2
		accum[sampleBase+1] += stemSamples[sampleBase+1] * w2
	}

	return nil
}

func (r *OlaRing) FlushFinalized(safeThroughFrame int, sink func([]float32) error) error {
	flushEnd := min(safeThroughFrame, r.totalFrames)
	if flushEnd <= r.flushedFrame {
		return nil
	}
	needed := (flushEnd - r.flushedFrame) * r.channels
	if cap(r.staging) < needed {
		r.staging = make([]float32, needed)
	} else {
		r.staging = r.staging[:needed]
	}
	if needed > 0 {
		_ = r.staging[needed-1]
	}
	out := 0
	validStart := min(max(r.flushedFrame, r.baseFrame), flushEnd)
	validEnd := min(flushEnd, r.baseFrame+r.chunkSize)
	if validEnd < validStart {
		validEnd = validStart
	}
	leading := validStart - r.flushedFrame
	clear(r.staging[:leading*r.channels])
	out += leading * r.channels
	validCount := validEnd - validStart
	if validCount > 0 {
		ringOffset := validStart - r.baseFrame
		norm := r.norm[ringOffset : ringOffset+validCount]
		accum := r.accum[ringOffset*2 : (ringOffset+validCount)*2]
		staging := r.staging[out : out+validCount*2]
		_ = accum[len(staging)-1]
		for frame, n := range norm {
			sampleBase := frame * 2
			if n > 1e-8 {
				invNorm := 1 / n
				staging[sampleBase] = accum[sampleBase] * invNorm
				staging[sampleBase+1] = accum[sampleBase+1] * invNorm
			} else {
				staging[sampleBase] = 0
				staging[sampleBase+1] = 0
			}
		}
		out += validCount * 2
	}
	clear(r.staging[out:needed])
	if err := sink(r.staging); err != nil {
		return err
	}
	r.flushedFrame = flushEnd
	return nil
}

func (r *OlaRing) FlushAll(sink func([]float32) error) error {
	return r.FlushFinalized(r.totalFrames, sink)
}

func (r *OlaRing) ShiftTo(newBaseFrame int, sink func([]float32) error) error {
	if err := r.FlushFinalized(newBaseFrame, sink); err != nil {
		return err
	}
	shift := newBaseFrame - r.baseFrame
	if shift <= 0 {
		return nil
	}
	if shift >= r.chunkSize {
		clear(r.accum)
		clear(r.norm)
		r.baseFrame = newBaseFrame
		return nil
	}
	remaining := r.chunkSize - shift
	copy(r.accum, r.accum[shift*r.channels:r.chunkSize*r.channels])
	copy(r.norm, r.norm[shift:r.chunkSize])
	clear(r.accum[remaining*r.channels:])
	clear(r.norm[remaining:])
	r.baseFrame = newBaseFrame
	return nil
}
