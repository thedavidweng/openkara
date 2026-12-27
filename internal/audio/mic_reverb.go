package audio

import "math"

var micCombTuning = [8]int{1116, 1188, 1277, 1356, 1422, 1491, 1557, 1617}
var micAllpassTuning = [4]int{556, 441, 341, 225}

const (
	micReverbReferenceRate = 44100.0
	micRoomFeedback        = 0.82
	micReverbDamping       = 0.3
	micAllpassFeedback     = 0.5
	micReverbInputGain     = 0.03
)

type micComb struct {
	buffer      []float32
	index       int
	filterStore float32
}

func newMicComb(length int) micComb {
	return micComb{buffer: make([]float32, max(1, length))}
}

func (c *micComb) process(input float32) float32 {
	output := c.buffer[c.index]
	c.filterStore = output*(1-micReverbDamping) + c.filterStore*micReverbDamping
	c.buffer[c.index] = input + c.filterStore*micRoomFeedback
	c.index++
	if c.index == len(c.buffer) {
		c.index = 0
	}
	return output
}

func (c *micComb) reset() {
	clear(c.buffer)
	c.filterStore = 0
}

type micAllpass struct {
	buffer []float32
	index  int
}

func newMicAllpass(length int) micAllpass {
	return micAllpass{buffer: make([]float32, max(1, length))}
}

func (a *micAllpass) process(input float32) float32 {
	buffered := a.buffer[a.index]
	a.buffer[a.index] = input + buffered*micAllpassFeedback
	a.index++
	if a.index == len(a.buffer) {
		a.index = 0
	}
	return buffered - input
}

func (a *micAllpass) reset() { clear(a.buffer) }

// micReverb is a small Schroeder/Freeverb-style mono reverb. Its delay
// lines are allocated up front so processing never allocates.
type micReverb struct {
	combs     []micComb
	allpasses []micAllpass
}

func newMicReverb(sampleRate int) *micReverb {
	scale := float32(max(1, sampleRate)) / micReverbReferenceRate
	scaled := func(length int) int { return int(math.Round(float64(float32(length) * scale))) }
	r := &micReverb{combs: make([]micComb, len(micCombTuning)), allpasses: make([]micAllpass, len(micAllpassTuning))}
	for i, length := range micCombTuning {
		r.combs[i] = newMicComb(scaled(length))
	}
	for i, length := range micAllpassTuning {
		r.allpasses[i] = newMicAllpass(scaled(length))
	}
	return r
}

// process returns the wet signal only.
func (r *micReverb) process(input float32) float32 {
	excitation := input * micReverbInputGain
	wet := float32(0)
	for i := range r.combs {
		wet += r.combs[i].process(excitation)
	}
	for i := range r.allpasses {
		wet = r.allpasses[i].process(wet)
	}
	return wet
}

func (r *micReverb) reset() {
	for i := range r.combs {
		r.combs[i].reset()
	}
	for i := range r.allpasses {
		r.allpasses[i].reset()
	}
}
