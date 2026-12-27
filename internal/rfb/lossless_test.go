package rfb

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// Include padding around a sub-tile, as in ZRLE. Packed input occupies
// the end of the output row during expansion, even in the last row.
func TestLosslessPaletteRows(t *testing.T) {
	var colours [256][4]byte
	for i := range colours {
		colours[i] = [4]byte{byte(i), byte(7 * i), byte(255 - i), 0}
	}
	const h = 5
	for _, tc := range []struct{ bits, count int }{
		{1, 2}, {2, 3}, {2, 4}, {4, 5}, {4, 16}, {8, 7}, {8, 256},
	} {
		for _, w := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 63, 64, 65, 480} {
			stride, packed := (w+3)*4, (w*tc.bits+7)/8
			raw := bytes.Repeat([]byte{0xff}, h*packed) // Leave unused bits set.
			got := bytes.Repeat([]byte{0xfd}, stride*h)
			want := bytes.Clone(got)
			for y := range h {
				for x := range w {
					bit := x * tc.bits
					index := (x*13 + y*71 + x/7) % tc.count
					// Encode the index one bit at a time, most significant first.
					for j := range tc.bits {
						if index&(1<<(tc.bits-1-j)) == 0 {
							raw[y*packed+(bit+j)/8] &^= 128 >> ((bit + j) % 8)
						}
					}
					copy(want[y*stride+4+x*4:], colours[index][:])
				}
			}
			p := pixelRect{got[4:], w, h, stride}
			r := bytes.NewReader(raw)
			err := p.indexed(r, colours[:tc.count], tc.bits)
			if err != nil || r.Len() != 0 || !bytes.Equal(got, want) {
				t.Fatalf("bits=%d colours=%d width=%d, left=%d err=%v", tc.bits, tc.count, w, r.Len(), err)
			}
		}
	}
}

func TestLosslessPaletteInvalid(t *testing.T) {
	// Invalid indices in the final byte must still be checked. Trailing
	// padding in the same byte has no corresponding pixel.
	for _, tc := range []struct{ bits, count int }{{2, 3}, {4, 15}, {8, 255}} {
		p := pixelRect{make([]byte, 132), 33, 1, 132}
		raw := make([]byte, (p.w*tc.bits+7)/8)
		palette := make([][4]byte, tc.count)
		raw[len(raw)-1] = 0xff
		if err := p.indexed(bytes.NewReader(raw), palette, tc.bits); !errors.Is(err, ErrProtocol) {
			t.Fatalf("invalid %d-bit index accepted, err=%v", tc.bits, err)
		}
		if err := p.indexed(bytes.NewReader(raw[1:]), palette, tc.bits); err != io.ErrUnexpectedEOF {
			t.Fatalf("truncated %d-bit indices, err=%v", tc.bits, err)
		}
	}
}

func TestLosslessTripleRows(t *testing.T) {
	const h = 5
	for _, tc := range []struct{ rgb, gradient bool }{{false, false}, {true, false}, {true, true}} {
		for w := 1; w <= 65; w++ {
			stride := (w + 3) * 4
			raw := make([]byte, 3*w*h)
			for i := range raw {
				raw[i] = byte(i*29 + i/17)
			}
			got := bytes.Repeat([]byte{0xfd}, stride*h)
			want := bytes.Clone(got)
			for y := range h {
				row := want[y*stride+4:][:w*4]
				for x := range w {
					q := raw[3*(y*w+x):]
					pixel := row[4*x:]
					pixel[0], pixel[1], pixel[2], pixel[3] = q[0], q[1], q[2], 0
					if tc.rgb {
						pixel[0], pixel[2] = pixel[2], pixel[0]
					}
				}
				if tc.gradient {
					var prev []byte
					if y > 0 {
						prev = want[(y-1)*stride+4:][:w*4]
					}
					restoreGradient(row, prev)
				}
			}
			p := pixelRect{got[4:], w, h, stride}
			r := bytes.NewReader(raw)
			err := p.triples(r, tc.rgb, tc.gradient)
			if err != nil || r.Len() != 0 || !bytes.Equal(got, want) {
				t.Fatalf("rgb=%v gradient=%v width=%d, left=%d err=%v", tc.rgb, tc.gradient, w, r.Len(), err)
			}
		}
	}
}
