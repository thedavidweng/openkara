//go:build darwin || windows

package separator

import "testing"

func TestGPUAdapterIsStable(t *testing.T) {
	first, err := gpuAdapter()
	second, secondErr := gpuAdapter()
	t.Logf("adapter %q, %v", first, err)
	if first != second || (err == nil) != (secondErr == nil) || (err == nil) == (first == "") {
		t.Fatalf("adapter changed: %q %v, %q %v", first, err, second, secondErr)
	}
}
