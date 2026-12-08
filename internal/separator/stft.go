package separator

import (
	"errors"
	"fmt"
	"math"
)

const (
	SpectralContractVersion = "openkara.spectral-contract/v1"
	SampleRate              = 44100
	Channels                = 2
	NFFT                    = 4096
	Hop                     = 1024
	NBins                   = NFFT/2 + 1
	ContractFreqs           = NFFT / 2
	OuterPad                = Hop / 2 * 3
	EnvelopeClamp           = float32(1e-8)
	EdgeInvalidSamples      = NFFT
)

var errInvalidSpectralInput = errors.New("invalid spectral input")

func PeriodicHann() []float32 {
	w := make([]float32, NFFT)
	for n := range w {
		s := math.Sin(math.Pi * float64(n) / NFFT)
		w[n] = float32(s * s)
	}
	return w
}

func ForwardFrames(samples int) int {
	if samples <= 0 {
		return 0
	}
	return (samples + Hop - 1) / Hop
}

func Magnitude(spectral []float32) []float32 { return spectral }

func reflectIndex(p, length int) int {
	if length <= 1 {
		return 0
	}
	period := 2 * (length - 1)
	q := p % period
	if q < 0 {
		q += period
	}
	if q >= length {
		q = period - q
	}
	return q
}

func reflectPad(src []float32, left, right int) []float32 {
	out := make([]float32, left+len(src)+right)
	for i := 0; i < left; i++ {
		out[i] = src[reflectIndex(i-left, len(src))]
	}
	copy(out[left:], src)
	for i := 0; i < right; i++ {
		out[left+len(src)+i] = src[reflectIndex(len(src)+i, len(src))]
	}
	return out
}

type SpectralPlans struct {
	window   []float32
	windowSq []float32
	bitrev   []uint16
	fwdTw    []complex64
	invTw    []complex64

	timeFrame    []float32
	complexFrame []complex64
	fftInput     []complex64
	freqFrame    []complex64
}

func NewSpectralPlans() *SpectralPlans {
	w := PeriodicHann()
	wsq := make([]float32, len(w))
	for i, v := range w {
		wsq[i] = v * v
	}

	levels := 12 // log2(4096)
	bitrev := make([]uint16, NFFT)
	for i := 0; i < NFFT; i++ {
		var r uint16
		v := uint16(i)
		for bit := 0; bit < levels; bit++ {
			r = (r << 1) | (v & 1)
			v >>= 1
		}
		bitrev[i] = r
	}

	fwd := make([]complex64, NFFT/2)
	inv := make([]complex64, NFFT/2)
	for k := 0; k < NFFT/2; k++ {
		angle := -2 * math.Pi * float64(k) / NFFT
		fwd[k] = complex(float32(math.Cos(angle)), float32(math.Sin(angle)))
		inv[k] = complex(real(fwd[k]), -imag(fwd[k]))
	}
	return &SpectralPlans{
		window:       w,
		windowSq:     wsq,
		bitrev:       bitrev,
		fwdTw:        fwd,
		invTw:        inv,
		timeFrame:    make([]float32, NFFT),
		complexFrame: make([]complex64, NFFT),
		fftInput:     make([]complex64, NFFT),
		freqFrame:    make([]complex64, NBins),
	}
}

func spectralNorm() float32 { return float32(1 / math.Sqrt(NFFT)) }

// fft4096 is the fixed-size radix-2 complex FFT used by both the forward real
// transform and the hermitian inverse. It is intentionally unscaled; the
// spectral contract supplies its exact 1/sqrt(NFFT) factor in each direction.
func (p *SpectralPlans) fft4096(in, out []complex64, inverse bool) {
	for i := 0; i < NFFT; i++ {
		out[p.bitrev[i]] = in[i]
	}
	twiddles := p.fwdTw
	if inverse {
		twiddles = p.invTw
	}
	for size := 2; size <= NFFT; size <<= 1 {
		half := size >> 1
		step := NFFT / size
		for start := 0; start < NFFT; start += size {
			for j := 0; j < half; j++ {
				tw := twiddles[j*step]
				even := out[start+j]
				odd := out[start+j+half] * tw
				out[start+j] = even + odd
				out[start+j+half] = even - odd
			}
		}
	}
}

func (p *SpectralPlans) forwardReal(frame []float32, out []complex64) {
	for i, v := range frame {
		p.fftInput[i] = complex(v, 0)
	}
	p.fft4096(p.fftInput, p.complexFrame, false)
	copy(out, p.complexFrame[:NBins])
}

