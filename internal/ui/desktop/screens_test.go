package desktop

import (
	"encoding/binary"
	"image"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// An ExtendedDesktopSize update can arrive without any pixel changes.
func sendLayout(p testpeer.Peer, reason, status byte, width, height int, ids ...byte) {
	b := []byte{0, 0, 0, 1, 0, reason, 0, status}
	pair := func(x, y int) {
		b = binary.BigEndian.AppendUint16(b, uint16(x))
		b = binary.BigEndian.AppendUint16(b, uint16(y))
	}
	pair(width, height)
	b = append(b, 255, 255, 254, 204, byte(len(ids)), 0, 0, 0)
	for i, id := range ids {
		b = append(b, 0, 0, 0, id)
		pair(i*width/len(ids), 0)
		pair(width/len(ids), height)
		b = append(b, 0, 0, 0, 1)
	}
	p.Send(b)
	p.ReadN(10)
}

func TestReconnectDisplayPreferences(t *testing.T) {
	const timeout = 3 * time.Second
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:advanced")
	a.Press("id:connect")
	connect := func(ids ...byte) testpeer.Peer {
		t.Helper()
		p := testpeer.Accept(t, ln, 6)
		// Layout can arrive after the desktop is mounted. Screen ID 0 is valid.
		a.WaitFor("id:first-frame", timeout)
		sendLayout(p, 0, 0, 4, 2, ids...)
		p.Send(append([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 0, 0, 0, 0}, make([]byte, 32)...))
		p.ReadN(10)
		a.WaitForGone("id:first-frame", timeout)
		return p
	}
	first := connect(7, 0)
	pressDesktopAction(a, "zoom")
	pressDesktopAction(a, "monitors")
	a.Press("id:monitor-2")
	first.Want([]byte{3, 0, 0, 2, 0, 0, 0, 2, 0, 2})
	first.Close()
	a.WaitFor("id:connection-stage", timeout)
	second := connect(0, 7)
	a.Press("id:more-menu")
	if !a.Exists("text:适应窗口") {
		t.Error("automatic reconnect lost original scale")
	}
	a.Press("id:monitors")
	if !a.Find("id:monitor-1").Props.Checked {
		t.Error("automatic reconnect did not follow the selected screen ID")
	}
	a.Press("id:monitor-1")
	second.Close()
	a.WaitFor("id:connection-stage", timeout)
	connect(7, 8)
	pressDesktopAction(a, "monitors")
	if !a.Find("id:monitor-all").Props.Checked {
		t.Fatal("missing screen should fall back to the entire desktop")
	}
	a.Press("id:monitor-2")
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", timeout)
	a.Press("id:connect")
	connect(7, 8)
	a.Press("id:more-menu")
	if !a.Exists("text:原始比例") {
		t.Fatal("new login inherited original scale")
	}
	a.Press("id:monitors")
	if !a.Find("id:monitor-all").Props.Checked {
		t.Fatal("new login inherited a screen selection")
	}
}

func TestMonitorSwitch(t *testing.T) {
	a, p := mockDesktop(t)
	if nsgotest.Target() != "" {
		p.SetDeadline(time.Now().Add(15 * time.Second))
	}
	sendLayout(p, 0, 0, 4, 2, 7, 0)
	// Each half of the desktop has a distinct blue component.
	row := []byte{10, 0, 0, 0, 10, 0, 0, 0, 90, 0, 0, 0, 90, 0, 0, 0}
	p.Send(append([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 0, 0, 0, 0}, append(row, row...)...))
	p.ReadN(10)
	waitFor := func(width int, blue byte) {
		t.Helper()
		a.WaitUntil(2*time.Second, func() bool {
			tiles := a.Find("id:canvas").Children
			if len(tiles) != 1 {
				return false
			}
			img := tiles[0].Image.Source.Pixels
			if img == nil || img.Bounds().Size() != image.Pt(width, 2) {
				return false
			}
			_, _, b, _ := img.At(0, 0).RGBA()
			return byte(b>>8) == blue
		})
	}
	waitFor(4, 10)
	pressDesktopAction(a, "monitors")
	if !a.Find("id:monitor-all").Props.Checked || a.Exists("id:follow-window") {
		t.Fatal("multi-screen desktop should show all monitors and preserve the layout")
	}
	a.Press("id:monitor-2")
	p.Want([]byte{3, 0, 0, 2, 0, 0, 0, 2, 0, 2})
	waitFor(2, 90)
	size := a.Find("id:canvas").Frame.Size
	point := core.Point{X: size.Width/2 - 20, Y: size.Height/2 - 20}
	a.MouseDownAt("id:canvas", point, core.MouseButtonLeft)
	a.MouseUpAt("id:canvas", point, core.MouseButtonLeft)
	p.Want([]byte{5, 1, 0, 2, 0, 0, 5, 0, 0, 2, 0, 0})
	// The same ID is now on the left. Only the layout changed.
	sendLayout(p, 2, 0, 4, 2, 0, 7)
	waitFor(2, 10)
	pressDesktopAction(a, "monitors")
	if !a.Find("id:monitor-1").Props.Checked {
		t.Fatal("selection did not follow screen ID 0")
	}
	a.Press("id:monitor-all")
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 2})
	waitFor(4, 10)
	pressDesktopAction(a, "monitors")
	a.Press("id:monitor-2")
	p.Want([]byte{3, 0, 0, 2, 0, 0, 0, 2, 0, 2})
	waitFor(2, 90)
	sendLayout(p, 0, 0, 4, 2, 0)
	waitFor(4, 10)
	a.Press("id:more-menu")
	if a.Exists("id:monitors") || a.Find("id:follow-window").Props.Checked {
		t.Fatal("removing a monitor must restore the whole desktop without changing remote resolution")
	}
}

