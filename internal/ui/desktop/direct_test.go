package desktop

import (
	"bytes"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func directListener(t *testing.T) net.Listener {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("headless window and credential store")
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ln.SetDeadline(time.Now().Add(10 * time.Second))
	return ln
}

func hiddenTestApp(t *testing.T, view func(*core.Scope) core.Node) *nsgotest.App {
	t.Helper()
	return nsgotest.StartApp(t, func(cx *core.Scope) {
		cx.SetMainView(func(cx *core.Scope) core.Node {
			desktop.CurrentWindow(cx).Hide()
			return view(cx)
		})
	}, nsgotest.Size(1120, 740), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
}

func directTestWindow(t *testing.T, r launch.Request) (*nsgotest.App, *nsgotest.Surface) {
	t.Helper()
	a := hiddenTestApp(t, func(cx *core.Scope) core.Node { return Direct(cx, r) })
	a.WaitUntil(2*time.Second, func() bool { return len(a.Surfaces()) == 2 })
	if a.Surface("index:0").Exists("id:quick-connect") {
		t.Fatal("CLI launch mounted the device library")
	}
	return a, a.Surface("title:" + r.Profile.DisplayName())
}

func TestDirectEnvironmentLogin(t *testing.T) {
	ln := directListener(t)
	t.Setenv("FERRYVNC_PASSWORD", "testpass")
	r, err := launch.Parse([]string{ln.Addr().String()}, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	a, w := directTestWindow(t, r)
	passwordLogin(t, ln, true, 2)
	w.WaitFor("id:more-menu", 3*time.Second)
	w.Press("id:more-menu")
	if w.Exists("id:show-center") || len(a.Secrets.Items()) != 0 {
		t.Fatal("dedicated CLI login must not expose the library or save a password")
	}
	w.Press("id:disconnect")
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
}

func TestDirectPasswordRetry(t *testing.T) {
	ln := directListener(t)
	r, err := launch.Parse([]string{ln.Addr().String(), "--password", "testpass"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, w := directTestWindow(t, r)
	// A rejected scripted password should stay in this window for correction.
	_, initial := passwordLogin(t, ln, false, 2)
	w.WaitFor("id:error", 3*time.Second)
	if w.Find("id:error").Text == "" || w.Find("id:password").Text != "" {
		t.Fatal("expected a visible login error with no prefilled password")
	}
	w.Type("id:password", "testpass")
	w.Press("id:connect")
	_, retry := passwordLogin(t, ln, true, 2)
	w.WaitFor("id:more-menu", 3*time.Second)
	if !bytes.Equal(initial, retry) || len(a.Secrets.Items()) != 0 {
		t.Fatal("command line and manually supplied credentials should be identical and temporary")
	}
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
}

func TestDirectCancelLinkPrompt(t *testing.T) {
	ln := directListener(t)
	r, err := launch.ParseURL("ferryvnc://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	a, w := directTestWindow(t, r)
	peer := passwordChallenge(t, ln, 2)
	w.WaitFor("id:password", 3*time.Second)
	w.Press("id:cancel")
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("canceled prompt did not close the pending connection: %v", err)
	}
}

func TestDirectSavedDevicePromptAndReconnect(t *testing.T) {
	ln := directListener(t)
	r, err := launch.Parse([]string{ln.Addr().String()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Profile.ID, r.Profile.Name, r.Profile.AutoReconnect = "lab", "测试机", true
	a, w := directTestWindow(t, r)
	peer := passwordChallenge(t, ln, 2)
	w.WaitFor("id:password", 3*time.Second)
	w.Type("id:password", "testpass")
	w.Press("id:connect")
	first := peer.ReadN(16)
	acceptPassword(peer)
	desktopFrame(peer)
	w.WaitFor("id:more-menu", 3*time.Second)
	w.WaitForGone("id:first-frame", 3*time.Second)
	peer.Close()
	w.WaitFor("id:connecting", 3*time.Second)
	_, second := passwordLogin(t, ln, true, 2)
	w.WaitFor("id:more-menu", 3*time.Second)
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
	if !bytes.Equal(first, second) || len(a.Secrets.Items()) != 0 {
		t.Fatal("reconnect should reuse the response without persisting the password")
	}
}

func hiddenCenter(t *testing.T) (*nsgotest.App, *deviceCenter) {
	t.Helper()
	var c *deviceCenter
	a := hiddenTestApp(t, func(cx *core.Scope) core.Node {
		c = newDeviceCenter(cx, nil, nil)
		c.listenForLinks()
		return c.view()
	})
	return a, c
}

func TestNormalLaunchWithoutLink(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless startup event timing")
	}
	a, c := hiddenCenter(t)
	a.Advance(200 * time.Millisecond)
	if !c.main.Visible() || !a.Exists("id:quick-connect") || c.sessionOnly {
		t.Fatal("ordinary launch should show the library")
	}
}

func TestDirectSystemLinks(t *testing.T) {
	ln := directListener(t)
	a, c := hiddenCenter(t)
	open := func() *nsgotest.Surface {
		t.Helper()
		a.Launch(nsgotest.Launch{Links: []string{"ferryvnc://" + ln.Addr().String()}})
		testpeer.Accept(t, ln, 3)
		w := a.Surface("title:" + ln.Addr().String())
		w.WaitFor("id:more-menu", 3*time.Second)
		return w
	}
	w := open()
	a.Advance(200 * time.Millisecond)
	if c.main.Visible() || !c.sessionOnly {
		t.Fatal("a cold URL launch revealed the library")
	}
	// A subsequent normal launch should still open the library.
	a.Launch(nsgotest.Launch{})
	if !c.main.Visible() || c.sessionOnly {
		t.Fatal("explicit reopen did not show the device center")
	}
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 1 })
	a.Press("id:quick-connect")
	a.Type("id:host", "unfinished")
	w = open()
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 1 })
	if c.host.Get() != "unfinished" || a.Quits != 0 || !c.main.Visible() {
		t.Fatal("warm URL launch affected the in-progress device form")
	}
}

func TestDirectFirstFrameRestart(t *testing.T) {
	ln := directListener(t)
	t.Setenv("FERRYVNC_PASSWORD", "temporary")
	r, err := launch.Parse([]string{ln.Addr().String()}, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	a, w := directTestWindow(t, r)
	first := passwordChallenge(t, ln, 2)
	reply := first.ReadN(16)
	acceptPassword(first)
	w.WaitFor("id:first-frame", 3*time.Second)
	a.Advance(firstFrameHelpDelay)
	w.Press("id:first-frame-retry")
	w.WaitFor("id:connecting", 3*time.Second)
	_, again := passwordLogin(t, ln, true, 2)
	w.WaitFor("id:more-menu", 3*time.Second)
	w.WaitForGone("id:first-frame", 3*time.Second)
	if !bytes.Equal(reply, again) || len(a.Secrets.Items()) != 0 {
		t.Fatal("manual first-frame restart should reuse only the current temporary login")
	}
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
}
