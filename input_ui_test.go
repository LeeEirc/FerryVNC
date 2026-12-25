package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDesktopClipboardAndBlur(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard")
	}
	a, p := mockDesktop(t)
	// A framebuffer request confirms the reader handled all preceding messages.
	frame := func() {
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 1, 2, 3, 0})
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	}
	frame()
	a.WaitUntil(3*time.Second, func() bool { return strings.Contains(a.Find("id:dimensions").Text, "2 × 2") })
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	p.ReadN(12) // left down/up
	a.KeyDown("a")
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})

	const mixed = "你好 FerryVNC"
	a.Clipboard = mixed
	a.Press("id:send-text")
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'a'}) // toolbar releases the key before physical key-up
	a.KeyUp("a")
	a.WaitFor("text:当前只能发送 Latin-1，未发送剪贴板", time.Second)
	a.Clipboard = "hello"
	a.Press("id:send-text")
	// No duplicate key-up or lossy clipboard message before this one.
	p.Want([]byte{6, 0, 0, 0, 0, 0, 0, 5, 'h', 'e', 'l', 'l', 'o'})

	// Negotiate UTF-8, request the viewer's text and echo its Provide packet.
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 27, 0, 0, 1, 0, 16, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	a.Clipboard = mixed
	a.Press("id:send-text")
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 252, 2, 0, 0, 1})
	h := p.ReadN(8)
	n := -int32(binary.BigEndian.Uint32(h[4:]))
	if h[0] != 6 || n < 4 || n > 1024 {
		t.Fatalf("unexpected clipboard header %x", h)
	}
	h[0] = 3
	a.Clipboard = "local"
	p.Send(append(h, p.ReadN(int(n))...))
	frame()
	if a.Clipboard != "local" {
		t.Fatal("changed local clipboard without a click")
	}
	a.Press("id:receive-text")
	if a.Clipboard != mixed {
		t.Fatalf("clipboard %q", a.Clipboard)
	}
}
