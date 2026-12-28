package rfb

import (
	"bytes"
	"encoding/binary"
	"image"

	"golang.org/x/image/webp"
)

const (
	tightWebP    = 0x0b
	tightQOI     = 0x0c
	encodingWebP = -1024
	encodingQOI  = -1886
)

// KasmVNC sends a complete image after the compact Tight payload length.
// Verify the inner dimensions against the RFB rectangle before allocating.
func (p pixelRect) decodeKasmImage(mode byte, data []byte) error {
	width, height := p.w, p.h
	if !validSize(width, height) || len(data) >= 1<<22 {
		return invalid("invalid KasmVNC image dimensions or length")
	}
	switch mode {
	case tightWebP:
		// A desktop tile is one VP8 or VP8L still image. Both RIFF and the
		// image chunk have lengths, with one pad byte for odd chunk lengths.
		if len(data) < 20 || binary.LittleEndian.Uint32(data[4:]) != uint32(len(data)-8) ||
			(string(data[12:16]) != "VP8 " && string(data[12:16]) != "VP8L") {
			return invalid("invalid Tight WebP container")
		}
		n := int64(binary.LittleEndian.Uint32(data[16:]))
		if n+n%2 != int64(len(data)-20) || n == 0 || n%2 != 0 && data[len(data)-1] != 0 {
			return invalid("invalid Tight WebP chunk length")
		}
		cfg, err := webp.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != width || cfg.Height != height {
			return invalid("invalid Tight WebP header or dimensions")
		}
		img, err := webp.Decode(bytes.NewReader(data))
		if err != nil || img == nil || img.Bounds().Size() != image.Pt(width, height) {
			return invalid("invalid Tight WebP image")
		}
		p.convertImage(img)
		return nil
	case tightQOI:
		return p.decodeKasmQOI(data)
	default:
		return invalid("unsupported KasmVNC image mode %d", mode)
	}
}

// KasmVNC 1.5.2 emits opaque RGB in row order, regardless of the server's
// native byte order. Its TightQOIEncoder uses RGB, DIFF, LUMA and RUN chunks.
func (p pixelRect) decodeKasmQOI(data []byte) error {
	w, h := p.w, p.h
	const end = "\x00\x00\x00\x00\x00\x00\x00\x01"
	if len(data) < 14+len(end) || string(data[:4]) != "qoif" ||
		binary.BigEndian.Uint32(data[4:]) != uint32(w) || binary.BigEndian.Uint32(data[8:]) != uint32(h) ||
		data[12] != 3 || data[13] > 1 || !bytes.HasSuffix(data, []byte(end)) {
		return invalid("invalid Tight QOI header, dimensions or end marker")
	}
	src := data[14 : len(data)-len(end)]
	// The longest run covers 62 pixels. A literal needs four bytes.
	if len(src) < (w*h+61)/62 || len(src) > 4*w*h {
		return invalid("invalid Tight QOI payload length")
	}
	// Decode straight into the reusable BGRX rectangle.
	dst := p.data
	var r, g, b byte
	for len(src) > 0 {
		op := src[0]
		src = src[1:]
		run := 1
		switch {
		case op == 0xfe: // RGB
			if len(src) < 3 {
				return invalid("truncated Tight QOI RGB")
			}
			r, g, b = src[0], src[1], src[2]
			src = src[3:]
		case op < 0x40 || op == 0xff:
			return invalid("unsupported Tight QOI chunk")
		case op < 0x80: // DIFF, with byte wraparound
			r += (op>>4)&3 - 2
			g += (op>>2)&3 - 2
			b += op&3 - 2
		case op < 0xc0: // LUMA
			if len(src) == 0 {
				return invalid("truncated Tight QOI LUMA")
			}
			dg := op&63 - 32
			r += dg + (src[0] >> 4) - 8
			g += dg
			b += dg + src[0]&15 - 8
			src = src[1:]
		default: // RUN
			run = int(op&63) + 1
		}
		if run > len(dst)/4 {
			return invalid("too many Tight QOI pixels")
		}
		for range run {
			dst[0], dst[1], dst[2], dst[3] = b, g, r, 0
			dst = dst[4:]
		}
	}
	if len(dst) != 0 {
		return invalid("missing Tight QOI pixels")
	}
	return nil
}
