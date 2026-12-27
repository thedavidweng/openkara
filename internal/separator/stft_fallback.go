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
	tw2048Inv [complexFFTSize]complex64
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
		t.tw2048Inv[i] = complex(float32(math.Cos(-a)), float32(math.Sin(-a)))
	}
	for i := 0; i < ContractFreqs; i++ {
		a := -2 * math.Pi * float64(i) / NFFT
		t.tw4096Fwd[i] = complex(float32(math.Cos(a)), float32(math.Sin(a)))
	}
	return t
}

func cmul32(a, b complex64) complex64 {
	ar, ai := real(a), imag(a)
	br, bi := real(b), imag(b)
	return complex(ar*br-ai*bi, ar*bi+ai*br)
}

func radix4ButterflyForward(a0, a1, a2, a3 complex64) (b0, b1, b2, b3 complex64) {
	t0 := a0 + a2
	t1 := a0 - a2
	t2 := a1 + a3
	t3 := a1 - a3
	t3 = complex(imag(t3), -real(t3))
	return t0 + t2, t1 + t3, t0 - t2, t1 - t3
}

func radix4ButterflyInverse(a0, a1, a2, a3 complex64) (b0, b1, b2, b3 complex64) {
	t0 := a0 + a2
	t1 := a0 - a2
	t2 := a1 + a3
	t3 := a1 - a3
	t3 = complex(-imag(t3), real(t3))
	return t0 + t2, t1 + t3, t0 - t2, t1 - t3
}

// fft1024Radix4 is an unscaled in-place radix-4 complex FFT. 1024 is 4^5.
func fft1024Radix4(a []complex64, inverse bool) {
	rev := &fftTables.rev4
	for i := 0; i < halfFFTSize; i++ {
		if r := int(rev[i]); r > i {
			a[i], a[r] = a[r], a[i]
		}
	}
	a = a[:halfFFTSize]
	if inverse {
		for start := 0; start < halfFFTSize; start += 4 {
			lane := a[start : start+4]
			lane[0], lane[1], lane[2], lane[3] = radix4ButterflyInverse(lane[0], lane[1], lane[2], lane[3])
		}
	} else {
		for start := 0; start < halfFFTSize; start += 4 {
			lane := a[start : start+4]
			lane[0], lane[1], lane[2], lane[3] = radix4ButterflyForward(lane[0], lane[1], lane[2], lane[3])
		}
	}
	tw := fftTables.tw1024Fwd[:]
	if inverse {
		tw = fftTables.tw1024Inv[:]
	}
	for size := 16; size <= halfFFTSize; size <<= 2 {
		quarter := size >> 2
		step := halfFFTSize / size
		_ = tw[3*(quarter-1)*step]
		if inverse {
			for start := 0; start < halfFFTSize; start += size {
				group := a[start : start+size]
				q0 := group[:quarter]
				q1 := group[quarter : 2*quarter]
				q2 := group[2*quarter : 3*quarter]
				q3 := group[3*quarter:]
				q0[0], q1[0], q2[0], q3[0] = radix4ButterflyInverse(q0[0], q1[0], q2[0], q3[0])
				for j := 1; j < quarter; j++ {
					a0 := q0[j]
					a1 := cmul32(q1[j], tw[j*step])
					a2 := cmul32(q2[j], tw[2*j*step])
					a3 := cmul32(q3[j], tw[3*j*step])
					q0[j], q1[j], q2[j], q3[j] = radix4ButterflyInverse(a0, a1, a2, a3)
				}
			}
		} else {
			for start := 0; start < halfFFTSize; start += size {
				group := a[start : start+size]
				q0 := group[:quarter]
				q1 := group[quarter : 2*quarter]
				q2 := group[2*quarter : 3*quarter]
				q3 := group[3*quarter:]
				q0[0], q1[0], q2[0], q3[0] = radix4ButterflyForward(q0[0], q1[0], q2[0], q3[0])
				for j := 1; j < quarter; j++ {
					a0 := q0[j]
					a1 := cmul32(q1[j], tw[j*step])
					a2 := cmul32(q2[j], tw[2*j*step])
					a3 := cmul32(q3[j], tw[3*j*step])
					q0[j], q1[j], q2[j], q3[j] = radix4ButterflyForward(a0, a1, a2, a3)
				}
			}
		}
	}
}

