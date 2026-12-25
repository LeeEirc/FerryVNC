package rfb

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"testing/iotest"
)

func TestCompressedReadFailures(t *testing.T) {
	broken := &net.OpError{Op: "read", Net: "tcp", Err: io.ErrClosedPipe}
	for _, enc := range []int32{7, 16} {
		raw := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
		packet := func(data []byte) []byte { return tightPacket([]byte{0}, data) }
		if enc == 16 {
			raw = append([]byte{0}, raw...)
			packet = zrlePacket
		}
		rejectBad := func(data []byte) {
			t.Helper()
			src := io.MultiReader(bytes.NewReader(packet(data)), iotest.ErrReader(broken))
			got, err := new(pixelDecoder).decode(bufio.NewReader(src), enc, 2, 2, nil)
			if got != nil || !errors.Is(err, ErrProtocol) || errors.Is(err, broken) ||
				errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("encoding %d misclassified bad block %x: %v", enc, data, err)
			}
		}
		// Cut a flushed block and a final block, including its Adler-32 trailer.
		for _, data := range [][]byte{pixelChunks(t, raw, raw)[0], pixelChunks(t, raw)[0]} {
			wire := packet(data)
			for i := len(wire) - len(data) + 2; i < len(wire); i++ {
				for _, cause := range []error{io.EOF, broken} {
					src := io.MultiReader(bytes.NewReader(wire[:i]), iotest.ErrReader(cause))
					got, err := new(pixelDecoder).decode(bufio.NewReader(src), enc, 2, 2, nil)
					if got != nil || errors.Is(err, ErrProtocol) {
						t.Fatalf("encoding %d cut at %d: %x %v", enc, i, got, err)
					}
					var op *net.OpError
					if cause == io.EOF {
						if !errors.Is(err, io.ErrUnexpectedEOF) {
							t.Fatalf("encoding %d cut at %d: %v", enc, i, err)
						}
					} else if !errors.As(err, &op) || op != broken || !errors.Is(err, io.ErrClosedPipe) {
						t.Fatalf("encoding %d lost network cause at %d: %v", enc, i, err)
					}
				}
			}
			// Advertise exactly the bytes delivered. The same missing byte
			// now represents malformed input, even if flate reports EOF.
			rejectBad(data[:len(data)-1])
		}
		rejectBad([]byte{0x78, 0x9c, 0x07})                         // reserved DEFLATE block type
		rejectBad([]byte{0x78, 0x9c, 0x01, 0x20, 0x00, 0xdf, 0xff}) // stored block missing 32 bytes
	}
}
