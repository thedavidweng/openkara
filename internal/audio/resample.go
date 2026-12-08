package audio

import (
	"errors"
	"math"
)

func validateResampleInput(samples []float32, channels, fromRate, toRate int) error {
	if channels <= 0 {
		return errors.New("audio: channels must be positive")
	}
	if fromRate <= 0 || toRate <= 0 {
		return errors.New("audio: sample rates must be positive")
	}
	if len(samples)%channels != 0 {
		return errors.New("audio: samples are not frame-aligned")
	}
	return nil
}

// ResampleLinear resamples interleaved PCM with per-channel linear interpolation.
func ResampleLinear(samples []float32, channels, fromRate, toRate int) ([]float32, error) {
	if err := validateResampleInput(samples, channels, fromRate, toRate); err != nil {
		return nil, err
	}
	if fromRate == toRate {
		return append([]float32(nil), samples...), nil
	}
	inputFrames := len(samples) / channels
	if inputFrames == 0 {
		return []float32{}, nil
	}
	outputFrames := max(1, int(math.Round(float64(inputFrames)*float64(toRate)/float64(fromRate))))
	out := make([]float32, outputFrames*channels)
	step := float64(fromRate) / float64(toRate)
	for frame := 0; frame < outputFrames; frame++ {
		position := float64(frame) * step
		index := int(position)
		fraction := float32(position - float64(index))
		next := min(index+1, inputFrames-1)
		if index >= inputFrames {
			index = inputFrames - 1
			next = index
			fraction = 0
		}
		for ch := 0; ch < channels; ch++ {
			a := samples[index*channels+ch]
			b := samples[next*channels+ch]
			out[frame*channels+ch] = a + (b-a)*fraction
		}
	}
	return out, nil
}

// ResampleSinc uses a windowed-sinc kernel. It is intended for offline or
// preload use; the mixer uses linear interpolation only at MyGo's final small
// device-rate conversion layer.
func ResampleSinc(samples []float32, channels, fromRate, toRate int) ([]float32, error) {
	if err := validateResampleInput(samples, channels, fromRate, toRate); err != nil {
		return nil, err
	}
	if fromRate == toRate {
		return append([]float32(nil), samples...), nil
	}
	inputFrames := len(samples) / channels
	if inputFrames == 0 {
		return []float32{}, nil
	}
	outputFrames := max(1, int(math.Round(float64(inputFrames)*float64(toRate)/float64(fromRate))))
	out := make([]float32, outputFrames*channels)
	const taps = 8
	step := float64(fromRate) / float64(toRate)
	cutoff := math.Min(1, float64(toRate)/float64(fromRate))
	for frame := 0; frame < outputFrames; frame++ {
		position := float64(frame) * step
		center := int(math.Floor(position))
		for ch := 0; ch < channels; ch++ {
			var sum, norm float64
			for tap := -taps + 1; tap <= taps; tap++ {
				index := center + tap
				if index < 0 || index >= inputFrames {
					continue
				}
				x := position - float64(index)
				weight := sinc(x*cutoff) * blackman((x+float64(taps))/float64(2*taps))
				sum += float64(samples[index*channels+ch]) * weight
				norm += weight
			}
			if norm != 0 {
				sum /= norm
			}
			out[frame*channels+ch] = float32(sum)
		}
	}
	return out, nil
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	x *= math.Pi
	return math.Sin(x) / x
}

func blackman(x float64) float64 {
	if x < 0 || x > 1 {
		return 0
	}
	return 0.42 - 0.5*math.Cos(2*math.Pi*x) + 0.08*math.Cos(4*math.Pi*x)
}

func ResamplePCM(pcm PCM, toRate int) (PCM, error) {
	samples, err := ResampleLinear(pcm.Samples, pcm.Channels, pcm.SampleRate, toRate)
	if err != nil {
		return PCM{}, err
	}
	return PCM{SampleRate: toRate, Channels: pcm.Channels, Samples: samples}, nil
}
