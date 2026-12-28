package desktop

import (
	"bytes"
	"net"
	"os"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func gatewayRequest(t *testing.T, ln net.Listener, args ...string) launch.Request {
	t.Helper()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	p := app.Profile{
		ID: "lab", Name: "实验室", Host: "desktop.invalid", Port: "5900", User: "alice",
		Proxy: proxy.Config{Kind: proxy.SOCKS5, Host: host, Port: port, User: "user"},
	}
	r, err := launch.Parse(append([]string{"--device", p.ID}, args...), os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	r.Profile, err = r.Resolve([]app.Profile{p})
	if err != nil {
		t.Fatal(err)
	}
	r.Device = ""
	return r
}

func gatewayAuth(t *testing.T, ln net.Listener, auth bool) testpeer.Peer {
	t.Helper()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	p := testpeer.New(t, conn)
	if auth {
		p.Want([]byte{5, 2, 0, 2})
		p.Send([]byte{5, 2})
		p.Want([]byte("\x01\x04user\x04pass"))
	} else {
		p.Want([]byte{5, 1, 0})
		p.Send([]byte{5, 0})
	}
	return p
}

// The loopback peer plays the gateway, then the VNC server on the same socket.
func gatewayPeer(t *testing.T, ln net.Listener, auth bool) testpeer.Peer {
	t.Helper()
	p := gatewayAuth(t, ln, auth)
	if auth {
		p.Send([]byte{1, 0})
	}
	p.Want([]byte("\x05\x01\x00\x03\x0fdesktop.invalid\x17\x0c"))
	p.Send([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{1, 2})
	p.Want([]byte{2})
	p.Send([]byte("test challenge 1"))
	return p
}

func TestDirectGatewayPassword(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		password string
	}{
		{"environment", nil, "from-env"},
		{"cli", []string{"--password=from-cli"}, "from-cli"},
		{"empty", []string{"--password="}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln := directListener(t)
			t.Setenv("FERRYVNC_PASSWORD", "from-env")
			r := gatewayRequest(t, ln, tc.args...)
			a, w := directTestWindow(t, r)
			w.WaitFor("id:proxy-password", 3*time.Second)
			if w.Exists("id:user") || w.Exists("id:password") || w.Exists("id:error") ||
				w.Find("id:proxy-password").Text != "" || !w.Find("id:connect").Props.Disabled {
				t.Fatal("only an empty gateway password should be requested before dialing")
			}
			w.Type("id:proxy-password", "pass")
			w.Press("id:connect")
			p := gatewayPeer(t, ln, true)
			response := p.ReadN(16)
			acceptPassword(p)
			desktopFrame(p)
			w.WaitFor("id:more-menu", 3*time.Second)
			w.WaitForGone("id:first-frame", 3*time.Second)
			w.Close()
			a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
			if len(a.Secrets.Items()) != 0 {
				t.Fatal("gateway login persisted a temporary password")
			}

			// Compare with the same challenge on a direct connection.
			plain := directListener(t)
			expected, err := launch.Parse([]string{plain.Addr().String(), "--password=" + tc.password}, nil)
			if err != nil {
				t.Fatal(err)
			}
			b, ref := directTestWindow(t, expected)
			_, want := passwordLogin(t, plain, true, 2)
			ref.WaitFor("id:more-menu", 3*time.Second)
			if !bytes.Equal(response, want) {
				t.Fatal("gateway login did not use the supplied VNC password")
			}
			ref.Close()
			b.WaitUntil(3*time.Second, func() bool { return b.Quits == 1 })
		})
	}
}

func TestDirectGatewayRetry(t *testing.T) {
	for _, tc := range []string{"same user", "changed user"} {
		t.Run(tc, func(t *testing.T) {
			ln := directListener(t)
			a, w := directTestWindow(t, gatewayRequest(t, ln, "--password=from-cli"))
			w.WaitFor("id:proxy-password", 3*time.Second)
			w.Type("id:proxy-password", "pass")
			w.Press("id:connect")
			gatewayAuth(t, ln, true).Send([]byte{1, 1})
			w.WaitFor("id:user", 3*time.Second)
			if w.Find("id:password").Text != "" || w.Find("id:proxy-password").Text != "" {
				t.Fatal("passwords should never be filled into the retry form")
			}
			if tc == "changed user" {
				w.Clear("id:user")
				w.Type("id:user", "bob")
			} else {
				// The proxy rejected us before VNC. A blank retry should
				// still send the launch password, once.
				w.Type("id:proxy-password", "pass")
				w.Press("id:connect")
				p := gatewayPeer(t, ln, true)
				p.ReadN(16)
				p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0})
				w.WaitFor("id:user", 3*time.Second)
			}
			// A different user or an actual VNC rejection ends that login.
			w.Type("id:proxy-password", "pass")
			w.Press("id:connect")
			gatewayPeer(t, ln, true)
			w.WaitFor("id:password", 3*time.Second)
			if w.Exists("id:proxy-password") || w.Find("id:password").Text != "" {
				t.Fatal("expected a fresh VNC password prompt after the tunnel opened")
			}
			w.Press("id:cancel")
			a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
		})
	}
}

func TestDirectGatewaySSHCancel(t *testing.T) {
	ln := directListener(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	r := gatewayRequest(t, ln, "--password=from-cli")
	r.Profile.Proxy.Kind = proxy.SSH
	a, w := directTestWindow(t, r)
	w.WaitFor("id:proxy-password", 3*time.Second)
	if w.Exists("id:password") || w.Exists("id:user") {
		t.Fatal("SSH without an agent or key should ask only for a gateway password")
	}
	w.Press("id:cancel")
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
}

func TestDirectGatewayAnonymous(t *testing.T) {
	ln := directListener(t)
	r := gatewayRequest(t, ln, "--password=from-cli")
	r.Profile.Proxy.User = ""
	a, w := directTestWindow(t, r)
	p := gatewayPeer(t, ln, false)
	p.ReadN(16)
	acceptPassword(p)
	desktopFrame(p)
	w.WaitFor("id:more-menu", 3*time.Second)
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
}
