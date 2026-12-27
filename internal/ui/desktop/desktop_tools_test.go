package desktop

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func pressDesktopAction(a *nsgotest.App, id string) {
	a.Press("id:more-menu")
	a.Press("id:" + id)
}

func desktopFrame(p testpeer.Peer) {
	desktopFrameAtSize(p, 2, 2)
}

func desktopFrameAtSize(p testpeer.Peer, w, h uint16) {
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 1, 2, 3, 0})
	p.Want([]byte{3, 1, 0, 0, 0, 0, byte(w >> 8), byte(w), byte(h >> 8), byte(h)})
}

func TestDesktopShortcutsAndRefresh(t *testing.T) {
	a, p := mockDesktop(t)
	a.Resize(850, 560)
	if !a.Exists("id:session-toolbar") || a.Exists("id:session-name") || !a.Exists("id:session-info") || a.Exists("id:dimensions") ||
		!a.Exists("id:files") || !a.Exists("id:fullscreen") || !a.Exists("id:more-menu") ||
		a.Exists("id:display-menu") || a.Exists("id:input-menu") || a.Exists("id:disconnect") {
		t.Fatal("expected only info, files, full screen and more on the toolbar", a.Dump())
	}
	if a.Find("id:viewport-y").Bounds() != a.Find("id:session-desktop").Bounds() {
		t.Fatal("the floating toolbar reserved space above the desktop", a.Dump())
	}
	pressDesktopAction(a, "refresh-screen")
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	desktopFrame(p)
	a.WaitForGone("id:first-frame", 3*time.Second)
	a.Press("id:more-menu")
	for _, id := range []string{"zoom", "refresh-screen", "send-text", "receive-text", "auto-clipboard", "shortcuts", "disconnect"} {
		if !a.Exists("id:" + id) {
			t.Fatalf("missing action %s in More", id)
		}
	}
	a.Press("id:shortcuts")
	a.Press("text:Ctrl+Alt+Delete")
	if a.Exists("id:disconnect") || a.Exists("id:shortcuts") {
		t.Fatal("a shortcut must close both menu levels")
	}
	p.Want([]byte{
		4, 1, 0, 0, 0, 0, 0xff, 0xe3,
		4, 1, 0, 0, 0, 0, 0xff, 0xe9,
		4, 1, 0, 0, 0, 0, 0xff, 0xff,
		4, 0, 0, 0, 0, 0, 0xff, 0xff,
		4, 0, 0, 0, 0, 0, 0xff, 0xe9,
		4, 0, 0, 0, 0, 0, 0xff, 0xe3,
	})
}

func TestFullscreenToolbar(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulate system-driven fullscreen changes")
	}
	a, _ := mockDesktop(t)
	a.SetEnvironment(core.Environment{OS: "macos", FullScreen: true})
	if !a.Exists("role:button 退出全屏") {
		t.Fatal("toolbar did not follow entry into fullscreen")
	}
	a.SetEnvironment(core.Environment{OS: "macos"})
	if !a.Exists("role:button 全屏") {
		t.Fatal("toolbar did not follow exit from fullscreen")
	}
}

func TestDesktopCursorOnlyUpdate(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspect the simulated cursor")
	}
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	a.Hover("id:canvas")
	p.Send([]byte{0, 0, 0, 1, 0, 1, 0, 0, 0, 2, 0, 1, 255, 255, 255, 17, 1, 2, 3, 0, 4, 5, 6, 0, 0x40})
	p.ReadN(10)
	a.WaitUntil(time.Second, func() bool { return a.ActiveCursor().Custom != nil })
	c := a.ActiveCursor()
	if c.Hotspot != (core.Point{X: 1}) || !bytes.Equal(c.Source.Pixels.Pix, []byte{0, 0, 0, 0, 6, 5, 4, 255}) {
		t.Fatal("wrong cursor mask, color or hotspot")
	}
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 255, 255, 255, 17})
	p.ReadN(10)
	a.WaitUntil(time.Second, func() bool { return a.ActiveCursor().Custom == nil })
}

