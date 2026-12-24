package audio

import "math"

// micGuard turns the voice down while it stays too loud. That ends the howl of
// a microphone that hears its own speaker, and holds back a shout. The level
// comes back slowly, so a howl does not start again at once.
const (
	micGuardCeiling   = 0.25 // RMS
	micGuardWindowMS  = 100
	micGuardStepDB    = 6.0
	micGuardMaxDB     = 30.0
	micGuardReleaseDB = 0.5 // per second
)

type micGuard struct {
	window int
	filled int
	energy float32
	cutDB  float64
	target float32
	gain   float32
}

func newMicGuard(sampleRate int) *micGuard {
	return &micGuard{window: sampleRate * micGuardWindowMS / 1000, target: 1, gain: 1}
}

func (g *micGuard) process(sample float32) float32 {
	g.gain += (g.target - g.gain) * 0.002
	sample *= g.gain
	g.energy += sample * sample
	if g.filled++; g.filled == g.window {
		if g.energy > micGuardCeiling*micGuardCeiling*float32(g.window) {
			g.cutDB = min(micGuardMaxDB, g.cutDB+micGuardStepDB)
		} else {
			g.cutDB = max(0, g.cutDB-micGuardReleaseDB*micGuardWindowMS/1000)
		}
		g.target = float32(math.Pow(10, -g.cutDB/20))
		g.filled, g.energy = 0, 0
	}
	return sample
}

func (g *micGuard) reset() { g.filled, g.energy, g.cutDB, g.target, g.gain = 0, 0, 0, 1, 1 }
