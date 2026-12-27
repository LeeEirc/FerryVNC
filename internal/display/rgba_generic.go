//go:build (!arm64 && !amd64) || purego || race

package display

// Keep conversions visible to the Go race detector.
func rgbaPrefix(dst, src []byte) int { return 0 }
