package rfb

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestClipboardReplyOrderAndSnapshot(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	p := testpeer.New(t, server)
	c := &Conn{nc: client}
	failed := make(chan error, 1)
	writer := c.ClipboardWriter(t.Context(), func(err error) { failed <- err })
	// Queue the replies first. Reading the clipboard when writing would
	// return the newer text twice and announce it for the intervening Peek.
	for _, text := range []string{"first\n中文", "", "second"} {
		c.clip.text = text
		flags := uint32(clipRequest | clipText)
		if text == "" {
			flags = clipPeek
		}
		if _, err := c.clipMessage(flags, nil); err != nil {
			t.Fatal(err)
		}
	}
	go writer()
	wantText := func(want string) {
		t.Helper()
		p.Want([]byte{6, 0, 0, 0})
		n := -int32(binary.BigEndian.Uint32(p.ReadN(4)))
		p.Want([]byte{16, 0, 0, 1})
		got, err := unpackText(p.ReadN(int(n) - 4))
		if err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
	wantText("first\n中文")
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 0})
	wantText("second")

	server.Close()
	if _, err := c.clipMessage(clipNotify|clipText, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-failed:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("missing clipboard write error")
	}
}

func TestClipboardReplyBacklog(t *testing.T) {
	c := &Conn{}
	c.ClipboardWriter(t.Context(), func(err error) { t.Error(err) })
	c.clip.text = strings.Repeat("x", 8<<20)
	for range 4 {
		if _, err := c.clipMessage(clipRequest|clipText, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.clipMessage(clipRequest|clipText, nil); err == nil {
		t.Fatal("unbounded text backlog")
	}
	for range cap(c.clip.replies) - len(c.clip.replies) {
		if _, err := c.clipMessage(clipNotify|clipText, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.clipMessage(clipNotify|clipText, nil); err == nil {
		t.Fatal("unbounded reply count")
	}
}
