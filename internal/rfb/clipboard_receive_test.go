package rfb

import (
	"bytes"
	"errors"
	"testing"
)

func TestClipboardProvideBoundaries(t *testing.T) {
	// TigerVNC sends the bytes up to Z_SYNC_FLUSH. A finished stream adds
	// an empty final block and an Adler-32 checksum.
	chunks := pixelChunks(t, []byte("\x00\x00\x00\x09中\r\n文\x00"), nil)
	finished := append(bytes.Clone(chunks[0]), chunks[1]...)
	c := &Conn{}
	for n := 0; n <= len(finished); n++ {
		event, err := c.clipMessage(clipProvide|clipText, finished[:n])
		if n == len(chunks[0]) || n == len(finished) {
			if err != nil || event != (ClipboardEvent{Text: "中\n文"}) {
				t.Fatalf("valid boundary at %d: %v, %v", n, event, err)
			}
		} else if !errors.Is(err, ErrProtocol) {
			t.Fatalf("truncated at %d: %v, %v", n, event, err)
		}
	}
	finished[len(finished)-1] ^= 1
	if _, err := unpackText(clipProvide|clipText, finished); !errors.Is(err, ErrProtocol) {
		t.Fatalf("bad checksum: %v", err)
	}
}

func TestClipboardMalformedFlush(t *testing.T) {
	// A complete stored block with no final bit, flush or checksum.
	unflushed := []byte{0x78, 0x9c, 0, 5, 0, 0xfa, 0xff, 0, 0, 0, 1, 0}
	if _, err := unpackText(clipProvide|clipText, unflushed); !errors.Is(err, ErrProtocol) {
		t.Fatalf("missing sync flush: %v", err)
	}
	for _, raw := range [][]byte{
		{0, 0, 0},
		{0, 0, 0, 0},
		{0, 0, 0, 2, 0},
		{0, 0, 0, 1, 'x'},
		{0, 0, 0, 2, 0xff, 0},
	} {
		if _, err := unpackText(clipProvide|clipText, pixelChunks(t, raw, nil)[0]); !errors.Is(err, ErrProtocol) {
			t.Fatalf("invalid text %x: %v", raw, err)
		}
	}
}

func TestWayVNCClipboardProvide(t *testing.T) {
	const flags = clipProvide | clipText
	// NeatVNC's length is eight bytes of UTF-8 and CRLF, plus a
	// separately written NUL. A one-byte text must also survive intact.
	c := &Conn{}
	for _, tc := range []struct{ raw, want string }{
		{"\x00\x00\x00\x08中\r\n文\x00", "中\n文"},
		{"\x00\x00\x00\x01x\x00", "x"},
	} {
		data := pixelChunks(t, []byte(tc.raw))[0]
		event, err := c.clipMessage(flags, data)
		if err != nil || event != (ClipboardEvent{Text: tc.want}) {
			t.Fatalf("unexpected WayVNC clipboard: %v, %v", event, err)
		}
	}
	for _, tc := range []struct {
		flags uint32
		data  []byte
	}{
		{flags, pixelChunks(t, []byte{0, 0, 0, 1, 'x'})[0]},
		{flags, pixelChunks(t, []byte{0, 0, 0, 1, 'x', 'y'})[0]},
		{flags, pixelChunks(t, []byte{0, 0, 0, 1, 'x', 0, 0})[0]},
		{flags, pixelChunks(t, []byte{0, 0, 0, 1, 0xff, 0})[0]},
		{flags, pixelChunks(t, []byte{0, 0, 0, 1, 'x', 0}, nil)[0]},
		{flags | 2, pixelChunks(t, []byte{0, 0, 0, 1, 'x', 0})[0]},
	} {
		if _, err := c.clipMessage(tc.flags, tc.data); !errors.Is(err, ErrProtocol) {
			t.Fatalf("accepted invalid clipboard, flags %#x: %v", tc.flags, err)
		}
	}
}

func TestClipboardFlushLimit(t *testing.T) {
	// Even data after a valid text field counts towards the inflated limit.
	raw := make([]byte, maxText+5)
	raw[3] = 1
	if _, err := unpackText(clipProvide|clipText, pixelChunks(t, raw, nil)[0]); !errors.Is(err, ErrProtocol) {
		t.Fatalf("excess decompressed clipboard data: %v", err)
	}
}
