//go:build linux

package separator

import (
	"runtime"
)

func ortIntraOpThreads() int { return max(1, min(8, runtime.NumCPU())) }
