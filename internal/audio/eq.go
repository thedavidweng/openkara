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

// SoftLimit is a continuous slope-matched tanh limiter. Samples below the
// threshold pass through unchanged; non-finite input is sanitized.
func SoftLimit(sample float32) float32 {
	if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
		return 0
	}
	magnitude := float32(math.Abs(float64(sample)))
	if magnitude <= LimiterThreshold {
		return sample
	}
	headroom := float32(1 - LimiterThreshold)
	compressed := float32(LimiterThreshold) + headroom*float32(math.Tanh(float64((magnitude-float32(LimiterThreshold))/headroom)))
	return float32(math.Copysign(float64(compressed), float64(sample)))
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

func PeakingCoefficients(sampleRate, frequency, q, gainDB float32) BiquadCoefficients {
	if sampleRate <= 0 || frequency <= 0 || frequency >= sampleRate/2 || q <= 0 {
		return BiquadCoefficients{B0: 1}
	}
	a := math.Pow(10, float64(gainDB)/40)
	w0 := 2 * math.Pi * float64(frequency) / float64(sampleRate)
	alpha := math.Sin(w0) / (2 * float64(q))
	cosw := math.Cos(w0)
	b0 := 1 + alpha*a
	b1 := -2 * cosw
	b2 := 1 - alpha*a
	a0 := 1 + alpha/a
	a1 := -2 * cosw
	a2 := 1 - alpha/a
	return normalizeBiquad(b0, b1, b2, a0, a1, a2)
}

func ShelfCoefficients(sampleRate, frequency, q, gainDB float32, high bool) BiquadCoefficients {
	if sampleRate <= 0 || frequency <= 0 || frequency >= sampleRate/2 || q <= 0 {
		return BiquadCoefficients{B0: 1}
	}
	a := math.Pow(10, float64(gainDB)/40)
	w0 := 2 * math.Pi * float64(frequency) / float64(sampleRate)
	cosw := math.Cos(w0)
	sinw := math.Sin(w0)
	alpha := sinw / (2 * float64(q))
	sqrtA := math.Sqrt(a)
	var b0, b1, b2, a0, a1, a2 float64
	if high {
		b0 = a * ((a + 1) + (a-1)*cosw + 2*sqrtA*alpha)
		b1 = -2 * a * ((a - 1) + (a+1)*cosw)
		b2 = a * ((a + 1) + (a-1)*cosw - 2*sqrtA*alpha)
		a0 = (a + 1) - (a-1)*cosw + 2*sqrtA*alpha
		a1 = 2 * ((a - 1) - (a+1)*cosw)
		a2 = (a + 1) - (a-1)*cosw - 2*sqrtA*alpha
	} else {
		b0 = a * ((a + 1) - (a-1)*cosw + 2*sqrtA*alpha)
		b1 = 2 * a * ((a - 1) - (a+1)*cosw)
		b2 = a * ((a + 1) - (a-1)*cosw - 2*sqrtA*alpha)
		a0 = (a + 1) + (a-1)*cosw + 2*sqrtA*alpha
		a1 = -2 * ((a - 1) + (a+1)*cosw)
		a2 = (a + 1) + (a-1)*cosw - 2*sqrtA*alpha
	}
	return normalizeBiquad(b0, b1, b2, a0, a1, a2)
}

func normalizeBiquad(b0, b1, b2, a0, a1, a2 float64) BiquadCoefficients {
	if a0 == 0 {
		return BiquadCoefficients{B0: 1}
	}
	return BiquadCoefficients{
		B0: float32(b0 / a0), B1: float32(b1 / a0), B2: float32(b2 / a0),
		A1: float32(a1 / a0), A2: float32(a2 / a0),
	}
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
	enabled    bool
	wetMix     float32
	targetWet  float32
}

func NewParametricEQ(sampleRate float32, channels int, specs []EQBandSpec) *ParametricEQ {
	if channels < 1 {
		channels = 1
	}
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

func (e *ParametricEQ) rebuildFilters() {
	e.filters = make([][]Biquad, e.channels)
	for ch := range e.filters {
		e.filters[ch] = make([]Biquad, len(e.specs))
		for band, spec := range e.specs {
			e.filters[ch][band].Coefficients = coefficientsFor(spec, e.sampleRate)
		}
	}
}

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

// Process filters interleaved samples in place with a short linear bypass
// crossfade. Filter coefficients are block-rate; gain changes therefore settle
// at the next decoder chunk rather than clicking immediately.
func (e *ParametricEQ) Process(samples []float32) {
	if len(samples) == 0 {
		return
	}
	frames := len(samples) / e.channels
	// Approximately 20ms bypass ramp.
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
			for band := range e.filters[ch] {
				wet = e.filters[ch][band].Process(wet)
			}
			samples[index] = dry*dryGain + wet*e.wetMix
		}
	}
}
