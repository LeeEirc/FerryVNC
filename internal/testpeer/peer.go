// Package testpeer provides the small loopback fixture shared by session and UI tests.
package testpeer

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

type Peer struct {
	net.Conn
	t *testing.T
}

func New(t *testing.T, conn net.Conn) Peer { return Peer{conn, t} }

func (p Peer) Send(b []byte) {
	p.t.Helper()
	if _, err := p.Write(b); err != nil {
		p.t.Fatal(err)
	}
}
func (p Peer) ReadN(n int) []byte {
	p.t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(p, b); err != nil {
		p.t.Fatal(err)
	}
	return b
}
func (p Peer) Want(b []byte) {
	p.t.Helper()
	if got := p.ReadN(len(b)); !bytes.Equal(got, b) {
		p.t.Fatalf("got %x want %x", got, b)
	}
}
func (p Peer) FT(kind, param byte, size uint32, data string) {
	b := []byte{7, kind, param, 0}
	b = binary.BigEndian.AppendUint32(b, size)
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	p.Send(append(b, data...))
}
func (p Peer) Request(k byte) string {
	p.t.Helper()
	b := p.ReadN(12)
	if b[0] != 7 || b[1] != k {
		p.t.Fatalf("want type 7/%d, got %x", k, b)
	}
	return string(p.ReadN(int(binary.BigEndian.Uint32(b[8:]))))
}
func Accept(t *testing.T, ln net.Listener, minor int) Peer {
	t.Helper()
	p := AcceptInit(t, ln, minor, DesktopName)
	p.ReadN(20)
	p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4)
	p.ReadN(10)
	return p
}

const DesktopName = "test desktop"

// AcceptInit stops after ServerInit. A file-only client sends no frame request.
func AcceptInit(t *testing.T, ln net.Listener, minor int, name string) Peer {
	t.Helper()
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	nc.SetDeadline(time.Now().Add(5 * time.Second))
	p := New(t, nc)
	p.Send([]byte(fmt.Sprintf("RFB 003.%03d\n", minor)))
	p.Want([]byte("RFB 003.003\n"))
	p.Send([]byte{0, 0, 0, 1})
	p.Want([]byte{1})
	init := append([]byte{0, 2, 0, 2}, make([]byte, 16)...)
	init = binary.BigEndian.AppendUint32(init, uint32(len(name)))
	p.Send(append(init, name...))
	return p
}
