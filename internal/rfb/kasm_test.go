package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

func TestKasmPointer(t *testing.T) {
	for _, tc := range []struct {
		mask   byte
		dx, dy int
	}{{1, 0, 0}, {1 | 8, 0, -100}, {1 | 16, 0, 100}, {1 | 32, -100, 0}, {1 | 64, 100, 0}} {
		got := kasmPointer(520, 42, tc.mask)
		want := []byte{5, 0, 1, 2, 8, 0, 42, byte(tc.dx >> 8), byte(tc.dx), byte(tc.dy >> 8), byte(tc.dy)}
		if !bytes.Equal(got, want) {
			t.Fatalf("buttons %d: %x", tc.mask, got)
		}
	}
}

func TestKasmStreamExtensions(t *testing.T) {
	// Membership notifications can bracket the same clipboard update.
	var b []byte
	for _, kind := range []byte{253, 254} {
		b = append(b, kind, 0, 0, 0, 4, 'd', 'e', 'm', 'o')
	}
	b = append(b, msgKasmClipboard, 1)
	b = append(b, kasmClipItem("text/plain", "你好")...)
	b = append(b, 2)
	c := &Conn{r: bufio.NewReader(bytes.NewReader(b))}
	if _, err := c.Receive(); !errors.Is(err, ErrProtocol) {
		t.Fatal("accepted Kasm message on ordinary RFB", err)
	}
	c = &Conn{negotiated: Negotiation{KasmVNC: true}, r: bufio.NewReader(bytes.NewReader(b))}
	if e, err := c.Receive(); err != nil || e != (ClipboardEvent{Text: "你好"}) {
		t.Fatal(e, err)
	}
	if e, err := c.Receive(); err != nil || e != (BellEvent{}) {
		t.Fatal(e, err)
	}
}

func TestKasmQualitySelection(t *testing.T) {
	for _, tc := range []struct {
		kasm bool
		jpeg int
		want int32
	}{
		{true, -1, encodingQOI}, {true, 8, encodingWebP}, {false, 8, -1063131698},
	} {
		c := &Conn{negotiated: Negotiation{KasmVNC: tc.kasm}}
		b := c.appendEncodings(nil, EncodingQuality{JPEG: tc.jpeg}, true)
		var extensions []int32
		for off := 4; off < len(b); off += 4 {
			code := int32(binary.BigEndian.Uint32(b[off:]))
			switch code {
			case encodingQOI, encodingWebP, -1063131698, -131070:
				extensions = append(extensions, code)
			}
		}
		want := []int32{tc.want}
		if !tc.kasm {
			want = append(want, -131070)
		}
		if !slices.Equal(extensions, want) {
			t.Fatalf("got extensions %v for %+v", extensions, tc)
		}
	}
}

func TestKasmTightUpdate(t *testing.T) {
	payload := kasmQOITile(1, 1, 0xfe, 0x11, 0x22, 0x33)
	packet := append([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 7, tightQOI << 4, byte(len(payload))}, payload...)
	for _, kasm := range []bool{false, true} {
		c := &Conn{negotiated: Negotiation{KasmVNC: kasm}, queueUpdate: func(bool) {}}
		c.decoder.kasm = kasm
		c.input.Reader = bytes.NewReader(packet)
		c.r = bufio.NewReader(&c.input)
		if err := c.resize(1, 1, nil); err != nil {
			t.Fatal(err)
		}
		_, err := c.Receive()
		if !kasm {
			if !errors.Is(err, ErrProtocol) {
				t.Fatal("accepted QOI outside of KasmVNC", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(c.frame, []byte{0x33, 0x22, 0x11, 0}) {
			t.Fatalf("BGRX %x", c.frame)
		}
		if primary, _ := c.FrameStats().Encodings(); primary != "Tight QOI" {
			t.Fatal(primary)
		}
	}
}
