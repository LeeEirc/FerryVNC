package rfb

import (
	"bufio"
	"encoding/binary"
	"hash"
	"hash/adler32"
	"io"

	"github.com/klauspost/compress/flate"
)

const deflateWindow = 1 << 15

// Each logical zlib stream retains just its running checksum and history.
// The second window amortizes compaction on streams of small rectangles.
type zStream struct {
	history []byte
	sum     hash.Hash32
	ended   bool
}

func (s *zStream) record(p []byte) {
	s.sum.Write(p)
	if len(p) >= deflateWindow {
		p = p[len(p)-deflateWindow:]
		s.history = s.history[:0]
	} else if len(s.history)+len(p) > cap(s.history) {
		copy(s.history, s.history[len(s.history)-deflateWindow:])
		s.history = s.history[:deflateWindow]
	}
	s.history = append(s.history, p...)
}

type blockInflater struct {
	input, output *bufio.Reader
	reader        io.ReadCloser
	wire          compressedInput
	stream        *zStream
	header        [4]byte
}

// Keep the readers on the decoder so each rectangle can switch dictionaries
// without allocating new input and checksum wrappers.
func (b *blockInflater) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	if n > 0 {
		b.stream.record(p[:n])
	}
	return n, err
}

// Only a failed read of bytes promised by the wire length is a transport
// error. The inflater can also report unexpected EOF for malformed DEFLATE.
type compressedInput struct {
	io.LimitedReader
	suffix string
	err    error
}

func (r *compressedInput) Read(p []byte) (int, error) {
	if r.N == 0 {
		if r.suffix == "" {
			return 0, io.EOF
		}
		n := copy(p, r.suffix)
		r.suffix = r.suffix[n:]
		return n, nil
	}
	n, err := r.LimitedReader.Read(p)
	if err == io.EOF && r.N == 0 {
		return n, nil // The suffix follows the last byte of the wire data.
	}
	if err != nil && r.N > 0 {
		// Never substitute the synthetic suffix for lost bytes.
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		r.err = err
	}
	return n, err
}

// Zlib, ZRLE and Tight use byte-aligned flushes. Append a
// final empty DEFLATE block so each rectangle can be decoded synchronously.
// A shared flate reader resumes the chosen stream with its last 32 KiB.
func (b *blockInflater) block(r *bufio.Reader, n int, s *zStream, decode func(*bufio.Reader) error) (err error) {
	if s.ended {
		return invalid("zlib stream already ended")
	}
	if s.sum == nil {
		if n < 2 {
			return invalid("missing zlib header")
		}
		header := b.header[:2]
		if _, err := io.ReadFull(r, header); err != nil {
			return err
		}
		if header[0]&15 != 8 || header[0]>>4 > 7 || header[1]&32 != 0 || binary.BigEndian.Uint16(header)%31 != 0 {
			return invalid("invalid zlib header")
		}
		n -= 2
		s.sum = adler32.New()
		if cap(s.history) < 2*deflateWindow {
			s.history = make([]byte, 0, 2*deflateWindow)
		}
	}
	const lastBlock = "\x01\x00\x00\xff\xff"
	b.wire = compressedInput{LimitedReader: io.LimitedReader{R: r, N: int64(n)}, suffix: lastBlock}
	b.stream = s
	dict := s.history[max(0, len(s.history)-deflateWindow):]
	if b.reader == nil {
		b.input = bufio.NewReader(&b.wire)
		b.reader = flate.NewReaderDict(b.input, dict)
		b.output = bufio.NewReaderSize(b, deflateWindow)
	} else {
		b.input.Reset(&b.wire)
		if err := b.reader.(flate.Resetter).Reset(b.input, dict); err != nil {
			return invalid("resetting DEFLATE reader: %v", err)
		}
		b.output.Reset(b)
	}
	defer func() {
		b.reader.Close()
		if b.wire.err != nil {
			err = b.wire.err
		}
	}()
	if err := decode(b.output); err != nil {
		return invalid("compressed rectangle: %v", err)
	}
	if _, err := b.output.ReadByte(); err != io.EOF {
		if err != nil {
			return invalid("invalid compressed block: %v", err)
		}
		return invalid("extra decompressed rectangle data")
	}
	// A flush consumes the synthetic block exactly. A real end of stream
	// leaves both the Adler-32 trailer and the entire synthetic block unread.
	remaining := int(b.wire.N) + b.input.Buffered() + len(b.wire.suffix)
	switch remaining {
	case 0:
		return nil
	case 4 + len(lastBlock):
		_, err := io.ReadFull(b.input, b.header[:])
		if err != nil || b.wire.N != 0 || len(b.wire.suffix) != len(lastBlock) ||
			binary.BigEndian.Uint32(b.header[:]) != s.sum.Sum32() {
			return invalid("invalid zlib checksum")
		}
		s.ended = true
		return nil
	default:
		return invalid("unexpected zlib block boundary")
	}
}

