package desktop

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestRA2IdentityPrompt(t *testing.T) {
	var v viewer
	a := startUI(t, func(cx *core.Scope) core.Node {
		v.cx = cx
		v.warning = core.NewSignal[*identityWarning](cx, nil)
		return core.Dynamic(func(*core.Scope) core.Node {
			if w := v.warning.Get(); w != nil {
				return v.identityPage(w)
			}
			return nil
		})
	})
	request := app.TrustRequest{
		Kind: "ra2", Address: "desktop.local:5900", Title: "核对 VNC 服务器公钥",
		Reason:      "VNC 画面、键鼠、剪贴板和文件不会加密。",
		Details:     "RA2ne_256 仅在登录时加密用户名和密码。",
		Fingerprint: strings.TrimSpace(strings.Repeat("00:11:22:33:44:55:66:77\n", 4)), Action: "仅本次继续",
		Notice: "仅本次信任此公钥，下次连接需重新核对。",
	}
	result := make(chan error, 1)
	show := func(ctx context.Context) {
		t.Helper()
		go func() { result <- v.confirm(ctx, request) }()
		a.WaitFor("id:ra2-warning", time.Second)
		if !a.Exists("text:RSA 公钥指纹 · SHA-256") || a.Exists("text:证书指纹") ||
			a.Find("id:ra2-fingerprint").Text != request.Fingerprint || !a.Exists("id:ra2-cancel") {
			t.Fatal("wrong identity prompt", a.Dump())
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	show(ctx)
	if nsgotest.Target() != "" {
		a.Screenshot("ra2-warning")
	}
	cancel()
	a.WaitForGone("id:ra2-warning", time.Second)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("expired handshake accepted", err)
	}
	show(t.Context())
	a.Press("id:ra2-continue")
	a.WaitUntil(time.Second, func() bool { return len(result) > 0 })
	if err := <-result; err != nil || a.Exists("id:ra2-warning") {
		t.Fatal("confirmation did not release the handshake", err)
	}
}

func TestUnverifiedLoginPrompt(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	const timeout = 4 * time.Second
	a.Type("id:user", "viewer")
	a.Type("id:password", "example")
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:advanced")
	warn := func() testpeer.Peer {
		t.Helper()
		a.Press("id:connect")
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conn.SetDeadline(time.Now().Add(timeout))
		p := testpeer.New(t, conn)
		p.Send([]byte("RFB 003.008\n"))
		p.Want([]byte("RFB 003.008\n"))
		p.Send([]byte{1, 119}) // MS-Logon IV
		p.Want([]byte{119})
		a.WaitFor("id:unverified-warning", timeout)
		if !a.Exists("text:无法验证服务器身份") || !a.Exists("text:仅本次继续") ||
			a.Exists("id:unverified-fingerprint") || strings.Contains(a.Dump(), "指纹") {
			t.Fatal("unexpected identity prompt", a.Dump())
		}
		return p
	}
	first := warn()
	a.Press("id:unverified-cancel")
	a.WaitFor("id:connect", timeout)
	first.Close()
	p := warn()
	a.Press("id:unverified-continue")
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p.Send(key.PublicKey().Bytes())
	// Canceling the first attempt cleared the input. Only after approval
	// should the next login request a new password on this connection.
	a.WaitFor("id:session-login", timeout)
	a.Type("id:password", "example")
	a.Press("id:connect")
	p.ReadN(32 + 272 + 80) // Public key and two encrypted login fields.
	p.Send([]byte{0, 0, 0, 0})
	p.Want([]byte{1})
	p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
	a.WaitFor("id:more-menu", timeout)
	p.Close()
	// A one-time confirmation must suppress the requested automatic retry.
	a.WaitFor("id:connect", timeout)
}

func TestCertificateConfirmation(t *testing.T) {
	testCertificateConfirmation(t, false)
}

func TestSOCKS5CertificateConfirmation(t *testing.T) {
	testCertificateConfirmation(t, true)
}

func testCertificateConfirmation(t *testing.T, viaProxy bool) {
	// Reuse the standard library's self-signed loopback certificate.
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	sum := sha256.Sum256(cert.Certificate().Raw)
	fingerprint := fmt.Sprintf("%x\n%x", sum[:16], sum[16:])
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	const timeout = 5 * time.Second
	accept := func(confirmed bool) {
		t.Helper()
		ln.SetDeadline(time.Now().Add(timeout))
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conn.SetDeadline(time.Now().Add(timeout))
		exchange := func(send, want []byte) {
			t.Helper()
			p := testpeer.New(t, conn)
			p.Send(send)
			p.Want(want)
		}
		if viaProxy {
			// Both handshakes must reach the same proxy, authenticate again and
			// ask it to resolve the VNC host (desktop.invalid:5900).
			exchange(nil, []byte{5, 2, 0, 2})
			exchange([]byte{5, 2}, []byte("\x01\x04user\x04pass"))
			exchange([]byte{1, 0}, []byte("\x05\x01\x00\x03\x0fdesktop.invalid\x17\x0c"))
			exchange([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}, nil)
		}
		version := []byte("RFB 003.008\n")
		exchange(version, version)
		exchange([]byte{2, 1, 19}, []byte{19}) // VeNCrypt even when None is offered.
		exchange([]byte{0, 2}, []byte{0, 2})
		exchange([]byte{0, 1, 0, 0, 1, 4}, []byte{0, 0, 1, 4}) // X509None
		exchange([]byte{1}, nil)
		secure := tls.Server(conn, cert.TLS)
		if err := secure.Handshake(); (err == nil) != confirmed {
			t.Fatalf("TLS handshake with confirmed=%t: %v", confirmed, err)
		}
		if confirmed {
			if viaProxy && secure.ConnectionState().ServerName != "desktop.invalid" {
				t.Fatal("TLS did not use the VNC hostname")
			}
			conn = secure
			exchange([]byte{0, 0, 0, 0}, []byte{1})
			exchange(append([]byte{0, 2, 0, 2}, make([]byte, 20)...), nil)
		}
	}

	a := startUI(t, newConnectionRoot)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	if viaProxy {
		a.Type("id:host", "desktop.invalid")
		a.Press("id:advanced")
		a.Press("id:proxy-socks5")
		a.Type("id:proxy-host", host)
		a.Clear("id:proxy-port")
		a.Type("id:proxy-port", port)
		a.Type("id:proxy-user", "user")
		a.Type("id:proxy-password", "pass")
		a.Press("id:advanced")
		a.Press("id:connect")
		accept(false)
		a.WaitFor("id:certificate-warning", timeout)
		a.Press("id:certificate-continue")
		accept(true)
		a.WaitFor("id:session-info", timeout)
		withSessionInfo(a, func() {
			a.WaitFor("text:TLS（仅本次信任）", timeout)
			if via := a.Find("id:network-status").Text; !strings.HasPrefix(via, "SOCKS5") || strings.Contains(via, "ms") {
				t.Fatal("unexpected proxy status", via)
			}
		})
		pressDesktopAction(a, "disconnect")
		a.WaitFor("id:connect", timeout)
		a.Press("id:advanced")
		if a.Find("id:proxy-password").Text != "" {
			t.Fatal("proxy password retained after login")
		}
		return
	}
	a.Type("id:host", host)
	a.Clear("id:port")
	a.Type("id:port", port)
	if nsgotest.Target() != "" {
		a.Screenshot("tls-auto")
	}
	warn := func() {
		t.Helper()
		a.Press("id:connect")
		accept(false)
		a.WaitFor("id:certificate-warning", timeout)
		if got := a.Find("id:certificate-fingerprint").Text; got != fingerprint {
			t.Fatalf("fingerprint %q, want %q", got, fingerprint)
		}
	}
	warn()
	if nsgotest.Target() != "" {
		a.Screenshot("certificate-warning")
	}
	a.Press("id:certificate-cancel")
	a.WaitFor("id:connect", timeout)
	warn()
	a.Press("id:certificate-continue")
	accept(true)
	a.WaitFor("id:more-menu", timeout)
	withSessionInfo(a, func() {
		a.WaitFor("text:TLS（仅本次信任）", timeout)
		if a.Find("id:authentication").Text != "X509None（免登录）" || a.Exists("id:server-extension") {
			t.Fatal("automatic negotiation must report the actual VeNCrypt subtype")
		}
	})
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", timeout)
	warn() // Trust only applies to the confirmed connection.
	a.Press("id:certificate-cancel")
	a.WaitFor("id:connect", timeout)

	a.Press("id:advanced")
	a.Press("id:tls")
	a.Press("id:connect")
	accept(false)
	a.WaitFor("id:error", timeout)
	if a.Exists("id:certificate-continue") {
		t.Fatal("strict TLS allowed a certificate exception")
	}
}
