//go:build darwin && !arm64

package separator

func packWindowed(frame, window, re, im []float32) {
	for i := 0; i < ContractFreqs; i++ {
		re[i] = frame[2*i] * window[2*i]
		im[i] = frame[2*i+1] * window[2*i+1]
	}
}
