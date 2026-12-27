package audio

import (
	"errors"
	"math"
)

var OpenKaraEQBandFrequenciesHz = [5]float32{60, 230, 910, 3600, 14000}

const (
	EQQ              = 0.707
	EQMinGainDB      = -12.0
	EQMaxGainDB      = 12.0
	LimiterThreshold = 0.95
)

// fastTanh32 is the C² Padé approximation of tanh on x >= 0.
func fastTanh32(x float32) float32 {
	if x >= 3 {
		return 1
	}
	x2 := x * x
	return x * (27 + x2) / (27 + 9*x2)
}

// SoftLimit is a continuous slope-matched tanh limiter; non-finite input is sanitized.
func SoftLimit(sample float32) float32 {
	bits := math.Float32bits(sample)
	magBits := bits & 0x7fffffff
	if magBits >= 0x7149f2ca { // |sample| >= 1e30, including Inf/NaN
		return 0
	}
	if magBits <= 0x3f733333 { // |sample| <= float32(LimiterThreshold)
		return sample
	}
	magnitude := math.Float32frombits(magBits)
	const headroom = float32(1 - LimiterThreshold)
	compressed := float32(LimiterThreshold) + headroom*fastTanh32((magnitude-LimiterThreshold)/headroom)
	return math.Float32frombits(math.Float32bits(compressed) | (bits & 0x80000000))
}

type BiquadCoefficients struct {
	B0, B1, B2 float32
	A1, A2     float32
}

func normalizeBiquad(b0, b1, b2, a0, a1, a2 float64) BiquadCoefficients {
	if a0 == 0 {
		return BiquadCoefficients{B0: 1}
	}
	return BiquadCoefficients{B0: float32(b0 / a0), B1: float32(b1 / a0), B2: float32(b2 / a0), A1: float32(a1 / a0), A2: float32(a2 / a0)}
}

func PeakingCoefficients(sampleRate, frequency, q, gainDB float32) BiquadCoefficients {
	if sampleRate <= 0 || frequency <= 0 || frequency >= sampleRate/2 || q <= 0 {
		return BiquadCoefficients{B0: 1}
	}
	a := math.Pow(10, float64(gainDB)/40)
	w0 := 2 * math.Pi * float64(frequency) / float64(sampleRate)
	alpha, cosw := math.Sin(w0)/(2*float64(q)), math.Cos(w0)
	return normalizeBiquad(1+alpha*a, -2*cosw, 1-alpha*a, 1+alpha/a, -2*cosw, 1-alpha/a)
}

type Biquad struct {
	Coefficients BiquadCoefficients
	z1, z2       float32
}

func (b *Biquad) Process(sample float32) float32 {
	out := b.Coefficients.B0*sample + b.z1
	b.z1 = b.Coefficients.B1*sample - b.Coefficients.A1*out + b.z2
	b.z2 = b.Coefficients.B2*sample - b.Coefficients.A2*out
	return out
}

func (b *Biquad) Reset() { b.z1, b.z2 = 0, 0 }

type ParametricEQ struct {
	sampleRate   float32
	channels     int
	gains        [5]float32
	filters      [2][5]Biquad
	extraFilters [][]Biquad
	active       [5]int
	activeCount  int
	enabled      bool
	wetMix       float32
	targetWet    float32
}

func NewOpenKaraEQ(sampleRate float32, channels int) *ParametricEQ {
	eq := &ParametricEQ{sampleRate: sampleRate, channels: max(channels, 1)}
	eq.rebuildFilters()
	return eq
}

func (e *ParametricEQ) rebuildFilters() {
	e.activeCount = 0
	for band, gain := range e.gains {
		if gain != 0 {
			e.active[e.activeCount] = band
			e.activeCount++
		}
	}
	for ch := 0; ch < min(e.channels, 2); ch++ {
		for band, gain := range e.gains {
			e.filters[ch][band] = Biquad{Coefficients: PeakingCoefficients(e.sampleRate, OpenKaraEQBandFrequenciesHz[band], EQQ, gain)}
		}
	}
	if e.channels <= 2 {
		e.extraFilters = nil
		return
	}
	if len(e.extraFilters) != e.channels-2 {
		e.extraFilters = make([][]Biquad, e.channels-2)
	}
	for ch := range e.extraFilters {
		if len(e.extraFilters[ch]) != len(e.gains) {
			e.extraFilters[ch] = make([]Biquad, len(e.gains))
		}
		for band, gain := range e.gains {
			e.extraFilters[ch][band] = Biquad{Coefficients: PeakingCoefficients(e.sampleRate, OpenKaraEQBandFrequenciesHz[band], EQQ, gain)}
		}
	}
}

