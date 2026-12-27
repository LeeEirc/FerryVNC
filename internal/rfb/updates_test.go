package rfb_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func fenceMessage(flags uint32, data ...byte) []byte {
	b := binary.BigEndian.AppendUint32([]byte{248, 0, 0, 0}, flags)
	return append(append(b, byte(len(data))), data...)
}

func TestContinuousUpdatesNegotiation(t *testing.T) {
	c, p := openWire(t, 8, &rfb.Config{QueueUpdate: func(bool) {}})
	if continuous, fence := c.UpdateSupport(); continuous || fence {
		t.Fatal("advertising extensions must not imply peer support")
	}
	for _, err := range []error{c.SetContinuousUpdates(true), c.SetContinuousUpdates(false), c.ProbeFence(), c.ReplyFence(rfb.FenceRequestEvent{})} {
		if !errors.Is(err, rfb.ErrUpdateUnsupported) {
			t.Fatal("unexpected unconfirmed extension write", err)
		}
	}
	done := receive(c, rfb.UpdateSupportEvent{}, rfb.BellEvent{})
	p.Send([]byte{150, 2})
	check(t, <-done)
	if continuous, fence := c.UpdateSupport(); !continuous || fence {
		t.Fatal("ContinuousUpdates should be confirmed independently")
	}
	done = async(func() error { return c.SetContinuousUpdates(true) })
	p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 3, 0, 3})
	check(t, <-done)
	done = receive(c, rfb.ResizeEvent{Width: 300, Height: 400}, rfb.LayoutEvent{})
	p.Send(update(rect(-223, 0, 0, 300, 400)))
	check(t, <-done)
	for _, on := range []bool{true, false} {
		done = async(func() error { return c.SetContinuousUpdates(on) })
		b := []byte{150, 0, 0, 0, 0, 0, 1, 44, 1, 144}
		if on {
			b[1] = 1
		}
		p.Want(b)
		check(t, <-done)
	}
	// End acknowledges disable. Re-announcing support here could cause
	// the session to disable it repeatedly.
	done = receive(c, rfb.ContinuousEndEvent{}, rfb.ContinuousEndEvent{}, rfb.BellEvent{})
	p.Send([]byte{150, 150, 2})
	check(t, <-done)
}

func TestFenceRequestQueue(t *testing.T) {
	c, p := openWire(t, 8, nil)
	var requests []rfb.FenceRequestEvent
	big := bytes.Repeat([]byte{0, 0xff}, 32)
	// TigerVNC's initial ping, a congestion probe, a full-length message with
	// unknown flags, and a zero-length message. Delay all writes until the
	// reader processes the Bell to prove that replies never block Receive.
	frames := bytes.Join([][]byte{
		fenceMessage(0x80000000, 0), fenceMessage(0x80000001, 1),
		fenceMessage(0xffffffff, big...), fenceMessage(0x80000006), {2},
	}, nil)
	done := async(func() error {
		confirmed := false
		for {
			ev, err := c.Receive()
			if err != nil {
				return err
			}
			switch e := ev.(type) {
			case rfb.FenceRequestEvent:
				requests = append(requests, e)
			case rfb.UpdateSupportEvent:
				if confirmed || len(requests) != 1 {
					return errors.New("unexpected Fence confirmation")
				}
				confirmed = true
			case rfb.BellEvent:
				if !confirmed {
					return errors.New("missing Fence confirmation")
				}
				return nil
			default:
				return fmt.Errorf("unexpected event %T", ev)
			}
		}
	})
	p.Send(frames)
	check(t, <-done)
	if continuous, fence := c.UpdateSupport(); continuous || !fence || len(requests) != 4 {
		t.Fatalf("unexpected negotiation: continuous=%v, fence=%v, requests=%d", continuous, fence, len(requests))
	}
	for i, reply := range [][]byte{fenceMessage(0, 0), fenceMessage(1, 1), fenceMessage(1, big...), fenceMessage(0)} {
		done = async(func() error { return c.ReplyFence(requests[i]) })
		p.Want(reply)
		check(t, <-done)
	}
}

func TestOversizedFence(t *testing.T) {
	c, p := openWire(t, 8, nil)
	done := receive(c, rfb.BellEvent{})
	p.Send(append(fenceMessage(0x80000001, make([]byte, 65)...), 2))
	check(t, <-done)
	if _, fence := c.UpdateSupport(); fence {
		t.Fatal("oversized request confirmed Fence support")
	}
	done = async(func() error { _, err := c.Receive(); return err })
	p.Send(fenceMessage(0x80000000, 1, 2)[:10])
	p.Close()
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("truncated fence", err)
	}
}

func TestFileChannelDoesNotNegotiateUpdates(t *testing.T) {
	c, p := openWire(t, 8, &rfb.Config{
		NoFramebuffer: true,
		ReadExtension: func(kind byte, r io.Reader) (rfb.Event, error) {
			return kind, nil
		},
	})
	done := receive(c, byte(150), byte(248))
	p.Send([]byte{150, 248})
	check(t, <-done)
	if continuous, fence := c.UpdateSupport(); continuous || fence {
		t.Fatal("unexpected desktop extensions on the file channel")
	}
}

func TestFenceProbeRTT(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := openWire(t, 8, nil)
		done := receive(c, rfb.UpdateSupportEvent{})
		p.Send(fenceMessage(0))
		check(t, <-done)
		probe := func() []byte {
			t.Helper()
			done := async(c.ProbeFence)
			p.Want([]byte{248, 0, 0, 0, 0x80, 0, 0, 0, 16})
			token := p.ReadN(16)
			check(t, <-done)
			return token
		}
		reply := func(flags uint32, token []byte, want time.Duration, wantOK bool) {
			t.Helper()
			done := receive(c, rfb.BellEvent{})
			p.Send(append(fenceMessage(flags, token...), 2))
			check(t, <-done)
			if got, ok := c.FenceRTT(); got != want || ok != wantOK {
				t.Fatalf("FenceRTT = %v, %v, want %v, %v", got, ok, want, wantOK)
			}
		}
		token := probe()
		check(t, c.ProbeFence()) // No overlapping probes.
		time.Sleep(10 * time.Millisecond)
		reply(0, token[:15], 0, false)
		reply(1, token, 0, false)
		wrong := bytes.Clone(token)
		wrong[0] ^= 0x80
		reply(0, wrong, 0, false)
		time.Sleep(15 * time.Millisecond)
		reply(0, token, 25*time.Millisecond, true)
		token2 := probe()
		time.Sleep(time.Millisecond)
		reply(0, token, 25*time.Millisecond, true) // Late duplicate.
		reply(0, token2, time.Millisecond, true)
		reply(0, probe(), 0, true) // Same clock tick supersedes the previous sample.
		p.SetDeadline(time.Time{})
		lost := probe()
		time.Sleep(31 * time.Second)
		if _, ok := c.FenceRTT(); ok || bytes.Equal(lost, probe()) {
			t.Fatal("stale sample or stuck probe")
		}
	})
}
