package separator

import (
	"math"
	"testing"
)

func TestSTFTRoundTripStereoInterior(t *testing.T) {
	samples := 44100
	x := make([]float32, Channels*samples)
	for c := 0; c < Channels; c++ {
		for n := 0; n < samples; n++ {
			v := math.Sin(2*math.Pi*440*float64(n)/SampleRate) + 0.25*math.Sin(2*math.Pi*1717*float64(n)/SampleRate)
			x[c*samples+n] = float32(0.2 * v)
		}
	}
	plans := NewSpectralPlans()
	z, err := plans.Spec(x, Channels, samples)
	if err != nil {
		t.Fatal(err)
	}
	y, err := plans.ISpec(z, Channels, samples)
	if err != nil {
		t.Fatal(err)
	}
	maxErr := float64(0)
	var power, noise float64
	for c := 0; c < Channels; c++ {
		for n := EdgeInvalidSamples; n < samples-EdgeInvalidSamples; n++ {
			d := float64(y[c*samples+n] - x[c*samples+n])
			if math.Abs(d) > maxErr {
				maxErr = math.Abs(d)
			}
			power += float64(x[c*samples+n] * x[c*samples+n])
			noise += d * d
		}
	}
	if maxErr >= 1e-4 {
		t.Fatalf("interior max error %g >= 1e-4", maxErr)
	}
	if noise == 0 || 10*math.Log10(power/noise) < 80 {
		t.Fatalf("SNR too low: %f", 10*math.Log10(power/noise))
	}
}

func TestSpectralContractConstantsAndSilence(t *testing.T) {
	if ForwardFrames(343980) != 336 {
		t.Fatal(ForwardFrames(343980))
	}
	w := PeriodicHann()
	if w[0] != 0 || math.Abs(float64(w[NFFT/2]-1)) > 1e-6 {
		t.Fatal("not periodic Hann")
	}
	plans := NewSpectralPlans()
	length := 10240
	z, err := plans.Spec(make([]float32, Channels*length), Channels, length)
	if err != nil {
		t.Fatal(err)
	}
	y, err := plans.ISpec(z, Channels, length)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range y {
		if v != 0 || math.IsNaN(float64(v)) {
			t.Fatalf("sample %d=%v", i, v)
		}
	}
}

func testReferenceFFT4096(in []complex128, inverse bool) []complex128 {
	out := make([]complex128, NFFT)
	for i := 0; i < NFFT; i++ {
		r, v := 0, i
		for bit := 0; bit < 12; bit++ {
			r = (r << 1) | (v & 1)
			v >>= 1
		}
		out[r] = in[i]
	}
	for size := 2; size <= NFFT; size <<= 1 {
		half := size >> 1
		for start := 0; start < NFFT; start += size {
			for j := 0; j < half; j++ {
				sign := -1.0
				if inverse {
					sign = 1
				}
				a := sign * 2 * math.Pi * float64(j) / float64(size)
				tw := complex(math.Cos(a), math.Sin(a))
				even := out[start+j]
				odd := out[start+j+half] * tw
				out[start+j] = even + odd
				out[start+j+half] = even - odd
			}
		}
	}
	return out
}

