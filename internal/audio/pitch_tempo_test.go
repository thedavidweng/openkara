package audio

import (
	"math"
	"testing"
)

// TestPitchAndTempoKeepTonesClean plays a steady tone through the processor
// and removes its expected partials. What is left is audible warble.
func TestPitchAndTempoKeepTonesClean(t *testing.T) {
	const rate, block = 44100, 8192
	for _, tone := range []float64{65.4, 220} {
		for _, change := range []struct {
			semitones int8
			tempo     float32
		}{{0, 1.05}, {0, 0.8}, {2, 1}, {-3, 1}, {2, 1.05}} {
			frame := 0
			source := func() (SourceInputKind, [2]float32) {
				var v float64
				for partial := 1; partial <= 4; partial++ {
					v += 0.2 * math.Sin(2*math.Pi*tone*float64(partial)*float64(frame)/rate)
				}
				frame++
				return SourceInputFrame, [2]float32{float32(v), float32(v)}
			}
			processor := NewPitchTempoProcessor()
			out := make([]float32, 2*(rate+block))
			processor.readInterleaved(change.semitones, change.tempo, 1, source, out)
			left := make([]float64, block)
			var signal, warble float64
			for i := range left {
				left[i] = float64(out[2*(rate+i)])
				signal += left[i] * left[i]
			}
			pitch := math.Pow(2, float64(change.semitones)/12)
			for range 20 {
				for partial := 1; partial <= 4; partial++ {
					step := 2 * math.Pi * tone * pitch * float64(partial) / rate
					var sin, cos float64
					for i, v := range left {
						s, c := math.Sincos(step * float64(i))
						sin, cos = sin+v*s, cos+v*c
					}
					for i := range left {
						s, c := math.Sincos(step * float64(i))
						left[i] -= (sin*s + cos*c) * 2 / block
					}
				}
			}
			for _, v := range left {
				warble += v * v
			}
			if db := 10 * math.Log10(signal/warble); !(db >= 25) { // also fails on NaN, which silence gives
				t.Errorf("%.0f Hz at %+d st, %.2fx: warble is only %.1f dB below the tone", tone, change.semitones, change.tempo, db)
			}
		}
	}
}
