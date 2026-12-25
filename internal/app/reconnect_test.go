package app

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
)

func TestRetryBudget(t *testing.T) {
	if Retry(0).AfterFailure(io.EOF) != 0 {
		t.Fatal("initial login should not retry")
	}
	next := Retry(0).AfterDisconnect(io.EOF, time.Second)
	if next != 1 || next.AfterFailure(net.ErrClosed) != 2 || next.AfterFailure(rfb.ErrAuth) != 0 {
		t.Fatal("unexpected retry after an interrupted session")
	}
	last := Retry(MaxReconnects)
	if last.AfterFailure(io.EOF) != 0 || last.AfterDisconnect(io.EOF, 29*time.Second) != 0 {
		t.Fatal("failed logins and short sessions must share a retry budget")
	}
	if last.AfterDisconnect(io.EOF, 30*time.Second) != 1 || last.AfterDisconnect(context.Canceled, time.Minute) != 0 {
		t.Fatal("stable sessions reset the budget only for network failures")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(next.Wait(ctx), context.Canceled) {
		t.Fatal("a cancelled retry should not proceed")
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
