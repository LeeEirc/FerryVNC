package desktop

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A loopback VeNCrypt peer, stopping before any login fields are exchanged.
func acceptLoginTLS(t *testing.T, ln net.Listener, cfg *tls.Config, subtype byte, trusted bool) testpeer.Peer {
	t.Helper()
	socket, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	socket.SetDeadline(time.Now().Add(5 * time.Second))
	p := testpeer.New(t, socket)
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{1, 19})
	p.Want([]byte{19})
	p.Send([]byte{0, 2})
	p.Want([]byte{0, 2})
	p.Send([]byte{0, 1, 0, 0, 1, subtype})
	p.Want([]byte{0, 0, 1, subtype})
	p.Send([]byte{1})
	server := tls.Server(socket, cfg)
	if err := server.Handshake(); (err == nil) != trusted {
		t.Fatalf("expected trusted=%t: %v", trusted, err)
	}
	return testpeer.New(t, server)
}

func TestDeviceCertificateMemory(t *testing.T) {
	ln := directListener(t)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	a := desktopTestCenter(t, []app.Profile{{ID: "a", Name: "测试机", Host: host, Port: port}})
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	const timeout = 3 * time.Second
	open := func(remember bool) (*nsgotest.Surface, testpeer.Peer) {
		t.Helper()
		a.Press("id:device-connect-a")
		a.Press("id:connect")
		w := a.Surface("title:测试机")
		acceptLoginTLS(t, ln, fixture.TLS, 4, false)
		if remember {
			w.WaitFor("id:certificate-remember", timeout)
			w.Press("id:certificate-remember")
		}
		p := acceptLoginTLS(t, ln, fixture.TLS, 4, true)
		p.Send(make([]byte, 4))
		p.Want([]byte{1})
		p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
		p.ReadN(20)
		p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4)
		p.ReadN(10)
		w.WaitFor("id:session-desktop", timeout)
		return w, p
	}
	closeWindow := func(w *nsgotest.Surface) {
		w.Close()
		a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 1 })
	}
	w, _ := open(true)
	closeWindow(w) // ServerInit without a frame must not save approval.
	w, p := open(true)
	desktopFrame(p)
	w.WaitForGone("id:first-frame", timeout)
	closeWindow(w)
	w, p = open(false) // A fresh TLS handshake checks the certificate again.
	desktopFrame(p)
	w.WaitForGone("id:first-frame", timeout)
	w.Press("id:session-info")
	w.WaitFor("text:TLS（已核对指纹）", timeout)
	closeWindow(w)
	a.Press("id:device-info-a")
	a.WaitFor("id:saved-fingerprint", timeout)
	a.Press("id:forget-identity")
	a.WaitForGone("id:saved-fingerprint", timeout)
	a.Press("id:close-details")
	w, _ = open(true)
	closeWindow(w)
}

func TestDirectUsernamePrompt(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	for _, supplied := range []bool{false, true} {
		ln := directListener(t)
		r, err := launch.Parse([]string{ln.Addr().String()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if supplied {
			r.HasPassword, r.Password = true, "test"
		}
		a, w := directTestWindow(t, r)
		acceptLoginTLS(t, ln, fixture.TLS, 6, false)
		w.WaitFor("id:certificate-warning", 3*time.Second)
		if w.Exists("id:certificate-remember") || w.Exists("id:user") {
			t.Fatal("direct launch exposed trust storage or premature credentials")
		}
		w.Press("id:certificate-continue")
		p := acceptLoginTLS(t, ln, fixture.TLS, 6, true)
		w.WaitFor("id:user", 3*time.Second)
		if w.Exists("id:password") == supplied || !w.Find("id:connect").Props.Disabled {
			t.Fatal("wrong fields or empty username allowed")
		}
		w.Type("id:user", "demo")
		if !supplied {
			w.Key("enter")
			if !w.Exists("id:password") {
				t.Fatal("Enter in the username field submitted an empty password")
			}
			w.Type("id:password", "test")
		}
		w.Press("id:connect")
		p.Want(append([]byte{0, 0, 0, 4, 0, 0, 0, 4}, "demotest"...))
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0})
		w.WaitFor("id:error", 3*time.Second)
		if w.Find("id:user").Text != "demo" || w.Find("id:password").Text != "" || len(a.Secrets.Items()) != 0 {
			t.Fatal("retry failed to keep only this session's username")
		}
		w.Close()
		a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
	}
}

func TestDirectSavedIdentity(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	ln := directListener(t)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	pin := sha256.Sum256(fixture.Certificate().Raw)
	saved := app.Profile{
		ID: "lab", Host: host, Port: port,
		Identity: app.ServerIdentity{Method: "X.509", Fingerprint: fmt.Sprintf("%x\n%x", pin[:16], pin[16:])},
	}
	a, w := directTestWindow(t, launch.Request{Profile: saved})
	acceptLoginTLS(t, ln, fixture.TLS, 6, false)
	acceptLoginTLS(t, ln, fixture.TLS, 6, true)
	w.WaitFor("id:user", 3*time.Second)
	w.Press("id:cancel")
	a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
}

