package desktop

import (
	"encoding/binary"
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
	waitForPeerFrame(a)
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	p.ReadN(12) // left down/up
	a.KeyDown("a")
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})

	const mixed = "你好 FerryVNC"
	a.Clipboard = mixed
	pressDesktopAction(a, "send-text")
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'a'}) // toolbar releases the key before physical key-up
	a.KeyUp("a")
	a.WaitFor("text:当前只能发送 Latin-1，未发送剪贴板", time.Second)
	a.Clipboard = "hello"
	pressDesktopAction(a, "send-text")
	// No duplicate key-up or lossy clipboard message before this one.
	p.Want([]byte{6, 0, 0, 0, 0, 0, 0, 5, 'h', 'e', 'l', 'l', 'o'})

	// Negotiate UTF-8, request the viewer's text and echo its Provide packet.
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 27, 0, 0, 1, 0, 16, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	a.Clipboard = mixed
	pressDesktopAction(a, "send-text")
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
	pressDesktopAction(a, "receive-text")
	if a.Clipboard != mixed {
		t.Fatalf("clipboard %q", a.Clipboard)
	}
}

func TestRefocusWithModifiers(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("assert exact event order in the simulated window")
	}
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	key := func(sym uint32, down byte) {
		t.Helper()
		p.Want(binary.BigEndian.AppendUint32([]byte{4, down, 0, 0}, sym))
	}
	// Ctrl was pressed outside the canvas. Its release goes to the old view.
	a.KeyDown("ctrl")
	mods := core.Modifiers{Control: true}
	a.MouseDownWith("id:canvas", core.MouseButtonLeft, mods)
	a.MouseUpWith("id:canvas", core.MouseButtonLeft, mods)
	key(0xffe3, 1)
	if b := p.ReadN(12); b[0] != 5 || b[1] != 1 || b[6] != 5 || b[7] != 0 {
		t.Fatalf("Ctrl+click: %x", b)
	}
	key(0xffe3, 0)
	a.Key("d")
	a.KeyDown("d")
	a.KeyUp("ctrl")
	a.KeyUp("d")
	key(0xffe3, 1)
	key('d', 1)
	key('d', 0)
	key(0xffe3, 0)
	// The second D release is the first event that sees Ctrl was lifted.
	key(0xffe3, 1)
	key('d', 1)
	key(0xffe3, 0)
	key('d', 0)
	a.Key("d")
	key('d', 1)
	key('d', 0)

	a.Wheel("id:canvas", core.Point{Y: 99}, core.Modifiers{Alt: true, Platform: true})
	key(0xffe9, 1)
	key(0xffeb, 1)
	if b := p.ReadN(12); b[0] != 5 || b[1] != 8 || b[6] != 5 || b[7] != 0 {
		t.Fatalf("modified wheel: %x", b)
	}
	key(0xffe9, 0)
	key(0xffeb, 0)
	// An actual Ctrl press on the canvas must not be supplemented or
	// released until its own key-up, even across multiple shortcuts.
	a.KeyDown("ctrl")
	a.Key("d")
	a.Key("a")
	a.KeyUp("ctrl")
	key(0xffe3, 1)
	key('d', 1)
	key('d', 0)
	key('a', 1)
	key('a', 0)
	key(0xffe3, 0)
	desktopFrame(p)
}

func TestRefocusReleaseBeforeDrop(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("assert exact event order in the simulated window")
	}
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	a.KeyDown("ctrl")
	a.MouseDownWith("id:canvas", core.MouseButtonLeft, core.Modifiers{Control: true})
	a.KeyUp("ctrl")
	// No intervening move to correct the remote modifier before the drop.
	a.MouseUpWith("id:canvas", core.MouseButtonLeft, core.Modifiers{})
	for _, down := range []byte{1, 0} {
		p.Want([]byte{4, down, 0, 0, 0, 0, 0xff, 0xe3})
		if b := p.ReadN(6); b[0] != 5 || b[1] != down {
			t.Fatalf("expected mouse button state %d, got %x", down, b)
		}
	}
	desktopFrame(p)
}

func TestDesktopHorizontalWheel(t *testing.T) {
	if target := nsgotest.Target(); target != "" && target != "macos" {
		t.Skip("assert exact wheel and modifier event order headless and on macOS")
	}
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	p.ReadN(12)
	a.Wheel("id:canvas", core.Point{X: 99, Y: -99}, core.Modifiers{Control: true})
	a.Wheel("id:canvas", core.Point{X: -99}, core.Modifiers{})
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0xff, 0xe3})
	wheel := func(mask byte) {
		t.Helper()
		if b := p.ReadN(12); b[0] != 5 || b[1] != mask || b[6] != 5 || b[7] != 0 {
			t.Fatalf("wheel mask %d and release: %x", mask, b)
		}
	}
	wheel(16)
	wheel(32)
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0xff, 0xe3})
	wheel(64)
	desktopFrame(p)
}
