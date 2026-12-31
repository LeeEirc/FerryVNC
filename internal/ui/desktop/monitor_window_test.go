package desktop

import (
	"image"
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The native Windows and Linux test hosts create child windows only
// when the test starts a desktop app with a main window.
func monitorTestApp(t *testing.T, root func(*core.Scope) core.Node) *nsgotest.App {
	t.Helper()
	opts := []nsgotest.Option{nsgotest.Size(1120, 740)}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	}
	return nsgotest.StartApp(t, func(cx *core.Scope) { cx.SetMainView(root) }, opts...)
}

func monitorLogin(t *testing.T, readOnly bool) (*nsgotest.App, testpeer.Peer) {
	t.Helper()
	ln := windowTestListener(t)
	a := monitorTestApp(t, newConnectionRoot)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	a.Type("id:host", host)
	a.Clear("id:port")
	a.Type("id:port", port)
	if readOnly {
		a.Press("id:advanced")
		a.Press("id:view-only")
	}
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	p.SetDeadline(time.Now().Add(30 * time.Second))
	a.WaitFor("id:more-menu", 3*time.Second)
	return a, p
}

// Both surfaces present different parts of one frame. Inspect their actual
// pixels so a second copy of the main canvas cannot pass the test.
func splitMonitor(t *testing.T, a *nsgotest.App) *nsgotest.Surface {
	t.Helper()
	pressDesktopAction(a, "monitors")
	a.WaitFor("id:monitor-split", 2*time.Second)
	a.Press("id:monitor-split")
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 2 })
	win := a.Surface("index:1")
	win.WaitFor("id:monitor-desktop", 2*time.Second)
	return win
}

func screenPixel(canvas *nsgotest.View, size image.Point, red, blue byte) bool {
	if len(canvas.Children) != 1 {
		return false
	}
	img := canvas.Children[0].Image.Source.Pixels
	if img == nil || img.Bounds().Size() != size {
		return false
	}
	r, _, b, _ := img.At(size.X/2, size.Y/2).RGBA()
	return near(r, red) && near(b, blue)
}

func near(value uint32, want byte) bool {
	d := int(value>>8) - int(want)
	return d >= -5 && d <= 5
}

func TestIndependentMonitorFirstFrame(t *testing.T) {
	a, p := monitorLogin(t, false)
	sendLayout(p, 0, 0, 4, 2, 7, 0)
	second := splitMonitor(t, a)
	// The layout allocates a correctly sized canvas before any pixels arrive.
	a.WaitUntil(3*time.Second, func() bool {
		return screenPixel(second.Find("id:canvas"), image.Pt(2, 2), 0, 0)
	})
	a.WaitFor("id:first-frame", 3*time.Second)
	size := second.Find("id:canvas").Frame.Size
	pos := core.Point{X: size.Width/2 - 15, Y: size.Height/2 - 15}
	clickAndType := func() {
		second.MouseDownAt("id:canvas", pos, core.MouseButtonLeft)
		second.MouseUpAt("id:canvas", pos, core.MouseButtonLeft)
		second.KeyDown("b")
		second.KeyUp("b")
	}
	clickAndType()
	// The next update request must not be preceded by any input.
	p.Send([]byte{0, 0, 0, 1, 0, 3, 0, 1, 0, 1, 0, 1, 0, 0, 0, 0, 90, 0, 0, 0})
	p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 4, 0, 2})
	a.WaitForGone("id:first-frame", 3*time.Second)
	a.WaitUntil(3*time.Second, func() bool {
		return screenPixel(second.Find("id:canvas"), image.Pt(2, 2), 0, 90)
	})
	clickAndType()
	p.Want([]byte{5, 1, 0, 2, 0, 0, 5, 0, 0, 2, 0, 0})
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'b', 4, 0, 0, 0, 0, 0, 0, 'b'})
}

