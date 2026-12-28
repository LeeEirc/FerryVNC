package desktop

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/crypto/ssh"
)

func TestKasmPasswordRequired(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless session windows")
	}
	for _, user := range []string{"", "demo"} {
		a, w := directTestWindow(t, launch.Request{Profile: app.Profile{
			Host: "desktop.invalid", Port: "443", Transport: webvnc.KasmVNC, User: user,
		}})
		w.WaitFor("id:password", 3*time.Second)
		if user == "" {
			w.Type("id:user", "demo")
			w.Key("enter")
			if !w.Find("id:password").Focused {
				t.Fatal("return in the username should focus the password")
			}
		}
		if !w.Find("id:connect").Props.Disabled {
			t.Fatal("KasmVNC must not submit a missing login password")
		}
		w.Key("enter")
		if w.Exists("id:error") || !w.Exists("id:password") {
			t.Fatal("return with an empty password should keep the prompt")
		}
		w.Type("id:password", "demo")
		if w.Find("id:connect").Props.Disabled {
			t.Fatal("complete KasmVNC login is still disabled")
		}
		w.Press("id:cancel")
		a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
	}
}

func TestKasmLoginAcrossSSHConfirmation(t *testing.T) {
	ln := directListener(t)
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, home)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	a, w := directTestWindow(t, launch.Request{Profile: app.Profile{
		ID: "lab", Host: "desktop.invalid", Port: "443", Transport: webvnc.KasmVNC,
		Proxy: proxy.Config{Kind: proxy.SSH, Host: host, Port: port, User: "gateway"},
	}})
	const timeout = 3 * time.Second
	w.WaitFor("id:proxy-password", timeout)
	w.Type("id:proxy-password", "proxy")
	w.Press("id:connect")
	w.WaitFor("id:user", timeout)
	w.Type("id:user", "demo")
	w.Type("id:password", "test")
	w.Press("id:connect")

	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	accept := func() net.Conn {
		t.Helper()
		ln.(*net.TCPListener).SetDeadline(time.Now().Add(timeout))
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(timeout))
		return conn
	}
	first := accept()
	_, _, _, err = ssh.NewServerConn(first, cfg)
	first.Close()
	if err == nil {
		t.Fatal("expected first-use SSH confirmation")
	}
	w.WaitFor("id:ssh-warning", timeout)
	w.Press("id:ssh-continue")
	// Reaching the second dial requires both Kasm credentials. Stop there.
	accept().Close()
	w.WaitFor("id:error", timeout)
	if w.Find("id:user").Text != "demo" || w.Find("id:password").Text != "" {
		t.Fatal("retry must preserve the prompted username and clear the password")
	}
	w.Close()
	a.WaitUntil(timeout, func() bool { return a.Quits == 1 })
}
