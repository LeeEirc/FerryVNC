package rfb

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
)

func TestTCPRTT(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tcp, err := net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	peer, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	// Reading the same socket through TLS must not require a TLS handshake.
	plain := &Conn{nc: tcp}
	secure := &Conn{nc: tls.Client(tcp, &tls.Config{})}
	ra2 := &Conn{nc: &ra2Conn{Conn: tcp}}
	rtt, ok := plain.TCPRTT()
	t.Logf("loopback TCP RTT: %v (available %t)", rtt, ok)
	if ok != (rtt > 0) {
		t.Fatalf("invalid TCP sample: %v, %v", rtt, ok)
	}
	if got, available := secure.TCPRTT(); got != rtt || available != ok {
		t.Fatalf("TLS sample %v, %v differs from TCP %v, %v", got, available, rtt, ok)
	}
	if got, available := ra2.TCPRTT(); got != rtt || available != ok {
		t.Fatalf("RA2 sample %v, %v differs from TCP %v, %v", got, available, rtt, ok)
	}
	tcp.Close()
	if n, err := peer.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("expected EOF without any probe data, got %d bytes, %v", n, err)
	}
	if got, available := secure.TCPRTT(); got != 0 || available {
		t.Fatalf("sample after close: %v, %v", got, available)
	}
}

func TestTCPRTTUnavailable(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	for _, nc := range []net.Conn{a, tls.Client(a, &tls.Config{})} {
		if got, ok := (&Conn{nc: nc}).TCPRTT(); ok || got != 0 {
			t.Fatalf("sample for %T: %v, %v", nc, got, ok)
		}
	}
}
