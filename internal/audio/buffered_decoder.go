package audio

import (
	"errors"
	"io"
	"sync"

	mygoaudio "github.com/egoist/mygo/audio"
)

const bufferedDecoderChunkFrames = 2048

// bufferedDecoder is a seek-aware PCM lookahead cache for decoders backed by
// high-latency readers. The producer owns the wrapped decoder; consumers only
// touch the ring.
type bufferedDecoder struct {
	decoder    mygoaudio.Decoder
	sampleRate int
	channels   int
	length     int64

	ring        []float32
	ringFrames  int
	chunkFrames int

	mu          sync.Mutex
	cond        sync.Cond
	readIndex   int
	count       int
	readFrame   int64
	writeFrame  int64
	generation  uint64
	needSeekGen uint64
	seekFrame   int64
	appliedGen  uint64
	producerErr error
	closed      bool
	done        chan struct{}
	closeOnce   sync.Once
	closeErr    error
}

func newBufferedDecoder(decoder mygoaudio.Decoder) *bufferedDecoder {
	rate := max(decoder.SampleRate(), 1)
	channels := max(decoder.Channels(), 1)
	ringFrames := 4 * rate
	ringFrames = max(ringFrames, rate)
	ringFrames = min(ringFrames, 6*rate)
	b := &bufferedDecoder{
		decoder:     decoder,
		sampleRate:  decoder.SampleRate(),
		channels:    decoder.Channels(),
		length:      decoder.Len(),
		ring:        make([]float32, ringFrames*channels),
		ringFrames:  ringFrames,
		chunkFrames: min(bufferedDecoderChunkFrames, ringFrames),
		generation:  1,
		appliedGen:  1,
		done:        make(chan struct{}),
	}
	b.cond.L = &b.mu
	go b.producer()
	return b
}

func (b *bufferedDecoder) SampleRate() int { return b.sampleRate }
func (b *bufferedDecoder) Channels() int   { return b.channels }
func (b *bufferedDecoder) Len() int64      { return b.length }

func (b *bufferedDecoder) writeIndex() int {
	return (b.readIndex + b.count) % b.ringFrames
}

func copyRingFrames(ring []float32, ringFrames, index int, src []float32, frames, channels int) {
	first := min(frames, ringFrames-index)
	copy(ring[index*channels:(index+first)*channels], src[:first*channels])
	remaining := frames - first
	if remaining > 0 {
		copy(ring[:remaining*channels], src[first*channels:frames*channels])
	}
}

func readRingFrames(dst, ring []float32, ringFrames, index int, frames, channels int) {
	first := min(frames, ringFrames-index)
	copy(dst[:first*channels], ring[index*channels:(index+first)*channels])
	remaining := frames - first
	if remaining > 0 {
		copy(dst[first*channels:frames*channels], ring[:remaining*channels])
	}
}

func (b *bufferedDecoder) producer() {
	defer close(b.done)
	scratch := make([]float32, b.chunkFrames*max(b.channels, 1))
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return
		}
		if b.needSeekGen > b.appliedGen {
			generation, frame := b.needSeekGen, b.seekFrame
			b.mu.Unlock()
			err := b.decoder.SetPosition(frame)
			b.mu.Lock()
			if generation == b.needSeekGen {
				b.appliedGen = generation
				if err != nil {
					b.producerErr = err
				}
			}
			b.cond.Broadcast()
			b.mu.Unlock()
			continue
		}
		freeFrames := b.ringFrames - b.count
		if b.producerErr == nil && freeFrames >= b.chunkFrames {
			generation := b.appliedGen
			writeIndex := b.writeIndex()
			b.mu.Unlock()

			n, err := b.decoder.Read(scratch)
			n -= n % b.channels
			frames := n / b.channels
			if frames > b.chunkFrames {
				frames = b.chunkFrames
				n = frames * b.channels
			}
			if err == nil && frames == 0 {
				err = io.ErrNoProgress
			}

			b.mu.Lock()
			if !b.closed && generation == b.generation && generation == b.appliedGen {
				if frames > 0 {
					copyRingFrames(b.ring, b.ringFrames, writeIndex, scratch, frames, b.channels)
					b.count += frames
					b.writeFrame += int64(frames)
				}
				if err != nil {
					b.producerErr = err
				}
			}
			b.cond.Broadcast()
			b.mu.Unlock()
			continue
		}
		b.cond.Wait()
		b.mu.Unlock()
	}
}

func (b *bufferedDecoder) Read(dst []float32) (int, error) {
	if b.channels <= 0 {
		return 0, errors.New("audio: decoder exposes no channels")
	}
	wantFrames := len(dst) / b.channels
	if wantFrames == 0 {
		return 0, nil
	}
	b.mu.Lock()
	for {
		if b.closed {
			b.mu.Unlock()
			return 0, io.ErrClosedPipe
		}
		if b.count > 0 {
			frames := min(wantFrames, b.count)
			readRingFrames(dst, b.ring, b.ringFrames, b.readIndex, frames, b.channels)
			b.readIndex = (b.readIndex + frames) % b.ringFrames
			b.count -= frames
			b.readFrame += int64(frames)
			b.cond.Broadcast()
			b.mu.Unlock()
			return frames * b.channels, nil
		}
		if b.producerErr != nil {
			err := b.producerErr
			b.mu.Unlock()
			return 0, err
		}
		b.cond.Wait()
	}
}

func (b *bufferedDecoder) SetPosition(frame int64) error {
	frame = max(frame, 0)
	if b.length > 0 {
		frame = min(frame, b.length)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return io.ErrClosedPipe
	}
	if frame >= b.readFrame && frame < b.writeFrame {
		delta := int(frame - b.readFrame)
		b.readIndex = (b.readIndex + delta) % b.ringFrames
		b.count -= delta
		b.readFrame = frame
		b.cond.Broadcast()
		return nil
	}
	b.generation++
	b.needSeekGen = b.generation
	b.seekFrame = frame
	b.readFrame, b.writeFrame = frame, frame
	b.readIndex, b.count = 0, 0
	b.producerErr = nil
	b.cond.Broadcast()
	return nil
}

func (b *bufferedDecoder) Close() error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		b.cond.Broadcast()
		b.mu.Unlock()
		// Give the wrapped decoder a chance to interrupt an in-flight network
		// read before waiting for the producer to exit.
		if closer, ok := b.decoder.(interface{ Close() error }); ok {
			b.closeErr = closer.Close()
		}
		<-b.done
	})
	return b.closeErr
}