// Zlib and ZRLE prefix each rectangle with the compressed byte count.
func (b *blockInflater) compressedLength(r *bufio.Reader, encoding string, limit int) (int, error) {
	if _, err := io.ReadFull(r, b.header[:]); err != nil {
		return 0, err
	}
	n := binary.BigEndian.Uint32(b.header[:])
	if n == 0 || n > uint32(limit) {
		return 0, invalid("invalid %s length %d", encoding, n)
	}
	return int(n), nil
}

// Encoding 6 carries Raw pixels, including the unused fourth byte. Its
// dictionary belongs to the connection, independent of Tight and ZRLE.
func (d *pixelDecoder) decodeZlib(r *bufio.Reader, p pixelRect) error {
	// Allow one extra byte per pixel plus framing for small rectangles.
	n, err := d.inflate.compressedLength(r, "Zlib", 5*p.w*p.h+1024)
	if err != nil {
		return err
	}
	return d.inflate.block(r, n, &d.zlib, func(src *bufio.Reader) error {
		_, err := io.ReadFull(src, p.data)
		return err
	})
}

func (d *pixelDecoder) decodeZRLE(r *bufio.Reader, p pixelRect) error {
	// Allow a 127-colour palette per tile and four bytes per plain RLE
	// singleton, with headroom for DEFLATE framing.
	tiles := ((p.w + 63) / 64) * ((p.h + 63) / 64)
	n, err := d.inflate.compressedLength(r, "ZRLE", 5*p.w*p.h+400*tiles+1024)
	if err != nil {
		return err
	}
	return d.inflate.block(r, n, &d.zrle, func(src *bufio.Reader) error {
		return p.tiles(64, func(t pixelRect) error { return d.zrleTile(src, t) })
	})
}

func (d *pixelDecoder) zrleTile(r *bufio.Reader, p pixelRect) error {
	mode, err := r.ReadByte()
	if err != nil {
		return err
	}
	if mode == 0 {
		return p.triples(r, false, false)
	}
	if mode > 16 && mode < 128 || mode == 129 {
		return invalid("invalid ZRLE mode %d", mode)
	}
	palette, err := d.readPalette(r, int(mode&127), false)
	if err != nil {
		return err
	}
	if mode >= 128 {
		return p.runs(r, palette)
	}
	if mode == 1 {
		p.fill(palette[0])
		return nil
	}
	bits := 4
	if mode == 2 {
		bits = 1
	} else if mode <= 4 {
		bits = 2
	}
	return p.indexed(r, palette, bits)
}

func (p pixelRect) runs(r *bufio.Reader, palette [][4]byte) error {
	var color [4]byte
	for offset := 0; offset < p.w*p.h; {
		extended := true
		if len(palette) == 0 {
			if _, err := io.ReadFull(r, color[:3]); err != nil {
				return err
			}
		} else {
			v, err := r.ReadByte()
			if err != nil {
				return err
			}
			if int(v&127) >= len(palette) {
				return invalid("invalid ZRLE run index")
			}
			color = palette[v&127]
			extended = v&128 != 0
		}
		length := 1
		for extended {
			b, err := r.ReadByte()
			if err != nil {
				return err
			}
			length += int(b)
			if length > p.w*p.h-offset {
				return invalid("ZRLE run outside tile")
			}
			extended = b == 255
		}
		// Runs may span multiple rows within the tile.
		for length > 0 {
			x, y := offset%p.w, offset/p.w
			run := min(length, p.w-x)
			p.sub(x, y, run, 1).fill(color)
			length -= run
			offset += run
		}
	}
	return nil
}
