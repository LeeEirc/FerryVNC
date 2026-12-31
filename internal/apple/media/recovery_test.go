package media

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestKeyframeRetryAfterLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Receiver{done: make(chan struct{})}
		defer r.Close()
		conn, peer := net.Pipe()
		defer peer.Close()
		go io.Copy(io.Discard, peer) // ignore all feedback, including the first retry
		s := &streams{generation: 1, cfg: configuration{width: 128}, stopped: make(chan struct{})}
		r.current = s
		s.video.conn, s.video.network = conn, &r.network
		if err := s.video.setup(make([]byte, 2*keySize)); err != nil {
			t.Fatal(err)
		}
		go s.video.receive(false, nil)
		want := func(n uint64) {
			t.Helper()
			synctest.Wait()
			if got := r.NetworkStats().VideoKeyframes; got != n {
				t.Fatalf("sent %d keyframe requests, want %d", got, n)
			}
		}
		want(1)
		r.FrameReady(1)
		time.Sleep(50 * time.Millisecond)
		s.video.abandon(1) // loss inside the startup PLI rate limit
		want(1)
		time.Sleep(2 * time.Second)
		want(3)
		r.FrameReady(1)
		time.Sleep(10 * time.Second)
		want(3)

		// A decoder can detect a broken picture even with no RTP gap.
		r.FrameLost(1)
		r.FrameReady(0) // stale decoder must not stop retries
		time.Sleep(6 * time.Second)
		want(10) // immediate PLI and six reports, no negotiation timeout
		r.FrameReady(1)
		r.FrameLost(0)
		time.Sleep(2 * time.Second)
		want(10)
		if err := r.RequestKeyframe(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		want(11) // manual refresh does not arm retries on an idle desktop
	})
}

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
