package rfb

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math/rand"
	"testing"
	"testing/iotest"
)

// Leave a sentinel after the rectangle to detect reads into the next message.
func checkPixels(t *testing.T, d *pixelDecoder, enc int32, w, h int, wire, want []byte) []byte {
	t.Helper()
	r := bufio.NewReaderSize(bytes.NewReader(append(bytes.Clone(wire), 0xdc)), 37)
	got, err := d.decode(r, enc, w, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoding %d (%dx%d) got %x, want %x", enc, w, h, got[:min(64, len(got))], want[:min(64, len(want))])
	}
	if b, err := r.ReadByte(); err != nil || b != 0xdc {
		t.Fatalf("wrong rectangle boundary: %x, %v", b, err)
	}
	return got
}

func TestPixelRectangles(t *testing.T) {
	var d pixelDecoder
	raw := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	old := checkPixels(t, &d, 0, 2, 1, raw, raw)
	next := make([]byte, 24)
	d.recycle(next)
	rre := []byte{0, 0, 0, 1, 5, 4, 3, 2, 1, 2, 3, 4, 0, 1, 0, 0, 0, 2, 0, 2}
	got := checkPixels(t, &d, 2, 3, 2, rre, bytes.Repeat([]byte{5, 4, 3, 2, 1, 2, 3, 4, 1, 2, 3, 4}, 2))
	if !bytes.Equal(old, raw) || &got[0] != &next[0] {
		t.Fatal("frame exchange did not preserve ownership")
	}
}

func TestPixelHextileEdges(t *testing.T) {
	wire := []byte{
		14, 1, 2, 3, 4, 5, 6, 7, 8, 1, 0xef, 0x10,
		8, 1, 0x0f, 0x10,
		24, 1, 9, 8, 7, 6, 0x00, 0x0f,
		0, 0, 0xff, 9, 8, 7, 6,
	}
	want := bytes.Repeat([]byte{1, 2, 3, 4}, 33*17)
	for y := 0; y < 17; y++ {
		copy(want[(y*33+32)*4:], []byte{9, 8, 7, 6})
	}
	copy(want[(15*33+14)*4:], bytes.Repeat([]byte{5, 6, 7, 8}, 4))
	checkPixels(t, new(pixelDecoder), 5, 33, 17, wire, want)
}

// The standard zlib writer supplies independent test vectors, including
// inter-rectangle references and a final checksum spanning all rectangles.
func pixelChunks(t *testing.T, blocks ...[]byte) [][]byte {
	t.Helper()
	var dst bytes.Buffer
	z := zlib.NewWriter(&dst)
	wire := make([][]byte, len(blocks))
	for i, block := range blocks {
		if _, err := z.Write(block); err != nil {
			t.Fatal(err)
		}
		finish := z.Flush
		if i == len(blocks)-1 {
			finish = z.Close
		}
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		wire[i] = bytes.Clone(dst.Bytes())
		dst.Reset()
	}
	return wire
}

func tightPacket(prefix, body []byte) []byte {
	n := len(body)
	for i := 0; i < 2 && n >= 128; i++ {
		prefix = append(prefix, byte(n)|0x80)
		n >>= 7
	}
	prefix = append(prefix, byte(n))
	return append(prefix, body...)
}

func TestPixelTightFilters(t *testing.T) {
	// A 4K x11vnc desktop sent a single 3295-pixel-wide background fill.
	checkPixels(t, new(pixelDecoder), 7, 3295, 2, []byte{0x80, 3, 2, 1},
		bytes.Repeat([]byte{1, 2, 3, 0}, 3295*2))
	var d pixelDecoder
	checkPixels(t, &d, 7, 2, 1, []byte{0x40, 0, 3, 2, 1, 6, 5, 4}, []byte{1, 2, 3, 0, 4, 5, 6, 0})
	checkPixels(t, &d, 7, 3, 2, []byte{0x40, 1, 1, 3, 2, 1, 6, 5, 4, 0x5f, 0xbf},
		[]byte{1, 2, 3, 0, 4, 5, 6, 0, 1, 2, 3, 0, 4, 5, 6, 0, 1, 2, 3, 0, 4, 5, 6, 0})
	checkPixels(t, &d, 7, 3, 1, []byte{0x40, 1, 2, 3, 2, 1, 6, 5, 4, 9, 8, 7, 2, 0, 1},
		[]byte{7, 8, 9, 0, 1, 2, 3, 0, 4, 5, 6, 0})
	// At the fourth pixel, red clips high, green low and blue wraps.
	delta := []byte{10, 240, 60, 190, 36, 40, 190, 36, 40, 7, 6, 255}
	checkPixels(t, &d, 7, 2, 2, tightPacket([]byte{0x40, 2}, pixelChunks(t, delta)[0]),
		[]byte{60, 240, 10, 0, 100, 20, 200, 0, 100, 20, 200, 0, 139, 6, 6, 0})
}

