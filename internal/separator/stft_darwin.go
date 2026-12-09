//go:build darwin

package separator

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var accelerateState struct {
	once   sync.Once
	ok     bool
	setup  unsafe.Pointer
	zrip   uintptr
	fftm   uintptr
	mtrans uintptr
	vma    uintptr
}

func accelerateAvailable() bool {
	accelerateState.once.Do(func() {
		h, err := purego.Dlopen("/System/Library/Frameworks/Accelerate.framework/Accelerate", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		var create func(log2n uintptr, radix int32) unsafe.Pointer
		purego.RegisterLibFunc(&create, h, "vDSP_create_fftsetup")
		sym, err := purego.Dlsym(h, "vDSP_fft_zrip")
		if err != nil {
			return
		}
		accelerateState.zrip = sym
		sym, err = purego.Dlsym(h, "vDSP_fftm_zrip")
		if err != nil {
			return
		}
		accelerateState.fftm = sym
		sym, err = purego.Dlsym(h, "vDSP_mtrans")
		if err != nil {
			return
		}
		accelerateState.mtrans = sym
		sym, err = purego.Dlsym(h, "vDSP_vma")
		if err != nil {
			return
		}
		accelerateState.vma = sym
		accelerateState.setup = create(12, 0)
		accelerateState.ok = accelerateState.setup != nil && accelerateState.zrip != 0 && accelerateState.fftm != 0 && accelerateState.mtrans != 0 && accelerateState.vma != 0
	})
	return accelerateState.ok
}

func accelerateRunBatch(w *spectralWorkspace, count, direction uintptr) {
	w.callArgs[0] = uintptr(accelerateState.setup)
	w.callArgs[1] = uintptr(unsafe.Pointer(&w.batchSplit))
	w.callArgs[2] = 1
	if count == 1 {
		w.callArgs[3] = 12
		w.callArgs[4] = direction
		_, _, _ = purego.SyscallN(accelerateState.zrip, w.callArgs[:5]...)
		return
	}
	w.callArgs[3] = accelerateFFTStride
	w.callArgs[4] = 12
	w.callArgs[5] = count
	w.callArgs[6] = direction
	_, _, _ = purego.SyscallN(accelerateState.fftm, w.callArgs[:7]...)
}

func accelerateTranspose(w *spectralWorkspace, src, dst []float32, rows, cols uintptr) {
	w.callArgs[0] = uintptr(unsafe.Pointer(&src[0]))
	w.callArgs[1] = 1
	w.callArgs[2] = uintptr(unsafe.Pointer(&dst[0]))
	w.callArgs[3] = 1
	w.callArgs[4] = rows
	w.callArgs[5] = cols
	_, _, _ = purego.SyscallN(accelerateState.mtrans, w.callArgs[:6]...)
}

func accelerateMultiplyAdd(w *spectralWorkspace, a, b, c []float32) {
	w.callArgs[0] = uintptr(unsafe.Pointer(&a[0]))
	w.callArgs[1] = 1
	w.callArgs[2] = uintptr(unsafe.Pointer(&b[0]))
	w.callArgs[3] = 1
	w.callArgs[4] = uintptr(unsafe.Pointer(&c[0]))
	w.callArgs[5] = 1
	w.callArgs[6] = uintptr(unsafe.Pointer(&c[0]))
	w.callArgs[7] = 1
	w.callArgs[8] = ContractFreqs
	_, _, _ = purego.SyscallN(accelerateState.vma, w.callArgs[:9]...)
}

func (p *SpectralPlans) specChannelAccelerate(dst, x []float32, c, samples, t int, w *spectralWorkspace) bool {
	if !accelerateAvailable() {
		return false
	}
	channel := x[c*samples : (c+1)*samples]
	w.padded = reuseFloat32(w.padded, NFFT)

	rePlane := (c * 2) * ContractFreqs * t
	imPlane := (c*2 + 1) * ContractFreqs * t
	for block := 0; block < t; block += accelerateFFTBatch {
		count := min(accelerateFFTBatch, t-block)
		for j := 0; j < count; j++ {
			frame := spectralFrame(channel, block+j, w.padded)
			re := w.batchReal[j*accelerateFFTStride : (j+1)*accelerateFFTStride]
			im := w.batchImag[j*accelerateFFTStride : (j+1)*accelerateFFTStride]
			packWindowed(frame, p.forwardWindow, re, im)
		}
		accelerateRunBatch(w, uintptr(count), 1)
		for j := 0; j < count; j++ {
			w.batchImag[j*accelerateFFTStride] = 0
		}
		accelerateTranspose(w, w.batchReal, w.transReal, ContractFreqs, uintptr(count))
		accelerateTranspose(w, w.batchImag, w.transImag, ContractFreqs, uintptr(count))
		for f := 0; f < ContractFreqs; f++ {
			copy(dst[rePlane+f*t+block:rePlane+f*t+block+count], w.transReal[f*count:(f+1)*count])
			copy(dst[imPlane+f*t+block:imPlane+f*t+block+count], w.transImag[f*count:(f+1)*count])
		}
	}
	return true
}

func (p *SpectralPlans) ispecChannelAccelerate(dst, z []float32, c, tin, length, outLen int, envelope []float32, w *spectralWorkspace) bool {
	if !accelerateAvailable() {
		return false
	}
	halfLen := outLen / 2
	w.signalEven = reuseFloat32(w.signalEven, halfLen)
	w.signalOdd = reuseFloat32(w.signalOdd, halfLen)
	clear(w.signalEven)
	clear(w.signalOdd)
	rePlane := (c * 2) * ContractFreqs * tin
	imPlane := (c*2 + 1) * ContractFreqs * tin
	for block := 0; block < tin; block += accelerateFFTBatch {
		count := min(accelerateFFTBatch, tin-block)
		for f := 0; f < ContractFreqs; f++ {
			copy(w.transReal[f*count:(f+1)*count], z[rePlane+f*tin+block:rePlane+f*tin+block+count])
			copy(w.transImag[f*count:(f+1)*count], z[imPlane+f*tin+block:imPlane+f*tin+block+count])
		}
		accelerateTranspose(w, w.transReal, w.batchReal, uintptr(count), ContractFreqs)
		accelerateTranspose(w, w.transImag, w.batchImag, uintptr(count), ContractFreqs)
		for j := 0; j < count; j++ {
			w.batchImag[j*accelerateFFTStride] = 0
		}
		accelerateRunBatch(w, uintptr(count), ^uintptr(0))
		for j := 0; j < count; j++ {
			start := (block + j + 2) * Hop
			re := w.batchReal[j*accelerateFFTStride : (j+1)*accelerateFFTStride]
			im := w.batchImag[j*accelerateFFTStride : (j+1)*accelerateFFTStride]
			pos := start / 2
			accelerateMultiplyAdd(w, re, p.inverseWindowEven, w.signalEven[pos:pos+ContractFreqs])
			accelerateMultiplyAdd(w, im, p.inverseWindowOdd, w.signalOdd[pos:pos+ContractFreqs])
		}
	}
	front := NFFT/2 + OuterPad
	base := c * length
	for k := 0; k+1 < length; k += 2 {
		idx := front + k
		dst[base+k] = w.signalEven[idx/2] * envelope[idx]
		dst[base+k+1] = w.signalOdd[(idx+1)/2] * envelope[idx+1]
	}
	if length&1 != 0 {
		idx := front + length - 1
		dst[base+length-1] = w.signalEven[idx/2] * envelope[idx]
	}
	return true
}
