package session

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"
)

// Model a slow uplink while the peer can still send frames and notifications.
type stalledClipboard struct {
	net.Conn
	started, resume chan struct{}
	unblock         func()
}

func (c *stalledClipboard) Write(b []byte) (int, error) {
	if len(b) >= 12 && b[0] == 6 && b[8] == 16 { // Extended Clipboard Provide
		close(c.started)
		<-c.resume
	}
	return c.Conn.Write(b)
}

func (c *stalledClipboard) Close() error {
	err := c.Conn.Close()
	c.unblock()
	return err
}

func TestDesktopDuringClipboardReply(t *testing.T) {
	c := &stalledClipboard{started: make(chan struct{}), resume: make(chan struct{})}
	c.unblock = sync.OnceFunc(func() { close(c.resume) })
	defer c.unblock()
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		var err error
		c.Conn, err = (&net.Dialer{}).DialContext(ctx, network, addr)
		return c, err
	}
	s, p := connectWith(t, Options{Dial: dial}, 3)
	s.TakeDamage()
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	if err := s.SetClipboard("local text"); err != nil {
		t.Fatal(err)
	}
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 252, 2, 0, 0, 1})
	select {
	case <-c.started:
	case <-time.After(time.Second):
		t.Fatal("missing clipboard reply")
	}
	// All three actions need a reply but none may stall the next frame.
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 252, 4, 0, 0, 0})
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 47, 22, 33, 0})
	select {
	case <-s.Frames():
		s.Frame(func(pix []byte, _, _ int) {
			if pix[0] != 47 {
				t.Error("stale frame")
			}
		})
	case <-time.After(time.Second):
		t.Fatal("clipboard reply blocked incoming frame")
	}
	// Closing the session must interrupt the write and stop both writers.
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("closing a session with pending clipboard replies stalled")
	}
}
