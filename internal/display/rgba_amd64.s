//go:build !purego && !race

#include "textflag.h"

// Convert sixteen packed BGRX pixels at a time on SSSE3 CPUs. The caller
// bounds both rows and passes a positive multiple of 64 bytes.
TEXT ·rgbaBlocks(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ n+16(FP), CX
	MOVOU shuffle<>(SB), X4
	PCMPEQL X5, X5
	PSLLL $24, X5
loop:
	MOVOU (SI), X0
	MOVOU 16(SI), X1
	MOVOU 32(SI), X2
	MOVOU 48(SI), X3
	PSHUFB X4, X0
	PSHUFB X4, X1
	PSHUFB X4, X2
	PSHUFB X4, X3
	POR X5, X0
	POR X5, X1
	POR X5, X2
	POR X5, X3
	MOVOU X0, (DI)
	MOVOU X1, 16(DI)
	MOVOU X2, 32(DI)
	MOVOU X3, 48(DI)
	ADDQ $64, SI
	ADDQ $64, DI
	SUBQ $64, CX
	JNZ loop
	RET

// Permute BGRX to RGBX within four packed pixels.
DATA shuffle<>+0(SB)/8, $0x0704050603000102
DATA shuffle<>+8(SB)/8, $0x0f0c0d0e0b08090a
GLOBL shuffle<>(SB), RODATA|NOPTR, $16
