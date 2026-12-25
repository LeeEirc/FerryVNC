package main

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestOriginalScrollAndFit(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspect the simulated scroll offsets")
	}
	a, p := mockDesktop(t)
	// Resize to 3840 × 2160 before switching to original scale.
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 15, 0, 8, 112, 255, 255, 255, 33})
	p.ReadN(10)
	a.WaitUntil(3*time.Second, func() bool { return strings.Contains(a.Find("id:dimensions").Text, "3840") })
	a.Press("id:zoom")
	x, y := a.Find("id:viewport-x"), a.Find("id:viewport-y")
	a.TouchpadScroll("id:canvas", core.Point{}, core.Point{X: -150, Y: -50}, core.Point{X: -10, Y: -20})
	a.Wheel("id:canvas", core.Point{Y: -99}, core.Modifiers{})
	if x.Offset.X != 160 || y.Offset.Y != 169 {
		t.Errorf("unfocused viewport offset = (%v, %v)", x.Offset.X, y.Offset.Y)
	}
	// A focused canvas still sends wheel clicks to the server.
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	p.ReadN(12)
	beforeX, beforeY := x.Offset.X, y.Offset.Y
	a.Wheel("id:canvas", core.Point{Y: 99}, core.Modifiers{})
	if b := p.ReadN(12); b[1] != 8 || b[7] != 0 || x.Offset.X != beforeX || y.Offset.Y != beforeY {
		t.Fatalf("focused wheel changed viewport or sent incorrect masks: %x", b)
	}
	a.Press("id:zoom")
	a.WaitUntil(3*time.Second, func() bool {
		tiles := a.Find("id:canvas").Children
		return tiles[len(tiles)-1].Image.Source.Pixels != nil
	})
	if x.Offset.X != 0 || y.Offset.Y != 0 || x.Content.Width > x.Frame.Size.Width {
		t.Fatalf("fit left a scrollable canvas: width %v/%v, offset (%v, %v)", x.Content.Width, x.Frame.Size.Width, x.Offset.X, y.Offset.Y)
	}
}

func TestPhysicalSpecialKeys(t *testing.T) {
	for code, want := range map[string]uint32{
		"Tab": 0xff09, "CapsLock": 0xffe5, "Insert": 0xff63, "F12": 0xffc9,
		"ArrowLeft": 0xff51, "NumpadDecimal": 0xffae, "Unidentified": 0,
		"ControlRight": 0xffe4, "AltLeft": 0xffe9, "MetaRight": 0xffec,
	} {
		// GTK can leave the logical name empty, notably for Shift+Tab.
		e := core.KeyEvent{Code: code, Modifiers: core.Modifiers{Shift: code == "Tab"}}
		if got := keysym(e); got != want {
			t.Errorf("%s = %#x, want %#x", code, got, want)
		}
	}
	if got := keysym(core.KeyEvent{Code: "KeyY", Key: "z"}); got != 'z' {
		t.Fatal("ignored the keyboard layout")
	}
}

func TestManualClipboardDuringSync(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard")
	}
	a, p := mockDesktop(t)
	p.Send(append([]byte{3, 0, 0, 0, 0, 0, 0, 3}, "old"...))
	desktopFrame(p)
	a.Press("id:auto-clipboard")
	a.Advance(time.Second)
	a.Press("id:receive-text")
	a.Advance(time.Second)
	if a.Clipboard != "old" {
		t.Fatal("missing manual copy")
	}
	a.Clipboard = "new"
	a.ClipboardChangeCount++
	a.Press("id:send-text")
	// The previous manual receive must not have echoed "old".
	p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 3}, "new"...))
	a.Advance(time.Second)
	a.ClipboardChangeCount++ // A real, repeated copy still counts.
	a.Advance(time.Second)
	p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 3}, "new"...))
	// The next poll must not mistake a manual receive for an oversized local copy.
	large := strings.Repeat("x", (32<<10)+1)
	p.Send(append([]byte{3, 0, 0, 0, 0, 0, 128, 1}, large...))
	desktopFrame(p)
	a.Advance(time.Second)
	a.Press("id:receive-text")
	a.Advance(time.Second)
	if a.Clipboard != large || !a.Exists("text:已复制到本机剪贴板") {
		t.Fatal("manual receive lost its text or triggered a send warning")
	}
	a.Press("id:disconnect")
	if _, err := p.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("extra clipboard bytes or no disconnect: %v", err)
	}
}
