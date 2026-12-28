package rfb

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"testing"
)

func decodeKasmImage(mode byte, data []byte, width, height int) (*image.RGBA, error) {
	p := pixelRect{w: width, h: height, stride: 4 * width}
	if validSize(width, height) {
		p.data = make([]byte, 4*width*height)
	}
	if err := p.decodeKasmImage(mode, data); err != nil {
		return nil, err
	}
	for i := 0; i < len(p.data); i += 4 {
		p.data[i], p.data[i+2], p.data[i+3] = p.data[i+2], p.data[i], 255
	}
	return &image.RGBA{Pix: p.data, Stride: p.stride, Rect: image.Rect(0, 0, width, height)}, nil
}

func kasmQOITile(width, height uint32, chunks ...byte) []byte {
	data := binary.BigEndian.AppendUint32([]byte("qoif"), width)
	data = binary.BigEndian.AppendUint32(data, height)
	data = append(data, 3, 1)
	data = append(data, chunks...)
	return append(data, 0, 0, 0, 0, 0, 0, 0, 1)
}

func TestKasmImageQOI(t *testing.T) {
	// RUN from black, literal RGB, DIFF (+1,-1,-2), LUMA (+17,+10,+2),
	// then a run crossing a scan line. Differences wrap modulo 256.
	data := kasmQOITile(3, 3, 0xc0, 0xfe, 255, 0, 3, 0x74, 0xaa, 0xf0, 0xc4)
	img, err := decodeKasmImage(0x0c, data, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 9 {
		want := color.RGBA{17, 9, 3, 255}
		switch i {
		case 0:
			want = color.RGBA{0, 0, 0, 255}
		case 1:
			want = color.RGBA{255, 0, 3, 255}
		case 2:
			want = color.RGBA{0, 255, 1, 255}
		}
		if got := img.At(i%3, i/3); got != want {
			t.Fatalf("pixel %d: got %v, want %v", i, got, want)
		}
	}
	if _, err := decodeKasmImage(0x0c, kasmQOITile(62, 1, 0xfd), 62, 1); err != nil {
		t.Fatal("longest QOI run:", err)
	}
}

func TestKasmImageRejectInvalidQOI(t *testing.T) {
	good := kasmQOITile(1, 1, 0xfe, 100, 200, 10)
	for i := range good {
		if _, err := decodeKasmImage(0x0c, good[:i], 1, 1); !errors.Is(err, ErrProtocol) {
			t.Fatalf("truncation at byte %d: %v", i, err)
		}
	}
	for i, value := range map[int]byte{0: 'x', 7: 0, 11: 2, 12: 2, 13: 2, len(good) - 1: 0} {
		data := bytes.Clone(good)
		data[i] = value
		if _, err := decodeKasmImage(0x0c, data, 1, 1); !errors.Is(err, ErrProtocol) {
			t.Fatalf("corrupted QOI byte %d: %v", i, err)
		}
	}
	for _, chunks := range [][]byte{
		nil, {0x80}, {0xfe, 1, 2}, {0xff, 1, 2, 3, 4}, {0x00}, {0xc1}, {0xc3}, {0xc2, 0xc0},
	} {
		if _, err := decodeKasmImage(0x0c, kasmQOITile(3, 1, chunks...), 3, 1); !errors.Is(err, ErrProtocol) {
			t.Fatalf("invalid QOI chunks %x: %v", chunks, err)
		}
	}
	if _, err := decodeKasmImage(0x0c, kasmQOITile(65535, 65535, 0xfd), 65535, 65535); !errors.Is(err, ErrProtocol) {
		t.Fatal("excessive dimensions:", err)
	}
	if _, err := decodeKasmImage(0x0d, good, 1, 1); !errors.Is(err, ErrProtocol) {
		t.Fatal("unknown Tight mode:", err)
	}
}

func TestKasmImageWebP(t *testing.T) {
	// Two synthetic red pixels encoded with libwebp (VP8, quality 80).
	data, err := hex.DecodeString("524946463c000000574542505650382030000000d001009d012a0200010001402625a00274ba01f80003b000fef2eb7ffcd815cd73eff7ffd2e0fd2e0fd2e0ffd2900000")
	if err != nil {
		t.Fatal(err)
	}
	img, err := decodeKasmImage(0x0b, data, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if d := (pixelDecoder{kasmPayload: data}); !d.tightLossy(tightWebP) {
		t.Fatal("VP8 needs a lossless repair")
	}
	for x := range 2 {
		p := color.RGBAModel.Convert(img.At(x, 0)).(color.RGBA)
		if p.R < 230 || p.G > 25 || p.B > 25 || p.A != 255 {
			t.Fatalf("WebP pixel %d: got %v, expected red", x, p)
		}
	}
	if _, err := decodeKasmImage(0x0b, data, 1, 2); !errors.Is(err, ErrProtocol) {
		t.Fatal("mismatched WebP dimensions:", err)
	}
	for i := range data {
		if _, err := decodeKasmImage(0x0b, data[:i], 2, 1); !errors.Is(err, ErrProtocol) {
			t.Fatalf("truncated WebP at %d: %v", i, err)
		}
	}
	for _, i := range []int{0, 4, 12, 16, 23} {
		damaged := bytes.Clone(data)
		damaged[i] ^= 0xff
		if _, err := decodeKasmImage(0x0b, damaged, 2, 1); !errors.Is(err, ErrProtocol) {
			t.Fatalf("damaged WebP byte %d: %v", i, err)
		}
	}
}

func TestKasmImageWebPPadding(t *testing.T) {
	// Red and blue, encoded by libwebp as a 17-byte VP8L chunk plus padding.
	data, err := hex.DecodeString("524946461e000000574542505650384c110000002f010000000f10f3bffff31f0e32a2ff0100")
	if err != nil {
		t.Fatal(err)
	}
	img, err := decodeKasmImage(0x0b, data, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if d := (pixelDecoder{kasmPayload: data}); d.tightLossy(tightWebP) {
		t.Fatal("VP8L pixels are already lossless")
	}
	if color.RGBAModel.Convert(img.At(0, 0)) != (color.RGBA{255, 0, 0, 255}) ||
		color.RGBAModel.Convert(img.At(1, 0)) != (color.RGBA{0, 0, 255, 255}) {
		t.Fatal("incorrect VP8L colours")
	}
	data[len(data)-1] = 1
	if _, err := decodeKasmImage(0x0b, data, 2, 1); !errors.Is(err, ErrProtocol) {
		t.Fatal("nonzero WebP padding:", err)
	}
}
