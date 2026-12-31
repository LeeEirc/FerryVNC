package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func TestResize(t *testing.T) {
	r, err := New(control{}, 800, 600, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, v := listener(t), listener(t)
	ports := make([]byte, 36)
	ports[1], ports[3], ports[13], ports[19] = 1, 1, 1, 1
	binary.BigEndian.PutUint16(ports[8:], uint16(a.LocalAddr().(*net.UDPAddr).Port))
	binary.BigEndian.PutUint16(ports[14:], uint16(v.LocalAddr().(*net.UDPAddr).Port))
	noOffer := func(w, h int) {
		t.Helper()
		if b, err := r.Resize(w, h); err != nil || b != nil {
			t.Fatalf("unexpected offer for %dx%d: %v", w, h, err)
		}
	}
	checkOffer := func(b []byte, w, h int, previous []byte) []byte {
		t.Helper()
		if len(b) < 220 || b[0] != 28 {
			t.Fatal("missing media offer")
		}
		keys := 128 + int(binary.BigEndian.Uint16(b[10:]))
		desc, err := description(b[keys+92:], 5)
		if err != nil || desc.n[4] != uint64(w) || desc.n[5] != uint64(h) {
			t.Fatal("incorrect video geometry", err)
		}
		if previous != nil {
			old := 128 + int(binary.BigEndian.Uint16(previous[10:]))
			if bytes.Equal(b[36:128], previous[36:128]) || bytes.Equal(b[keys:keys+92], previous[old:old+92]) {
				t.Fatal("reused media keys")
			}
		}
		return b[keys : keys+92]
	}
	accept := func(w, h uint64) []byte {
		t.Helper()
		reply, err := r.Handle(testAnswer(t, message{}.number(1, 91).number(4, w).number(5, h), true))
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	noOffer(640, 360) // before ports
	b, err := r.Handle(ports)
	if err != nil {
		t.Fatal(err)
	}
	initial := checkOffer(b, 640, 360, nil)
	vTarget, _ := feedback(t, v, serverContext(t, initial))
	aTarget, _ := feedback(t, a, serverContext(t, b[36:128]))
	noOffer(1280, 720) // only the latest pending change should survive
	noOffer(1024, 576)
	if _, err = r.Resize(800, 0); err == nil {
		t.Fatal("accepted invalid geometry")
	}
	second := accept(640, 360)
	keys := checkOffer(second, 1024, 576, b)
	if reply := accept(960, 540); reply != nil {
		t.Fatal("retried a server-capped resolution")
	}
	noOffer(1024, 576)
	noOffer(960, 540)
	oldFormat := r.VideoFormat()
	if oldFormat.Width != 960 || oldFormat.Height != 540 || oldFormat.SSRC != 91 || oldFormat.Generation == 0 {
		t.Fatal("unexpected video format", oldFormat)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	entered := make(chan struct{})
	resume := make(chan struct{})
	delivered := make(chan VideoFormat, 4)
	go func() {
		first := true
		result <- r.Run(ctx, func(p *rtp.Packet, audio bool) error {
			if first {
				first = false
				close(entered)
				select {
				case <-resume:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			delivered <- r.VideoFormat()
			return nil
		})
	}()
	// Use the same SSRC, RTP sequence and UDP endpoint in both generations.
	send := func(k []byte) {
		t.Helper()
		p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 100, SSRC: 91, SequenceNumber: 11}, Payload: []byte{1}}
		raw, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		wire, err := serverContext(t, k[46:]).EncryptRTP(nil, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = v.WriteToUDP(wire, vTarget); err != nil {
			t.Fatal(err)
		}
	}
	send(keys)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("no video before resize")
	}
	third, err := r.Resize(800, 600)
	if err != nil {
		t.Fatal(err)
	}
	keys = checkOffer(third, 800, 600, second)
	noOffer(800, 600)
	if reply := accept(800, 600); reply != nil {
		t.Fatal("resize did not settle")
	}
	r.mu.Lock()
	avPort := r.current.audio.conn.LocalAddr().(*net.UDPAddr).Port
	r.mu.Unlock()
	if avPort != aTarget.Port {
		t.Fatal("audio endpoint changed")
	}
	close(resume)
	send(keys)
	for i := range 2 {
		select {
		case f := <-delivered:
			if i == 0 && f != oldFormat {
				t.Fatal("old callback saw new format", f)
			}
			if i == 1 && (f.Width != 800 || f.Height != 600 || f.Generation <= oldFormat.Generation || f.SSRC != oldFormat.SSRC) {
				t.Fatal("did not adopt new video generation", f)
			}
		case err := <-result:
			t.Fatal("premature shutdown", err)
		case <-ctx.Done():
			t.Fatal("resize lost media")
		}
	}
	r.Close()
	if err := <-result; !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := r.Resize(800, 600); !errors.Is(err, net.ErrClosed) {
		t.Fatal("resize on closed receiver", err)
	}
}

func TestVideoRepairWindow(t *testing.T) {
	var q reorder
	var delivered []uint16
	var arrivals []time.Time
	send := func(p arrival) error {
		arrivals = append(arrivals, p.at)
		delivered = append(delivered, p.SequenceNumber)
		return nil
	}
	start := time.Unix(1, 0)
	push := func(seq uint16, at time.Time) {
		t.Helper()
		if err := q.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: seq}}, at, send); err != nil {
			t.Fatal(err)
		}
	}
	push(65534, start)
	if !slices.Equal(delivered, []uint16{65534}) || !q.deadline.IsZero() {
		t.Fatal("delayed an in-order packet")
	}
	push(1, start)
	push(0, start.Add(time.Millisecond))
	if len(delivered) != 1 || !q.deadline.Equal(start.Add(repairWait)) {
		t.Fatal("incorrect gap deadline")
	}
	push(65535, start.Add(2*time.Millisecond))
	if !slices.Equal(delivered, []uint16{65534, 65535, 0, 1}) || q.bytes != 0 || !q.deadline.IsZero() {
		t.Fatal("failed repair across sequence wrap", delivered)
	}
	if !slices.Equal(arrivals, []time.Time{start, start.Add(2 * time.Millisecond), start.Add(time.Millisecond), start}) {
		t.Fatal("reordering changed the capture times", arrivals)
	}
	push(3, start)
	if err := q.drain(true, send); err != nil {
		t.Fatal(err)
	}
	push(2, start)
	if !slices.Equal(delivered, []uint16{65534, 65535, 0, 1, 3}) {
		t.Fatal("late packet reached decoder")
	}
	for i := range maxHeldPackets {
		push(uint16(5+i), start)
	}
	if q.bytes != 0 || len(q.pending) != 0 || len(delivered) != 5+maxHeldPackets {
		t.Fatal("queue not bounded")
	}
}
