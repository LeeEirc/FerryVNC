package rfb

import (
	"bytes"
	"testing"
)

func TestKasmPointer(t *testing.T) {
	for _, tc := range []struct {
		mask   byte
		dx, dy int
	}{{1, 0, 0}, {1 | 8, 0, -100}, {1 | 16, 0, 100}, {1 | 32, -100, 0}, {1 | 64, 100, 0}} {
		got := kasmPointer(520, 42, tc.mask)
		want := []byte{5, 0, 1, 2, 8, 0, 42, byte(tc.dx >> 8), byte(tc.dx), byte(tc.dy >> 8), byte(tc.dy)}
		if !bytes.Equal(got, want) {
			t.Fatalf("buttons %d: %x", tc.mask, got)
		}
	}
}
