//go:build (arm64 || amd64) && !purego && !race

package display

import (
	"runtime"

	"golang.org/x/sys/cpu"
)

// ARM64 has NEON. Older x86-64 processors need the portable path.
var useRGBABlocks = runtime.GOARCH == "arm64" || cpu.X86.HasSSSE3

// Convert complete 16-pixel groups. The caller handles any short tail.
func rgbaPrefix(dst, src []byte) int {
	n := min(len(dst), len(src)) &^ 63
	if n == 0 || !useRGBABlocks {
		return 0
	}
	rgbaBlocks(&dst[0], &src[0], n)
	return n
}

//go:noescape
func rgbaBlocks(dst, src *byte, n int)
