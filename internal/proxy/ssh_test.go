package proxy

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

func sshTestKey(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer, key
}

func sshListener(t *testing.T, known ssh.PublicKey) (*net.TCPListener, Config) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("AppData", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ln.SetDeadline(time.Now().Add(6 * time.Second))
	dir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var entry string
	if known != nil {
		entry = knownhosts.Line([]string{ln.Addr().String()}, known) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "known_hosts"), []byte(entry), 0600); err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	return ln, Config{Kind: SSH, Host: host, Port: port, User: "viewer"}
}

// Echo only the requested direct-tcpip channel. The client must leave
// desktop.invalid for the SSH server to resolve.
func serveSSH(ln net.Listener, config *ssh.ServerConfig) {
	raw, err := ln.Accept()
	if err != nil {
		return
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(6 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(raw, config)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	open, ok := <-channels
	if !ok || open.ChannelType() != "direct-tcpip" {
		return
	}
	var dst struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}
	if ssh.Unmarshal(open.ExtraData(), &dst) != nil || dst.Host != "desktop.invalid" || dst.Port != 5901 {
		open.Reject(ssh.Prohibited, "unexpected destination")
		return
	}
	ch, requests, err := open.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	io.Copy(ch, ch)
	conn.Wait() // Closing the forwarded connection must also close its SSH transport.
}

func TestSSHForward(t *testing.T) {
	host, _ := sshTestKey(t)
	user, key := sshTestKey(t)
	rejected := errors.New("authentication rejected")
	server := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if c.User() == "viewer" && string(password) == "test-password" {
				return nil, nil
			}
			return nil, rejected
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "viewer" && bytes.Equal(k.Marshal(), user.PublicKey().Marshal()) {
				return nil, nil
			}
			return nil, rejected
		},
	}
	server.AddHostKey(host)
	// OpenSSH may save just the Ed25519 key of a multi-key server.
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ssh.NewSignerFromKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	server.AddHostKey(other)
	for _, tc := range []struct {
		name, password string
		known          ssh.PublicKey
		keyFile, ok    bool
	}{
		{"password", "test-password", host.PublicKey(), false, true},
		{"agent", "", host.PublicKey(), false, true},
		{"encrypted key", "unlock", host.PublicKey(), true, true},
		{"wrong password", "wrong", host.PublicKey(), false, false},
		{"unknown host", "test-password", nil, false, false},
		{"changed host", "test-password", user.PublicKey(), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, c := sshListener(t, tc.known)
			if tc.name == "agent" {
				testAgent(t, key)
			}
			if tc.keyFile {
				block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("unlock"))
				if err != nil {
					t.Fatal(err)
				}
				c.KeyFile = "~/.ssh/id_ed25519"
				path := filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519")
				if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
					t.Fatal(err)
				}
			}
			dial, err := c.Dialer(tc.password)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { serveSSH(ln, server); close(done) }()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			conn, err := dial(ctx, "tcp", "desktop.invalid:5901")
			cancel() // The RFB session outlives its dial context.
			if err != nil {
				if tc.ok || errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				var keyErr *HostKeyWarning
				if tc.known == nil || !bytes.Equal(tc.known.Marshal(), host.PublicKey().Marshal()) {
					if !errors.As(err, &keyErr) || (len(keyErr.Previous) == 0) != (tc.known == nil) {
						t.Fatalf("expected host key rejection, got %v", err)
					}
				}
				return
			}
			defer conn.Close()
			if !tc.ok {
				t.Fatal("accepted untrusted host or wrong password")
			}
			if err := conn.SetDeadline(time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("expired deadline: %v", err)
			}
			if err := conn.SetReadDeadline(time.Time{}); err != nil {
				t.Fatal(err)
			}
			if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, "RFB"); err != nil {
				t.Fatal(err)
			}
			data := make([]byte, 3)
			if _, err := io.ReadFull(conn, data); err != nil || string(data) != "RFB" {
				t.Fatalf("echo %q: %v", data, err)
			}
			conn.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("SSH transport still open")
			}
		})
	}
}

func TestSSHCancelHandshake(t *testing.T) {
	host, _ := sshTestKey(t)
	ln, c := sshListener(t, host.PublicKey())
	dial, err := c.Dialer("test-password")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := dial(ctx, "tcp", "desktop.invalid:5901")
		done <- err
	}()
	raw, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(raw, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel() // The proxy has accepted TCP but has not sent its SSH banner.
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled handshake: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not unblock the SSH handshake")
	}
}

func testAgent(t *testing.T, key ed25519.PrivateKey) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix SSH agent socket")
	}
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "ferry-agent")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	t.Setenv("SSH_AUTH_SOCK", socket)
	go func() {
		if conn, err := listener.Accept(); err == nil {
			defer conn.Close()
			agent.ServeAgent(keyring, conn)
		}
	}()
}
