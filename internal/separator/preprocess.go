package separator

import (
	"fmt"
	"math"
)

// PCM is interleaved float32 audio in the same boundary form used by the
// decoder and stem writer: L0,R0,L1,R1,...
type PCM struct {
	SampleRateHz int
	Channels     int
	Samples      []float32
}

func (p PCM) Frames() int {
	if p.Channels <= 0 {
		return 0
	}
	return len(p.Samples) / p.Channels
}

// NormalizePCM validates the Demucs stereo contract and resamples to 44.1 kHz.
// Resampling is linear and deterministic; separation callers normally receive
// 44.1 kHz library audio, so this path is a compatibility normalization rather
// than the hot path.
func NormalizePCM(input PCM) (PCM, error) {
	if input.Channels != Channels {
		return PCM{}, fmt.Errorf("Demucs preprocessing requires stereo audio, got %d channels", input.Channels)
	}
	if input.SampleRateHz <= 0 {
		return PCM{}, fmt.Errorf("invalid input sample rate %d", input.SampleRateHz)
	}
	if len(input.Samples)%input.Channels != 0 {
		return PCM{}, fmt.Errorf("interleaved sample count %d is not divisible by channels", len(input.Samples))
	}
	if input.SampleRateHz == SampleRate {
		return input, nil
	}

	frames := input.Frames()
	if frames == 0 {
		return PCM{SampleRateHz: SampleRate, Channels: Channels}, nil
	}
	ratio := float64(SampleRate) / float64(input.SampleRateHz)
	outFrames := int(math.Round(float64(frames) * ratio))
	if outFrames < 1 {
		outFrames = 1
	}
	out := make([]float32, outFrames*Channels)
	for frame := 0; frame < outFrames; frame++ {
		pos := float64(frame) / ratio
		left := int(math.Floor(pos))
		right := min(left+1, frames-1)
		frac := float32(pos - float64(left))
		if left >= frames {
			left = frames - 1
		}
		for ch := 0; ch < Channels; ch++ {
			a := input.Samples[left*Channels+ch]
			b := input.Samples[right*Channels+ch]
			out[frame*Channels+ch] = a + (b-a)*frac
		}
	}
	return PCM{SampleRateHz: SampleRate, Channels: Channels, Samples: out}, nil
}

func planarWindow(dst, source []float32, channels, chunkSize, chunkStartFrame, chunkFrameCount int) {
	clear(dst)
	for frame := 0; frame < chunkFrameCount; frame++ {
		srcOffset := (chunkStartFrame + frame) * channels
		for ch := 0; ch < channels; ch++ {
			dst[ch*chunkSize+frame] = source[srcOffset+ch]
		}
	}
}