func fft2048Core(z, even, odd []complex64, inverse bool) {
	fft1024Radix4(even, inverse)
	fft1024Radix4(odd, inverse)
	tw := fftTables.tw2048Fwd[:]
	if inverse {
		tw = fftTables.tw2048Inv[:]
	}
	for k := 0; k < halfFFTSize; k++ {
		t := cmul32(tw[k], odd[k])
		z[k] = even[k] + t
		z[k+halfFFTSize] = even[k] - t
	}
}

// fft2048 performs an unscaled complex FFT by two radix-4 1024-point
// transforms and one radix-2 combination stage.
func fft2048(z, even, odd []complex64, inverse bool) {
	for i := 0; i < halfFFTSize; i++ {
		even[i] = z[2*i]
		odd[i] = z[2*i+1]
	}
	fft2048Core(z, even, odd, inverse)
}

func forwardRealBin(zk, zm, tw complex64) (re, im float32) {
	zkr, zki := real(zk), imag(zk)
	zmr, zmi := real(zm), imag(zm)
	dr, di := zkr-zmr, zki+zmi
	c, s := real(tw), imag(tw)
	qr := c*dr - s*di
	qi := c*di + s*dr
	return 0.5 * (zkr + zmr + qi), 0.5 * (zki - zmi - qr)
}

// fallbackForwardReal leaves the raw, unscaled 4096-point real DFT bins
// 0..2047 in w.realp/w.imagp.
func fallbackForwardReal(w *spectralWorkspace, frame, window []float32) {
	for i := 0; i < halfFFTSize; i++ {
		base := 4 * i
		w.even[i] = complex(frame[base]*window[base], frame[base+1]*window[base+1])
		w.odd[i] = complex(frame[base+2]*window[base+2], frame[base+3]*window[base+3])
	}
	fft2048Core(w.z, w.even, w.odd, false)
	z := w.z[:ContractFreqs]
	realp := w.realp[:ContractFreqs]
	imagp := w.imagp[:ContractFreqs]
	tw := fftTables.tw4096Fwd[:]
	z0 := z[0]
	realp[0], imagp[0] = forwardRealBin(z0, z0, tw[0])
	for k := 1; k < ContractFreqs; k++ {
		zk, zm := z[k], z[ContractFreqs-k]
		zkr, zki := real(zk), imag(zk)
		zmr, zmi := real(zm), imag(zm)
		dr, di := zkr-zmr, zki+zmi
		c, s := real(tw[k]), imag(tw[k])
		qr := c*dr - s*di
		qi := c*di + s*dr
		realp[k] = 0.5 * (zkr + zmr + qi)
		imagp[k] = 0.5 * (zki - zmi - qr)
	}
	w.imagp[0] = 0
}

// fallbackInverseHermitian consumes bins 0..2047 from w.realp/w.imagp and
// leaves the same unscaled inverse as the old 4096-point complex FFT: even
// output samples in realp and odd output samples in imagp.
func fallbackInverseHermitian(w *spectralWorkspace) {
	realp := w.realp[:ContractFreqs]
	imagp := w.imagp[:ContractFreqs]
	tw := fftTables.tw4096Fwd[:]
	pack := func(k int, a, b, c, d float32) {
		er, ei := a+c, b+d
		dr, di := a-c, b-d
		tc, ts := real(tw[k]), imag(tw[k])
		qr := dr*tc + di*ts
		qi := di*tc - dr*ts
		v := complex(0.5*(er-qi), 0.5*(ei+qr))
		if k&1 == 0 {
			w.even[k/2] = v
		} else {
			w.odd[k/2] = v
		}
	}
	pack(0, realp[0], imagp[0], 0, 0)
	for k := 1; k < ContractFreqs; k++ {
		mirror := ContractFreqs - k
		pack(k, realp[k], imagp[k], realp[mirror], -imagp[mirror])
	}
	fft2048Core(w.z, w.even, w.odd, true)
	for i := 0; i < ContractFreqs; i++ {
		w.realp[i] = 2 * real(w.z[i])
		w.imagp[i] = 2 * imag(w.z[i])
	}
}