func TestChangedDeviceIdentity(t *testing.T) {
	var v *viewer
	a := startUI(t, func(cx *core.Scope) core.Node {
		v = newViewer(cx)
		return core.Dynamic(func(*core.Scope) core.Node {
			if w := v.warning.Get(); w != nil {
				return v.identityPage(w)
			}
			return nil
		})
	})
	old := app.ServerIdentity{Method: "RA2", Fingerprint: "known"}
	for _, next := range []app.ServerIdentity{{Method: "RA2", Fingerprint: "changed"}, {Method: "RA2ne", Fingerprint: "known"}} {
		device := &deviceApproval{saved: app.Profile{Identity: old}}
		result := make(chan error, 1)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		go func() {
			result <- v.confirmDevice(ctx, app.TrustRequest{Kind: "ra2", RememberAs: next.Method, Fingerprint: next.Fingerprint, Action: "仅本次继续"}, device)
		}()
		a.WaitFor("id:ra2-previous", time.Second)
		if !strings.Contains(a.Find("id:ra2-previous").Text, old.Fingerprint) || a.Find("id:ra2-fingerprint").Text != next.Fingerprint {
			t.Fatal("identity change not displayed")
		}
		a.Press("id:ra2-continue")
		if err := <-result; err != nil || device.approved.Fingerprint != "" {
			t.Fatal("one-time choice changed trust", err)
		}
		cancel()
	}
}

func TestImportCAOption(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless file picker")
	}
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	path := filepath.Join(t.TempDir(), "server.crt")
	if err := os.WriteFile(path, fixture.Certificate().Raw, 0600); err != nil {
		t.Fatal(err)
	}
	a := startUI(t, newConnectionRoot)
	a.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: path}} }
	a.Press("id:advanced")
	if a.Exists("id:import-ca") {
		t.Fatal("CA available outside strict TLS")
	}
	a.Press("id:tls")
	a.Press("id:import-ca")
	a.WaitFor("id:ca-name", time.Second)
	a.Press("id:remove-ca")
	a.WaitFor("id:import-ca", time.Second)
}

func TestUnavailableSavedPassword(t *testing.T) {
	ln := windowTestListener(t)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	device := app.Profile{ID: "a", Name: "测试机", Host: host, Port: port, RememberPassword: true, LastConnected: 1}
	a := desktopTestCenter(t, []app.Profile{device})
	a.Press("id:device-connect-a")
	w := a.Surface("title:测试机")
	const timeout = 3 * time.Second
	p := passwordChallenge(t, ln, 2)
	w.WaitFor("id:session-login", timeout)
	if !w.Exists("id:password-notice") || !strings.Contains(w.Find("id:password-notice").Text, "未找到") ||
		strings.Contains(w.Find("id:password-hint").Text, "留空") {
		t.Fatal("missing credential should prompt on the original connection without offering saved login")
	}
	w.Type("id:password", "wrong")
	w.Press("id:connect")
	p.ReadN(16)
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0})
	w.WaitFor("id:error", timeout)
	if strings.Contains(w.Find("id:password-hint").Text, "留空") || len(a.Secrets.Items()) != 0 {
		t.Fatal("a rejected replacement must not restore the saved password hint or update storage")
	}
	w.Press("id:connect")
	p = passwordChallenge(t, ln, 2)
	w.WaitFor("id:session-login", timeout)
	if w.Exists("id:password-notice") {
		t.Fatal("retried a missing credential")
	}
	w.Type("id:password", "new")
	w.Press("id:connect")
	p.ReadN(16)
	acceptPassword(p)
	w.WaitFor("id:first-frame", timeout)
	if len(a.Secrets.Items()) != 0 {
		t.Fatal("stored the replacement before seeing the desktop")
	}
	desktopFrame(p)
	a.WaitUntil(timeout, func() bool { return len(a.Secrets.Items()) == 1 })
}

func TestPromptedDeviceRetry(t *testing.T) {
	ln := directListener(t)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	a := desktopTestCenter(t, []app.Profile{{ID: "a", Name: "测试机", Host: host, Port: port, RememberPassword: true, PasswordPending: true}})
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	w := a.Surface("title:测试机")
	const timeout = 3 * time.Second
	begin := func() testpeer.Peer {
		t.Helper()
		acceptLoginTLS(t, ln, fixture.TLS, 6, false)
		w.WaitFor("id:certificate-remember", timeout)
		w.Press("id:certificate-remember")
		return acceptLoginTLS(t, ln, fixture.TLS, 6, true)
	}
	p := begin()
	w.WaitFor("id:user", timeout)
	w.Type("id:user", "demo")
	w.Type("id:password", "oops")
	w.Press("id:connect")
	p.Want(append([]byte{0, 0, 0, 4, 0, 0, 0, 4}, "demooops"...))
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0})
	w.WaitFor("id:error", timeout)
	w.Type("id:password", "test")
	w.Press("id:connect")
	p = begin()
	p.Want(append([]byte{0, 0, 0, 4, 0, 0, 0, 4}, "demotest"...))
	p.Send(make([]byte, 4))
	p.Want([]byte{1})
	p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
	p.ReadN(20)
	p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4)
	p.ReadN(10)
	w.WaitFor("id:session-desktop", timeout)
	desktopFrame(p)
	w.WaitForGone("id:first-frame", timeout)
	w.Close()
	a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 1 })
	a.Press("id:devices-recent")
	a.WaitFor("id:device-info-a", timeout)
	a.Press("id:device-info-a")
	a.WaitFor("id:saved-fingerprint", timeout)
	a.Press("id:detail-edit")
	if a.Find("id:user").Text != "" || len(a.Secrets.Items()) != 0 {
		t.Fatal("a one-off login overwrote the device credentials")
	}
}