func TestPixelTightInterleavedStreams(t *testing.T) {
	var d pixelDecoder
	var streams [4][][]byte
	var want [4][]byte
	for i := range streams {
		src := make([]byte, 3*128*64)
		rand.New(rand.NewSource(int64(i))).Read(src)
		streams[i] = pixelChunks(t, src, src, src, src)
		if len(streams[i][1]) > len(src)/2 {
			t.Fatal("fixture did not use the dictionary")
		}
		for j := 0; j < len(src); j += 3 {
			want[i] = append(want[i], src[j+2], src[j+1], src[j], 0)
		}
	}
	for round := 0; round < 4; round++ {
		for i := range streams {
			got := checkPixels(t, &d, 7, 128, 64, tightPacket([]byte{byte(i << 4)}, streams[i][round]), want[i])
			clear(got) // Returning the pixels must not expose the persistent dictionary.
		}
	}
	checkPixels(t, &d, 7, 2, 1, []byte{0x8f, 6, 7, 8}, []byte{8, 7, 6, 0, 8, 7, 6, 0})
	for i := range streams {
		checkPixels(t, &d, 7, 128, 64, tightPacket([]byte{byte(i << 4)}, streams[i][0]), want[i])
	}
}

func TestPixelTightJPEG(t *testing.T) {
	var buf bytes.Buffer
	src := image.NewGray(image.Rect(0, 0, 1, 1))
	src.Pix[0] = 127
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}
	wire := tightPacket([]byte{0x90}, buf.Bytes())
	var d pixelDecoder
	checkPixels(t, &d, 7, 1, 1, wire, []byte{127, 127, 127, 0})
	calls := 0
	custom := func(b []byte) (image.Image, error) {
		calls++
		if !bytes.Equal(b, buf.Bytes()) {
			t.Fatal("wrong JPEG payload")
		}
		out := image.NewRGBA(image.Rect(4, 6, 5, 7))
		out.SetRGBA(4, 6, color.RGBA{9, 8, 7, 255})
		return out, nil
	}
	if _, err := d.decode(bufio.NewReader(bytes.NewReader(wire)), 7, 2, 1, custom); !errors.Is(err, ErrProtocol) || calls != 0 {
		t.Fatalf("JPEG preflight: calls=%d err=%v", calls, err)
	}
	got, err := d.decode(bufio.NewReader(bytes.NewReader(wire)), 7, 1, 1, custom)
	if err != nil || calls != 1 || !bytes.Equal(got, []byte{7, 8, 9, 0}) {
		t.Fatalf("JPEG callback: calls=%d got=%x err=%v", calls, got, err)
	}
}

func zrlePacket(data []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...)
}

func TestPixelZRLE(t *testing.T) {
	a := []byte{1, 2, 3, 0}
	b := []byte{4, 5, 6, 0}
	c := []byte{7, 8, 9, 0}
	cases := []struct {
		w, h      int
		raw, want []byte
	}{
		{2, 1, []byte{0, 1, 2, 3, 4, 5, 6}, append(a, b...)},
		{2, 2, []byte{1, 1, 2, 3}, bytes.Repeat(a, 4)},
		{3, 2, []byte{2, 1, 2, 3, 4, 5, 6, 0x5f, 0xbf}, bytes.Repeat(append(a, b...), 3)},
		{3, 1, []byte{3, 1, 2, 3, 4, 5, 6, 7, 8, 9, 0x93}, append(append(c, b...), a...)},
		{3, 1, []byte{5, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 0x41, 0x2f}, []byte{13, 14, 15, 0, 4, 5, 6, 0, 7, 8, 9, 0}},
		{16, 16, []byte{128, 1, 2, 3, 255, 0}, bytes.Repeat(a, 256)},
		{3, 2, []byte{130, 1, 2, 3, 4, 5, 6, 0, 129, 3, 0}, append(append(a, bytes.Repeat(b, 4)...), a...)},
	}
	blocks := make([][]byte, len(cases))
	for i, v := range cases {
		blocks[i] = v.raw
	}
	var d pixelDecoder
	for i, part := range pixelChunks(t, blocks...) {
		v := cases[i]
		checkPixels(t, &d, 16, v.w, v.h, zrlePacket(part), v.want)
	}
	rejectPixels(t, &d, 16, 1, 1, zrlePacket(pixelChunks(t, []byte{1, 1, 2, 3})[0]))
}

