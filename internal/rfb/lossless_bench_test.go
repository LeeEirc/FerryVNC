package rfb

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"testing"
)

// Measure the expansion loops separately from DEFLATE and framebuffer writes.
func BenchmarkLosslessExpand(b *testing.B) {
	for _, tc := range []struct {
		name       string
		w, h, bits int
		rgb        bool
	}{
		{"Tight/Palette2", 480, 270, 1, false},
		{"Tight/Palette256", 480, 270, 8, false},
		{"Tight/RGB", 480, 270, 24, true},
		{"ZRLE/Palette2", 64, 64, 1, false},
		{"ZRLE/Palette4", 64, 64, 2, false},
		{"ZRLE/Palette16", 64, 64, 4, false},
		{"ZRLE/BGR", 64, 64, 24, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			p := pixelRect{make([]byte, 4*tc.w*tc.h), tc.w, tc.h, 4 * tc.w}
			var palette [256][4]byte
			for i := range palette {
				palette[i] = [4]byte{byte(i), 255, byte(255 - i), 0}
			}
			data := make([]byte, tc.w*tc.h*tc.bits/8)
			for i := range data {
				data[i] = byte(i)
			}
			src := bytes.NewReader(data)
			b.SetBytes(int64(len(p.data)))
			b.ReportAllocs()
			for b.Loop() {
				src.Reset(data)
				var err error
				if tc.bits == 24 {
					err = p.triples(src, tc.rgb, false)
				} else {
					err = p.indexed(src, palette[:1<<tc.bits], tc.bits)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// 4K update containing 64 rectangles in one Tight stream. Include wire
// parsing, inflation and painting. Generate all payloads outside the timer.
func BenchmarkTightLossless4K(b *testing.B) {
	const w, h, n = 480, 270, 8
	for _, name := range []string{"Palette2", "RGB"} {
		b.Run(name, func(b *testing.B) {
			var wire, compressed bytes.Buffer
			wire.Write([]byte{0, 0, n * n})
			z := zlib.NewWriter(&compressed)
			for y := 0; y < n*h; y += h {
				for x := 0; x < n*w; x += w {
					mask := make([]byte, w*h/8)
					rgb := make([]byte, w*h*3)
					for j := range h {
						for i := range w {
							u, v, k := x+i, y+j, j*w+i
							p := rgb[k*3:]
							p[0], p[1], p[2] = byte((u+v)/7), byte(u/4), byte(v/2)
							if v%22 >= 7 && v%22 < 9 && u%224 < 110 || u%140 < 5 && v%120 < 70 {
								p[0], p[1], p[2] = 29, 26, 35
								mask[k/8] |= 128 >> (k % 8)
							}
						}
					}
					prefix, raw := []byte{0}, rgb
					if name == "Palette2" {
						prefix, raw = []byte{0x40, 1, 1, 245, 245, 245, 29, 26, 35}, mask
					}
					if x == 0 && y == 0 {
						prefix[0] |= 1 // Reset stream 0 on each replay.
					}
					compressed.Reset()
					z.Write(raw)
					z.Flush()
					wire.Write(binary.BigEndian.AppendUint32(pair(pair(nil, x, y), w, h), 7))
					wire.Write(tightPacket(prefix, compressed.Bytes()))
				}
			}
			z.Close()
			src := bytes.NewReader(wire.Bytes())
			c := Conn{queueUpdate: func(bool) {}}
			c.input.Reader = src
			c.r = bufio.NewReader(&c.input)
			if err := c.resize(n*w, n*h, nil); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				src.Reset(wire.Bytes())
				c.events = c.events[:0]
				if err := c.update(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
