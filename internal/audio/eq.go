package audio

import (
	"errors"
	"math"
)

var OpenKaraEQBandFrequenciesHz = [5]float32{60, 230, 910, 3600, 14000}
var TenBandEQFrequenciesHz = [10]float32{31, 62, 125, 250, 500, 1000, 2000, 4000, 8000, 16000}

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

type BiquadKind int

const (
	BiquadPeaking BiquadKind = iota
	BiquadLowShelf
	BiquadHighShelf
)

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

func ShelfCoefficients(sampleRate, frequency, q, gainDB float32, high bool) BiquadCoefficients {
	if sampleRate <= 0 || frequency <= 0 || frequency >= sampleRate/2 || q <= 0 {
		return BiquadCoefficients{B0: 1}
	}
	a := math.Pow(10, float64(gainDB)/40)
	w0 := 2 * math.Pi * float64(frequency) / float64(sampleRate)
	cosw, sinw := math.Cos(w0), math.Sin(w0)
	alpha, sqrtA := sinw/(2*float64(q)), math.Sqrt(a)
	ap, am := a+1, a-1
	if high {
		return normalizeBiquad(a*(ap+am*cosw+2*sqrtA*alpha), -2*a*(am+ap*cosw), a*(ap+am*cosw-2*sqrtA*alpha), ap-am*cosw+2*sqrtA*alpha, 2*(am-ap*cosw), ap-am*cosw-2*sqrtA*alpha)
	}
	return normalizeBiquad(a*(ap-am*cosw+2*sqrtA*alpha), 2*a*(am-ap*cosw), a*(ap-am*cosw-2*sqrtA*alpha), ap+am*cosw+2*sqrtA*alpha, -2*(am+ap*cosw), ap+am*cosw-2*sqrtA*alpha)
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

type EQBandSpec struct {
	FrequencyHz float32
	Q           float32
	GainDB      float32
	Kind        BiquadKind
}

type ParametricEQ struct {
	sampleRate float32
	channels   int
	specs      []EQBandSpec
	filters    [][]Biquad
	active     []int
	enabled    bool
	wetMix     float32
	targetWet  float32
}

func NewParametricEQ(sampleRate float32, channels int, specs []EQBandSpec) *ParametricEQ {
	channels = max(channels, 1)
	eq := &ParametricEQ{sampleRate: sampleRate, channels: channels, specs: append([]EQBandSpec(nil), specs...)}
	eq.rebuildFilters()
	return eq
}

func NewOpenKaraEQ(sampleRate float32, channels int) *ParametricEQ {
	specs := make([]EQBandSpec, len(OpenKaraEQBandFrequenciesHz))
	for i, frequency := range OpenKaraEQBandFrequenciesHz {
		specs[i] = EQBandSpec{FrequencyHz: frequency, Q: EQQ, Kind: BiquadPeaking}
	}
	return NewParametricEQ(sampleRate, channels, specs)
}

func (e *ParametricEQ) Bands() int { return len(e.specs) }

func coefficientsFor(spec EQBandSpec, sampleRate float32) BiquadCoefficients {
	switch spec.Kind {
	case BiquadLowShelf:
		return ShelfCoefficients(sampleRate, spec.FrequencyHz, spec.Q, spec.GainDB, false)
	case BiquadHighShelf:
		return ShelfCoefficients(sampleRate, spec.FrequencyHz, spec.Q, spec.GainDB, true)
	default:
		return PeakingCoefficients(sampleRate, spec.FrequencyHz, spec.Q, spec.GainDB)
	}
}

func (e *ParametricEQ) rebuildFilters() {
	e.filters = make([][]Biquad, e.channels)
	e.active = e.active[:0]
	for band, spec := range e.specs {
		if spec.GainDB != 0 {
			e.active = append(e.active, band)
		}
	}
	for ch := range e.filters {
		e.filters[ch] = make([]Biquad, len(e.specs))
		for band, spec := range e.specs {
			e.filters[ch][band].Coefficients = coefficientsFor(spec, e.sampleRate)
		}
	}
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
	if len(gains) != len(e.specs) {
		return errors.New("eq gain count does not match bands")
	}
	if err := ValidateGains(gains); err != nil {
		return err
	}
	for i, gain := range gains {
		e.specs[i].GainDB = gain
	}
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

func (e *ParametricEQ) Enabled() bool { return e.enabled }

func biquadStep(c BiquadCoefficients, z1, z2, sample float32) (float32, float32, float32) {
	out := c.B0*sample + z1
	z1 = c.B1*sample - c.A1*out + z2
	z2 = c.B2*sample - c.A2*out
	return out, z1, z2
}

// processStereo4 keeps the common four-active-band cascade in CPU registers.
func (e *ParametricEQ) processStereo4(samples []float32, frames int) {
	left, right := e.filters[0], e.filters[1]
	a0, a1, a2, a3 := e.active[0], e.active[1], e.active[2], e.active[3]
	c0, c1, c2, c3 := left[a0].Coefficients, left[a1].Coefficients, left[a2].Coefficients, left[a3].Coefficients
	zl0a, zl0b := left[a0].z1, left[a0].z2
	zl1a, zl1b := left[a1].z1, left[a1].z2
	zl2a, zl2b := left[a2].z1, left[a2].z2
	zl3a, zl3b := left[a3].z1, left[a3].z2
	zr0a, zr0b := right[a0].z1, right[a0].z2
	zr1a, zr1b := right[a1].z1, right[a1].z2
	zr2a, zr2b := right[a2].z1, right[a2].z2
	zr3a, zr3b := right[a3].z1, right[a3].z2
	for frame := 0; frame < frames; frame++ {
		index := frame * 2
		l, r := samples[index], samples[index+1]
		l, zl0a, zl0b = biquadStep(c0, zl0a, zl0b, l)
		r, zr0a, zr0b = biquadStep(c0, zr0a, zr0b, r)
		l, zl1a, zl1b = biquadStep(c1, zl1a, zl1b, l)
		r, zr1a, zr1b = biquadStep(c1, zr1a, zr1b, r)
		l, zl2a, zl2b = biquadStep(c2, zl2a, zl2b, l)
		r, zr2a, zr2b = biquadStep(c2, zr2a, zr2b, r)
		l, zl3a, zl3b = biquadStep(c3, zl3a, zl3b, l)
		r, zr3a, zr3b = biquadStep(c3, zr3a, zr3b, r)
		samples[index], samples[index+1] = l, r
	}
	left[a0].z1, left[a0].z2 = zl0a, zl0b
	left[a1].z1, left[a1].z2 = zl1a, zl1b
	left[a2].z1, left[a2].z2 = zl2a, zl2b
	left[a3].z1, left[a3].z2 = zl3a, zl3b
	right[a0].z1, right[a0].z2 = zr0a, zr0b
	right[a1].z1, right[a1].z2 = zr1a, zr1b
	right[a2].z1, right[a2].z2 = zr2a, zr2b
	right[a3].z1, right[a3].z2 = zr3a, zr3b
}

// Process filters interleaved samples in place with a short bypass crossfade.
func (e *ParametricEQ) Process(samples []float32) {
	if len(samples) == 0 || (!e.enabled && e.wetMix == 0) {
		return
	}
	frames := len(samples) / e.channels
	if e.wetMix == 1 && e.targetWet == 1 {
		if e.channels == 2 && len(e.active) == 4 {
			e.processStereo4(samples, frames)
			return
		}
		for ch := 0; ch < e.channels; ch++ {
			for frame, index := 0, ch; frame < frames; frame, index = frame+1, index+e.channels {
				sample := samples[index]
				for _, band := range e.active {
					sample = e.filters[ch][band].Process(sample)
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
			for _, band := range e.active {
				wet = e.filters[ch][band].Process(wet)
			}
			samples[index] = dry*dryGain + wet*e.wetMix
		}
	}
}
