package desktop

import (
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func clipboardText(p testpeer.Peer, value string) {
	p.Send(append([]byte{3, 0, 0, 0, 0, 0, 0, byte(len(value))}, value...))
	desktopFrame(p) // The session has processed ServerCutText before replying.
}

func openClipboardWindow(t *testing.T, a *nsgotest.App, ln net.Listener, id, name string) (*nsgotest.Surface, testpeer.Peer) {
	t.Helper()
	a.Press("id:device-connect-" + id)
	a.Type("id:password", "test")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	// This socket spans many UI actions and a second window. Its handshake
	// deadline is too short for the whole scenario under the race detector.
	p.SetDeadline(time.Now().Add(20 * time.Second))
	w := a.Surface("title:" + name)
	w.WaitFor("id:more-menu", 4*time.Second)
	return w, p
}

func TestClipboardAcrossSessionWindows(t *testing.T) {
	a, ln := windowTestCenter(t)
	press := func(w *nsgotest.Surface, action string) {
		w.WaitFor("id:more-menu", 4*time.Second)
		w.Press("id:more-menu")
		w.Press("id:" + action)
	}
	first, p := openClipboardWindow(t, a, ln, "a", "工作室")
	if nsgotest.Target() != "" {
		// The native host does not implement the simulated clipboard or its
		// clock. Exercise the guard with both windows open and no data transfer.
		second, _ := openClipboardWindow(t, a, ln, "b", "测试机")
		for _, w := range []*nsgotest.Surface{first, second} {
			press(w, "auto-clipboard")
			w.WaitFor("text:"+clipboardWindowHint, 3*time.Second)
		}
		return
	}
	press(first, "receive-text")
	first.WaitFor("id:cancel-receive", time.Second)
	a.Press("id:device-info-b")
	if first.Exists("id:cancel-receive") {
		t.Fatal("opening another device's details left a delayed receive pending")
	}
	a.Press("id:close-details")

	press(first, "auto-clipboard")
	a.Press("id:device-info-b")
	a.Press("id:detail-edit")
	a.Clipboard = "form"
	a.ClipboardChangeCount++
	a.Advance(time.Second)
	clipboardText(p, "remote")
	a.Advance(time.Second)
	a.Press("id:cancel-edit")
	a.Advance(time.Second)
	desktopFrame(p)
	if a.Clipboard != "form" {
		t.Fatal("active device form did not isolate clipboard changes")
	}
	first.FocusWindow()
	a.Advance(time.Second)
	clipboardText(p, "resumed")
	a.Advance(time.Second)
	if a.Clipboard != "resumed" {
		t.Fatal("synchronization did not resume after closing the form")
	}

	second, q := openClipboardWindow(t, a, ln, "b", "测试机")
	second.Press("id:session-info")
	second.WaitFor("text:多窗口 · 仅手动收发", time.Second)
	second.Press("id:session-info")
	press(second, "receive-text")
	if second.Exists("id:cancel-receive") {
		t.Fatal("waiting for clipboard text with multiple sessions")
	}
	press(second, "auto-clipboard")
	second.WaitFor("text:"+clipboardWindowHint, time.Second)
	a.Clipboard = "other"
	a.ClipboardChangeCount++
	a.Advance(time.Second)
	clipboardText(p, "one")
	clipboardText(q, "two")
	a.Advance(time.Second)
	if a.Clipboard != "other" {
		t.Fatal("a second session left automatic clipboard transfer active")
	}
	press(second, "send-text")
	q.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 5}, "other"...))
	press(second, "receive-text")
	if a.Clipboard != "two" {
		t.Fatal("explicit receive should still work in a second window")
	}

	minimize := func(title string, minimized bool) {
		a.SetWindowEnvironment(title, func(env *core.Environment) { env.Minimized = minimized })
	}
	minimize("工作室", true)
	clipboardText(q, "before")
	a.Advance(time.Second)
	if a.Clipboard != "two" {
		t.Fatal("minimizing another session silently enabled automatic sync")
	}
	second.Press("id:more-menu")
	second.WaitFor("text:仅同步此窗口", time.Second)
	second.Press("id:auto-clipboard")
	a.Advance(time.Second)
	clipboardText(p, "hidden")
	a.Advance(time.Second)
	if a.Clipboard != "two" {
		t.Fatal("copied a hidden or pre-existing selection from another window")
	}
	clipboardText(q, "visible")
	a.Advance(time.Second)
	if a.Clipboard != "visible" {
		t.Fatal("selected window did not copy new remote text")
	}
	a.Clipboard = "new"
	a.ClipboardChangeCount++
	a.Advance(time.Second)
	q.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 3}, "new"...))
	desktopFrame(p) // No local clipboard bytes sent to the hidden window.

	minimize("工作室", false)
	minimize("测试机", true)
	press(first, "auto-clipboard")
	a.Advance(time.Second)
	clipboardText(q, "old owner")
	a.Advance(time.Second)
	if a.Clipboard != "new" {
		t.Fatal("previous owner remained active after switching windows")
	}
	clipboardText(p, "first")
	a.Advance(time.Second)
	if a.Clipboard != "first" {
		t.Fatal("could not explicitly select a different window")
	}
	minimize("测试机", false)
	clipboardText(p, "ambiguous")
	a.Advance(time.Second)
	if a.Clipboard != "first" {
		t.Fatal("restoring another window left automatic sync active")
	}
	second.Close()
	a.WaitUntil(time.Second, func() bool { return len(a.Surfaces()) == 2 })
	a.Advance(time.Second)
	clipboardText(p, "ignored")
	a.Advance(time.Second)
	if a.Clipboard != "first" {
		t.Fatal("closing another window silently restarted synchronization")
	}
	press(first, "auto-clipboard")
	clipboardText(p, "enabled")
	a.Advance(time.Second)
	if a.Clipboard != "enabled" {
		t.Fatal("could not opt back in with one session")
	}
}