func TestRealFFTBackendParity(t *testing.T) {
	frame := make([]float32, NFFT)
	for i := range frame {
		frame[i] = float32(math.Sin(float64(i)*0.173) + 0.31*math.Cos(float64(i)*0.071))
	}
	ones := make([]float32, NFFT)
	for i := range ones {
		ones[i] = 1
	}
	complexIn := make([]complex128, NFFT)
	for i, v := range frame {
		complexIn[i] = complex(float64(v), 0)
	}
	ref := testReferenceFFT4096(complexIn, false)

	checkForward := func(name string, accelerated bool) {
		w := newSpectralWorkspace()
		scale := float32(1)
		if accelerated {
			if !accelerateAvailable() {
				t.Skip(name + " unavailable")
			}
			for i := 0; i < ContractFreqs; i++ {
				w.batchReal[i] = frame[2*i]
				w.batchImag[i] = frame[2*i+1]
			}
			accelerateRunBatch(w, 1, 1)
			copy(w.realp, w.batchReal[:ContractFreqs])
			copy(w.imagp, w.batchImag[:ContractFreqs])
			w.imagp[0] = 0
			scale = 0.5
		} else {
			fallbackForwardReal(w, frame, ones)
		}
		maxErr := 0.0
		maxK := -1
		for k := 0; k < ContractFreqs; k++ {
			d := math.Hypot(float64(w.realp[k]*scale*spectralNorm())-real(ref[k])*float64(spectralNorm()), float64(w.imagp[k]*scale*spectralNorm())-imag(ref[k])*float64(spectralNorm()))
			if d > maxErr {
				maxErr = d
				maxK = k
			}
		}
		if maxErr >= 1e-4 {
			t.Fatalf("%s forward max error %g at %d >= 1e-4", name, maxErr, maxK)
		}
	}
	checkForward("fallback", false)
	checkForward("accelerate", true)

	checkInverse := func(name string, accelerated bool) {
		w := newSpectralWorkspace()
		for k := 0; k < ContractFreqs; k++ {
			w.realp[k] = float32(real(ref[k]))
			w.imagp[k] = float32(imag(ref[k]))
		}
		if accelerated {
			if !accelerateAvailable() {
				t.Skip(name + " unavailable")
			}
			copy(w.batchReal, w.realp)
			copy(w.batchImag, w.imagp)
			w.batchImag[0] = 0
			accelerateRunBatch(w, 1, ^uintptr(0))
			copy(w.realp, w.batchReal[:ContractFreqs])
			copy(w.imagp, w.batchImag[:ContractFreqs])
		} else {
			fallbackInverseHermitian(w)
		}
		full := make([]complex128, NFFT)
		for k := 0; k < ContractFreqs; k++ {
			full[k] = ref[k]
			if k != 0 {
				full[NFFT-k] = complex(real(ref[k]), -imag(ref[k]))
			}
		}
		refTime := testReferenceFFT4096(full, true)
		maxErr := 0.0
		for i := 0; i < ContractFreqs; i++ {
			de := math.Abs(float64(w.realp[i])/NFFT - real(refTime[2*i])/NFFT)
			do := math.Abs(float64(w.imagp[i])/NFFT - real(refTime[2*i+1])/NFFT)
			maxErr = max(maxErr, de, do)
		}
		if maxErr >= 1e-4 {
			t.Fatalf("%s inverse max error %g >= 1e-4", name, maxErr)
		}
	}
	checkInverse("fallback", false)
	checkInverse("accelerate", true)
}

func TestFallbackSpectralRoundTrip(t *testing.T) {
	plans := NewSpectralPlans()
	plans.accelerate = false
	length := 10240
	x := make([]float32, Channels*length)
	for c := 0; c < Channels; c++ {
		for n := 0; n < length; n++ {
			x[c*length+n] = float32(0.2*math.Sin(float64(n)*.041) + 0.1*math.Cos(float64(n)*.013+float64(c)))
		}
	}
	z, err := plans.Spec(x, Channels, length)
	if err != nil {
		t.Fatal(err)
	}
	y, err := plans.ISpec(z, Channels, length)
	if err != nil {
		t.Fatal(err)
	}
	maxErr := 0.0
	for c := 0; c < Channels; c++ {
		for n := EdgeInvalidSamples; n < length-EdgeInvalidSamples; n++ {
			d := math.Abs(float64(y[c*length+n] - x[c*length+n]))
			maxErr = max(maxErr, d)
		}
	}
	if maxErr >= 1e-4 {
		t.Fatalf("fallback roundtrip max error %g >= 1e-4", maxErr)
	}
}