func TestReadOnlyDesktop(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:view-only")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:files", 3*time.Second)
	withSessionInfo(a, func() {
		a.WaitFor("text:只读", time.Second)
	})
	a.Press("id:more-menu")
	if !a.Find("id:files").Props.Disabled || !a.Find("id:send-text").Props.Disabled || a.Exists("id:auto-clipboard") || a.Exists("id:shortcuts") {
		t.Fatal("unexpected write controls on read-only desktop")
	}
	a.Press("id:receive-text")
	desktopFrame(p)
	waitForPeerFrame(a)
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	a.KeyDown("a")
	a.KeyUp("a")
	pressDesktopAction(a, "disconnect")
	if _, err := p.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read-only session sent input or remained open: %v", err)
	}
}

func TestManualClipboardWithoutText(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated clipboard")
	}
	a, p := mockDesktop(t)
	a.Clipboard = ""
	pressDesktopAction(a, "send-text")
	desktopFrame(p) // No empty ClientCutText before the next frame request.
	a.WaitFor("text:本机剪贴板没有可发送的文本", time.Second)
	a.Clipboard = " \n"
	a.ClipboardChangeCount++
	pressDesktopAction(a, "send-text")
	p.Want([]byte{6, 0, 0, 0, 0, 0, 0, 2, ' ', '\n'})
}

