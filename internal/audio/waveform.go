package audio

import (
	"errors"
	"fmt"
	"math"
)

var (
	ErrWaveformZeroChannels   = errors.New("audio has zero channels")
	ErrWaveformZeroSampleRate = errors.New("audio has zero sample rate")
)

// ComputeWaveformPeaks computes exact-count peak buckets using floor boundary
// partitioning. Peaks are physical decoded amplitude, not normalized by the
// song-wide maximum, and non-finite input samples count as zero.
func ComputeWaveformPeaks(pcm PCM, buckets int) ([]float32, error) {
	if pcm.Channels == 0 {
		return nil, ErrWaveformZeroChannels
	}
	if pcm.SampleRate == 0 {
		return nil, ErrWaveformZeroSampleRate
	}
	if buckets < 24 || buckets > 1000 {
		return nil, fmt.Errorf("bucket count %d is outside the valid range 24..1000", buckets)
	}
	if len(pcm.Samples)%pcm.Channels != 0 {
		return nil, fmt.Errorf("samples length %d is not a multiple of channels %d", len(pcm.Samples), pcm.Channels)
	}
	peaks := make([]float32, buckets)
	frames := pcm.Frames()
	if frames == 0 {
		return peaks, nil
	}
	for bucket := 0; bucket < buckets; bucket++ {
		start := bucket * frames / buckets
		end := (bucket + 1) * frames / buckets
		if end <= start {
			start = min(start, frames-1)
			end = start + 1
		}
		peaks[bucket] = maxAbsPeak(pcm.Samples, start, end, pcm.Channels)
	}
	return peaks, nil
}

func maxAbsPeak(samples []float32, startFrame, endFrame, channels int) float32 {
	var peak float32
	for frame := startFrame; frame < endFrame; frame++ {
		base := frame * channels
		for ch := 0; ch < channels; ch++ {
			sample := samples[base+ch]
			if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
				continue
			}
			abs := float32(math.Abs(float64(sample)))
			if abs > peak {
				peak = abs
			}
		}
	}
	return min(max(peak, 0), 1)
}
