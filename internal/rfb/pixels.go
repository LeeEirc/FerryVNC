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
	pixels  []byte
	palette [256][4]byte
	zlib    zStream
	tight   [4]zStream
	zrle    zStream
	inflate blockInflater
}

// recycle exchanges a completed full-screen rectangle for the previous frame.
func (d *pixelDecoder) recycle(pix []byte) { d.pixels = pix }

// The caller validates the rectangle against the framebuffer and consumes
// the result before the next decode. Partial rectangles are never published.
func (d *pixelDecoder) decode(r *bufio.Reader, encoding int32, w, h int, decodeJPEG JPEGDecoder) ([]byte, error) {
	if !validSize(w, h) {
		return nil, invalid("invalid pixel rectangle %dx%d", w, h)
	}
	if cap(d.pixels) < 4*w*h {
		d.pixels = make([]byte, 4*w*h)
	}
	d.pixels = d.pixels[:4*w*h]
	p := pixelRect{d.pixels, w, h, 4 * w}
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
	for y := 0; y < p.h; y++ {
		row := p.row(y)
		src := row[len(row)-(p.w*bits+7)/8:]
		if _, err := io.ReadFull(r, src); err != nil {
			return err
		}
		for x := 0; x < p.w; x++ {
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
		for i, j := 0, 0; i < len(row); i, j = i+4, j+3 {
			b, g, red := src[j], src[j+1], src[j+2]
			if rgb {
				b, red = red, b
			}
			row[i], row[i+1], row[i+2], row[i+3] = b, g, red, 0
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
	case 9:
		data, err := readJPEG(r, nil, p.w, p.h)
		if err != nil {
			return err
		}
		return p.jpeg(data, decodeJPEG)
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
			d.tight[i] = zStream{}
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
	dst := &image.RGBA{Pix: p.data, Stride: p.stride, Rect: image.Rect(0, 0, p.w, p.h)}
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
	for i := 0; i < len(p.data); i += 4 {
		p.data[i], p.data[i+2], p.data[i+3] = p.data[i+2], p.data[i], 0
	}
	return nil
}
