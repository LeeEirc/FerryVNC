package session

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/video"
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

func TestInteractivePull(t *testing.T) {
	for _, tc := range []struct {
		name             string
		input            func(*Session)
		wire             []byte
		fast, switchRate bool
	}{
		{"key", func(s *Session) { s.Key('a', true) }, []byte{4, 1, 0, 0, 0, 0, 0, 'a'}, true, false},
		{"click", func(s *Session) { s.Pointer(1, 0, 1) }, []byte{5, 1, 0, 1, 0, 0}, true, false},
		{"drag", func(s *Session) { s.Pointer(1, 1, 1) }, []byte{5, 1, 0, 1, 0, 1}, true, false},
		{"hover", func(s *Session) { s.Pointer(1, 0, 0) }, []byte{5, 0, 0, 1, 0, 0}, false, false},
		{"mode change", func(s *Session) { s.Key('a', true) }, []byte{4, 1, 0, 0, 0, 0, 0, 'a'}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, p := frameSession(t)
				if tc.name == "drag" {
					s.Pointer(0, 0, 1)
					p.Want([]byte{5, 1, 0, 0, 0, 0})
				}
				const interval = time.Second / 15
				pull := []byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2}
				s.SetFrameInterval(interval)
				p.Send(videoPixel())
				p.Want(pull)
				start := time.Now()
				p.Send(videoPixel())
				time.Sleep(5 * time.Millisecond)
				tc.input(s)
				p.Want(tc.wire)
				if time.Since(start) != 5*time.Millisecond {
					t.Fatal("input blocked behind frame pacing")
				}
				p.Want(pull)
				want := interval
				if tc.fast {
					want = interval / 2
				}
				if elapsed := time.Since(start); elapsed != want {
					t.Fatalf("pull at %v, want %v", elapsed, want)
				}
				p.Send(videoPixel())
				want = 2 * interval
				if tc.switchRate {
					time.Sleep(5 * time.Millisecond)
					s.SetFrameInterval(time.Second / 60)
					want = interval/2 + time.Second/60
				}
				p.Want(pull)
				if elapsed := time.Since(start); elapsed != want {
					t.Fatalf("next pull at %v, want %v", elapsed, want)
				}
			})
		})
	}
}

func TestFrameCostsFollowDamage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := frameSession(t)
		send := func(wait time.Duration) {
			msg := videoPixel()
			p.Send(msg[:16])
			p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
			time.Sleep(wait)
			p.Send(msg[16:])
			synctest.Wait()
		}
		send(20 * time.Millisecond)
		first := time.Now()
		send(4 * time.Millisecond)
		dirty, cost := s.TakeFrameUpdates()
		send(time.Millisecond)
		if len(dirty) != 2 || cost.FirstReady != first || cost.Updates != 2 || cost.Receive != 24*time.Millisecond || cost.Bytes != 40 || cost.Areas[video.Raw] != 2 {
			t.Fatalf("mismatched aggregate: %v %+v", dirty, cost)
		}
		if _, c := s.TakeFrameUpdates(); c.Bytes != 20 || c.Updates != 1 || c.Receive != time.Millisecond || c.Areas[video.Raw] != 1 {
			t.Fatal("next frame included earlier work", c)
		}
		if _, c := s.TakeFrameUpdates(); c != (UpdateCost{}) {
			t.Fatal("empty snapshot has cost", c)
		}
	})
}