func (e *ParametricEQ) filter(ch, band int) *Biquad {
	if ch < 2 {
		return &e.filters[ch][band]
	}
	return &e.extraFilters[ch-2][band]
}

func ValidateGains(gains []float32) error {
	for _, gain := range gains {
		if math.IsNaN(float64(gain)) || math.IsInf(float64(gain), 0) {
			return errors.New("eq gain must be finite")
		}
		if gain < EQMinGainDB || gain > EQMaxGainDB {
			return errors.New("eq gain out of range")
		}
	}
	return nil
}

func (e *ParametricEQ) SetGains(gains []float32) error {
	if len(gains) != len(e.gains) {
		return errors.New("eq gain count does not match bands")
	}
	if err := ValidateGains(gains); err != nil {
		return err
	}
	e.gains = [5]float32(gains)
	e.rebuildFilters()
	return nil
}

func (e *ParametricEQ) SetEnabled(enabled bool) {
	e.enabled = enabled
	if enabled {
		e.targetWet = 1
	} else {
		e.targetWet = 0
	}
}

func biquadStep(c BiquadCoefficients, z1, z2, sample float32) (float32, float32, float32) {
	out := c.B0*sample + z1
	z1 = c.B1*sample - c.A1*out + z2
	z2 = c.B2*sample - c.A2*out
	return out, z1, z2
}

// processStereo dispatches to a cascade specialized for the active band count.
func (e *ParametricEQ) processStereo(samples []float32, frames int) {
	samples = samples[:frames*2]
	switch e.activeCount {
	case 1:
		e.processStereo1(samples)
	case 2:
		e.processStereo2(samples)
	case 3:
		e.processStereo3(samples)
	case 4:
		e.processStereo4(samples)
	case 5:
		e.processStereo5(samples)
	}
}

func (e *ParametricEQ) processStereo1(samples []float32) {
	a0 := e.active[0]
	c0 := e.filters[0][a0].Coefficients
	zl0a, zl0b := e.filters[0][a0].z1, e.filters[0][a0].z2
	zr0a, zr0b := e.filters[1][a0].z1, e.filters[1][a0].z2
	for len(samples) >= 2 {
		left, right := samples[0], samples[1]
		left, zl0a, zl0b = biquadStep(c0, zl0a, zl0b, left)
		right, zr0a, zr0b = biquadStep(c0, zr0a, zr0b, right)
		samples[0], samples[1] = left, right
		samples = samples[2:]
	}
	e.filters[0][a0].z1, e.filters[0][a0].z2 = zl0a, zl0b
	e.filters[1][a0].z1, e.filters[1][a0].z2 = zr0a, zr0b
}

func (e *ParametricEQ) processStereo2(samples []float32) {
	a0 := e.active[0]
	a1 := e.active[1]
	c0 := e.filters[0][a0].Coefficients
	c1 := e.filters[0][a1].Coefficients
	zl0a, zl0b := e.filters[0][a0].z1, e.filters[0][a0].z2
	zl1a, zl1b := e.filters[0][a1].z1, e.filters[0][a1].z2
	zr0a, zr0b := e.filters[1][a0].z1, e.filters[1][a0].z2
	zr1a, zr1b := e.filters[1][a1].z1, e.filters[1][a1].z2
	for len(samples) >= 2 {
		left, right := samples[0], samples[1]
		left, zl0a, zl0b = biquadStep(c0, zl0a, zl0b, left)
		right, zr0a, zr0b = biquadStep(c0, zr0a, zr0b, right)
		left, zl1a, zl1b = biquadStep(c1, zl1a, zl1b, left)
		right, zr1a, zr1b = biquadStep(c1, zr1a, zr1b, right)
		samples[0], samples[1] = left, right
		samples = samples[2:]
	}
	e.filters[0][a0].z1, e.filters[0][a0].z2 = zl0a, zl0b
	e.filters[0][a1].z1, e.filters[0][a1].z2 = zl1a, zl1b
	e.filters[1][a0].z1, e.filters[1][a0].z2 = zr0a, zr0b
	e.filters[1][a1].z1, e.filters[1][a1].z2 = zr1a, zr1b
}

