package rfb

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math/rand"
	"testing"
	"testing/iotest"
)

func TestTightResetDropsHistory(t *testing.T) {
	raw := make([]byte, 3*128*64)
	rand.New(rand.NewSource(17)).Read(raw)
	blocks := pixelChunks(t, raw, raw, raw)
	if len(blocks[1]) >= len(raw)/2 {
		t.Fatal("fixture did not use the previous dictionary")
	}
	var d pixelDecoder
	_, err := d.decode(bufio.NewReader(bytes.NewReader(tightPacket([]byte{0}, blocks[0]))), 7, 128, 64, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh stream with a valid header but matches from the old dictionary
	// must fail even when storage for that dictionary was recycled.
	reset := append(bytes.Clone(blocks[0][:2]), blocks[1]...)
	rejectPixels(t, &d, 7, 128, 64, tightPacket([]byte{1}, reset))
}

func TestInflateStreamBoundaries(t *testing.T) {
	// Span multiple 32 KiB windows and exercise the buffered Huffman reader.
	raw := make([]byte, 4*257*129)
	rand.New(rand.NewSource(42)).Read(raw)
	for i := range raw {
		raw[i] &= 0x3f
	}
	blocks := pixelChunks(t, raw, raw[:4096], raw)
	for _, wrap := range []func(io.Reader) io.Reader{iotest.OneByteReader, iotest.DataErrReader} {
		var d pixelDecoder
		for i, block := range blocks {
			w, h := 257, 129
			if i == 1 {
				w, h = 32, 32
			}
			// EOF can coincide with the final byte of a complete wire block.
			r := bufio.NewReaderSize(wrap(bytes.NewReader(zrlePacket(block))), 16)
			got, err := d.decode(r, 6, w, h, nil)
			if err != nil || !bytes.Equal(got, raw[:4*w*h]) {
				t.Fatalf("rectangle %d: wrong pixels or error %v", i, err)
			}
		}
	}
	wire := zrlePacket(blocks[0])
	for _, cut := range []int{4096, 4097, 32768, len(wire) - 1} {
		r := bufio.NewReader(iotest.DataErrReader(bytes.NewReader(wire[:cut])))
		if got, err := new(pixelDecoder).decode(r, 6, 257, 129, nil); got != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cut at byte %d: got %d bytes, %v", cut, len(got), err)
		}
	}
}
