package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"testing"
)

// Exercise the complete update path, including wire parsing and painting.
// Keep the exact same compressed rectangles for serial, parallel and native runs.
func BenchmarkTightJPEG(b *testing.B) {
	const w, h = 480, 270
	for _, n := range []int{4, 8} {
		b.Run(fmt.Sprintf("%dx%d", n*w, n*h), func(b *testing.B) {
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			var wire bytes.Buffer
			wire.Write([]byte{0, 0, byte(n * n)})
			for y := 0; y < n*h; y += h {
				for x := 0; x < n*w; x += w {
					for j := range h {
						for i := range w {
							u, v := x+i, y+j
							p := img.Pix[j*img.Stride+i*4:]
							p[0], p[1], p[2], p[3] = byte((u+v)/7), byte(u/4), byte(v/2), 255
							if v%22 >= 7 && v%22 < 9 && u%224 < 110 || u%140 < 5 && v%120 < 70 {
								p[0], p[1], p[2] = 29, 26, 35
							}
						}
					}
					var data bytes.Buffer
					if err := jpeg.Encode(&data, img, &jpeg.Options{Quality: 85}); err != nil {
						b.Fatal(err)
					}
					wire.Write(binary.BigEndian.AppendUint32(pair(pair(nil, x, y), w, h), 7))
					wire.Write(tightPacket([]byte{0x90}, data.Bytes()))
				}
			}
			src := bytes.NewReader(wire.Bytes())
			c := Conn{queueUpdate: func(bool) {}}
			defer c.batch.close()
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
