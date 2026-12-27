package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"testing"
	"testing/iotest"
)

func TestPixelZlibSyncFlush(t *testing.T) {
	// Two Z_SYNC_FLUSH rectangles generated using libz at level 5.
	// Only the first has a stream header. Neither ends the stream.
	first := []byte{0, 0, 0, 16, 0x78, 0x5e, 0x62, 0x64, 0x62, 0xfe, 0xcf, 0xca, 0xc6, 0xce, 0, 0, 0, 0, 0xff, 0xff}
	next := []byte{0, 0, 0, 9, 0x62, 0x84, 0xd2, 0, 0, 0, 0, 0xff, 0xff}
	want := []byte{1, 2, 3, 255, 5, 6, 7, 0}
	var d pixelDecoder
	checkPixels(t, &d, 6, 2, 1, first, want)
	checkPixels(t, &d, 6, 1, 2, next, want)
	rejectPixels(t, new(pixelDecoder), 6, 1, 2, next)
}

func TestPixelZlibInterleavedStreams(t *testing.T) {
	// Use more than a window of incompressible input, then reference the
	// tail of that window after other encodings have used the same inflater.
	raw := make([]byte, 4*257*101)
	rand.New(rand.NewSource(6)).Read(raw)
	tail := raw[len(raw)-4*128*48:]
	blocks := pixelChunks(t, raw, tail, tail)
	if len(blocks[1]) > len(tail)/2 {
		t.Fatal("fixture did not use the previous rectangle's dictionary")
	}
	tight := pixelChunks(t, bytes.Repeat([]byte{3, 2, 1}, 4), bytes.Repeat([]byte{6, 5, 4}, 4))
	zrle := pixelChunks(t, []byte{1, 1, 2, 3}, []byte{1, 4, 5, 6})
	var d pixelDecoder
	clear(checkPixels(t, &d, 6, 257, 101, zrlePacket(blocks[0]), raw))
	for i, want := range [][]byte{{1, 2, 3, 0}, {4, 5, 6, 0}} {
		checkPixels(t, &d, 7, 2, 2, tightPacket([]byte{0}, tight[i]), bytes.Repeat(want, 4))
		checkPixels(t, &d, 16, 1, 1, zrlePacket(zrle[i]), want)
		d.recycle(nil)
		clear(checkPixels(t, &d, 6, 128, 48, zrlePacket(blocks[i+1]), tail))
	}
	// The final block included a real end-of-stream and checksum.
	rejectPixels(t, &d, 6, 1, 1, zrlePacket(pixelChunks(t, raw[:4])[0]))
}

func TestPixelZlibBounds(t *testing.T) {
	for _, size := range [][2]int{{0, 1}, {1, 0}, {-1, 1}, {65536, 1}, {8192, 8193}} {
		rejectPixels(t, new(pixelDecoder), 6, size[0], size[1], nil)
	}
	for _, n := range []uint32{0, 1, 1030, 0xffffffff} {
		rejectPixels(t, new(pixelDecoder), 6, 1, 1, binary.BigEndian.AppendUint32(nil, n))
	}
	for _, size := range []int{0, 3, 5, 1 << 18} {
		wire := zrlePacket(pixelChunks(t, make([]byte, size))[0])
		rejectPixels(t, new(pixelDecoder), 6, 1, 1, wire)
	}
}

func TestPixelZlibTruncation(t *testing.T) {
	raw := []byte{1, 2, 3, 4}
	flush := pixelChunks(t, raw, raw)[0]
	closed := pixelChunks(t, raw)[0]
	for _, data := range [][]byte{flush, closed} {
		// Zlib and ZRLE use the same four-byte compressed length prefix.
		packet := zrlePacket(data)
		for cut := range len(packet) {
			r := bufio.NewReader(iotest.OneByteReader(bytes.NewReader(packet[:cut])))
			got, err := new(pixelDecoder).decode(r, 6, 1, 1, nil)
			if got != nil || !(errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)) {
				t.Fatalf("transport truncated at %d: got %x, %v", cut, got, err)
			}
		}
		// A malformed block with its full advertised length is a protocol error.
		rejectPixels(t, new(pixelDecoder), 6, 1, 1, zrlePacket(data[:len(data)-1]))
		rejectPixels(t, new(pixelDecoder), 6, 1, 1, zrlePacket(append(bytes.Clone(data), 1)))
	}
	flush[0] ^= 1
	closed[len(closed)-1] ^= 1
	rejectPixels(t, new(pixelDecoder), 6, 1, 1, zrlePacket(flush))
	rejectPixels(t, new(pixelDecoder), 6, 1, 1, zrlePacket(closed))
}
