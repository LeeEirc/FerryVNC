package desktop

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func disconnectRememberedDevice(t *testing.T, auto bool) (*nsgotest.App, net.Listener, []byte) {
	t.Helper()
	ln := windowTestListener(t)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	device := app.Profile{ID: "a", Name: "工作室", Host: host, Port: port, AutoReconnect: auto, RememberPassword: true, PasswordPending: true}
	a := desktopTestCenter(t, []app.Profile{device})
	a.Press("id:device-connect-a")
	a.Type("id:password", "first")
	a.Press("id:connect")
	first, response := passwordLogin(t, ln, true, 2)
	a.Press("id:devices-recent")
	a.WaitFor("id:device-a", 4*time.Second) // The first frame's password write has finished.
	first.Close()
	return a, ln, response
}

func TestReconnectExhaustedUsesSavedPassword(t *testing.T) {
	a, ln, response := disconnectRememberedDevice(t, true)
	w := a.Surface("title:工作室")
	const timeout = 4 * time.Second
	for range app.MaxReconnects {
		w.WaitFor("id:connecting", timeout)
		peer, _ := passwordLogin(t, ln, true, 2)
		w.WaitFor("id:more-menu", timeout)
		w.WaitForGone("id:first-frame", timeout)
		peer.Close()
	}
	w.WaitFor("id:error", timeout)
	if !strings.Contains(w.Find("id:password-hint").Text, "留空") {
		t.Fatal("retry lost the password saved after the first frame")
	}
	// An empty manual retry should use the saved password once. If the
	// server rejects it, another empty retry must ask for a replacement.
	w.Press("id:connect")
	_, again := passwordLogin(t, ln, false, 2)
	if !bytes.Equal(response, again) {
		t.Fatal("manual retry did not use the saved login")
	}
	checkRejectedRetry(t, w, ln)
}

func TestReconnectRejectedPassword(t *testing.T) {
	a, ln, _ := disconnectRememberedDevice(t, true)
	w := a.Surface("title:工作室")
	w.WaitFor("id:connecting", 4*time.Second)
	passwordLogin(t, ln, false, 2)
	checkRejectedRetry(t, w, ln)
}

func checkRejectedRetry(t *testing.T, w *nsgotest.Surface, ln net.Listener) {
	t.Helper()
	const timeout = 4 * time.Second
	w.WaitFor("id:error", timeout)
	if strings.Contains(w.Find("id:password-hint").Text, "留空") {
		t.Fatal("retry offered the rejected password again")
	}
	w.Press("id:connect")
	passwordChallenge(t, ln, 2)
	w.WaitFor("id:password", timeout)
	w.Press("id:cancel")
}

func TestReconnectPasswordOptOut(t *testing.T) {
	a, ln, initial := disconnectRememberedDevice(t, false)
	w := a.Surface("title:工作室")
	const timeout = 4 * time.Second
	w.WaitFor("id:error", timeout)
	w.Type("id:password", "replacement")
	a.Press("id:device-more-a")
	a.Press("id:device-edit-a")
	a.Press("id:remember-password")
	a.Press("id:update-favorite")
	w.WaitFor("text:本次登录不记住密码", timeout)
	if w.Find("id:password").Text == "" {
		t.Fatal("changing the password preference reset the retry form")
	}
	w.Press("id:connect")
	_, reply := passwordLogin(t, ln, true, 2)
	w.WaitFor("id:more-menu", timeout)
	w.WaitForGone("id:first-frame", timeout)
	if bytes.Equal(initial, reply) || len(a.Secrets.Items()) != 0 {
		t.Fatal("retry ignored the new password or the opt-out")
	}
	w.Close()
}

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
