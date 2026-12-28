package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func kasmClipItem(mime, value string) []byte {
	b := append([]byte{0x12, 0x34, 0x56, 0x78, byte(len(mime))}, mime...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(value)))
	return append(b, value...)
}

func TestKasmClipboardReceive(t *testing.T) {
	plain := kasmClipItem("text/plain", "second")
	image := kasmClipItem("image/png", "\x89PNG")
	unicode := kasmClipItem(`Text/Plain; charset="UTF-8"`, "中文\nabc\x00")
	for _, tc := range []struct {
		name  string
		items [][]byte
		want  Event
	}{
		{"mixed", [][]byte{image, unicode, plain, image}, ClipboardEvent{Text: "中文\nabc"}},
		{"image", [][]byte{image, kasmClipItem("text/html", "<p>hidden</p>")}, nil},
		{"invalid", [][]byte{kasmClipItem("text/plain", "\xff"), kasmClipItem("text/plain; charset=latin1", "abcd")}, nil},
		{"empty", [][]byte{kasmClipItem("text/plain", "")}, ClipboardEvent{}},
		{"none", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := []byte{byte(len(tc.items))}
			for _, item := range tc.items {
				msg = append(msg, item...)
			}
			c := &Conn{r: bufio.NewReaderSize(bytes.NewReader(append(msg, 2)), 16)}
			if got, err := c.readKasmClipboard(); err != nil || got != tc.want {
				t.Fatalf("got %#v, %v, want %#v", got, err, tc.want)
			}
			if got, err := c.Receive(); err != nil || got != (BellEvent{}) {
				t.Fatalf("next message: %#v, %v", got, err)
			}
		})
	}
}

func TestKasmClipboardBounds(t *testing.T) {
	msg := append([]byte{2}, kasmClipItem("text/plain", "ok")...)
	msg = append(msg, kasmClipItem("image/png", "abc")...)
	for i := range msg {
		c := &Conn{r: bufio.NewReader(bytes.NewReader(msg[:i]))}
		if ev, err := c.readKasmClipboard(); err == nil || ev != nil {
			t.Fatalf("accepted truncated clipboard at %d", i)
		}
	}
	// A second MIME type must share the budget, even if it is ignored.
	for _, n := range []uint32{maxText, ^uint32(0)} {
		binary.BigEndian.PutUint32(msg[len(msg)-7:], n)
		c := &Conn{r: bufio.NewReader(bytes.NewReader(msg))}
		if ev, err := c.readKasmClipboard(); !errors.Is(err, ErrProtocol) || ev != nil {
			t.Fatalf("accepted oversized clipboard: %#v, %v", ev, err)
		}
	}
}

func TestKasmClipboardSend(t *testing.T) {
	for _, text := range []string{"\xff", strings.Repeat("x", maxText+1)} {
		if err := (&Conn{}).sendKasmClipboard(text); !errors.Is(err, ErrClipboardUnsupported) {
			t.Fatalf("invalid text: %v", err)
		}
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetReadDeadline(time.Now().Add(3 * time.Second))
	c := &Conn{nc: client, negotiated: Negotiation{KasmVNC: true}}
	done := make(chan error, 1)
	go func() { done <- c.SetClipboard("中\n") }()
	// One type, no operation ID, byte length and no terminating NUL.
	want := []byte("\xb4\x01\x0atext/plain\x00\x00\x00\x04中\n")
	got := make([]byte, len(want))
	if _, err := io.ReadFull(server, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("message %x, %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