func TestIndependentMonitorWindows(t *testing.T) {
	a, p := monitorLogin(t, false)
	sendLayout(p, 0, 0, 4, 2, 7, 0)
	paint := func(left, right byte) {
		row := []byte{left, 0, 0, 0, left, 0, 0, 0, right, 0, 0, 0, right, 0, 0, 0}
		p.Send(append([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 0, 0, 0, 0}, append(row, row...)...))
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 4, 0, 2})
	}
	paint(15, 90)
	waitForCanvas(a, 3*time.Second)
	second := splitMonitor(t, a)
	check := func(left, right byte) {
		t.Helper()
		a.WaitUntil(3*time.Second, func() bool {
			return screenPixel(a.Find("id:canvas"), image.Pt(2, 2), 0, left) && screenPixel(second.Find("id:canvas"), image.Pt(2, 2), 0, right)
		})
	}
	check(15, 90)
	paint(40, 145)
	check(40, 145)
	size := second.Find("id:canvas").Frame.Size
	pos := core.Point{X: size.Width/2 - 15, Y: size.Height/2 - 15}
	second.MouseDownAt("id:canvas", pos, core.MouseButtonLeft)
	second.MouseUpAt("id:canvas", pos, core.MouseButtonLeft)
	p.Want([]byte{5, 1, 0, 2, 0, 0, 5, 0, 0, 2, 0, 0})
	// The secondary canvas retains keyboard focus when switching back
	// to its window. No further click should be needed to resume typing.
	a.Surface("index:0").FocusWindow()
	second.FocusWindow()
	second.KeyDown("b")
	second.KeyUp("b")
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'b', 4, 0, 0, 0, 0, 0, 0, 'b'})
	sendLayout(p, 2, 0, 4, 2, 0, 7)
	check(145, 40)
	second.MouseDownAt("id:canvas", pos, core.MouseButtonLeft)
	second.MouseUpAt("id:canvas", pos, core.MouseButtonLeft)
	p.Want([]byte{5, 1, 0, 0, 0, 0, 5, 0, 0, 0, 0, 0})
	second.Close()
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 1 && screenPixel(a.Find("id:canvas"), image.Pt(4, 2), 0, 145) })
	paint(22, 108)
	second = splitMonitor(t, a)
	check(22, 108)
	sendLayout(p, 0, 0, 4, 2, 0)
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 1 && screenPixel(a.Find("id:canvas"), image.Pt(4, 2), 0, 108) })
}

func TestIndependentMonitorMerge(t *testing.T) {
	a, p := monitorLogin(t, true)
	sendLayout(p, 0, 0, 6, 2, 3, 5, 0)
	paint := func() {
		var row []byte
		for _, blue := range []byte{20, 80, 155} {
			row = append(row, blue, 0, 0, 0, blue, 0, 0, 0)
		}
		p.Send(append([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 6, 0, 2, 0, 0, 0, 0}, append(row, row...)...))
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 6, 0, 2})
	}
	paint()
	waitForCanvas(a, 3*time.Second)
	detach := func(id string, count int) {
		t.Helper()
		pressDesktopAction(a, "monitors")
		a.WaitFor("id:monitor-open-"+id, 2*time.Second)
		a.Press("id:monitor-open-" + id)
		a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == count })
	}
	detach("2", 2)
	detach("3", 3)
	second, third := a.Surface("index:1"), a.Surface("index:2")
	a.WaitUntil(3*time.Second, func() bool {
		return screenPixel(a.Find("id:canvas"), image.Pt(2, 2), 0, 20) &&
			screenPixel(second.Find("id:canvas"), image.Pt(2, 2), 0, 80) &&
			screenPixel(third.Find("id:canvas"), image.Pt(2, 2), 0, 155)
	})
	third.MouseDown("id:canvas", core.MouseButtonLeft)
	third.MouseUp("id:canvas", core.MouseButtonLeft)
	paint() // No input on a view-only connection, just the next update request.
	pressDesktopAction(a, "monitors")
	a.WaitFor("id:monitor-merge", 2*time.Second)
	if a.Exists("id:monitor-open-1") {
		t.Fatal("last screen cannot be detached from the main window")
	}
	a.Press("id:monitor-merge")
	merged := func() bool {
		return len(a.Surfaces()) == 1 && screenPixel(a.Find("id:canvas"), image.Pt(6, 2), 0, 80)
	}
	a.WaitUntil(3*time.Second, merged)
	detach("2", 2)
	sendLayout(p, 2, 0, 6, 2, 5, 0)
	a.WaitUntil(3*time.Second, merged)
	splitMonitor(t, a)
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 1 })
}

func TestMonitorWindowClipboard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated clipboard and clock")
	}
	a, ln := windowTestCenter(t)
	first, p := openClipboardWindow(t, a, ln, "a", "工作室")
	sendLayout(p, 0, 0, 2, 2, 3, 5)
	desktopFrame(p)
	first.WaitForGone("id:first-frame", 3*time.Second)
	first.Press("id:more-menu")
	first.Press("id:auto-clipboard")
	a.Advance(time.Second)
	first.Press("id:more-menu")
	first.Press("id:monitors")
	first.Press("id:monitor-split")
	child := a.Surface("index:2")
	child.WaitFor("id:monitor-desktop", time.Second)
	child.FocusWindow()
	a.SetWindowEnvironment("工作室", func(env *core.Environment) { env.Minimized = true })
	a.Advance(time.Second)
	clipboardText(p, "from secondary")
	a.Advance(time.Second)
	if a.Clipboard != "from secondary" {
		t.Fatal("focused monitor did not share the session clipboard")
	}
	second, _ := openClipboardWindow(t, a, ln, "b", "测试机")
	second.Press("id:more-menu")
	second.Press("id:auto-clipboard")
	second.WaitFor("text:"+clipboardWindowHint, time.Second)
}
