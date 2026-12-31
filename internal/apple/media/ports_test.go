package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/rtp"
)

func mediaPorts(audio, video int) []byte {
	b := make([]byte, 20)
	b[1], b[3], b[13], b[19] = 1, 1, 1, 1
	binary.BigEndian.PutUint16(b[8:], uint16(audio))
	binary.BigEndian.PutUint16(b[14:], uint16(video))
	return b
}

func TestPendingMediaPorts(t *testing.T) {
	port := func(c *net.UDPConn) int { return c.LocalAddr().(*net.UDPAddr).Port }
	newReceiver := func(t *testing.T, sound bool) *Receiver {
		r, err := New(control{}, 800, 600, sound)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		return r
	}
	handle := func(t *testing.T, r *Receiver, msg []byte, wantOffer bool) []byte {
		t.Helper()
		b, err := r.Handle(msg)
		if err != nil || (len(b) > 0) != wantOffer {
			t.Fatalf("message type %d, expected offer=%t, got %d bytes, %v", msg[1], wantOffer, len(b), err)
		}
		return b
	}
	t.Run("default ports", func(t *testing.T) {
		r := newReceiver(t, false)
		v1, v2 := listener(t), listener(t)
		r.peer.Port = port(v1) - 1
		if b, err := r.Offer(); err != nil || len(b) == 0 {
			t.Fatal("missing default offer", err)
		}
		handle(t, r, mediaPorts(0, port(v2)), false)
		if b, err := r.Offer(); err != nil || b != nil {
			t.Fatal("fallback probe superseded announced ports", err)
		}
		answer := testAnswer(t, message{}.number(1, 77), false)
		handle(t, r, answer, true)
		handle(t, r, answer, false)
		if c := r.current.video.conn; c.RemoteAddr().(*net.UDPAddr).Port != port(v2) {
			t.Fatal("still using the default endpoint", c.RemoteAddr())
		}
	})
	t.Run("reverted and audio only", func(t *testing.T) {
		r := newReceiver(t, true)
		a1, a2, v := listener(t), listener(t), listener(t)
		p1, p2 := mediaPorts(port(a1), port(v)), mediaPorts(port(a2), port(v))
		answer := testAnswer(t, message{}.number(1, 77), true)
		handle(t, r, p1, true)
		handle(t, r, p2, false)
		handle(t, r, p1, false)
		handle(t, r, answer, false)
		handle(t, r, p1, true) // a fresh negotiation after the answer
		handle(t, r, p2, false)
		handle(t, r, answer, true)
		handle(t, r, answer, false)
		if c := r.current.audio.conn; c == nil || c.RemoteAddr().(*net.UDPAddr).Port != port(a2) {
			t.Fatal("missed audio-only port change")
		}
	})
	videoKeys := func(offer []byte) []byte { return offer[128+int(binary.BigEndian.Uint16(offer[10:])):] }
	// Check receiver reports and authenticated packets using the exact offer
	// the peer answered. A replacement offer would invalidate these keys.
	checkDelivery := func(t *testing.T, r *Receiver, audio, video *net.UDPConn, offer []byte) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		done := make(chan error, 1)
		got := make(chan byte, 2)
		go func() {
			done <- r.Run(ctx, func(p *rtp.Packet, audio bool) error {
				if !audio {
					r.FrameReady(r.VideoFormat().Generation)
				}
				got <- p.PayloadType
				return nil
			})
		}()
		send := func(peer *net.UDPConn, keys []byte, pt byte, id uint32) {
			t.Helper()
			addr, _ := feedback(t, peer, serverContext(t, keys))
			p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SequenceNumber: 1, SSRC: id}, Payload: []byte{1}}
			raw, err := p.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			wire, err := serverContext(t, keys[keySize:]).EncryptRTP(nil, raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := peer.WriteToUDP(wire, addr); err != nil {
				t.Fatal(err)
			}
			select {
			case recv := <-got:
				if recv != pt {
					t.Fatalf("wrong payload type %d", recv)
				}
			case err := <-done:
				t.Fatal("early receiver exit", err)
			case <-ctx.Done():
				t.Fatal("lost packet on negotiated port", pt)
			}
		}
		if audio != nil {
			send(audio, offer[36:128], audioPT, 13)
		}
		send(video, videoKeys(offer), videoPT, 77)
		r.mu.Lock()
		recovered := r.recovery == nil
		r.mu.Unlock()
		if !recovered {
			t.Fatal("new picture did not end recovery")
		}
		r.Close()
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	}
	t.Run("video only default", func(t *testing.T) {
		r := newReceiver(t, false)
		v := listener(t)
		r.peer.Port = port(v) - 1
		offer, err := r.Offer()
		if err != nil || len(offer) == 0 {
			t.Fatal("missing default offer", err)
		}
		// A late notice drops the unused audio port, leaving video intact.
		handle(t, r, mediaPorts(0, port(v)), false)
		handle(t, r, testAnswer(t, message{}.number(1, 77), false), false)
		checkDelivery(t, r, nil, v, offer)
	})
	t.Run("video only resize", func(t *testing.T) {
		r := newReceiver(t, false)
		a, v := listener(t), listener(t)
		first := handle(t, r, mediaPorts(0, port(v)), true)
		feedback(t, v, serverContext(t, videoKeys(first)))
		answer := testAnswer(t, message{}.number(1, 77), false)
		handle(t, r, answer, false)
		offer, err := r.Resize(960, 540)
		if err != nil || len(offer) == 0 {
			t.Fatal("missing resize offer", err)
		}
		handle(t, r, mediaPorts(port(a), port(v)), false)
		handle(t, r, answer, false)
		checkDelivery(t, r, nil, v, offer)
	})
	t.Run("resize", func(t *testing.T) {
		r := newReceiver(t, true)
		a1, v1, a2, v2 := listener(t), listener(t), listener(t), listener(t)
		p1, p2 := mediaPorts(port(a1), port(v1)), mediaPorts(port(a2), port(v2))
		handle(t, r, p1, true)
		handle(t, r, testAnswer(t, message{}.number(1, 77), true), false)
		first, err := r.Resize(960, 540)
		if err != nil || len(first) == 0 {
			t.Fatal("missing resize offer", err)
		}
		deadline := r.recovery
		handle(t, r, p1, false)
		handle(t, r, mediaPorts(port(a1), port(v2)), false)
		if b, err := r.Resize(1280, 720); err != nil || b != nil {
			t.Fatal("overlapping resize", err)
		}
		handle(t, r, p2, false)
		handle(t, r, p2, false)
		if _, err := r.Handle(mediaPorts(port(v2), port(v2))); !errors.Is(err, badMessage) {
			t.Fatal("invalid port pair accepted", err)
		}
		// This answer already matches the latest layout. Only the change
		// in UDP endpoints requires another offer and fresh keys.
		answer := testAnswer(t, message{}.number(1, 77).number(4, 1280).number(5, 720), true)
		next := handle(t, r, answer, true)
		if deadline == nil || r.recovery != deadline || r.generation != 3 || bytes.Equal(first[20:128], next[20:128]) {
			t.Fatal("expected one fresh offer sharing the original deadline")
		}
		desc, err := description(videoKeys(next)[92:], 5)
		if err != nil || desc.n[4] != 1280 || desc.n[5] != 720 {
			t.Fatal("lost pending layout", err)
		}
		handle(t, r, p2, false)
		handle(t, r, answer, false)
		checkDelivery(t, r, a2, v2, next)
	})
}

func TestPendingPortDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Receiver{done: make(chan struct{}), generation: 1}
		defer r.Close()
		replaceStream(t, r)
		time.Sleep(reconfigureTimeout - time.Millisecond)
		if b, err := r.Handle(mediaPorts(12000, 12001)); err != nil || b != nil {
			t.Fatal("unexpected parallel offer", err)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		select {
		case <-r.done:
		default:
			t.Fatal("port announcement extended recovery")
		}
		if err := r.Run(t.Context(), nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("wrong recovery error", err)
		}
		if b, err := r.Handle(mediaPorts(12002, 12003)); !errors.Is(err, net.ErrClosed) || b != nil {
			t.Fatal("reopened closed receiver", err)
		}
	})
}
