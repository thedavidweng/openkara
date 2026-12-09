package audio

import (
	"errors"
	"math"
	"runtime"
	"sync"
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

func resampleSize(samples []float32, channels, fromRate, toRate int) (inputFrames, outputFrames int, step float64) {
	inputFrames = len(samples) / channels
	outputFrames = max(1, int(math.Round(float64(inputFrames)*float64(toRate)/float64(fromRate))))
	return inputFrames, outputFrames, float64(fromRate) / float64(toRate)
}

// ResampleLinear resamples interleaved PCM with per-channel linear interpolation.
func ResampleLinear(samples []float32, channels, fromRate, toRate int) ([]float32, error) {
	if err := validateResampleInput(samples, channels, fromRate, toRate); err != nil {
		return nil, err
	}
	if fromRate == toRate {
		return append([]float32(nil), samples...), nil
	}
	inputFrames, outputFrames, step := resampleSize(samples, channels, fromRate, toRate)
	if inputFrames == 0 {
		return []float32{}, nil
	}
	out := make([]float32, outputFrames*channels)
	for frame := 0; frame < outputFrames; frame++ {
		position := float64(frame) * step
		index := min(int(position), inputFrames-1)
		fraction := float32(position - float64(index))
		if int(position) >= inputFrames {
			fraction = 0
		}
		next := min(index+1, inputFrames-1)
		for ch := 0; ch < channels; ch++ {
			a, b := samples[index*channels+ch], samples[next*channels+ch]
			out[frame*channels+ch] = a + (b-a)*fraction
		}
	}
	return out, nil
}

const (
	sincPhases = 256
	sincTaps   = 8
	sincWidth  = sincTaps * 2
)

type sincPhaseTable [sincPhases][sincWidth]float32

var sincTables sync.Map

func sincTableFor(cutoff float64) *sincPhaseTable {
	key := int64(math.Round(cutoff * 65536))
	if table, ok := sincTables.Load(key); ok {
		return table.(*sincPhaseTable)
	}
	table := &sincPhaseTable{}
	for phase := 0; phase < sincPhases; phase++ {
		fraction := float64(phase) / sincPhases
		var norm float64
		var weights [sincWidth]float64
		for tapIndex := 0; tapIndex < sincWidth; tapIndex++ {
			x := fraction - float64(tapIndex-sincTaps+1)
			weights[tapIndex] = sinc(x*cutoff) * blackman((x+float64(sincTaps))/float64(2*sincTaps))
			norm += weights[tapIndex]
		}
		if norm == 0 {
			norm = 1
		}
		for tapIndex := range weights {
			table[phase][tapIndex] = float32(weights[tapIndex] / norm)
		}
	}
	actual, _ := sincTables.LoadOrStore(key, table)
	return actual.(*sincPhaseTable)
}

// ResampleSinc uses a windowed-sinc kernel for offline/preload resampling.
func ResampleSinc(samples []float32, channels, fromRate, toRate int) ([]float32, error) {
	if err := validateResampleInput(samples, channels, fromRate, toRate); err != nil {
		return nil, err
	}
	if fromRate == toRate {
		return append([]float32(nil), samples...), nil
	}
	inputFrames, outputFrames, step := resampleSize(samples, channels, fromRate, toRate)
	if inputFrames == 0 {
		return []float32{}, nil
	}
	out := make([]float32, outputFrames*channels)
	table := sincTableFor(math.Min(1, float64(toRate)/float64(fromRate)))
	runRange := func(firstFrame, lastFrame int) {
		for frame := firstFrame; frame < lastFrame; frame++ {
			position := float64(frame) * step
			center := int(math.Floor(position))
			phase := int((position-float64(center))*sincPhases + 0.5)
			if phase == sincPhases {
				phase = 0
			}
			weights := &table[phase]
			first, last := center-sincTaps+1, center+sincTaps
			if channels == 2 && first >= 0 && last < inputFrames {
				in := samples[first*2 : (last+1)*2]
				var left, right float32
				for tap := 0; tap < sincWidth; tap++ {
					left += in[tap*2] * weights[tap]
					right += in[tap*2+1] * weights[tap]
				}
				out[frame*2], out[frame*2+1] = left, right
				continue
			}
			var norm float32
			for tap := 0; tap < sincWidth; tap++ {
				index := first + tap
				if index < 0 || index >= inputFrames {
					continue
				}
				weight := weights[tap]
				norm += weight
				for ch := 0; ch < channels; ch++ {
					out[frame*channels+ch] += samples[index*channels+ch] * weight
				}
			}
			if norm != 0 && norm != 1 {
				for ch := 0; ch < channels; ch++ {
					out[frame*channels+ch] /= norm
				}
			}
		}
	}
	workers := min(runtime.GOMAXPROCS(0), outputFrames/4096)
	if workers <= 1 {
		runRange(0, outputFrames)
	} else {
		var wg sync.WaitGroup
		for worker := 0; worker < workers; worker++ {
			first, last := worker*outputFrames/workers, (worker+1)*outputFrames/workers
			wg.Add(1)
			go func() { defer wg.Done(); runRange(first, last) }()
		}
		wg.Wait()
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
