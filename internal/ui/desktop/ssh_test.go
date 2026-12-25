package desktop

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/crypto/ssh"
)

func TestSSHHostConfirmation(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, home)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	newHost := func() ssh.Signer {
		t.Helper()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}
	const timeout = 5 * time.Second
	accept := func(host ssh.Signer, trust bool) {
		t.Helper()
		ln.SetDeadline(time.Now().Add(timeout))
		raw, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(timeout))
		attempted := false
		cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			attempted = true
			if c.User() != "viewer" || string(pass) != "test-password" {
				return nil, errors.New("unexpected credentials")
			}
			return nil, nil
		}}
		cfg.AddHostKey(host)
		conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
		if !trust {
			if attempted || err == nil {
				t.Fatal("sent credentials before trusting the SSH host")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		ch, ok := <-channels
		if !ok || ch.ChannelType() != "direct-tcpip" {
			t.Fatal("missing SSH forwarding request")
		}
		// Stop at the gateway so the same form can initiate the next connection.
		ch.Reject(ssh.ConnectionFailed, "desktop offline")
	}

	a := startUI(t, newConnectionRoot)
	ip, port, _ := net.SplitHostPort(ln.Addr().String())
	a.Type("id:host", "desktop.invalid")
	a.Press("id:advanced")
	a.Press("id:proxy-ssh")
	a.Type("id:proxy-host", ip)
	a.Clear("id:proxy-port")
	a.Type("id:proxy-port", port)
	a.Type("id:proxy-user", "viewer")
	connect := func() {
		a.Type("id:proxy-password", "test-password")
		a.Press("id:connect")
	}
	warn := func(host ssh.Signer) {
		t.Helper()
		connect()
		accept(host, false)
		a.WaitFor("id:ssh-warning", timeout)
		if got := a.Find("id:ssh-fingerprint").Text; got != ssh.FingerprintSHA256(host.PublicKey()) {
			t.Fatalf("wrong SSH fingerprint %q", got)
		}
	}
	host := newHost()
	warn(host)
	if nsgotest.Target() != "" {
		a.Screenshot("ssh-warning")
	}
	a.Press("id:ssh-cancel")
	a.WaitFor("id:connect", timeout)
	if nsgotest.Target() != "" {
		return // Never persist a test host in a separate native app process.
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "FerryVNC", "ssh_hosts.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("cancel created a trust record")
	}
	confirm := func(host ssh.Signer) {
		t.Helper()
		a.Press("id:ssh-continue")
		accept(host, true)
		a.WaitFor("id:error", timeout)
		connect()
		accept(host, true) // A subsequent connection needs no prompt.
		a.WaitFor("id:error", timeout)
	}
	warn(host)
	confirm(host)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	replacement := newHost()
	warn(replacement)
	if !strings.Contains(a.Find("id:ssh-previous").Text, ssh.FingerprintSHA256(host.PublicKey())) {
		t.Fatal("missing previous host fingerprint")
	}
	a.Press("id:ssh-cancel")
	a.WaitFor("id:connect", timeout)
	connect()
	accept(host, true) // Declining the change kept the original fingerprint.
	a.WaitFor("id:error", timeout)
	warn(replacement)
	confirm(replacement)
}
