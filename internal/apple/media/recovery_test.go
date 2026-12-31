package media

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// Emulate a completed socket switch without leaving the fake clock.
func replaceStream(t *testing.T, r *Receiver) *streams {
	t.Helper()
	conn, peer := net.Pipe()
	t.Cleanup(func() { peer.Close() })
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil {
		r.current.close()
	}
	r.generation++
	s := &streams{stopped: make(chan struct{}), generation: r.generation}
	s.video.conn = conn
	r.current = s
	r.awaitPictureLocked(s)
	return s
}

func TestReconfigureDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Receiver{done: make(chan struct{}), generation: 1}
		defer r.Close()
		first := replaceStream(t, r)
		first.cfg.width = 128
		time.Sleep(4 * time.Second)
		next := replaceStream(t, r)
		r.FrameReady(first.generation) // old decoder
		r.FrameReady(next.generation)  // no answer yet
		if !next.video.awaitingPicture.Load() {
			t.Fatal("prematurely acknowledged a new offer")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-next.stopped:
		default:
			t.Fatal("successive offers extended the deadline")
		}
		if err := r.Run(t.Context(), nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	})
}

func TestReconfigureSuccessAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Receiver{done: make(chan struct{}), generation: 1}
		defer r.Close()
		for range 2 {
			s := replaceStream(t, r)
			s.cfg.width = 96
			time.Sleep(reconfigureTimeout - time.Millisecond)
			r.FrameReady(s.generation)
			if s.video.awaitingPicture.Load() {
				t.Fatal("still requesting keyframes")
			}
			time.Sleep(time.Minute)
			select {
			case <-r.done:
				t.Fatal("idle stream timed out")
			default:
			}
		}
		replaceStream(t, r)
		r.Close()
		time.Sleep(time.Minute)
		if err := r.Run(t.Context(), nil); !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	})
}
