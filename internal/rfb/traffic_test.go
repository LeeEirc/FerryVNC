package rfb

import (
	"io"
	"net"
	"testing"
)

// A transport may transfer some bytes before reporting a failure.
type partialIO struct{ net.Conn }

func (partialIO) Read([]byte) (int, error)  { return 3, io.EOF }
func (partialIO) Write([]byte) (int, error) { return 2, io.ErrClosedPipe }

func TestTrafficPartialIO(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	counts := &Traffic{}
	c := &Conn{nc: partialIO{a}, traffic: counts}
	var buf [10]byte
	if n, err := (trafficReader{c.nc, counts}).Read(buf[:]); n != 3 || err != io.EOF {
		t.Fatal("counting changed the read result", n, err)
	}
	if err := c.send(buf[:]); err != io.ErrClosedPipe {
		t.Fatal("counting changed the write error", err)
	}
	if rx, tx := counts.Bytes(); rx != 3 || tx != 2 {
		t.Fatalf("counted %d received, %d sent", rx, tx)
	}
}
