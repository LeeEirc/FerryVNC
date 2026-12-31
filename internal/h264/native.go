//go:build !no_h264 && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package h264

import (
	"math"
	"os"
	"unsafe"
)

type decoder struct {
	lib                  *library
	hw                   *hardwareContext
	w, h                 int32
	codec, parser, scale uintptr
	input, unit          *packet
	picture              *frame
	matrix, full, format int32
	codedW, codedH       int32
	rows                 []byte
}

func (l *library) newDecoder(w, h int, p *Preference) (Decoder, error) {
	return l.preferHardware(w, h, l.codec, true, p)
}

func (l *library) newHEVC(w, h int, p *Preference) (Decoder, error) {
	return l.preferHardware(w, h, l.hevc, false, p)
}

func (l *library) preferHardware(w, h int, codec uintptr, avc bool, p *Preference) (Decoder, error) {
	software := func() (Decoder, error) {
		d, err := l.create(w, h, codec, avc, false)
		if err != nil {
			return nil, err
		}
		return d, nil
	}
	// Tiny RFB rectangles and the process-wide override are always software.
	if l.hw == nil || w < 128 || h < 64 || os.Getenv("FERRY_DISABLE_HWACCEL") == "1" {
		return software()
	}
	if p == nil {
		p = &Preference{}
	}
	d := &accelerated{
		software: software, preference: p, avc: avc, pixels: w * h,
		hardware: func() (Decoder, error) { return l.create(w, h, codec, avc, true) },
	}
	if !p.canTry(avc) || !d.enable() {
		var err error
		if d.current, err = software(); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (l *library) create(w, h int, codec uintptr, avc, hardware bool) (*decoder, error) {
	if codec == 0 {
		return nil, ErrUnavailable
	}
	d := &decoder{lib: l, w: int32(w), h: int32(h)}
	d.codec = l.allocContext(codec)
	if hardware {
		var err error
		if d.hw, err = l.setupHardware(d.codec, codec); err != nil {
			l.freeContext(&d.codec)
			return nil, err
		}
	}
	if avc {
		d.parser = l.parserInit(27) // AV_CODEC_ID_H264
	}
	d.input, d.unit = l.allocPacket(), l.allocPacket()
	d.picture = l.allocFrame()
	// Bound allocation before decoding an SPS, allowing for aligned macroblocks.
	// Frame threading would retain the first picture until another update.
	limit := int64(max(256, (w+63)&^63)) * int64(max(256, (h+63)&^63))
	if d.codec == 0 || avc && d.parser == 0 || d.input == nil || d.unit == nil || d.picture == nil ||
		l.setInt(d.codec, "max_pixels", limit, 0) < 0 || l.setInt(d.codec, "threads", 1, 0) < 0 ||
		l.openCodec(d.codec, codec, 0) < 0 {
		d.Close()
		return nil, ErrUnavailable
	}
	return d, nil
}

func (d *decoder) Close() {
	l := d.lib
	if d.scale != 0 {
		l.freeScale(d.scale)
		d.scale = 0
	}
	if d.parser != 0 {
		l.parserClose(d.parser)
		d.parser = 0
	}
	l.freePacket(&d.unit)
	l.freePacket(&d.input)
	l.freeFrame(&d.picture)
	l.freeContext(&d.codec)
	d.hw.close()
	d.rows = nil
}

func (d *decoder) backendName() string {
	if d.hw != nil {
		return d.hw.name()
	}
	return "FFmpeg"
}

// Decode all access units in order but convert only the final picture.
// av_new_packet supplies the zero padding required by the bitstream parser.
// The parser may point into this input or its own buffer. The unit packet
// borrows that pointer only until avcodec_send_packet returns.
func (d *decoder) Decode(src, dst []byte) error {
	if d.codec == 0 || len(src) == 0 || len(src) > MaxPayload || len(dst) != int(d.w*d.h)*4 {
		return errFrame
	}
	l := d.lib
	if l.newPacket(d.input, int32(len(src))) < 0 {
		return errFrame
	}
	defer l.unrefPacket(d.input)
	data := unsafe.Slice(d.input.data, len(src))
	copy(data, src)
	if d.parser == 0 {
		if l.send(d.codec, d.input) < 0 || l.receive(d.codec, d.picture) < 0 {
			return errFrame
		}
		return d.convert(dst)
	}
	frames := 0
	boundary := false
	for {
		// A zero-size call terminates this complete rectangle, not the
		// reference frame history of the decoder.
		n := l.parse(d.parser, d.codec, &d.unit.data, &d.unit.size, unsafe.SliceData(data), int32(len(data)), math.MinInt64, math.MinInt64, -1)
		if n < 0 || n > int32(len(data)) {
			return errFrame
		}
		// After an explicit flush the parser may report the previous
		// frame boundary once at offset zero in the next access unit.
		if len(data) > 0 && n == 0 && d.unit.size == 0 {
			if boundary {
				return errFrame
			}
			boundary = true
			continue
		}
		if d.unit.size > 0 {
			frames++
			if frames > 256 || d.unit.size > int32(len(src)) || d.unit.data == nil {
				return errFrame
			}
			sent := l.send(d.codec, d.unit)
			d.unit.data, d.unit.size = nil, 0
			if sent < 0 || l.receive(d.codec, d.picture) < 0 {
				return errFrame
			}
		}
		if len(data) == 0 {
			break
		}
		data = data[n:]
	}
	if frames == 0 {
		return errFrame
	}
	return d.convert(dst)
}

func (d *decoder) convert(dst []byte) error {
	l, f := d.lib, d.picture
	if d.hw != nil {
		var err error
		f, err = d.hw.download(f)
		if err != nil {
			return err
		}
	}
	if f.width < d.w || f.height < d.h || f.format < 0 {
		return errFrame
	}
	format := l.yuv420
	if d.hw != nil && (f.format == l.nv12 || d.parser == 0 && (f.format == l.nv24 || f.format == l.vuyx)) {
		format = f.format
	} else if d.parser == 0 && (f.format == l.yuv444 || f.format == l.yuvj444) {
		format = l.yuv444
	} else if f.format != l.yuv420 && f.format != l.yuvj420 {
		if d.parser != 0 {
			// Valid AVC picture, but this decoder cannot convert its
			// pixel format (e.g. 4:4:4 or 10-bit) for the framebuffer.
			return ErrUnavailable
		}
		return errFrame
	}
	var space, colourRange int64
	l.getInt(d.codec, "colorspace", 0, &space)
	l.getInt(d.codec, "color_range", 0, &colourRange)
	matrix := int32(space)
	switch matrix {
	case 1, 4, 5, 6, 7, 9: // BT.709, FCC, BT.470BG, SMPTE 170M/240M, BT.2020
	default:
		matrix = 5 // SWS_CS_DEFAULT
	}
	var full int32
	if colourRange == 2 || f.format == l.yuvj420 || f.format == l.yuvj444 {
		full = 1
	}
	if d.scale == 0 || d.format != format || d.matrix != matrix || d.full != full || d.codedW != f.width || d.codedH != f.height {
		if d.scale != 0 {
			l.freeScale(d.scale)
		}
		// Convert at decoded size, even for an odd-width RFB crop. Using
		// the crop width here would change the chroma sampling positions.
		d.format = format
		d.scale = l.getScale(f.width, f.height, format, f.width, f.height, l.bgra, 2, 0, 0, 0)
		coeff := l.coefficients(matrix)
		if d.scale == 0 || coeff == 0 || l.setColors(d.scale, coeff, full, coeff, 1, 0, 1<<16, 1<<16) < 0 {
			return errFrame
		}
		d.matrix, d.full = matrix, full
		d.codedW, d.codedH = f.width, f.height
	}
	// Keep a 64-byte row stride for SIMD. Aligned desktop widths can
	// convert straight into the existing RFB back buffer.
	row := 4 * d.w
	stride := (4*f.width + 63) &^ 63
	out := dst
	crop := row != stride || d.h != f.height
	if crop {
		if len(d.rows) < int(stride*f.height) {
			d.rows = make([]byte, stride*f.height)
		}
		out = d.rows
	}
	planes := [4]*byte{&out[0]}
	strides := [4]int32{stride}
	if l.scale(d.scale, &f.data[0], &f.stride[0], 0, f.height, &planes[0], &strides[0]) != f.height {
		return errFrame
	}
	if crop {
		for y := range d.h {
			copy(dst[y*row:(y+1)*row], out[y*stride:])
		}
	}
	return nil
}