func (e *ParametricEQ) processStereo3(samples []float32) {
	a0 := e.active[0]
	a1 := e.active[1]
	a2 := e.active[2]
	c0 := e.filters[0][a0].Coefficients
	c1 := e.filters[0][a1].Coefficients
	c2 := e.filters[0][a2].Coefficients
	zl0a, zl0b := e.filters[0][a0].z1, e.filters[0][a0].z2
	zl1a, zl1b := e.filters[0][a1].z1, e.filters[0][a1].z2
	zl2a, zl2b := e.filters[0][a2].z1, e.filters[0][a2].z2
	zr0a, zr0b := e.filters[1][a0].z1, e.filters[1][a0].z2
	zr1a, zr1b := e.filters[1][a1].z1, e.filters[1][a1].z2
	zr2a, zr2b := e.filters[1][a2].z1, e.filters[1][a2].z2
	for len(samples) >= 2 {
		left, right := samples[0], samples[1]
		left, zl0a, zl0b = biquadStep(c0, zl0a, zl0b, left)
		right, zr0a, zr0b = biquadStep(c0, zr0a, zr0b, right)
		left, zl1a, zl1b = biquadStep(c1, zl1a, zl1b, left)
		right, zr1a, zr1b = biquadStep(c1, zr1a, zr1b, right)
		left, zl2a, zl2b = biquadStep(c2, zl2a, zl2b, left)
		right, zr2a, zr2b = biquadStep(c2, zr2a, zr2b, right)
		samples[0], samples[1] = left, right
		samples = samples[2:]
	}
	e.filters[0][a0].z1, e.filters[0][a0].z2 = zl0a, zl0b
	e.filters[0][a1].z1, e.filters[0][a1].z2 = zl1a, zl1b
	e.filters[0][a2].z1, e.filters[0][a2].z2 = zl2a, zl2b
	e.filters[1][a0].z1, e.filters[1][a0].z2 = zr0a, zr0b
	e.filters[1][a1].z1, e.filters[1][a1].z2 = zr1a, zr1b
	e.filters[1][a2].z1, e.filters[1][a2].z2 = zr2a, zr2b
}

func (e *ParametricEQ) processStereo4(samples []float32) {
	a0 := e.active[0]
	a1 := e.active[1]
	a2 := e.active[2]
	a3 := e.active[3]
	c0 := e.filters[0][a0].Coefficients
	c1 := e.filters[0][a1].Coefficients
	c2 := e.filters[0][a2].Coefficients
	c3 := e.filters[0][a3].Coefficients
	zl0a, zl0b := e.filters[0][a0].z1, e.filters[0][a0].z2
	zl1a, zl1b := e.filters[0][a1].z1, e.filters[0][a1].z2
	zl2a, zl2b := e.filters[0][a2].z1, e.filters[0][a2].z2
	zl3a, zl3b := e.filters[0][a3].z1, e.filters[0][a3].z2
	zr0a, zr0b := e.filters[1][a0].z1, e.filters[1][a0].z2
	zr1a, zr1b := e.filters[1][a1].z1, e.filters[1][a1].z2
	zr2a, zr2b := e.filters[1][a2].z1, e.filters[1][a2].z2
	zr3a, zr3b := e.filters[1][a3].z1, e.filters[1][a3].z2
	for len(samples) >= 2 {
		left, right := samples[0], samples[1]
		left, zl0a, zl0b = biquadStep(c0, zl0a, zl0b, left)
		right, zr0a, zr0b = biquadStep(c0, zr0a, zr0b, right)
		left, zl1a, zl1b = biquadStep(c1, zl1a, zl1b, left)
		right, zr1a, zr1b = biquadStep(c1, zr1a, zr1b, right)
		left, zl2a, zl2b = biquadStep(c2, zl2a, zl2b, left)
		right, zr2a, zr2b = biquadStep(c2, zr2a, zr2b, right)
		left, zl3a, zl3b = biquadStep(c3, zl3a, zl3b, left)
		right, zr3a, zr3b = biquadStep(c3, zr3a, zr3b, right)
		samples[0], samples[1] = left, right
		samples = samples[2:]
	}
	e.filters[0][a0].z1, e.filters[0][a0].z2 = zl0a, zl0b
	e.filters[0][a1].z1, e.filters[0][a1].z2 = zl1a, zl1b
	e.filters[0][a2].z1, e.filters[0][a2].z2 = zl2a, zl2b
	e.filters[0][a3].z1, e.filters[0][a3].z2 = zl3a, zl3b
	e.filters[1][a0].z1, e.filters[1][a0].z2 = zr0a, zr0b
	e.filters[1][a1].z1, e.filters[1][a1].z2 = zr1a, zr1b
	e.filters[1][a2].z1, e.filters[1][a2].z2 = zr2a, zr2b
	e.filters[1][a3].z1, e.filters[1][a3].z2 = zr3a, zr3b
}

