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

func decodeBlock(m Message) ([]byte, error) {
	if !validBlock(m.Size, len(m.Data)) {
		return nil, fmt.Errorf("uvft: invalid file block")
	}
	if m.Size == 0 {
		return m.Data, nil
	}
	r := bytes.NewReader(m.Data)
	z, err := zlib.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("uvft: zlib: %w", err)
	}
	defer z.Close()
	// Read to EOF to verify the zlib checksum, but never expand above one
	// original block. bytes.Reader implements io.ByteReader so remaining bytes
	// identify trailing data, rather than data buffered by the zlib decoder.
	data, err := io.ReadAll(io.LimitReader(z, BlockSize+1))
	if err != nil {
		return nil, fmt.Errorf("uvft: zlib: %w", err)
	}
	if len(data) == 0 || len(data) > BlockSize || r.Len() != 0 {
		return nil, fmt.Errorf("uvft: invalid decompressed block length or trailing data")
	}
	return data, nil
}
