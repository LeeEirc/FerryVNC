package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
)

// pixelDecoder belongs to the connection reader. The negotiated pixel
// format is little-endian true colour with the high byte unused.
type pixelDecoder struct {
	kasm        bool
	kasmPayload []byte
	pixels      []byte
	palette     [256][4]byte
	zlib        zStream
	tight       [4]zStream
	zrle        zStream
	inflate     blockInflater
}

// recycle exchanges a completed full-screen rectangle for the previous frame.
func (d *pixelDecoder) recycle(pix []byte) { d.pixels = pix }

func (d *pixelDecoder) buffer(n int) []byte {
	if cap(d.pixels) < n {
		d.pixels = make([]byte, n)
	}
	d.pixels = d.pixels[:n]
	return d.pixels
}

// The caller validates the rectangle against the framebuffer and consumes
// the result before the next decode. Partial rectangles are never published.
func (d *pixelDecoder) decode(r *bufio.Reader, encoding int32, w, h int, decodeJPEG JPEGDecoder) ([]byte, error) {
	if !validSize(w, h) {
		return nil, invalid("invalid pixel rectangle %dx%d", w, h)
	}
	p := pixelRect{d.buffer(4 * w * h), w, h, 4 * w}
	var err error
	switch encoding {
	case 0:
		_, err = io.ReadFull(r, p.data)
	case 2:
		err = p.rre(r)
	case 5:
		var colors hexColors
		err = p.tiles(16, func(t pixelRect) error { return colors.tile(r, t) })
	case 6:
		err = d.decodeZlib(r, p)
	case 7:
		err = d.decodeTight(r, p, decodeJPEG)
	case 16:
		err = d.decodeZRLE(r, p)
	default:
		err = invalid("unknown pixel encoding %d", encoding)
	}
	if err != nil {
		return nil, err
	}
	return d.pixels, nil
}

type pixelRect struct {
	data         []byte
	w, h, stride int
}

func (p pixelRect) row(y int) []byte {
	return p.data[y*p.stride : y*p.stride+4*p.w]
}

func (p pixelRect) sub(x, y, w, h int) pixelRect {
	return pixelRect{p.data[y*p.stride+4*x:], w, h, p.stride}
}

