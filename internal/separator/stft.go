package separator

import (
	"errors"
	"fmt"
	"math"
	"sync"
)

const (
	SampleRate         = 44100
	Channels           = 2
	NFFT               = 4096
	Hop                = 1024
	ContractFreqs      = NFFT / 2
	OuterPad           = Hop / 2 * 3
	EnvelopeClamp      = float32(1e-8)
	EdgeInvalidSamples = NFFT
)

const (
	accelerateFFTBatch    = 32
	accelerateFFTStride   = ContractFreqs
	fallbackSpectralBlock = 16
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

func reuseFloat32(buf []float32, n int) []float32 {
	if cap(buf) < n {
		return make([]float32, n)
	}
	return buf[:n]
}

type fftSplitComplex struct {
	realp *float32
	imagp *float32
}

type spectralWorkspace struct {
	batchSplit fftSplitComplex
	callArgs   [9]uintptr
	padded     []float32
	signal     []float32
	signalEven []float32
	signalOdd  []float32
	batchReal  []float32
	batchImag  []float32
	transReal  []float32
	transImag  []float32

	realp []float32
	imagp []float32
	z     []complex64
	even  []complex64
	odd   []complex64
}

func newSpectralWorkspace() *spectralWorkspace {
	w := &spectralWorkspace{
		realp:     make([]float32, ContractFreqs),
		imagp:     make([]float32, ContractFreqs),
		batchReal: make([]float32, accelerateFFTBatch*accelerateFFTStride),
		batchImag: make([]float32, accelerateFFTBatch*accelerateFFTStride),
		transReal: make([]float32, accelerateFFTBatch*ContractFreqs),
		transImag: make([]float32, accelerateFFTBatch*ContractFreqs),
		z:         make([]complex64, ContractFreqs),
		even:      make([]complex64, ContractFreqs/2),
		odd:       make([]complex64, ContractFreqs/2),
	}
	w.batchSplit.realp = &w.batchReal[0]
	w.batchSplit.imagp = &w.batchImag[0]
	return w
}

type SpectralPlans struct {
	window            []float32
	forwardWindow     []float32
	fallbackWindow    []float32
	windowSq          []float32
	inverseWindow     []float32
	inverseWindowEven []float32
	inverseWindowOdd  []float32
	work              [2]*spectralWorkspace
	envelopes         map[int][]float32
	envelopeMu        sync.RWMutex
	accelerate        bool
}

func NewSpectralPlans() *SpectralPlans {
	w := PeriodicHann()
	wsq := make([]float32, len(w))
	fw := make([]float32, len(w))
	fbw := make([]float32, len(w))
	iw := make([]float32, len(w))
	iwe := make([]float32, ContractFreqs)
	iwo := make([]float32, ContractFreqs)
	norm := spectralNorm()
	for i, v := range w {
		wsq[i] = v * v
		fw[i] = v * norm * 0.5
		fbw[i] = v * norm
		iw[i] = v * norm
		if i&1 == 0 {
			iwe[i/2] = iw[i]
		} else {
			iwo[i/2] = iw[i]
		}
	}
	return &SpectralPlans{
		window:            w,
		forwardWindow:     fw,
		fallbackWindow:    fbw,
		windowSq:          wsq,
		inverseWindow:     iw,
		inverseWindowEven: iwe,
		inverseWindowOdd:  iwo,
		work:              [2]*spectralWorkspace{newSpectralWorkspace(), newSpectralWorkspace()},
		envelopes:         make(map[int][]float32),
		accelerate:        accelerateAvailable(),
	}
}

func spectralNorm() float32 { return float32(1 / math.Sqrt(NFFT)) }

// spectralFrame returns the frame at outer-ring offset tf*Hop. The contract's
// two padding stages collapse to exactly that offset, so interior frames are
// read directly and only the reflective edges need a scratch copy.
func spectralFrame(channel []float32, tf int, scratch []float32) []float32 {
	rel := tf*Hop - OuterPad
	if rel >= 0 && rel+NFFT <= len(channel) {
		return channel[rel : rel+NFFT]
	}
	base := tf*Hop - OuterPad
	for i := range scratch {
		scratch[i] = channel[reflectIndex(base+i, len(channel))]
	}
	return scratch
}

// Spec transforms channel-planar waveform [channels][samples] into the
// spectral-core tensor layout [channel][real/imag][frequency][time].
func (p *SpectralPlans) Spec(x []float32, channels, samples int) ([]float32, error) {
	return p.SpecInto(nil, x, channels, samples)
}

// SpecInto is Spec with caller-owned destination and reusable scratch storage.
func (p *SpectralPlans) SpecInto(dst, x []float32, channels, samples int) ([]float32, error) {
	if channels <= 0 || samples < 0 || len(x) != channels*samples {
		return nil, fmt.Errorf("%w: waveform length %d does not equal channels*samples", errInvalidSpectralInput, len(x))
	}
	t := ForwardFrames(samples)
	need := channels * 2 * ContractFreqs * t
	if cap(dst) < need {
		dst = make([]float32, need)
	} else {
		dst = dst[:need]
	}
	if channels != Channels {
		return nil, fmt.Errorf("%w: spectral contract requires stereo, got %d channels", errInvalidSpectralInput, channels)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.specChannel(dst, x, 1, samples, t, p.work[1])
	}()
	p.specChannel(dst, x, 0, samples, t, p.work[0])
	wg.Wait()
	return dst, nil
}

func (p *SpectralPlans) specChannel(dst, x []float32, c, samples, t int, w *spectralWorkspace) {
	if p.accelerate && p.specChannelAccelerate(dst, x, c, samples, t, w) {
		return
	}
	channel := x[c*samples : (c+1)*samples]
	w.padded = reuseFloat32(w.padded, NFFT)

	rePlane := (c * 2) * ContractFreqs * t
	imPlane := (c*2 + 1) * ContractFreqs * t
	for block := 0; block < t; block += fallbackSpectralBlock {
		count := min(fallbackSpectralBlock, t-block)
		for j := 0; j < count; j++ {
			fallbackForwardReal(w, spectralFrame(channel, block+j, w.padded), p.fallbackWindow)
			for f := 0; f < ContractFreqs; f++ {
				w.transReal[f*count+j] = w.realp[f]
				w.transImag[f*count+j] = w.imagp[f]
			}
		}
		for f := 0; f < ContractFreqs; f++ {
			copy(dst[rePlane+f*t+block:rePlane+f*t+block+count], w.transReal[f*count:(f+1)*count])
			copy(dst[imPlane+f*t+block:imPlane+f*t+block+count], w.transImag[f*count:(f+1)*count])
		}
	}
}

// ISpec transforms one spectral tensor [channels][2][frequency][time] back
// to channel-planar waveform [channels][length], applying the contract's
// zero-frame re-padding, windowed overlap-add, envelope clamp, and crops.
func (p *SpectralPlans) ISpec(z []float32, channels, length int) ([]float32, error) {
	return p.ISpecInto(nil, z, channels, length)
}

// ISpecInto is ISpec with caller-owned destination and reusable scratch storage.
func (p *SpectralPlans) ISpecInto(dst, z []float32, channels, length int) ([]float32, error) {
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
	need := channels * length
	if cap(dst) < need {
		dst = make([]float32, need)
	} else {
		dst = dst[:need]
	}
	envelope := p.envelope(nFrames, outLen)
	if channels != Channels {
		return nil, fmt.Errorf("%w: spectral contract requires stereo, got %d channels", errInvalidSpectralInput, channels)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.ispecChannel(dst, z, 1, tin, length, outLen, envelope, p.work[1])
	}()
	p.ispecChannel(dst, z, 0, tin, length, outLen, envelope, p.work[0])
	wg.Wait()
	return dst, nil
}

func (p *SpectralPlans) envelope(nFrames, outLen int) []float32 {
	p.envelopeMu.RLock()
	envelope := p.envelopes[nFrames]
	p.envelopeMu.RUnlock()
	if envelope != nil {
		return envelope
	}
	p.envelopeMu.Lock()
	defer p.envelopeMu.Unlock()
	if envelope = p.envelopes[nFrames]; envelope != nil {
		return envelope
	}
	envelope = make([]float32, outLen)
	for frame := 0; frame < nFrames; frame++ {
		start := frame * Hop
		for i, wsq := range p.windowSq {
			envelope[start+i] += wsq
		}
	}
	for i, v := range envelope {
		if v < EnvelopeClamp {
			v = EnvelopeClamp
		}
		envelope[i] = 1 / v
	}
	p.envelopes[nFrames] = envelope
	return envelope
}

func (p *SpectralPlans) ispecChannel(dst, z []float32, c, tin, length, outLen int, envelope []float32, w *spectralWorkspace) {
	if p.accelerate && p.ispecChannelAccelerate(dst, z, c, tin, length, outLen, envelope, w) {
		return
	}
	w.signal = reuseFloat32(w.signal, outLen)
	clear(w.signal)
	rePlane := (c * 2) * ContractFreqs * tin
	imPlane := (c*2 + 1) * ContractFreqs * tin
	for block := 0; block < tin; block += fallbackSpectralBlock {
		count := min(fallbackSpectralBlock, tin-block)
		for f := 0; f < ContractFreqs; f++ {
			copy(w.transReal[f*count:(f+1)*count], z[rePlane+f*tin+block:rePlane+f*tin+block+count])
			copy(w.transImag[f*count:(f+1)*count], z[imPlane+f*tin+block:imPlane+f*tin+block+count])
		}
		for j := 0; j < count; j++ {
			for f := 0; f < ContractFreqs; f++ {
				w.realp[f] = w.transReal[f*count+j]
				w.imagp[f] = w.transImag[f*count+j]
			}
			w.imagp[0] = 0
			fallbackInverseHermitian(w)
			start := (block + j + 2) * Hop
			iw := p.inverseWindow
			for i := 0; i < ContractFreqs; i++ {
				w.signal[start+2*i] += w.realp[i] * iw[2*i]
				w.signal[start+2*i+1] += w.imagp[i] * iw[2*i+1]
			}
		}
	}
	front := NFFT/2 + OuterPad
	base := c * length
	for k := 0; k < length; k++ {
		idx := front + k
		dst[base+k] = w.signal[idx] * envelope[idx]
	}
}
