//go:build darwin && arm64

#include "textflag.h"

// func packWindowedNEON(frame, window, re, im *float32, n int)
// frame and window are interleaved even/odd; re and im are contiguous.
TEXT ·packWindowedNEON(SB), NOSPLIT|NOFRAME, $0
	MOVD frame+0(FP), R0
	MOVD window+8(FP), R1
	MOVD re+16(FP), R2
	MOVD im+24(FP), R3
	MOVD n+32(FP), R4
loop:
	VLD2.P 32(R0), [V0.S4, V1.S4]
	VLD2.P 32(R1), [V2.S4, V3.S4]
	VFMUL V0.S4, V2.S4, V0.S4
	VFMUL V1.S4, V3.S4, V1.S4
	VST1.P [V0.S4], 16(R2)
	VST1.P [V1.S4], 16(R3)
	SUBS $4, R4
	BNE loop
	RET
