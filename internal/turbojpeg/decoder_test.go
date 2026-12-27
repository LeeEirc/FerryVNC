package turbojpeg

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"testing"
)

func TestDecodeChecksBuffers(t *testing.T) {
	if d, err := newDecoder(nil); err != ErrUnavailable || d != nil {
		t.Fatal("missing library must allow fallback")
	}
	var closed int
	d, err := newDecoder(&library{
		create:  func() uintptr { return 1 },
		destroy: func(uintptr) { closed++ },
		decode: func(uintptr, []byte, []byte, int32, int32) error {
			t.Fatal("invalid buffers reached the native decoder")
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	src, dst := []byte{1}, make([]byte, 16)
	for _, size := range []image.Point{{0, 1}, {1, -1}, {3, 2}, {math.MaxInt, math.MaxInt}} {
		if d.Decode(src, dst, size.X, size.Y) != errDimensions {
			t.Fatal("accepted invalid size", size)
		}
	}
	if d.Decode(nil, dst, 2, 2) != errDimensions || d.Decode(src, dst[:15], 2, 2) != errDimensions {
		t.Fatal("accepted a missing or short buffer")
	}
	d.Close()
	d.Close()
	if closed != 1 || d.Decode(src, dst, 2, 2) != ErrUnavailable {
		t.Fatal("Close must release the native handle exactly once")
	}
}

func TestDecoder(t *testing.T) {
	d, err := New()
	if err == ErrUnavailable && open() == nil {
		t.Skip("TurboJPEG not installed or disabled")
	}
	if err != nil {
		t.Fatal(err)
	}
	checkDecoder(t, d)
}

func checkDecoder(t *testing.T, d *Decoder) {
	t.Helper()
	defer d.Close()
	const w, h = 23, 25
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		c := color.RGBA{R: 240, A: 255}
		if y >= h/2 {
			c = color.RGBA{B: 240, A: 255}
		}
		for x := range w {
			im.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	src := b.Bytes()
	buf := bytes.Repeat([]byte{123}, 4*w*h+2)
	dst := buf[1 : len(buf)-1]
	if d.Decode(src, dst, h, w) == nil || !bytes.Equal(dst, bytes.Repeat([]byte{123}, len(dst))) {
		t.Fatal("wrong dimensions must fail before writing any pixels")
	}
	if d.Decode(src[:len(src)-10], dst, w, h) == nil {
		t.Fatal("accepted a truncated JPEG")
	}
	for range 2 {
		if err := d.Decode(src, dst, w, h); err != nil {
			t.Fatal(err)
		}
		last := dst[len(dst)-4:]
		if dst[0] > 10 || dst[1] > 10 || dst[2] < 230 || last[0] < 230 || last[1] > 10 || last[2] > 10 {
			t.Fatal("unexpected channel order or stride", dst[:4], last)
		}
		for i := 3; i < len(dst); i += 4 {
			if dst[i] != 0 {
				t.Fatal("nonzero BGRX padding")
			}
		}
		if buf[0] != 123 || buf[len(buf)-1] != 123 {
			t.Fatal("decoder wrote outside destination")
		}
	}
}
