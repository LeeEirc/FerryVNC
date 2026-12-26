package session

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

// Use the regular RFB handshake over a synchronous pipe so synctest can
// advance directly to the next request without real network timing.
type frameListener struct {
	net.Listener
	server net.Conn
}

func (l frameListener) Accept() (net.Conn, error) { return l.server, nil }

func frameSession(t *testing.T) (*Session, testpeer.Peer) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	var s *Session
	done := make(chan error, 1)
	go func() {
		var err error
		s, err = Dial(t.Context(), "localhost:5900", Options{
			Files: true,
			Dial:  func(context.Context, string, string) (net.Conn, error) { return client, nil },
		})
		done <- err
	}()
	p := testpeer.Accept(t, frameListener{server: server}, 6)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, p
}

func TestFrameInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := frameSession(t)
		empty := []byte{0, 0, 0, 0} // Even updates without pixels need a follow-up.
		last := time.Now()
		wantRequest := func(delay time.Duration) {
			t.Helper()
			p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
			if elapsed := time.Since(last); elapsed != delay {
				t.Fatalf("request interval %v, want %v", elapsed, delay)
			}
			last = time.Now()
		}
		for range 2 {
			p.Send(empty)
			wantRequest(0) // No pacing until explicitly enabled.
		}
		for _, fps := range []int{15, 30, 60} {
			interval := time.Second / time.Duration(fps)
			s.SetFrameInterval(interval)
			time.Sleep(5 * time.Millisecond)
			p.Send(empty)
			wantRequest(interval)
		}

		// Change both ways while a request is pending. Multiple responses
		// and repeated settings must not restart the interval or add requests.
		for _, fps := range []int{15, 60} {
			p.Send(empty)
			synctest.Wait()
			time.Sleep(5 * time.Millisecond)
			interval := time.Second / time.Duration(fps)
			s.SetFrameInterval(interval)
			s.SetFrameInterval(interval)
			p.Send(empty)
			wantRequest(interval)
		}
		s.SetFrameInterval(time.Second / 30)
		time.Sleep(time.Second)
		s.Key('a', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'}) // No idle polling.
		p.Send(empty)
		wantRequest(time.Second) // The idle period already covered the interval.
	})
}

func TestDeferredFramePriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := frameSession(t)
		s.SetFrameInterval(time.Second / 15)
		start := time.Now()
		update := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 1, 2, 3, 0}
		p.Send(update)
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		p.Send(update)
		synctest.Wait()
		if err := s.flushInput(); err != nil { // Before an upload block.
			t.Fatal(err)
		}
		s.Key('x', true)
		s.Pointer(1, 1, 1)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'x', 5, 1, 0, 1, 0, 1})
		refreshed := make(chan error, 1)
		go func() { refreshed <- s.Refresh() }()
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		if err := <-refreshed; err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != 0 {
			t.Fatal("input or manual refresh waited behind an incremental request")
		}
		time.Sleep(time.Second)
		s.Key('x', false)
		p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'x'}) // Refresh consumed the deferred request.

		p.Send(update)
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		p.Send(update)
		synctest.Wait()
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 3, 255, 255, 255, 33})
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 3})
		p.Send(update)
		synctest.Wait()
		s.Pointer(1, 1, 0)
		s.Disconnect()
		p.Want([]byte{5, 0, 0, 1, 0, 1})
		wantClosed(t, p)
		if time.Since(start) != time.Second {
			t.Fatal("resize or disconnect waited behind an incremental request")
		}
	})
}
