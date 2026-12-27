//go:build !purego && !race

#include "textflag.h"

// Convert sixteen packed BGRX pixels at a time. The caller has already
// bounded both rows and passes a positive multiple of 64 bytes.
TEXT ·rgbaBlocks(SB), NOSPLIT, $0-24
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD n+16(FP), R2
	VMOVI $255, V7.B16
loop:
	VLD4.P 64(R1), [V0.B16, V1.B16, V2.B16, V3.B16]
	VMOV V2.B16, V4.B16
	VMOV V1.B16, V5.B16
	VMOV V0.B16, V6.B16
	VST4.P [V4.B16, V5.B16, V6.B16, V7.B16], 64(R0)
	SUBS $64, R2
	BNE loop
	RET
