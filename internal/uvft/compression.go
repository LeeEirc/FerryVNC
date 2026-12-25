package uvft

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
)

func validBlock(flag uint32, n int) bool {
	switch flag {
	case 0:
		return n > 0 && n <= BlockSize
	case compressedFlag:
		return n > 0 && n <= maxCompressedBlock
	default:
		return false
	}
}

// Each FT block is an independent zlib stream, not a framebuffer inflater.
// Keep one writer per upload to avoid allocating a compressor for every 8 KiB.
type blockEncoder struct {
	buf bytes.Buffer
	w   *zlib.Writer
}

func (e *blockEncoder) encode(data []byte) Message {
	raw := Message{Kind: Block, Data: data}
	if len(data) <= 16 {
		return raw
	}
	e.buf.Reset()
	if e.w == nil {
		w, err := zlib.NewWriterLevel(&e.buf, zlib.BestSpeed)
		if err != nil {
			return raw
		}
		e.w = w
	} else {
		e.w.Reset(&e.buf)
	}
	_, err := e.w.Write(data)
	closeErr := e.w.Close()
	if err != nil || closeErr != nil || e.buf.Len() >= len(data) {
		return raw
	}
	// The caller writes synchronously before encoding the next block.
	return Message{Kind: Block, Size: compressedFlag, Data: e.buf.Bytes()}
}

// Reuse the underlying inflater and a bounded output buffer per download.
// The returned data remains valid only until the next decode call.
type blockDecoder struct {
	in  bytes.Reader
	z   io.ReadCloser
	buf [BlockSize + 1]byte
}

func (d *blockDecoder) close() {
	if d.z != nil {
		_ = d.z.Close()
		d.z = nil
	}
}

func (d *blockDecoder) decode(m Message) ([]byte, error) {
	if !validBlock(m.Size, len(m.Data)) {
		return nil, fmt.Errorf("uvft: invalid file block")
	}
	if m.Size == 0 {
		return m.Data, nil
	}
	d.in.Reset(m.Data)
	var err error
	if d.z == nil {
		d.z, err = zlib.NewReader(&d.in)
	} else {
		// zlib.NewReader guarantees that its returned reader implements Reset.
		err = d.z.(zlib.Resetter).Reset(&d.in, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("uvft: zlib: %w", err)
	}

	// Read until a genuine EOF, which verifies the checksum. In particular
	// io.ErrUnexpectedEOF from a truncated zlib stream is NOT a valid ending.
	// Keep at most one original block plus one byte to detect oversize output.
	n := 0
	for n < len(d.buf) {
		k, err := d.z.Read(d.buf[n:])
		n += k
		if err == io.EOF {
			if n == 0 || n > BlockSize || d.in.Len() != 0 {
				return nil, fmt.Errorf("uvft: invalid decompressed block length or trailing data")
			}
			return d.buf[:n], nil
		}
		if err != nil {
			return nil, fmt.Errorf("uvft: zlib: %w", err)
		}
	}
	return nil, fmt.Errorf("uvft: decompressed block exceeds limit")
}
