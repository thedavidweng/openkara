//go:build darwin

package separator

import (
	"runtime"
	"syscall"
)

func ortIntraOpThreads() int {
	if runtime.GOARCH == "arm64" {
		if n, err := syscall.SysctlUint32("hw.perflevel0.physicalcpu"); err == nil && n > 0 {
			return int(n)
		}
	}
	return max(1, min(4, runtime.NumCPU()))
}
