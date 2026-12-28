package desktop

import (
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestReconnectBeforeFirstFrameRemembersPassword(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI and in-memory credentials")
	}
	ln := windowTestListener(t)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	device := app.Profile{ID: "a", Host: host, Port: port, AutoReconnect: true, RememberPassword: true, PasswordPending: true}
	var c *deviceCenter
	var recorded int
	a := startUI(t, func(cx *core.Scope) core.Node {
		c = newDeviceCenter(cx, []app.Profile{device}, nil)
		c.main = nil
		// Each connected update follows its optional credential write.
		c.save = func([]app.Profile) error {
			recorded++
			return nil
		}
		c.choose(device, loginPage)
		return c.view()
	})
	const timeout = 4 * time.Second
	login := func() testpeer.Peer {
		t.Helper()
		p := passwordChallenge(t, ln, 2)
		p.ReadN(16)
		acceptPassword(p)
		a.WaitFor("id:first-frame", timeout)
		return p
	}
	a.Type("id:password", "first")
	a.Press("id:connect")
	first := login()
	first.Close()
	a.WaitFor("id:cancel", timeout)
	second := login()
	if len(a.Secrets.Items()) != 0 || recorded != 0 {
		t.Fatal("server initialization recorded a login without a frame")
	}
	desktopFrame(second)
	a.WaitUntil(timeout, func() bool { return recorded == 1 })
	saved, ok := c.savedDevice(device.ID)
	n := rfb.Negotiation{SecurityType: 2}
	store := c.cx.Secrets()
	if password, err := saved.LoadPassword(store, n); !ok || !autoLogin(saved) || err != nil || password != "first" {
		t.Fatal("first frame after automatic reconnect did not save the new password", err)
	}

	// Another session can update this same login. A later reconnect of
	// the running desktop must not write its older password back.
	if err := saved.SavePassword(store, "newer", n); err != nil {
		t.Fatal(err)
	}
	second.Close()
	a.WaitFor("id:cancel", timeout)
	third := login()
	desktopFrame(third)
	a.WaitUntil(timeout, func() bool { return recorded == 2 })
	if password, err := saved.LoadPassword(store, n); err != nil || password != "newer" {
		t.Fatal("a later reconnect overwrote a newer password", err)
	}
}