func TestFollowWindow(t *testing.T) {
	a, p := mockDesktop(t)
	if nsgotest.Target() != "" {
		p.SetDeadline(time.Now().Add(15 * time.Second))
	}
	a.Press("id:more-menu")
	if !a.Find("id:follow-window").Props.Disabled {
		t.Fatal("resize must wait for ExtendedDesktopSize")
	}
	sendLayout(p, 0, 0, 2, 2, 42)
	a.WaitUntil(time.Second, func() bool { return !a.Find("id:follow-window").Props.Disabled })
	if a.Find("id:follow-window").Props.Checked {
		t.Fatal("resize must be opt-in")
	}
	a.Press("id:follow-window")
	a.Resize(700, 500)
	a.Advance(resizeDelay / 2)
	a.Resize(866, 560)
	a.Advance(resizeDelay + time.Millisecond)
	area := a.Find("id:viewport-y").Frame.Size
	w, h := int(area.Width+.5), int(area.Height+.5)
	request := func(w, h int) {
		t.Helper()
		x, y := byte(w>>8), byte(h>>8)
		p.Want([]byte{251, 0, x, byte(w), y, byte(h), 1, 0, 0, 0, 0, 42, 0, 0, 0, 0, x, byte(w), y, byte(h), 0, 0, 0, 1})
	}
	request(w, h)
	// Do not issue a second request until the first one is answered.
	a.Resize(920, 560)
	a.Advance(2 * resizeDelay)
	sendLayout(p, 1, 0, w, h, 42)
	a.Press("id:session-info")
	a.WaitUntil(2*time.Second, func() bool { return strings.HasPrefix(a.Find("id:dimensions").Text, "866 ×") })
	a.Press("id:session-info")
	a.Advance(resizeDelay + time.Millisecond)
	request(920, h)
	// A rejection for the old window must not disable a fresh opt-in.
	pressDesktopAction(a, "follow-window")
	a.Resize(950, 560)
	pressDesktopAction(a, "follow-window")
	sendLayout(p, 1, 3, 0, 0)
	// The native test clock also needs an explicit step for the debounce.
	a.Advance(2 * resizeDelay)
	var b [24]byte
	read := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(p, b[:])
		read <- err
	}()
	a.WaitUntil(2*time.Second, func() bool { return len(read) > 0 })
	if err := <-read; err != nil || b[0] != 251 || binary.BigEndian.Uint16(b[2:]) != 950 {
		t.Fatalf("missing new resize request: %x, %v", b, err)
	}
	sendLayout(p, 1, 1, 0, 0)
	a.WaitFor("id:feedback", time.Second)
	if !strings.Contains(a.Find("id:feedback").Text, "不允许") {
		t.Fatal("missing resize rejection message")
	}
	a.Press("id:more-menu")
	if a.Find("id:follow-window").Props.Checked {
		t.Fatal("server denied resize, automatic retries must stop")
	}
	a.Press("id:refresh-screen")
	p.Want([]byte{3, 0, 0, 0, 0, 0, byte(w >> 8), byte(w), byte(h >> 8), byte(h)})
}
