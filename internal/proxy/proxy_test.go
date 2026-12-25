package proxy

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestProxyConfig(t *testing.T) {
	if d, err := (Config{}).Dialer(""); d != nil || err != nil {
		t.Fatal("direct should use the default dialer", err)
	}
	socks := Config{Kind: SOCKS5, Host: "[::1]", Port: "1080"}
	if addr, err := socks.Gateway(); err != nil || addr != "[::1]:1080" {
		t.Fatal(addr, err)
	}
	for _, c := range []Config{
		{Kind: "unsupported"}, {Host: "gateway"}, {Kind: SSH, Host: "gateway", Port: "22"},
		{Kind: SOCKS5, Host: "gateway:1080", Port: "1080"}, {Kind: SOCKS5, Host: "gateway", Port: "0"},
		{Kind: SOCKS5, Host: "gateway", Port: "1080", User: "user"},
	} {
		if _, err := c.Dialer(""); err == nil {
			t.Fatal("invalid settings accepted", c)
		}
	}
	if _, err := socks.Dialer("missing-user"); err == nil {
		t.Fatal("missing SOCKS5 username")
	}
	socks.User = "viewer"
	if _, err := socks.Dialer(strings.Repeat("a", 256)); err == nil {
		t.Fatal("oversized password")
	}
}

func TestSOCKS5Anonymous(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(4 * time.Second)
	ln.SetDeadline(deadline)
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	dial, err := (Config{Kind: SOCKS5, Host: host, Port: port}).Dialer("")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		conn, err := dial(ctx, "tcp", "127.0.0.1:5900")
		if err == nil {
			cancel()
			conn.SetWriteDeadline(deadline)
			_, err = conn.Write([]byte("RFB"))
			conn.Close()
		}
		done <- err
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	peer := testpeer.New(t, conn)
	peer.Want([]byte{5, 1, 0})
	peer.Send([]byte{5, 0})
	peer.Want([]byte{5, 1, 0, 1, 127, 0, 0, 1, 0x17, 0x0c})
	peer.Send([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	peer.Want([]byte("RFB"))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