func TestPixelZRLETileBoundaries(t *testing.T) {
	raw := []byte{1, 1, 2, 3, 128, 4, 5, 6, 63, 1, 7, 8, 9, 0, 10, 11, 12}
	want := bytes.Repeat(append(bytes.Repeat([]byte{1, 2, 3, 0}, 64), 4, 5, 6, 0), 64)
	want = append(want, bytes.Repeat([]byte{7, 8, 9, 0}, 64)...)
	want = append(want, 10, 11, 12, 0)
	checkPixels(t, new(pixelDecoder), 16, 65, 65, zrlePacket(pixelChunks(t, raw)[0]), want)
}

func rejectPixels(t *testing.T, d *pixelDecoder, enc int32, w, h int, wire []byte) {
	t.Helper()
	got, err := d.decode(bufio.NewReader(iotest.OneByteReader(bytes.NewReader(wire))), enc, w, h, nil)
	if !errors.Is(err, ErrProtocol) || got != nil {
		t.Fatalf("expected protocol error for %d %x, got %x, %v", enc, wire, got, err)
	}
}

func TestPixelInvalidRectangles(t *testing.T) {
	for _, v := range []struct {
		enc  int32
		data []byte
	}{
		{2, []byte{255, 255, 255, 255, 0, 0, 0, 0}},
		{2, []byte{0, 0, 0, 1, 1, 2, 3, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 1}},
		{5, []byte{0}},
		{5, []byte{10, 1, 2, 3, 4, 1, 0, 0}},
		{5, []byte{14, 1, 2, 3, 4, 5, 6, 7, 8, 1, 0, 1}},
		{7, []byte{0xf0}},
		{7, []byte{0x40, 3}},
		{7, []byte{0x40, 1, 0}},
		{7, []byte{0x40, 1, 2, 1, 2, 3, 4, 5, 6, 7, 8, 9, 3}},
		{7, []byte{0x90, 1, 0}},
		{16, []byte{255, 255, 255, 255}},
		{16, []byte{0, 0, 0, 0}},
	} {
		rejectPixels(t, new(pixelDecoder), v.enc, 1, 1, v.data)
	}
	for _, raw := range [][]byte{
		{17}, {127}, {129}, {128, 1, 2, 3, 1}, {130, 1, 2, 3, 4, 5, 6, 2},
		{3, 1, 2, 3, 4, 5, 6, 7, 8, 9, 0xc0}, {1, 1, 2, 3, 4}, {1, 1, 2},
	} {
		rejectPixels(t, new(pixelDecoder), 16, 1, 1, zrlePacket(pixelChunks(t, raw)[0]))
	}
}

func TestPixelCompressedBoundaries(t *testing.T) {
	raw := []byte{1, 1, 2, 3}
	closed := pixelChunks(t, raw)[0]
	flush := pixelChunks(t, raw, raw)[0]
	for _, v := range [][]byte{closed, flush} {
		rejectPixels(t, new(pixelDecoder), 16, 1, 1, zrlePacket(append(bytes.Clone(v), 127)))
		rejectPixels(t, new(pixelDecoder), 16, 1, 1, zrlePacket(v[:len(v)-1]))
		// Preserve the advertised length when simulating transport truncation.
		// A shorter message ending at a block boundary can itself be valid.
		packet := zrlePacket(v)
		for i := 6; i < len(packet); i++ {
			r := bufio.NewReader(iotest.OneByteReader(bytes.NewReader(packet[:i])))
			got, err := new(pixelDecoder).decode(r, 16, 1, 1, nil)
			if got != nil || !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrProtocol) {
				t.Fatalf("truncated ZRLE at %d: %v", i, err)
			}
		}
	}
	closed[len(closed)-1] ^= 1
	rejectPixels(t, new(pixelDecoder), 16, 1, 1, zrlePacket(closed))
	flush[1] ^= 1
	rejectPixels(t, new(pixelDecoder), 16, 1, 1, zrlePacket(flush))
	for _, size := range []int{11, 13, 1 << 20} {
		wire := tightPacket([]byte{0}, pixelChunks(t, make([]byte, size))[0])
		rejectPixels(t, new(pixelDecoder), 7, 2, 2, wire)
	}
}