func (p pixelRect) tiles(size int, visit func(pixelRect) error) error {
	for y := 0; y < p.h; y += size {
		for x := 0; x < p.w; x += size {
			if err := visit(p.sub(x, y, min(size, p.w-x), min(size, p.h-y))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p pixelRect) fill(c [4]byte) {
	line := p.row(0)
	for i := 0; i < len(line); i += 4 {
		copy(line[i:i+4], c[:])
	}
	for y := 1; y < p.h; y++ {
		copy(p.row(y), line)
	}
}

// RFC 6143 section 7.7.3. Bound the work even for overlapping subrectangles.
func (p pixelRect) rre(r *bufio.Reader) error {
	var v [12]byte
	if _, err := io.ReadFull(r, v[:8]); err != nil {
		return err
	}
	count := binary.BigEndian.Uint32(v[:4])
	if count > uint32(p.w*p.h) {
		return invalid("excessive RRE subrectangle count %d", count)
	}
	p.fill([4]byte(v[4:8]))
	budget := 4 * p.w * p.h
	for range count {
		if _, err := io.ReadFull(r, v[:]); err != nil {
			return err
		}
		x, y := int(binary.BigEndian.Uint16(v[4:])), int(binary.BigEndian.Uint16(v[6:]))
		w, h := int(binary.BigEndian.Uint16(v[8:])), int(binary.BigEndian.Uint16(v[10:]))
		if w == 0 || h == 0 || x+w > p.w || y+h > p.h || w*h > budget {
			return invalid("invalid RRE subrectangle")
		}
		budget -= w * h
		p.sub(x, y, w, h).fill([4]byte(v[:4]))
	}
	return nil
}

type hexColors struct {
	bg, fg         [4]byte
	haveBG, haveFG bool
}

// RFC 6143 section 7.7.4. Raw tiles break colour inheritance. Coloured
// subrectangles invalidate only the shared foreground.
func (c *hexColors) tile(r *bufio.Reader, p pixelRect) error {
	flags, err := r.ReadByte()
	if err != nil {
		return err
	}
	if flags&1 != 0 {
		*c = hexColors{}
		for y := 0; y < p.h; y++ {
			if _, err := io.ReadFull(r, p.row(y)); err != nil {
				return err
			}
		}
		return nil
	}
	colored := flags&16 != 0
	if flags&^31 != 0 || colored && flags&4 != 0 {
		return invalid("invalid Hextile mask %#x", flags)
	}
	if flags&2 != 0 {
		if _, err := io.ReadFull(r, c.bg[:]); err != nil {
			return err
		}
		c.haveBG = true
	}
	if !c.haveBG {
		return invalid("missing Hextile background")
	}
	p.fill(c.bg)
	if flags&4 != 0 {
		if _, err := io.ReadFull(r, c.fg[:]); err != nil {
			return err
		}
		c.haveFG = true
	}
	if colored {
		c.haveFG = false
	}
	if flags&8 == 0 {
		return nil
	}
	n, err := r.ReadByte()
	if err != nil {
		return err
	}
	if n > 0 && !colored && !c.haveFG {
		return invalid("missing Hextile foreground")
	}
	for range n {
		if colored {
			if _, err := io.ReadFull(r, c.fg[:]); err != nil {
				return err
			}
		}
		pos, err := r.ReadByte()
		if err != nil {
			return err
		}
		size, err := r.ReadByte()
		if err != nil {
			return err
		}
		x, y := int(pos>>4), int(pos&15)
		w, h := int(size>>4)+1, int(size&15)+1
		if x+w > p.w || y+h > p.h {
			return invalid("Hextile subrectangle outside tile")
		}
		p.sub(x, y, w, h).fill(c.fg)
	}
	return nil
}

// Tight uses RGB triples, ZRLE uses the low three bytes of a wire pixel (BGR).
func (d *pixelDecoder) readPalette(r io.Reader, n int, rgb bool) ([][4]byte, error) {
	palette := d.palette[:n]
	for i := range palette {
		c := &palette[i]
		if _, err := io.ReadFull(r, c[:3]); err != nil {
			return nil, err
		}
		if rgb {
			c[0], c[2] = c[2], c[0]
		}
	}
	return palette, nil
}

// Read each packed row into the tail of its own output row. Expanding
// from left to right never overwrites unread input.
func (p pixelRect) indexed(r io.Reader, palette [][4]byte, bits int) error {
	// Pre-expand each possible nibble using this rectangle's colours.
	// Only full palettes can skip the per-index bounds checks.
	var table [16][16]byte
	full := len(palette) == 1<<bits
	if full && bits <= 2 && p.w*bits >= 8 {
		for nibble := range table {
			for i := range 4 / bits {
				index := (nibble >> (4 - (i+1)*bits)) & (len(palette) - 1)
				copy(table[nibble][i*4:], palette[index][:])
			}
		}
	}
	for y := 0; y < p.h; y++ {
		row := p.row(y)
		src := row[len(row)-(p.w*bits+7)/8:]
		if _, err := io.ReadFull(r, src); err != nil {
			return err
		}
		switch {
		case bits == 8:
			for i, index := range src {
				if int(index) >= len(palette) {
					return invalid("index %d outside %d-colour palette", index, len(palette))
				}
				copy(row[i*4:i*4+4], palette[index][:])
			}
			continue
		case full && bits == 1:
			for len(row) >= 32 {
				v := src[0]
				copy(row[:16], table[v>>4][:])
				copy(row[16:32], table[v&15][:])
				row, src = row[32:], src[1:]
			}
		case full && bits == 2:
			for len(row) >= 16 {
				v := src[0]
				copy(row[:8], table[v>>4][:8])
				copy(row[8:16], table[v&15][:8])
				row, src = row[16:], src[1:]
			}
		case full && bits == 4:
			for len(row) >= 8 {
				v := src[0]
				copy(row[:4], palette[v>>4][:])
				copy(row[4:8], palette[v&15][:])
				row, src = row[8:], src[1:]
			}
		}
		// Incomplete palette or last padded byte of a row.
		for x := 0; x < len(row)/4; x++ {
			bit := x * bits
			index := int(src[bit/8]>>(8-bits-bit%8)) & (1<<bits - 1)
			if index >= len(palette) {
				return invalid("index %d outside %d-colour palette", index, len(palette))
			}
			copy(row[4*x:4*x+4], palette[index][:])
		}
	}
	return nil
}

func (p pixelRect) triples(r io.Reader, rgb, gradient bool) error {
	var prev []byte
	for y := 0; y < p.h; y++ {
		row := p.row(y)
		src := row[p.w:]
		if _, err := io.ReadFull(r, src); err != nil {
			return err
		}
		dst := row
		// Read 12 packed bytes as two overlapping words, then separate
		// the two 24-bit pixels in each word with zero padding.
		for len(src) >= 12 {
			var a, b uint64
			if rgb {
				a = binary.BigEndian.Uint64(src) >> 16
				b = binary.BigEndian.Uint64(src[4:])
				a = (a>>24)&0xffffff | (a&0xffffff)<<32
				b = (b>>24)&0xffffff | (b&0xffffff)<<32
			} else {
				a = binary.LittleEndian.Uint64(src)
				b = binary.LittleEndian.Uint64(src[4:]) >> 16
				a = a&0xffffff | (a>>24&0xffffff)<<32
				b = b&0xffffff | (b>>24&0xffffff)<<32
			}
			binary.LittleEndian.PutUint64(dst, a)
			binary.LittleEndian.PutUint64(dst[8:], b)
			dst, src = dst[16:], src[12:]
		}
		for len(src) != 0 {
			b, g, red := src[0], src[1], src[2]
			if rgb {
				b, red = red, b
			}
			dst[0], dst[1], dst[2], dst[3] = b, g, red, 0
			dst, src = dst[4:], src[3:]
		}
		if gradient {
			restoreGradient(row, prev)
			prev = row
		}
	}
	return nil
}

func restoreGradient(row, prev []byte) {
	for x := 0; x < len(row); x += 4 {
		for i := x; i < x+3; i++ {
			pred := 0
			if x > 0 {
				pred = int(row[i-4])
			}
			if prev != nil {
				pred += int(prev[i])
				if x > 0 {
					pred -= int(prev[i-4])
				}
			}
			row[i] += byte(min(255, max(0, pred)))
		}
	}
}

// Tight compact lengths carry 7, 7, then 8 bits in increasing significance.
func tightLength(r *bufio.Reader) (int, error) {
	n := 0
	for shift := 0; ; shift += 7 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b < 128 || shift == 14 {
			if b == 0 {
				return 0, invalid("invalid Tight payload length")
			}
			return n | int(b)<<shift, nil
		}
		n |= int(b&127) << shift
	}
}

const tightJPEG = 9

// Called after a successful decode, before reusing the Tight payload.
// VP8L tiles are lossless and need no later repair.
func (d *pixelDecoder) tightLossy(mode byte) bool {
	return mode == tightJPEG || mode == tightWebP && string(d.kasmPayload[12:16]) == "VP8 "
}

func (d *pixelDecoder) decodeTight(r *bufio.Reader, p pixelRect, decodeJPEG JPEGDecoder) error {
	// x11vnc can send a solid fill wider than the usual 2048-pixel
	// Tight tile. The caller has already checked the framebuffer bounds.
	control, err := r.ReadByte()
	if err != nil {
		return err
	}
	d.resetTight(control)
	mode := control >> 4
	switch mode {
	case 8:
		color, err := d.readPalette(r, 1, true)
		if err != nil {
			return err
		}
		p.fill(color[0])
		return nil
	case tightJPEG:
		data, err := readJPEG(r, nil, p.w, p.h)
		if err != nil {
			return err
		}
		return p.jpeg(data, decodeJPEG)
	case tightWebP, tightQOI:
		if !d.kasm {
			return invalid("unexpected KasmVNC Tight mode %d", mode)
		}
		n, err := tightLength(r)
		if err != nil {
			return err
		}
		d.kasmPayload = resizeBytes(d.kasmPayload, n)
		if _, err := io.ReadFull(r, d.kasmPayload); err != nil {
			return err
		}
		return p.decodeKasmImage(mode, d.kasmPayload)
	}
	if mode > 7 {
		return invalid("unsupported Tight mode %d", mode)
	}
	var filter byte
	if mode&4 != 0 {
		filter, err = r.ReadByte()
		if err != nil {
			return err
		}
	}
	var palette [][4]byte
	bits := 24
	switch filter {
	case 0, 2: // Copy, gradient
	case 1:
		n, err := r.ReadByte()
		if err != nil {
			return err
		}
		if n == 0 {
			return invalid("Tight palette requires at least two colours")
		}
		palette, err = d.readPalette(r, int(n)+1, true)
		if err != nil {
			return err
		}
		bits = 8
		if n == 1 {
			bits = 1
		}
	default:
		return invalid("unknown Tight filter %d", filter)
	}
	read := func(src *bufio.Reader) error {
		if filter == 1 {
			return p.indexed(src, palette, bits)
		}
		return p.triples(src, true, filter == 2)
	}
	size := ((p.w*bits + 7) / 8) * p.h
	if size < 12 {
		return read(r)
	}
	n, err := tightLength(r)
	if err != nil {
		return err
	}
	return d.inflate.block(r, n, &d.tight[mode&3], read)
}

func (d *pixelDecoder) resetTight(control byte) {
	for i := range d.tight {
		if control&(1<<i) != 0 {
			// A reset invalidates the dictionary, but can reuse its storage.
			d.tight[i] = zStream{history: d.tight[i].history[:0]}
		}
	}
}

func readJPEG(r *bufio.Reader, buf []byte, w, h int) ([]byte, error) {
	n, err := tightLength(r)
	if err != nil {
		return nil, err
	}
	data := resizeBytes(buf, n)
	if _, err = io.ReadFull(r, data); err != nil {
		return nil, err
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != w || cfg.Height != h {
		return nil, invalid("invalid Tight JPEG header or dimensions")
	}
	return data, nil
}

func (p pixelRect) jpeg(data []byte, decode JPEGDecoder) error {
	var img image.Image
	var err error
	if decode == nil {
		img, err = jpeg.Decode(bytes.NewReader(data))
	} else {
		img, err = decode(data)
	}
	if err != nil {
		return invalid("Tight JPEG: %v", err)
	}
	if img == nil || img.Bounds().Size() != image.Pt(p.w, p.h) {
		return invalid("wrong decoded JPEG dimensions")
	}
	p.convertImage(img)
	return nil
}

func (p pixelRect) convertImage(img image.Image) {
	dst := &image.RGBA{Pix: p.data, Stride: p.stride, Rect: image.Rect(0, 0, p.w, p.h)}
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
	for i := 0; i < len(p.data); i += 4 {
		p.data[i], p.data[i+2], p.data[i+3] = p.data[i+2], p.data[i], 0
	}
}
