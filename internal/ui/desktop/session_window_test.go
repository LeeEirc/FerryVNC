package desktop

import (
	"bytes"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func windowTestCenter(t *testing.T) (*nsgotest.App, net.Listener) {
	return namedWindowTestCenter(t, "工作室")
}

func desktopTestCenter(t *testing.T, profiles []app.Profile) *nsgotest.App {
	t.Helper()
	opts := []nsgotest.Option{nsgotest.Size(1120, 740)}
	switch nsgotest.Target() {
	case "":
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	case "macos", "windows", "linux":
	default:
		t.Skip("requires desktop windows")
	}
	return nsgotest.StartApp(t, func(cx *core.Scope) {
		cx.SetMainView(func(cx *core.Scope) core.Node {
			// StartApp has no nsgo.WindowTitleBar option.
			desktop.SetTitleBar(cx, desktop.TitleBarHidden, CenterTitleHeight)
			c := newDeviceCenter(cx, profiles, nil)
			c.save = func([]app.Profile) error { return nil }
			c.saveView = func(bool) error { return nil }
			return c.view()
		})
	}, opts...)
}

func namedWindowTestCenter(t *testing.T, name string) (*nsgotest.App, net.Listener) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ln.SetDeadline(time.Now().Add(15 * time.Second))
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	// Two saved devices can use the same endpoint. Their windows belong
	// to the device IDs, independently of how either desktop identifies itself.
	profiles := []app.Profile{
		{ID: "a", Name: name, Host: host, Port: port, Files: true},
		{ID: "b", Name: "测试机", Host: host, Port: port},
	}
	return desktopTestCenter(t, profiles), ln
}

func TestSessionTitleBar(t *testing.T) {
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	p.SetDeadline(time.Now().Add(30 * time.Second))
	w := a.Surface("title:工作室")
	w.WaitFor("id:more-menu", 4*time.Second)
	title := w.Find("id:session-titlebar").Bounds()
	view := w.Find("id:viewport-y").Bounds()
	size := w.Find("id:session-desktop").Frame.Size
	if title.Origin.Y != 0 || title.Size.Width != size.Width || title.Size.Height < sessionTitleHeight ||
		view.Origin.Y != title.Size.Height || view.Size.Height+title.Size.Height != size.Height || w.Exists("id:session-toolbar") {
		t.Fatalf("expected one title above the desktop, got title %v, viewport %v, window %v", title, view, size)
	}
	if !w.Exists("id:title-signal") || !w.Exists("id:title-rate") || !w.Exists("id:title-fps") ||
		!w.Exists("id:files") || !w.Exists("id:fullscreen") || w.Find("id:session-name").Text != "工作室" {
		t.Fatal("missing title controls or status")
	}
	sendLayout(p, 0, 0, 1920, 1080, 42)
	w.WaitFor("text:1920 × 1080", 3*time.Second)
	a.Advance(1050 * time.Millisecond)
	if !strings.Contains(w.Find("id:title-rate").Text, "Mbps") {
		t.Fatal("the title should show a measured download rate after the first second")
	}
	if nsgotest.Target() != "" {
		w.Screenshot("session-titlebar")
	}
	w.Press("id:session-info")
	details := w.WaitFor("id:session-details", time.Second).Bounds()
	if details.Origin.X > size.Width/3 || details.Origin.Y < view.Origin.Y || w.Find("id:address").Text != ln.Addr().String() ||
		w.Find("id:viewport-y").Bounds() != view {
		t.Fatalf("expected details under the left side of the title, got %v", details)
	}
	w.Press("id:session-info")
	w.Press("id:more-menu")
	w.Press("id:refresh-screen")
	// Clicking controls in the title must not send remote pointer events.
	p.Want([]byte{3, 0, 0, 0, 0, 0, 7, 128, 4, 56})
	w.Press("id:files")
	p.Request(7)
	if !w.Exists("id:files-backdrop") || w.Find("id:viewport-y").Bounds() != view {
		t.Fatal("opening files from the title should overlay the same viewport")
	}
	p.FT(14, 0, 0, "")
	w.Press("id:files")
}