func (e *ParametricEQ) processStereo5(samples []float32) {
	a0 := e.active[0]
	a1 := e.active[1]
	a2 := e.active[2]
	a3 := e.active[3]
	a4 := e.active[4]
	c0 := e.filters[0][a0].Coefficients
	c1 := e.filters[0][a1].Coefficients
	c2 := e.filters[0][a2].Coefficients
	c3 := e.filters[0][a3].Coefficients
	c4 := e.filters[0][a4].Coefficients
	zl0a, zl0b := e.filters[0][a0].z1, e.filters[0][a0].z2
	zl1a, zl1b := e.filters[0][a1].z1, e.filters[0][a1].z2
	zl2a, zl2b := e.filters[0][a2].z1, e.filters[0][a2].z2
	zl3a, zl3b := e.filters[0][a3].z1, e.filters[0][a3].z2
	zl4a, zl4b := e.filters[0][a4].z1, e.filters[0][a4].z2
	zr0a, zr0b := e.filters[1][a0].z1, e.filters[1][a0].z2
	zr1a, zr1b := e.filters[1][a1].z1, e.filters[1][a1].z2
	zr2a, zr2b := e.filters[1][a2].z1, e.filters[1][a2].z2
	zr3a, zr3b := e.filters[1][a3].z1, e.filters[1][a3].z2
	zr4a, zr4b := e.filters[1][a4].z1, e.filters[1][a4].z2
	for len(samples) >= 2 {
		left, right := samples[0], samples[1]
		left, zl0a, zl0b = biquadStep(c0, zl0a, zl0b, left)
		right, zr0a, zr0b = biquadStep(c0, zr0a, zr0b, right)
		left, zl1a, zl1b = biquadStep(c1, zl1a, zl1b, left)
		right, zr1a, zr1b = biquadStep(c1, zr1a, zr1b, right)
		left, zl2a, zl2b = biquadStep(c2, zl2a, zl2b, left)
		right, zr2a, zr2b = biquadStep(c2, zr2a, zr2b, right)
		left, zl3a, zl3b = biquadStep(c3, zl3a, zl3b, left)
		right, zr3a, zr3b = biquadStep(c3, zr3a, zr3b, right)
		left, zl4a, zl4b = biquadStep(c4, zl4a, zl4b, left)
		right, zr4a, zr4b = biquadStep(c4, zr4a, zr4b, right)
		samples[0], samples[1] = left, right
		samples = samples[2:]
	}
	e.filters[0][a0].z1, e.filters[0][a0].z2 = zl0a, zl0b
	e.filters[0][a1].z1, e.filters[0][a1].z2 = zl1a, zl1b
	e.filters[0][a2].z1, e.filters[0][a2].z2 = zl2a, zl2b
	e.filters[0][a3].z1, e.filters[0][a3].z2 = zl3a, zl3b
	e.filters[0][a4].z1, e.filters[0][a4].z2 = zl4a, zl4b
	e.filters[1][a0].z1, e.filters[1][a0].z2 = zr0a, zr0b
	e.filters[1][a1].z1, e.filters[1][a1].z2 = zr1a, zr1b
	e.filters[1][a2].z1, e.filters[1][a2].z2 = zr2a, zr2b
	e.filters[1][a3].z1, e.filters[1][a3].z2 = zr3a, zr3b
	e.filters[1][a4].z1, e.filters[1][a4].z2 = zr4a, zr4b
}

// Process filters interleaved samples in place with a short bypass crossfade.
func (e *ParametricEQ) Process(samples []float32) {
	if len(samples) == 0 || (!e.enabled && e.wetMix == 0) {
		return
	}
	frames := len(samples) / e.channels
	if e.wetMix == 1 && e.targetWet == 1 {
		if e.channels == 2 {
			e.processStereo(samples, frames)
			return
		}
		for ch := 0; ch < e.channels; ch++ {
			for frame, index := 0, ch; frame < frames; frame, index = frame+1, index+e.channels {
				sample := samples[index]
				for _, band := range e.active[:e.activeCount] {
					sample = e.filter(ch, band).Process(sample)
				}
				samples[index] = sample
			}
		}
		return
	}
	wetStep := float32(1)
	if e.sampleRate > 0 && frames > 0 {
		wetStep = 1 / (e.sampleRate * 0.020)
	}
	for frame := 0; frame < frames; frame++ {
		if e.wetMix < e.targetWet {
			e.wetMix = min(e.targetWet, e.wetMix+wetStep)
		} else if e.wetMix > e.targetWet {
			e.wetMix = max(e.targetWet, e.wetMix-wetStep)
		}
		if e.wetMix == 0 {
			continue
		}
		dryGain := 1 - e.wetMix
		for ch := 0; ch < e.channels; ch++ {
			index := frame*e.channels + ch
			dry := samples[index]
			wet := dry
			for _, band := range e.active[:e.activeCount] {
				wet = e.filter(ch, band).Process(wet)
			}
			samples[index] = dry*dryGain + wet*e.wetMix
		}
	}
}
