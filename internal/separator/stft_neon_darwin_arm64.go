//go:build darwin && arm64

package separator

func packWindowedNEON(frame, window, re, im *float32, n int)

func packWindowed(frame, window, re, im []float32) {
	packWindowedNEON(&frame[0], &window[0], &re[0], &im[0], ContractFreqs)
}
