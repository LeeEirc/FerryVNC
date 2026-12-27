package rfb

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"testing"
)

// Decode the same desktop patch in each wire format. Each flushed rectangle
// is larger than a DEFLATE window, so after warming up the stream the next
// rectangle always starts with exactly the same dictionary.
func BenchmarkLosslessStreams(b *testing.B) {
	const w, h = 512, 256
	var zlibRaw, tightRaw, zrleRaw []byte
	for y := range h {
		for x := range w {
			r, g, blue := byte((x+y)/7), byte(x/4), byte(y/2)
			if y%22 >= 7 && y%22 < 9 && x%224 < 110 || x%140 < 5 && y%120 < 70 {
				r, g, blue = 29, 26, 35
			}
			zlibRaw = append(zlibRaw, blue, g, r, 0)
			tightRaw = append(tightRaw, r, g, blue)
		}
	}
	for ty := 0; ty < h; ty += 64 {
		for tx := 0; tx < w; tx += 64 {
			zrleRaw = append(zrleRaw, 0) // Raw tile
			for y := ty; y < ty+64; y++ {
				for x := tx; x < tx+64; x++ {
					i := (y*w + x) * 4
					zrleRaw = append(zrleRaw, zlibRaw[i:i+3]...)
				}
			}
		}
	}
	for _, tc := range []struct {
		name string
		enc  int32
		data []byte
	}{
		{"Zlib", 6, zlibRaw},
		{"Tight", 7, tightRaw},
		{"ZRLE", 16, zrleRaw},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var d pixelDecoder
			var src bytes.Reader
			r := bufio.NewReader(&src)
			var block bytes.Buffer
			z := zlib.NewWriter(&block)
			var wire []byte
			for range 2 {
				block.Reset()
				if _, err := z.Write(tc.data); err != nil {
					b.Fatal(err)
				}
				if err := z.Flush(); err != nil {
					b.Fatal(err)
				}
				if tc.enc == 7 {
					wire = tightPacket([]byte{0}, block.Bytes())
				} else {
					wire = zrlePacket(block.Bytes())
				}
				src.Reset(wire)
				got, err := d.decode(r, tc.enc, w, h, nil)
				if err != nil || !bytes.Equal(got, zlibRaw) {
					b.Fatalf("decode failed or pixels differ: %v", err)
				}
			}
			if err := z.Close(); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(zlibRaw)))
			b.ReportAllocs()
			for b.Loop() {
				src.Reset(wire)
				if _, err := d.decode(r, tc.enc, w, h, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
