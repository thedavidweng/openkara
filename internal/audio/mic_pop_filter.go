package audio

import "math"

// A close microphone turns "p" and "b" into low-frequency thumps. This
// adaptive high-pass raises its cutoff and ducks a little during such a
// burst; a sustained low note makes the detector let go instead.
const (
	micPopRestHz     = 90.0
	micPopHz         = 400.0
	micPopDetectHz   = 110.0
	micPopFloor      = 0.01
	micPopRatioStart = 0.4
	micPopRatioSpan  = 0.3
	micPopDuck       = 0.6
	micPopAttackMS   = 0.5
	micPopReleaseMS  = 80.0
	micPopHoldMS     = 120.0
	micPopHoldStart  = 0.55
	micPopHoldSpan   = 0.2
	micPopSqrtTwo    = float32(math.Sqrt2)
)

type micSVF struct {
	s1, s2 float32
}

// split returns the low and high outputs for a prewarped cutoff g.
func (f *micSVF) split(input, g float32) (float32, float32) {
	a1 := 1 / (1 + g*(g+micPopSqrtTwo))
	a2 := g * a1
	v3 := input - f.s2
	band := a1*f.s1 + a2*v3
	low := f.s2 + a2*f.s1 + g*a2*v3
	f.s1 = 2*band - f.s1
	f.s2 = 2*low - f.s2
	return low, input - micPopSqrtTwo*band - low
}

type micPopFilter struct {
	detector  [2]micSVF
	filter    [2]micSVF
	detectG   float32
	restG     float32
	popG      float32
	attack    float32
	release   float32
	hold      float32
	held      float32
	lowLevel  float32
	fullLevel float32
}

func newMicPopFilter(sampleRate int) *micPopFilter {
	rate := float32(max(1, sampleRate))
	prewarp := func(hz float32) float32 {
		return float32(math.Tan(math.Pi * float64(min(hz/rate, 0.45))))
	}
	smoothing := func(ms float32) float32 {
		return float32(1 - math.Exp(-1000/(float64(ms)*float64(rate))))
	}
	return &micPopFilter{
		detectG: prewarp(micPopDetectHz), restG: prewarp(micPopRestHz), popG: prewarp(micPopHz),
		attack: smoothing(micPopAttackMS), release: smoothing(micPopReleaseMS), hold: smoothing(micPopHoldMS),
	}
}

func (f *micPopFilter) process(input float32) float32 {
	if math.IsNaN(float64(input)) || math.IsInf(float64(input), 0) {
		input = 0
	}
	low := input
	for i := range f.detector {
		low, _ = f.detector[i].split(low, f.detectG)
	}
	f.lowLevel = f.follow(f.lowLevel, abs32(low))
	f.fullLevel = f.follow(f.fullLevel, abs32(input))
	amount := float32(0)
	if f.lowLevel > micPopFloor {
		ratio := f.lowLevel / max(f.fullLevel, f.lowLevel)
		amount = clamp01((ratio - micPopRatioStart) / micPopRatioSpan)
	}
	acting := float32(0)
	if amount > 0.05 {
		acting = 1
	}
	f.held += (acting - f.held) * f.hold
	amount *= 1 - clamp01((f.held-micPopHoldStart)/micPopHoldSpan)

	g := f.restG + (f.popG-f.restG)*amount
	output := input
	for i := range f.filter {
		_, output = f.filter[i].split(output, g)
	}
	return output * (1 - micPopDuck*amount)
}

func (f *micPopFilter) reset() {
	f.detector, f.filter = [2]micSVF{}, [2]micSVF{}
	f.held, f.lowLevel, f.fullLevel = 0, 0, 0
}

func (f *micPopFilter) follow(level, input float32) float32 {
	coefficient := f.release
	if input > level {
		coefficient = f.attack
	}
	return level + (input-level)*coefficient
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func clamp01(v float32) float32 { return min(1, max(0, v)) }