func TestClipboardDeviceSearchFocus(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated clipboard and window focus")
	}
	a, ln := windowTestCenter(t)
	w, p := openClipboardWindow(t, a, ln, "a", "工作室")
	w.Press("id:more-menu")
	w.Press("id:receive-text")
	w.WaitFor("id:cancel-receive", time.Second)
	a.Type("id:device-search", "work")
	w.WaitForGone("id:cancel-receive", time.Second)
	w.Press("id:more-menu")
	w.Press("id:auto-clipboard")
	a.Advance(time.Second)
	clipboardText(p, "before")
	a.Advance(time.Second)
	if a.Clipboard != "before" {
		t.Fatal("focused viewer did not start syncing")
	}

	a.Clear("id:device-search")
	a.Type("id:device-search", "build")
	clipboardText(p, "unfocused")
	a.Advance(time.Second)
	if a.Clipboard != "before" {
		t.Fatal("device search did not pause incoming text")
	}
	a.Clipboard = "search"
	a.ClipboardChangeCount++
	a.Advance(time.Second)
	w.FocusWindow()
	a.Advance(time.Second)
	desktopFrame(p) // No local text sent during the pause or on reactivation.
	if a.Clipboard != "search" {
		t.Fatal("window reactivation replayed old text")
	}
	clipboardText(p, "after")
	a.Advance(time.Second)
	if a.Clipboard != "after" {
		t.Fatal("returning to the viewer did not resume new transfers")
	}
}

func TestClipboardCenterVisibility(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated clipboard and window lifecycle")
	}
	for _, mode := range []string{"hide", "minimize"} {
		t.Run(mode, func(t *testing.T) {
			a, ln := windowTestCenter(t)
			center := a.Surface("index:0")
			w, peer := openClipboardWindow(t, a, ln, "a", "工作室")
			w.Press("id:more-menu")
			w.Press("id:auto-clipboard")
			a.Press("id:device-info-b")
			a.Press("id:detail-edit")
			// A visible editor pauses sync even if the viewer regains focus.
			w.FocusWindow()
			a.Clipboard = "draft"
			a.ClipboardChangeCount++
			clipboardText(peer, "while editing")
			a.Advance(time.Second)
			if mode == "hide" {
				center.Close()
			} else {
				a.SetWindowEnvironment("", func(e *core.Environment) { e.Minimized = true })
			}
			a.Advance(time.Second)
			if a.Clipboard != "draft" {
				t.Fatal("resuming copied text from the paused interval")
			}
			clipboardText(peer, "after") // Also checks that the draft was not sent.
			a.Advance(time.Second)
			if a.Clipboard != "after" {
				t.Fatal("an invisible device editor kept clipboard sync paused")
			}
			if mode == "hide" {
				w.Press("id:more-menu")
				w.Press("id:show-center")
			} else {
				a.SetWindowEnvironment("", func(e *core.Environment) { e.Minimized = false })
			}
			center.WaitFor("id:cancel-edit", time.Second)
			w.FocusWindow()
			clipboardText(peer, "editing again")
			a.Advance(time.Second)
			if a.Clipboard != "after" {
				t.Fatal("restoring the open editor did not pause clipboard sync")
			}
		})
	}
}