func (p *SpectralPlans) inverseHermitian(oneSided []complex64, out []float32) {
	for i := range p.fftInput {
		p.fftInput[i] = 0
	}
	p.fftInput[0] = complex(real(oneSided[0]), 0)
	for k := 1; k < ContractFreqs; k++ {
		z := oneSided[k]
		p.fftInput[k] = z
		p.fftInput[NFFT-k] = complex(real(z), -imag(z))
	}
	// The contract drops the Nyquist bin in the forward direction and
	// reconstructs it as zero in the inverse direction.
	p.fftInput[ContractFreqs] = 0
	p.fft4096(p.fftInput, p.complexFrame, true)
	for i := range out {
		out[i] = real(p.complexFrame[i])
	}
}

// Spec transforms channel-planar waveform [channels][samples] into the
// spectral-core tensor layout [channel][real/imag][frequency][time].
func (p *SpectralPlans) Spec(x []float32, channels, samples int) ([]float32, error) {
	if channels <= 0 || samples < 0 || len(x) != channels*samples {
		return nil, fmt.Errorf("%w: waveform length %d does not equal channels*samples", errInvalidSpectralInput, len(x))
	}
	le := ForwardFrames(samples)
	t := le
	norm := spectralNorm()
	out := make([]float32, channels*2*ContractFreqs*t)
	for c := 0; c < channels; c++ {
		channel := x[c*samples : (c+1)*samples]
		padR := OuterPad + le*Hop - samples
		outer := reflectPad(channel, OuterPad, padR)
		padded := reflectPad(outer, NFFT/2, NFFT/2)
		for tf := 0; tf < t; tf++ {
			start := (tf + 2) * Hop
			for i := 0; i < NFFT; i++ {
				p.timeFrame[i] = padded[start+i] * p.window[i]
			}
			p.forwardReal(p.timeFrame, p.freqFrame)
			reBase := (c*2)*ContractFreqs*t + tf
			imBase := (c*2+1)*ContractFreqs*t + tf
			for f := 0; f < ContractFreqs; f++ {
				out[reBase+f*t] = real(p.freqFrame[f]) * norm
				out[imBase+f*t] = imag(p.freqFrame[f]) * norm
			}
		}
	}
	return out, nil
}

// ISpec transforms one spectral tensor [channels][2][frequency][time] back
// to channel-planar waveform [channels][length], applying the contract's
// zero-frame re-padding, windowed overlap-add, envelope clamp, and crops.
func (p *SpectralPlans) ISpec(z []float32, channels, length int) ([]float32, error) {
	if channels <= 0 || length < 0 {
		return nil, fmt.Errorf("%w: invalid channel count or length", errInvalidSpectralInput)
	}
	perChan := 2 * ContractFreqs
	if channels*perChan == 0 || len(z)%(channels*perChan) != 0 {
		return nil, fmt.Errorf("%w: tensor length %d is not a channel multiple", errInvalidSpectralInput, len(z))
	}
	tin := len(z) / (channels * perChan)
	nFrames := tin + 4
	outLen := NFFT + Hop*(nFrames-1)
	norm := spectralNorm()
	out := make([]float32, channels*length)

	envelope := make([]float32, outLen)
	for frame := 0; frame < nFrames; frame++ {
		start := frame * Hop
		for i, wsq := range p.windowSq {
			envelope[start+i] += wsq
		}
	}

	signal := make([]float32, outLen)
	for c := 0; c < channels; c++ {
		for i := range signal {
			signal[i] = 0
		}
		for frame := 0; frame < nFrames; frame++ {
			if frame >= 2 && frame < 2+tin {
				df := frame - 2
				reBase := (c*2)*ContractFreqs*tin + df
				imBase := (c*2+1)*ContractFreqs*tin + df
				for f := 0; f < ContractFreqs; f++ {
					p.freqFrame[f] = complex(z[reBase+f*tin], z[imBase+f*tin])
				}
			} else {
				for f := 0; f < ContractFreqs; f++ {
					p.freqFrame[f] = 0
				}
			}
			p.freqFrame[ContractFreqs] = 0
			p.inverseHermitian(p.freqFrame, p.timeFrame)
			start := frame * Hop
			for i := 0; i < NFFT; i++ {
				signal[start+i] += p.timeFrame[i] * p.window[i] * norm
			}
		}
		front := NFFT / 2
		for k := 0; k < length; k++ {
			idx := front + OuterPad + k
			env := envelope[idx]
			if env < EnvelopeClamp {
				env = EnvelopeClamp
			}
			out[c*length+k] = signal[idx] / env
		}
	}
	return out, nil
}