func TestSessionTitleBarCompact(t *testing.T) {
	name := strings.Repeat("工作室-Desktop-", 6)
	a, ln := namedWindowTestCenter(t, name)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 3)
	w := a.Surface("title:" + name)
	w.WaitFor("id:more-menu", 4*time.Second)
	desktopFrame(p)
	w.WaitFor("text:2 × 2", 3*time.Second)
	w.Resize(500, 360)
	check := func(insets core.Edges) {
		t.Helper()
		info, more := w.Find("id:session-info").Bounds(), w.Find("id:more-menu").Bounds()
		width := w.Find("id:session-titlebar").Frame.Size.Width
		label := w.Find("id:session-name").Bounds()
		if info.Origin.X < insets.Left || more.Origin.X+more.Size.Width > width-insets.Right ||
			w.Find("id:files").Bounds().Origin.X-info.Origin.X-info.Size.Width < 44 ||
			label.Size.Width <= 0 || label.Size.Height > sessionTitleHeight || label.Origin.X+label.Size.Width > w.Find("id:title-signal").Bounds().Origin.X ||
			w.Find("id:viewport-y").Bounds().Origin.Y < insets.Top ||
			w.Exists("id:title-resolution") || w.Exists("id:title-fps") || !w.Exists("id:title-signal") {
			t.Fatalf("compact title with insets %v: name %v, info %v, more %v", insets, label, info, more)
		}
	}
	if nsgotest.Target() != "" {
		w.WaitUntil(3*time.Second, func() bool { return w.Find("id:session-titlebar").Frame.Size.Width < 550 })
		check(core.Edges{})
		w.Screenshot("session-titlebar-compact")
		return
	}
	opts := a.Opened[len(a.Opened)-1]
	if opts.TitleBar != core.TitleBarHidden || opts.TitleBarHeight != sessionTitleHeight ||
		w.Find("id:session-titlebar").Props.WindowDrag != core.WindowDragOn || w.Find("id:session-info").Props.WindowDrag != core.WindowDragOff {
		t.Fatal("expected a draggable custom title with interactive controls")
	}
	for _, insets := range []core.Edges{{Left: 78, Top: 38}, {Right: 138, Top: 38}, {Left: 40, Right: 72, Top: 42}} {
		a.SetWindowEnvironment(name, func(e *core.Environment) { e.TitleBar = insets })
		check(insets)
		if w.Exists("id:title-rate") {
			t.Fatal("expected the rate to collapse after the other readings")
		}
	}
	w.Resize(1120, 740)
	if w.Find("id:title-resolution").Text != "2 × 2" {
		t.Fatal("title did not restore selected dimensions")
	}
}

func TestFloatingToolbar(t *testing.T) {
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 3)
	p.SetDeadline(time.Now().Add(30 * time.Second)) // Native screenshots and popups take several seconds.
	w := a.Surface("title:工作室")
	w.WaitFor("id:fullscreen", 4*time.Second)
	canvasID := w.Find("id:canvas").ID
	w.Press("id:fullscreen")
	if nsgotest.Target() == "" {
		a.SetWindowEnvironment("工作室", func(e *core.Environment) { e.FullScreen = true })
	}
	w.WaitUntil(5*time.Second, func() bool { return !w.Exists("id:session-titlebar") })
	size := w.Find("id:session-desktop").Frame.Size
	viewport := w.Find("id:viewport-y").Frame
	if w.Exists("id:session-toolbar") || viewport.Origin.Y != 0 || viewport.Size != size {
		t.Fatalf("the hidden toolbar reserved space: desktop %v, viewport %v", size, viewport)
	}
	top := core.Point{X: size.Width / 2, Y: 4}
	w.HoverAt("id:session-desktop", top)
	w.Hover("id:canvas")
	a.Advance(toolbarRevealDelay + time.Millisecond)
	if w.Exists("id:session-toolbar") {
		t.Fatal("crossing the top edge revealed the toolbar")
	}
	if nsgotest.Target() != "" {
		w.Screenshot("toolbar-hidden")
	}
	w.HoverAt("id:session-desktop", top)
	a.Advance(toolbarRevealDelay + 150*time.Millisecond)
	w.WaitFor("id:more-menu", time.Second)
	bar := w.Find("id:session-toolbar").Frame
	center := bar.Origin.X + bar.Size.Width/2
	if center < top.X-1 || center > top.X+1 || bar.Size.Width > 220 || w.Find("id:viewport-y").Frame != viewport {
		t.Fatalf("expected a compact centered toolbar over the same viewport: %v", bar)
	}
	if nsgotest.Target() != "" {
		w.Screenshot("toolbar-visible")
	} else {
		desktopFrame(p)
		w.WaitUntil(time.Second, func() bool { return len(w.Find("id:canvas").Children) > 0 })
		padding := core.Point{X: 2, Y: bar.Size.Height / 2}
		w.MouseDownAt("id:session-toolbar", padding, core.MouseButtonLeft)
		w.MouseUpAt("id:session-toolbar", padding, core.MouseButtonLeft)
	}
	w.Hover("id:session-info")
	a.Advance(toolbarHideDelay + 150*time.Millisecond)
	w.Press("id:session-info")
	w.Hover("id:session-details")
	a.Advance(toolbarHideDelay + 150*time.Millisecond)
	if !w.Exists("id:session-toolbar") || w.Find("id:address").Text != ln.Addr().String() || w.Find("id:viewport-y").Frame != viewport {
		t.Fatal("connection details should stay open without resizing the desktop")
	}
	if nsgotest.Target() != "" {
		w.Screenshot("toolbar-details")
	}
	w.Press("id:session-info")
	w.Press("id:more-menu")
	w.Hover("id:refresh-screen")
	a.Advance(toolbarHideDelay + 150*time.Millisecond)
	w.Press("id:refresh-screen")
	// No pointer events from the toolbar or its popups should precede the refresh.
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	w.Hover("id:canvas")
	a.Advance(toolbarHideDelay + 150*time.Millisecond)
	if w.Exists("id:session-toolbar") || w.Find("id:viewport-y").Frame != viewport {
		t.Fatal("the toolbar should disappear without resizing the canvas")
	}
	if nsgotest.Target() != "" {
		return
	}

	w.HoverAt("id:canvas", top)
	w.MouseDownAt("id:canvas", top, core.MouseButtonLeft)
	a.Advance(time.Second)
	if w.Exists("id:session-toolbar") {
		t.Fatal("a remote mouse press should cancel the pending reveal")
	}
	w.HoverAt("id:canvas", core.Point{X: top.X + 5, Y: 5})
	a.Advance(time.Second)
	if w.Exists("id:session-toolbar") {
		t.Fatal("the toolbar interrupted a remote drag")
	}
	w.MouseUpAt("id:canvas", top, core.MouseButtonLeft)
	for _, mask := range []byte{1, 1, 0} {
		if event := p.ReadN(6); event[0] != 5 || event[1] != mask {
			t.Fatalf("remote drag mask %d: %x", mask, event)
		}
	}
	w.HoverAt("id:session-desktop", top)
	a.Advance(toolbarRevealDelay + 150*time.Millisecond)
	w.Press("id:session-info")
	a.SetWindowEnvironment("工作室", func(e *core.Environment) { e.FullScreen = false })
	if !w.Exists("id:session-titlebar") || w.Exists("id:session-toolbar") || w.Exists("id:session-details") ||
		w.Find("id:canvas").ID != canvasID || !w.Exists("role:button 全屏") {
		t.Fatal("leaving fullscreen should restore the title and preserve the canvas without stale popups")
	}
}