func TestClipboardClosingMinimizedSession(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated clipboard and window lifecycle")
	}
	a, ln := windowTestCenter(t)
	first, peer := openClipboardWindow(t, a, ln, "a", "工作室")
	second, _ := openClipboardWindow(t, a, ln, "b", "测试机")
	a.SetWindowEnvironment("测试机", func(e *core.Environment) { e.Minimized = true })
	first.Press("id:more-menu")
	first.Press("id:auto-clipboard")
	a.Advance(time.Second)
	clipboardText(peer, "pending")
	second.Close()
	a.WaitUntil(time.Second, func() bool { return len(a.Surfaces()) == 2 })
	a.Advance(time.Second)
	if a.Clipboard != "pending" {
		t.Fatal("closing a minimized session lost a copy between polls")
	}
}

func TestAutomaticClipboardWindowChange(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard and simulated window lifecycle")
	}
	for _, tc := range []struct {
		name      string
		lifecycle core.Lifecycle
		minimized bool
	}{
		{"inactive", core.LifecycleInactive, false},
		{"background", core.LifecycleBackground, false},
		{"minimized", core.LifecycleActive, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, p := mockDesktop(t)
			pressDesktopAction(a, "auto-clipboard")
			a.Advance(time.Second)
			a.SetWindowEnvironment("", func(env *core.Environment) {
				env.Lifecycle, env.Minimized = tc.lifecycle, tc.minimized
			})
			a.Clipboard = "another window"
			a.ClipboardChangeCount++
			a.Advance(time.Second)
			clipboardText(p, "while away")
			a.Advance(time.Second)
			if a.Clipboard != "another window" {
				t.Fatal("inactive session overwrote the local clipboard")
			}
			a.SetWindowEnvironment("", func(env *core.Environment) {
				env.Lifecycle, env.Minimized = core.LifecycleActive, false
			})
			a.Advance(time.Second)
			desktopFrame(p) // No local copy sent while inactive or on reactivation.
			if a.Clipboard != "another window" {
				t.Fatal("reactivation copied stale remote text")
			}
			a.Clipboard = "new"
			a.ClipboardChangeCount++
			a.Advance(time.Second)
			p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 3}, "new"...))
			clipboardText(p, "back")
			a.Advance(time.Second)
			if a.Clipboard != "back" {
				t.Fatal("foreground synchronization did not resume")
			}
		})
	}
}

func TestDelayedClipboardWindowChange(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use only the mock clipboard and simulated window lifecycle")
	}
	a, p := mockDesktop(t)
	a.Clipboard = "local"
	a.ClipboardChangeCount++
	pressDesktopAction(a, "receive-text")
	a.WaitFor("id:cancel-receive", time.Second)
	a.SetWindowEnvironment("", func(env *core.Environment) { env.Lifecycle = core.LifecycleInactive })
	if a.Exists("id:cancel-receive") {
		t.Fatal("waiting continued after the window lost focus")
	}
	a.SetWindowEnvironment("", func(env *core.Environment) { env.Lifecycle = core.LifecycleActive })
	clipboardText(p, "late")
	a.Advance(time.Second)
	if a.Clipboard != "local" {
		t.Fatal("a delayed receive survived a window switch")
	}
	pressDesktopAction(a, "receive-text")
	if a.Clipboard != "late" {
		t.Fatal("explicit receive failed after switching back")
	}
}
