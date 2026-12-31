//go:build darwin

package separator

import (
	"strings"
	"syscall"
)

// gpuAdapter names the GPU and its driver. An Apple Silicon Mac has one GPU,
// which its model and chip determine, and macOS ships the driver.
func gpuAdapter() (string, error) {
	parts := make([]string, 0, 3)
	for _, name := range []string{"hw.model", "machdep.cpu.brand_string", "kern.osversion"} {
		value, err := syscall.Sysctl(name)
		if err != nil {
			return "", err
		}
		parts = append(parts, value)
	}
	return strings.Join(parts, " / "), nil
}