func TestSessionWindows(t *testing.T) {
	a, ln := windowTestCenter(t)
	center := a.Surface("index:0")
	const timeout = 4 * time.Second
	connect := func(id, name string) (*nsgotest.Surface, testpeer.Peer) {
		t.Helper()
		a.Press("id:device-connect-" + id)
		a.Type("id:password", "test")
		a.Press("id:connect")
		peer := testpeer.Accept(t, ln, 3)
		peer.SetDeadline(time.Now().Add(30 * time.Second)) // Allow time for native menu and window transitions.
		w := a.Surface("title:" + name)
		w.WaitFor("id:more-menu", 4*time.Second)
		if w.Find("id:session-name").Text != name || !w.Exists("id:session-info") || a.Exists("id:password") {
			t.Fatal("a separate session window should identify its device in the title bar")
		}
		return w, peer
	}
	windowAction := func(w *nsgotest.Surface, want nsgotest.WindowAction) {
		t.Helper()
		if nsgotest.Target() != "" {
			return
		}
		if commands := w.Window(); len(commands) == 0 || commands[len(commands)-1].Action != want {
			t.Fatalf("expected window action %q, got %v", want, commands)
		}
	}
	refresh := func(w *nsgotest.Surface, peer testpeer.Peer) {
		t.Helper()
		w.WaitFor("id:more-menu", 4*time.Second)
		w.Press("id:more-menu")
		w.Press("id:refresh-screen")
		peer.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	}
	first, p := connect("a", "工作室")
	second, q := connect("b", "测试机")
	refresh(first, p)
	refresh(second, q)
	a.WaitFor("id:device-live-a", timeout)
	a.WaitFor("id:device-live-b", timeout)
	if nsgotest.Target() != "" {
		first.Screenshot("devices-session")
		a.Screenshot("devices-open")
	}
	a.Press("id:devices-recent")
	if !a.Exists("id:device-a") || !a.Exists("id:device-b") {
		t.Fatal("successful sessions missing from recent devices")
	}

	var before int
	if nsgotest.Target() == "" {
		before = len(first.Window())
	}
	a.Press("id:device-connect-a")
	if len(a.Surfaces()) != 3 || nsgotest.Target() == "" && len(first.Window()) <= before || a.Exists("id:password") {
		t.Fatal("opening the first device again should focus its existing window")
	}
	windowAction(first, nsgotest.WindowOrderFront)
	a.Press("id:device-info-a")
	if !a.Find("id:detail-remove").Props.Disabled || a.Find("id:detail-edit").Props.Disabled {
		t.Fatal("an open device should allow editing but prevent removal")
	}
	a.Press("id:close-details")
	if center.Close() {
		t.Fatal("closing the center ended the app during a session")
	}
	windowAction(center, nsgotest.WindowHide)
	first.Press("id:more-menu")
	first.Press("id:show-center")
	windowAction(center, nsgotest.WindowOrderFront)
	center.Close()
	windowAction(center, nsgotest.WindowHide)

	// A native close and an explicit disconnect must release just their
	// own connection. Only the last one should reopen the hidden center.
	first.Close()
	a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 2 })
	if _, err := p.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("first connection remained open after its window closed: %v", err)
	}
	windowAction(center, nsgotest.WindowHide)
	refresh(second, q)
	second.Press("id:more-menu")
	second.Press("id:disconnect")
	a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 1 })
	if _, err := q.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("disconnect left the second connection open: %v", err)
	}
	windowAction(center, nsgotest.WindowOrderFront)
	if !center.Exists("id:device-connect-a") || !center.Exists("id:device-connect-b") || center.Exists("id:error") {
		t.Fatal("device center did not return to the library")
	}
}

