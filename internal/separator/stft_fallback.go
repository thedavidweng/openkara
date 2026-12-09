package separator

import "math"

const (
	complexFFTSize = ContractFreqs     // 2048
	halfFFTSize    = ContractFreqs / 2 // 1024
)

type realFFTTables struct {
	rev4      [halfFFTSize]uint16
	tw1024Fwd [halfFFTSize]complex64
	tw1024Inv [halfFFTSize]complex64
	tw2048Fwd [complexFFTSize]complex64
	tw4096Fwd [ContractFreqs]complex64
}

var fftTables = newRealFFTTables()

func newRealFFTTables() *realFFTTables {
	t := &realFFTTables{}
	for i := 0; i < halfFFTSize; i++ {
		v, r := i, 0
		for bit := 0; bit < 5; bit++ {
			r = (r << 2) | (v & 3)
			v >>= 2
		}
		t.rev4[i] = uint16(r)
		a := -2 * math.Pi * float64(i) / halfFFTSize
		t.tw1024Fwd[i] = complex(float32(math.Cos(a)), float32(math.Sin(a)))
		t.tw1024Inv[i] = complex(float32(math.Cos(-a)), float32(math.Sin(-a)))
	}
	for i := 0; i < complexFFTSize; i++ {
		a := -2 * math.Pi * float64(i) / complexFFTSize
		t.tw2048Fwd[i] = complex(float32(math.Cos(a)), float32(math.Sin(a)))
	}
	for i := 0; i < ContractFreqs; i++ {
		a := -2 * math.Pi * float64(i) / NFFT
		t.tw4096Fwd[i] = complex(float32(math.Cos(a)), float32(math.Sin(a)))
	}
	return t
}

// fft1024Radix4 is an unscaled in-place radix-4 complex FFT. 1024 is 4^5.
func fft1024Radix4(a []complex64, inverse bool) {
	rev := fftTables.rev4
	for i := 0; i < halfFFTSize; i++ {
		if r := int(rev[i]); r > i {
			a[i], a[r] = a[r], a[i]
		}
	}
	tw := fftTables.tw1024Fwd[:]
	if inverse {
		tw = fftTables.tw1024Inv[:]
	}
	for size := 4; size <= halfFFTSize; size <<= 2 {
		quarter := size >> 2
		step := halfFFTSize / size
		for start := 0; start < halfFFTSize; start += size {
			for j := 0; j < quarter; j++ {
				a0 := a[start+j]
				a1 := a[start+j+quarter] * tw[j*step]
				a2 := a[start+j+2*quarter] * tw[2*j*step]
				a3 := a[start+j+3*quarter] * tw[3*j*step]
				t0 := a0 + a2
				t1 := a0 - a2
				t2 := a1 + a3
				t3 := a1 - a3
				if inverse {
					t3 *= complex(0, 1)
				} else {
					t3 *= complex(0, -1)
				}
				a[start+j] = t0 + t2
				a[start+j+quarter] = t1 + t3
				a[start+j+2*quarter] = t0 - t2
				a[start+j+3*quarter] = t1 - t3
			}
		}
	}
}

// fft2048 performs an unscaled complex FFT by two radix-4 1024-point
// transforms and one radix-2 combination stage.
func fft2048(z, even, odd []complex64, inverse bool) {
	for i := 0; i < halfFFTSize; i++ {
		even[i] = z[2*i]
		odd[i] = z[2*i+1]
	}
	fft1024Radix4(even, inverse)
	fft1024Radix4(odd, inverse)
	for k := 0; k < halfFFTSize; k++ {
		tw := fftTables.tw2048Fwd[k]
		if inverse {
			tw = complex(real(tw), -imag(tw))
		}
		t := tw * odd[k]
		z[k] = even[k] + t
		z[k+halfFFTSize] = even[k] - t
	}
}

// fallbackForwardReal leaves the raw, unscaled 4096-point real DFT bins
// 0..2047 in w.realp/w.imagp.
func fallbackForwardReal(w *spectralWorkspace, frame, window []float32) {
	for i := 0; i < ContractFreqs; i++ {
		w.z[i] = complex(frame[2*i]*window[2*i], frame[2*i+1]*window[2*i+1])
	}
	fft2048(w.z, w.even, w.odd, false)
	for k := 0; k < ContractFreqs; k++ {
		zk := w.z[k]
		zmk := w.z[(ContractFreqs-k)%ContractFreqs]
		zmk = complex(real(zmk), -imag(zmk))
		diff := zk - zmk
		x := (zk+zmk)*0.5 + complex(0, -0.5)*fftTables.tw4096Fwd[k]*diff
		w.realp[k] = real(x)
		w.imagp[k] = imag(x)
	}
	w.imagp[0] = 0
}

// fallbackInverseHermitian consumes bins 0..2047 from w.realp/w.imagp and
// leaves the same unscaled inverse as the old 4096-point complex FFT: even
// output samples in realp and odd output samples in imagp.
func fallbackInverseHermitian(w *spectralWorkspace) {
	for k := 0; k < ContractFreqs; k++ {
		xk := complex(w.realp[k], w.imagp[k])
		var xkm complex64
		if k != 0 {
			mk := ContractFreqs - k
			xkm = complex(w.realp[mk], -w.imagp[mk])
		}
		e := (xk + xkm) * 0.5
		tw := fftTables.tw4096Fwd[k]
		o := (xk - xkm) * 0.5 * complex(real(tw), -imag(tw))
		w.z[k] = complex(real(e)-imag(o), imag(e)+real(o))
	}
	fft2048(w.z, w.even, w.odd, true)
	for i := 0; i < ContractFreqs; i++ {
		w.realp[i] = 2 * real(w.z[i])
		w.imagp[i] = 2 * imag(w.z[i])
	}
}
