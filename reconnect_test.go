package main

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAutoReconnect(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	const timeout = 4 * time.Second
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:advanced")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:disconnect", timeout)
	p.Close()
	a.WaitFor("id:cancel", timeout)
	second := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:disconnect", timeout)
	if a.Exists("id:panel") {
		t.Fatal("unexpected file activity on reconnect")
	}
	// A connection cut in the middle of a Tight block is also retryable.
	second.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 7, 0, 16, 0x78, 0x9c, 0x01})
	second.Close()
	a.WaitFor("id:cancel", timeout)
	a.Press("id:cancel")
	a.WaitFor("id:connect", timeout)
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:disconnect", timeout)
	a.Press("id:disconnect")
	a.WaitFor("id:connect", timeout)
	if a.Exists("id:error") {
		t.Fatal("manual disconnect triggered retry")
	}
}

func TestReconnectErrors(t *testing.T) {
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, io.ErrShortWrite, net.ErrClosed, context.DeadlineExceeded,
		&net.OpError{Op: "dial", Err: io.ErrClosedPipe},
		&net.OpError{Op: "socks connect", Err: &net.OpError{Op: "read", Err: errors.New("connection reset")}}} {
		if !networkFailure(err) {
			t.Fatal("expected retry for", err)
		}
	}
	for _, err := range []error{context.Canceled, rfb.ErrAuth, rfb.ErrProtocol, rfb.ErrSecurity,
		rfb.ErrCertificateChanged, &proxy.HostKeyWarning{},
		&net.OpError{Op: "socks connect", Err: errors.New("login rejected")},
		&net.OpError{Op: "socks connect", Err: &net.OpError{Op: "dial", Err: context.Canceled}}} {
		if networkFailure(err) {
			t.Fatal("unexpected retry for", err)
		}
	}
}

func TestSOCKS5ReconnectErrors(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	dial, err := (proxy.Config{Kind: proxy.SOCKS5, Host: host, Port: port, User: "u"}).Dialer("p")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	connect := func() error {
		conn, err := dial(ctx, "tcp", "desktop.invalid:5900")
		if conn != nil {
			conn.Close()
		}
		return err
	}
	result := make(chan error, 1)
	go func() { result <- connect() }()
	ln.SetDeadline(deadline)
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	p := testpeer.New(t, conn)
	p.Want([]byte{5, 2, 0, 2})
	p.Send([]byte{5, 2})
	p.Want([]byte{1, 1, 'u', 1, 'p'})
	p.Send([]byte{1, 1}) // Username/password authentication rejected.
	if err := <-result; err == nil || networkFailure(err) {
		t.Fatal("expected a non-retryable SOCKS5 login rejection, got", err)
	}
	ln.Close()
	if err := connect(); ctx.Err() != nil || !networkFailure(err) {
		t.Fatal("expected a retryable SOCKS5 gateway connection failure, got", err)
	}
}

func TestReconnectFavorite(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use a temporary favorites folder in the headless process")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	a := startUI(t, Root)
	a.Type("id:host", "localhost")
	a.Press("id:advanced")
	a.Press("id:separate-downloads")
	a.Press("id:auto-reconnect")
	a.Press("id:view-only")
	if !a.Find("id:enable-files").Props.Disabled || a.Exists("id:separate-downloads") {
		t.Fatal("view-only mode still offers file transfer")
	}
	a.Press("id:favorite")
	saved, err := loadProfiles()
	want := profile{Host: "localhost", Port: "5900", AutoReconnect: true, ViewOnly: true}
	if err != nil || len(saved) != 1 || saved[0] != want {
		t.Fatal("saved view-only profile", saved, err)
	}
	a.Press("id:new")
	a.Press("role:button localhost:5900")
	a.Press("id:favorite")
	if saved, err := loadProfiles(); err != nil || len(saved) != 0 {
		t.Fatal("favorite did not restore view-only and reconnect settings", err)
	}
}