func TestDelayedClipboard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard")
	}
	start := func(t *testing.T) (*nsgotest.App, testpeer.Peer) {
		t.Helper()
		a, p := mockDesktop(t)
		a.Clipboard = "local"
		a.ClipboardChangeCount++
		pressDesktopAction(a, "receive-text")
		a.WaitFor("text:取消接收", time.Second)
		return a, p
	}
	send := func(p testpeer.Peer) {
		p.Send(append([]byte{3, 0, 0, 0, 0, 0, 0, 6}, "remote"...))
		desktopFrame(p) // Ensure the session has processed the preceding ServerCutText.
	}
	t.Run("first selection", func(t *testing.T) {
		a, p := start(t)
		a.Advance(15 * time.Second)
		send(p)
		a.Advance(time.Second)
		if a.Clipboard != "remote" || !a.Exists("text:已复制到本机剪贴板") {
			t.Fatal("one receive click did not copy the delayed selection")
		}
	})
	for _, value := range []string{"new", "local"} {
		t.Run("local copy "+value, func(t *testing.T) {
			a, p := start(t)
			a.Clipboard = value
			a.ClipboardChangeCount++ // Recopying the same text also invalidates the wait.
			send(p)
			a.Advance(time.Second)
			if a.Clipboard != value {
				t.Fatal("delayed selection overwrote a newer local copy")
			}
			pressDesktopAction(a, "receive-text")
			if a.Clipboard != "remote" {
				t.Fatal("explicit retry did not copy the cached selection")
			}
		})
	}
	t.Run("cancel", func(t *testing.T) {
		a, p := start(t)
		pressDesktopAction(a, "refresh-screen")
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		a.Advance(6 * time.Second)
		if !strings.Contains(a.Find("id:feedback").Text, "等待远端文本") {
			t.Fatal("refresh hid the pending clipboard request")
		}
		a.Press("id:cancel-receive")
		send(p)
		a.Advance(time.Second)
		if a.Clipboard != "local" || !a.Exists("text:已取消接收") {
			t.Fatal("cancelled receive still handled the selection")
		}
	})
	t.Run("menu cancel", func(t *testing.T) {
		a, p := start(t)
		pressDesktopAction(a, "receive-text")
		send(p)
		a.Advance(6 * time.Second)
		if a.Clipboard != "local" || a.Exists("id:feedback") {
			t.Fatal("menu cancellation left a pending copy or a stale message")
		}
	})
	t.Run("cancel with files open", func(t *testing.T) {
		a, p := start(t)
		a.Press("id:files")
		p.Request(7)
		p.FT(14, 0, 1, "")
		listReport(p, 42)
		a.WaitFor("id:files-backdrop", time.Second)
		a.Press("id:cancel-receive")
		send(p)
		a.Advance(time.Second)
		if a.Clipboard != "local" || !a.Exists("id:files-backdrop") || a.Exists("id:cancel-receive") {
			t.Fatal("the file overlay consumed the cancel action")
		}
	})
	t.Run("send cancels receive", func(t *testing.T) {
		a, p := start(t)
		pressDesktopAction(a, "send-text")
		p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 5}, "local"...))
		send(p)
		a.Advance(time.Second)
		if a.Clipboard != "local" || a.Exists("text:取消接收") {
			t.Fatal("a previous receive survived a manual send")
		}
	})
	t.Run("auto sync takes over", func(t *testing.T) {
		a, p := start(t)
		pressDesktopAction(a, "auto-clipboard")
		pressDesktopAction(a, "receive-text")
		if a.Exists("text:取消接收") {
			t.Fatal("started a second receiver during auto sync")
		}
		a.Advance(time.Second)
		send(p)
		a.Advance(time.Second)
		if a.Clipboard != "remote" {
			t.Fatal("auto sync did not receive the first selection")
		}
		desktopFrame(p) // No clipboard echo.
	})
	t.Run("disconnect", func(t *testing.T) {
		a, p := start(t)
		send(p)
		pressDesktopAction(a, "disconnect")
		a.Advance(time.Second)
		if a.Clipboard != "local" {
			t.Fatal("pending receive wrote to the clipboard after disconnect")
		}
	})
	t.Run("timeout", func(t *testing.T) {
		a, p := start(t)
		a.Advance(24 * time.Second)
		if !a.Exists("text:取消接收") {
			t.Fatal("receive stopped before the startup deadline")
		}
		a.Advance(time.Second)
		a.WaitFor("text:尚未收到远端剪贴板文本", time.Second)
		pressDesktopAction(a, "receive-text")
		send(p)
		a.Advance(time.Second)
		if a.Clipboard != "local" || a.Exists("text:取消接收") {
			t.Fatal("receive restarted the wait after the startup deadline")
		}
	})
	t.Run("RFB 3.3", func(t *testing.T) {
		a, ln := mockLogin(t)
		defer ln.Close()
		a.Press("id:connect")
		testpeer.Accept(t, ln, 3)
		a.WaitFor("id:more-menu", 3*time.Second)
		pressDesktopAction(a, "receive-text")
		if !a.Exists("text:尚未收到远端剪贴板文本") {
			t.Fatal("unexpected wait on a non-3.6 server")
		}
	})
}

func TestAutomaticClipboard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard")
	}
	a, p := mockDesktop(t)
	copyLocal := func(value string) {
		a.Clipboard = value
		a.ClipboardChangeCount++
		a.Advance(time.Second)
	}
	copyRemote := func(value string) {
		p.Send(append([]byte{3, 0, 0, 0, 0, 0, 0, byte(len(value))}, value...))
		desktopFrame(p)
		a.Advance(time.Second)
	}
	copyLocal("keep")
	copyRemote("old")
	pressDesktopAction(a, "auto-clipboard")
	if a.Exists("id:auto-clipboard") {
		t.Fatal("enabling sync must close the menu")
	}
	withSessionInfo(a, func() {
		a.WaitFor("text:同步中", time.Second)
	})
	a.Advance(time.Second)
	if a.Clipboard != "keep" {
		t.Fatal("replaced clipboard on enable")
	}
	for range 2 {
		copyLocal("new")
		p.Want([]byte{6, 0, 0, 0, 0, 0, 0, 3, 'n', 'e', 'w'})
	}
	copyRemote("new")
	// x11vnc 3.6 announces UTF-8 with legacy text messages.
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 0x17, 0, 0, 1, 0, 16, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	copyRemote("第二次")
	if a.Clipboard != "第二次" {
		t.Fatal("did not receive remote clipboard")
	}
	// Do not echo the peer's change. It can copy the same text again
	// without ever sending the intermediate local copy back to us.
	a.Advance(time.Second)
	copyLocal("本地")
	p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 6}, "本地"...))
	copyRemote("第二次")
	if a.Clipboard != "第二次" {
		t.Fatal("missed a repeated remote copy")
	}
	// The native write must not mask a subsequent user copy of the same text.
	copyLocal("第二次")
	p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 9}, "第二次"...))
	pressDesktopAction(a, "auto-clipboard")
	copyLocal("local")
	copyRemote("off")
	withSessionInfo(a, func() {
		if a.Clipboard != "local" || !a.Exists("text:手动") || a.Exists("text:同步中") {
			t.Fatal("clipboard sync did not stop")
		}
	})
}

