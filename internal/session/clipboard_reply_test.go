package session

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// Model a slow uplink while the peer can still send frames and notifications.
type stalledClipboard struct {
	net.Conn
	started, resume chan struct{}
	unblock         func()
	first           sync.Once
}

func (c *stalledClipboard) Write(b []byte) (int, error) {
	if len(b) >= 12 && b[0] == 6 && b[8] == 16 { // Extended Clipboard Provide
		c.first.Do(func() {
			close(c.started)
			<-c.resume
		})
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
	if err := s.SetClipboard(strings.Repeat("x", 12<<20)); err != nil {
		t.Fatal(err)
	}
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
	request := []byte{3, 0, 0, 0, 255, 255, 255, 252, 2, 0, 0, 1}
	p.Send(request)
	select {
	case <-c.started:
	case <-time.After(4 * time.Second):
		t.Fatal("missing clipboard reply")
	}
	// Three requests for the same 12 MiB snapshot and 34 notifications
	// used to disconnect on the byte and message limits respectively.
	p.Send(bytes.Repeat(request, 2))
	p.Send(bytes.Repeat([]byte{3, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1}, 34))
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
	case <-s.Done():
		t.Fatal(s.Err())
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
