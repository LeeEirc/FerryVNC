package media

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/rtp"
)

// Keep the real connected socket for packets, clocks and cancellation. Only
// inject the OS errors, which otherwise depend on how each OS handles ICMP.
type audioFaultConn struct {
	net.Conn
	reads    int
	failRead func(int) error
}

func (c *audioFaultConn) Read(b []byte) (int, error) {
	c.reads++
	if err := c.failRead(c.reads); err != nil {
		return 0, &net.OpError{Op: "read", Net: "udp", Err: err}
	}
	return c.Conn.Read(b)
}

func (*audioFaultConn) Write([]byte) (int, error) {
	return 0, &net.OpError{Op: "write", Net: "udp", Err: errors.New("feedback unavailable")}
}

func TestAudioReceiveRecovery(t *testing.T) {
	r, err := New(control{}, 800, 600, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, v := listener(t), listener(t)
	offer, err := r.start(a.LocalAddr().(*net.UDPAddr).Port, v.LocalAddr().(*net.UDPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	video := offer[128+int(binary.BigEndian.Uint16(offer[10:])):]
	aTarget, _ := feedback(t, a, serverContext(t, offer[36:]))
	vTarget, _ := feedback(t, v, serverContext(t, video))
	aTx, vTx := serverContext(t, offer[82:]), serverContext(t, video[46:])
	if _, err = r.Handle(testAnswer(t, message{}.number(1, 77), true)); err != nil {
		t.Fatal(err)
	}
	r.current.audio.conn = &audioFaultConn{Conn: r.current.audio.conn, failRead: func(n int) error {
		if n == 2 {
			return errors.New("transient socket error")
		}
		return nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	type event struct {
		audio bool
		seq   uint16
		stats NetworkStats
	}
	got := make(chan event, 8)
	done := make(chan error, 1)
	go func() {
		done <- r.Run(ctx, func(p *rtp.Packet, audio bool) error {
			got <- event{audio, p.SequenceNumber, r.NetworkStats()}
			if audio && p.SequenceNumber == 1 {
				// Even an application error implementing net.Error is terminal.
				return &net.OpError{Op: "write", Err: errors.New("delivery failed")}
			}
			return nil
		})
	}()
	send := func(seq uint16, audio bool) {
		t.Helper()
		conn, target, tx, pt, id := v, vTarget, vTx, byte(videoPT), uint32(77)
		if audio {
			conn, target, tx, pt, id = a, aTarget, aTx, audioPT, 13
		}
		p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SSRC: id, SequenceNumber: seq}, Payload: []byte{1}}
		raw, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		wire, err := tx.EncryptRTP(nil, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = conn.WriteToUDP(wire, target); err != nil {
			t.Fatal(err)
		}
	}
	want := func(seq uint16, audio bool, retries uint64) {
		t.Helper()
		select {
		case e := <-got:
			if e.audio != audio || e.seq != seq || e.stats.AudioRetries < retries || e.stats.AudioRetrying || (audio && e.stats.AudioStopped) {
				t.Fatalf("unexpected delivery %+v", e)
			}
		case err := <-done:
			t.Fatal("receiver exited early", err)
		case <-ctx.Done():
			t.Fatal("delivery stalled", r.NetworkStats())
		}
	}
	// The first retry is a failed receiver report. A read error between
	// packets spans the RTP sequence wrap on the same UDP endpoint.
	send(65535, true)
	want(65535, true, 1)
	send(0, true)
	want(0, true, 2)
	send(1, true)
	want(1, true, 2)
	for !r.NetworkStats().AudioStopped && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	send(42, false)
	want(42, false, 2)
	cancel()
	select {
	case err := <-done:
		if st := r.NetworkStats(); !errors.Is(err, context.Canceled) || st.AudioRetrying || st.AudioStopped {
			t.Fatal("stale state after shutdown", err, st)
		}
	case <-time.After(time.Second):
		t.Fatal("receiver did not stop")
	}
}

func TestAudioRetryBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, peer := net.Pipe()
		defer c.Close()
		defer peer.Close()
		r := new(Receiver)
		s := &streams{stopped: make(chan struct{})}
		fault := &audioFaultConn{Conn: c, failRead: func(int) error { return errors.New("offline") }}
		s.audio.conn = fault
		s.audio.nextReport = time.Now().Add(time.Minute)
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.receiveAudio(s, nil)
		}()
		for i, delay := range []time.Duration{50, 100, 200, 400, 500, 500} {
			time.Sleep(delay*time.Millisecond - time.Nanosecond)
			synctest.Wait()
			if st := r.NetworkStats(); !st.AudioRetrying || st.AudioStopped || st.AudioRetries != uint64(i) {
				t.Fatalf("attempt %d: %+v", i, st)
			}
			time.Sleep(time.Nanosecond)
		}
		synctest.Wait()
		close(s.stopped)
		synctest.Wait()
		select {
		case <-done:
			if fault.reads != 7 {
				t.Fatalf("expected initial read and six retries, got %d", fault.reads)
			}
		default:
			t.Fatal("retry delay prevented cancellation")
		}
		fault.failRead = func(int) error { return net.ErrClosed }
		s.stopped = make(chan struct{})
		r.receiveAudio(s, nil)
		if st := r.NetworkStats(); st.AudioRetrying || !st.AudioStopped || st.AudioRetries != 6 {
			t.Fatal("closed socket was retried", st)
		}
	})
}
