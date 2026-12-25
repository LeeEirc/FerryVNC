package proxy

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestSSHHostKeyTrust(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	host, _ := sshTestKey(t)
	other, _ := sshTestKey(t)
	old, next := host.PublicKey(), other.PublicKey()
	ln, _ := sshListener(t, old) // Isolates both OpenSSH and app config directories.
	addr := ln.Addr()
	dir, err := os.UserConfigDir()
	must(err)
	app := filepath.Join(dir, "FerryVNC", "ssh_hosts.json")
	system := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	check := func(remote net.Addr, key ssh.PublicKey) error {
		t.Helper()
		cb, err := hostKeyCallback()
		must(err)
		return cb(remote.String(), remote, key)
	}
	warning := func(remote net.Addr, key ssh.PublicKey, previous ...string) *HostKeyWarning {
		t.Helper()
		err := check(remote, key)
		var w *HostKeyWarning
		if !errors.As(err, &w) || w.Address != remote.String() || w.Key == nil ||
			!bytes.Equal(w.Key.Marshal(), key.Marshal()) || !slices.Equal(w.Previous, previous) {
			t.Fatalf("expected warning with previous %v, got %+v (%v)", previous, w, err)
		}
		return w
	}

	must(check(addr, old))
	warning(addr, next, ssh.FingerprintSHA256(old))
	must(os.Remove(system))
	first, stale := warning(addr, old), warning(addr, next)
	for _, path := range []string{app, system} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected file before confirmation: %s (%v)", path, err)
		}
	}
	must(first.Save())
	if _, err := os.Stat(system); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("confirmation modified OpenSSH known_hosts", err)
	}
	before, err := os.ReadFile(app)
	must(err)
	if err := stale.Save(); err == nil {
		t.Fatal("accepted stale confirmation")
	}
	if after, err := os.ReadFile(app); err != nil || !bytes.Equal(before, after) {
		t.Fatal("stale confirmation changed saved keys", err)
	}
	must(check(addr, old))
	warning(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}, old)

	// After an explicit rotation the app's choice wins over OpenSSH, except for revocations.
	entry := []byte(knownhosts.Line([]string{addr.String()}, old) + "\n")
	must(os.WriteFile(system, entry, 0600))
	third, _ := sshTestKey(t)
	stale = warning(addr, third.PublicKey(), ssh.FingerprintSHA256(old))
	must(warning(addr, next, ssh.FingerprintSHA256(old)).Save())
	if err := stale.Save(); err == nil {
		t.Fatal("accepted stale key replacement")
	}
	must(check(addr, next))
	warning(addr, old, ssh.FingerprintSHA256(next))
	if got, err := os.ReadFile(system); err != nil || !bytes.Equal(got, entry) {
		t.Fatal("replacement modified OpenSSH known_hosts", err)
	}
	revoked := "@revoked " + knownhosts.Line([]string{addr.String()}, next) + "\n"
	must(os.WriteFile(system, []byte(revoked), 0600))
	var w *HostKeyWarning
	if err := check(addr, next); err == nil || errors.As(err, &w) {
		t.Fatalf("revoked key must be rejected without confirmation, got %v", err)
	}
}
