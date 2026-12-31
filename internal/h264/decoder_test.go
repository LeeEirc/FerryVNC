package h264

import (
	"bytes"
	"errors"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestDecoderBounds(t *testing.T) {
	for _, size := range [][2]int{{0, 1}, {1, -1}, {8193, 1}, {8192, 8192}} {
		if _, err := New(size[0], size[1]); !errors.Is(err, errFrame) {
			t.Errorf("size %v: %v", size, err)
		}
	}
	if !Available() {
		if _, err := New(32, 16); !errors.Is(err, ErrUnavailable) {
			t.Fatal(err)
		}
		return
	}
	d, err := New(33, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	dst := make([]byte, 33*16*4)
	red, _, _ := testpeer.H264Frames()
	for _, tc := range []struct{ src, dst []byte }{{nil, dst}, {red, dst[:4]}, {red, dst}} {
		if err := d.Decode(tc.src, tc.dst); err == nil {
			t.Fatal("accepted empty data, short destination, or undersized video")
		}
	}
}

func TestDecoderReferenceFrames(t *testing.T) {
	if !Available() {
		t.Skip("local FFmpeg not available")
	}
	checkReferenceFrames(t, backend().avc)
}

func checkReferenceFrames(t *testing.T, newDecoder factory) {
	t.Helper()
	red, split, repeat := testpeer.H264Frames()
	for _, size := range [][2]int{{32, 16}, {27, 13}, {2, 2}, {1, 1}} {
		w, h := size[0], size[1]
		d, err := newDecoder(w, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		raw := bytes.Repeat([]byte{0x52}, w*h*4+64)
		dst := raw[:w*h*4]
		for i, data := range [][]byte{red, split, repeat, append(red, split...), repeat, append(append(red, split...), repeat...)} {
			clear(dst)
			if err := d.Decode(data, dst); err != nil {
				t.Fatalf("dimensions %v, step %d: %v", size, i, err)
			}
			for off := 0; off < len(dst); off += 4 {
				b, g, r := dst[off], dst[off+1], dst[off+2]
				blue := i != 0 && off/4%w < 16
				if g > 8 || (blue && (b < 240 || r > 15)) || (!blue && (r < 240 || b > 15)) {
					t.Fatalf("dimensions %v, step %d: pixel %d RGB=%d,%d,%d", size, i, off/4, r, g, b)
				}
			}
			if !bytes.Equal(raw[len(dst):], bytes.Repeat([]byte{0x52}, 64)) {
				t.Fatal("wrote beyond destination")
			}
		}
		d.Close()
		if err := d.Decode(red, dst); err == nil {
			t.Fatal("accepted input after close")
		}
	}
}