func TestAutomaticClipboardLimit(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard")
	}
	a, p := mockDesktop(t)
	pressDesktopAction(a, "auto-clipboard")
	a.Advance(time.Second)
	large := strings.Repeat("a", (32<<10)+1)
	a.Clipboard = large
	a.ClipboardChangeCount++
	a.Advance(time.Second)
	a.WaitFor("text:本机文本超过 32 KiB，请手动发送", time.Second)
	desktopFrame(p) // No clipboard bytes before the next frame request.
	pressDesktopAction(a, "send-text")
	p.Want([]byte{6, 0, 0, 0, 0, 0, 128, 1})
	if string(p.ReadN(len(large))) != large {
		t.Fatal("manual send truncated text")
	}
	remote := strings.Repeat("b", len(large))
	p.Send(append([]byte{3, 0, 0, 0, 0, 0, 128, 1}, remote...))
	desktopFrame(p)
	a.Advance(time.Second)
	a.WaitFor("text:远端文本超过 32 KiB，请手动接收", time.Second)
	if a.Clipboard != large {
		t.Fatal("automatic receive overwrote clipboard")
	}
	pressDesktopAction(a, "receive-text")
	if a.Clipboard != remote {
		t.Fatal("manual receive truncated text")
	}
}

type pendingKeyConn struct {
	net.Conn
	began, resume chan struct{}
}

func (c *pendingKeyConn) Write(b []byte) (int, error) {
	if len(b) == 8 && b[0] == 4 && b[1] == 1 {
		close(c.began)
		<-c.resume
	}
	return c.Conn.Write(b)
}

func TestClipboardDuringDisconnect(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	c := &pendingKeyConn{began: make(chan struct{}), resume: make(chan struct{})}
	opts := session.Options{Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var err error
		c.Conn, err = (&net.Dialer{}).DialContext(ctx, network, addr)
		return c, err
	}}
	var s *session.Session
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		s, err = session.Dial(t.Context(), ln.Addr().String(), opts)
	}()
	p := testpeer.Accept(t, ln, 6)
	<-ready
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defer close(c.resume)
	a := startUI(t, func(cx *core.Scope) core.Node {
		v := newViewer(cx)
		v.active.Set(activeDesktop{session: s})
		return v.desktop(cx, s, app.Profile{Host: "localhost", Port: "5900"})
	})
	a.Clipboard = "local"
	a.ClipboardChangeCount++
	pressDesktopAction(a, "auto-clipboard")
	a.Advance(time.Second)
	s.Key('a', true)
	select {
	case <-c.began:
	case <-time.After(2 * time.Second):
		t.Fatal("missing key")
	}
	pressDesktopAction(a, "disconnect")
	// The session is still alive until the pending key write completes.
	p.Send(append([]byte{3, 0, 0, 0, 0, 0, 0, 6}, "remote"...))
	a.WaitUntil(time.Second, func() bool { return s.Clipboard() == "remote" })
	a.Advance(time.Second)
	if a.Clipboard != "local" {
		t.Fatalf("copied %q to local after disconnect", a.Clipboard)
	}
	pressDesktopAction(a, "receive-text")
	if a.Clipboard != "local" {
		t.Fatal("manual receive remained active during disconnect")
	}
}