func TestSessionWindowFailureKeepsDraft(t *testing.T) {
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Type("id:password", "test")
	a.Press("id:connect")
	// Hold the first handshake until the user has edited the second form.
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a.Surface("title:工作室").WaitFor("id:connecting", time.Second)
	a.Press("id:device-info-b")
	a.Press("id:detail-edit")
	a.Clear("id:name")
	a.Type("id:name", "未保存的草稿")
	conn.Close()
	a.WaitUntil(4*time.Second, func() bool { return len(a.Surfaces()) == 1 })
	if a.Find("id:name").Text != "未保存的草稿" || a.Exists("id:error") || !a.Exists("id:update-favorite") {
		t.Fatal("a failed background session replaced the current draft or its message")
	}
	a.Press("id:cancel-edit")
	if msg := a.Find("id:center-notice").Text; !strings.Contains(msg, "工作室") || !strings.Contains(msg, "连接失败") {
		t.Fatal("the failed session was not identified in the device center")
	}
}

func TestSessionWindowRetryAndCancel(t *testing.T) {
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Type("id:password", "test")
	a.Press("id:connect")
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	a.WaitFor("id:error", 4*time.Second)
	if a.Find("id:password").Text != "" || a.Find("id:name").Text != "工作室" {
		t.Fatal("a failed session should return to its own login without the password")
	}
	a.Press("id:connect")
	conn, err = ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	w := a.Surface("title:工作室")
	w.WaitFor("id:connecting", time.Second)
	w.Press("id:cancel")
	a.WaitUntil(4*time.Second, func() bool { return len(a.Surfaces()) == 1 })
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("cancel did not close connection: %v", err)
	}
	a.Press("id:devices-recent")
	if !a.Exists("id:empty-devices") || a.Exists("id:password") {
		t.Fatal("failed or canceled dials must not enter recent devices")
	}
}

func TestSessionWindowRememberedDevice(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the in-memory credential store")
	}
	a, ln := windowTestCenter(t)
	const timeout = 3 * time.Second
	a.Press("id:device-connect-a")
	a.Press("id:advanced")
	chooseAuth(t, a, "VNC 密码")
	a.Press("id:favorite")
	a.Press("id:remember-password")
	a.Type("id:password", "verified")
	a.Press("id:connect")
	first, initial := passwordLogin(t, ln, true)
	closeSession := func(p testpeer.Peer) {
		t.Helper()
		w := a.Surface("title:工作室")
		w.WaitFor("id:more-menu", 4*time.Second)
		w.Press("id:more-menu")
		w.Press("id:disconnect")
		a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 1 })
		p.Close()
	}
	closeSession(first)
	if len(a.Secrets.Items()) != 1 {
		t.Fatal("successful device login did not store the credential")
	}
	a.Press("id:device-connect-a")
	if a.Exists("id:password") {
		t.Fatal("expected direct login for remembered device")
	}
	second, again := passwordLogin(t, ln, true)
	if !bytes.Equal(initial, again) {
		t.Fatal("remembered device lost its credential")
	}
	closeSession(second)
	a.Press("id:device-more-a")
	a.Press("id:manual-login-a")
	a.Press("id:remember-password")
	a.WaitUntil(timeout, func() bool { return len(a.Secrets.Items()) == 0 })
	a.Press("id:show-favorites")
	a.Press("id:device-connect-a")
	if !a.Exists("id:password") || a.Find("id:password").Text != "" {
		t.Fatal("expected manual login after forgetting a credential")
	}
}
