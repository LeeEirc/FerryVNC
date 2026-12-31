package media

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// Hold the first decoder callback while the reader fills the queue. A NACK
// sent while that callback is blocked proves that feedback can run ahead.
func TestSlowVideoDecoder(t *testing.T) {
	for _, action := range []string{"repair", "close", "cancel", "resize", "error"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			r, err := New(control{}, 800, 600, false)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			v := listener(t)
			ports := make([]byte, 20)
			ports[1] = 1
			binary.BigEndian.PutUint16(ports[14:], uint16(v.LocalAddr().(*net.UDPAddr).Port))
			offer, err := r.Handle(ports)
			if err != nil {
				t.Fatal(err)
			}
			keys := func(b []byte) []byte { return b[128+int(binary.BigEndian.Uint16(b[10:])):] }
			rx := serverContext(t, keys(offer))
			tx := serverContext(t, keys(offer)[46:])
			target, _ := feedback(t, v, rx)
			accept := func() {
				t.Helper()
				if _, err := r.Handle(testAnswer(t, message{}.number(1, 77), false)); err != nil {
					t.Fatal(err)
				}
			}
			accept()

			release := make(chan struct{})
			var releasedAt time.Time
			calls := make(chan uint16, maxQueuedPackets+8)
			result := make(chan error, 1)
			decodeErr := errors.New("decoder stopped")
			go func() {
				result <- r.Run(ctx, func(p *rtp.Packet, audio bool) error {
					at := r.VideoArrival()
					if at.IsZero() || at.After(time.Now()) || p.SequenceNumber == 2 && at.After(releasedAt) {
						t.Error("incorrect packet arrival time", at)
					}
					calls <- p.SequenceNumber
					if p.SequenceNumber == 1 {
						select {
						case <-release:
						case <-ctx.Done():
						}
						if action == "error" {
							return decodeErr
						}
					}
					return nil
				})
			}()
			feedback(t, v, rx) // initial receiver report
			feedback(t, v, rx) // keyframe request
			send := func(seq uint16) {
				t.Helper()
				p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: videoPT, SSRC: 77,
					SequenceNumber: seq, Marker: action != "error"}, Payload: []byte{1}}
				raw, err := p.Marshal()
				if err != nil {
					t.Fatal(err)
				}
				wire, err := tx.EncryptRTP(nil, raw, nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := v.WriteToUDP(wire, target); err != nil {
					t.Fatal(err)
				}
			}
			want := func(seq uint16) {
				t.Helper()
				select {
				case got := <-calls:
					if got != seq {
						t.Fatalf("got sequence %d, want %d", got, seq)
					}
				case err := <-result:
					t.Fatal("early shutdown", err)
				case <-ctx.Done():
					t.Fatal("delivery stalled")
				}
			}
			send(1)
			want(1)
			end := uint16(3) // two complete pictures queued for one tile
			if action == "error" {
				end = maxQueuedPackets + 1 // fragments without any markers
			}
			for seq := uint16(2); seq <= end; seq++ {
				send(seq)
			}
			send(end + 2)
			send(end + 1)
			_, packet := feedback(t, v, rx)
			nack, ok := packet.(*rtcp.TransportLayerNack)
			if !ok || len(nack.Nacks) != 1 || nack.Nacks[0].PacketID != end+1 {
				t.Fatalf("no gap feedback during decode: %T", packet)
			}
			if len(calls) != 0 {
				t.Fatal("concurrent video callbacks")
			}
			wantErr := net.ErrClosed
			switch action {
			case "close":
				r.Close()
			case "cancel":
				wantErr = context.Canceled
				cancel()
			case "resize":
				next, err := r.Resize(640, 480)
				if err != nil {
					t.Fatal(err)
				}
				tx = serverContext(t, keys(next)[46:])
				accept()
				send(9)
			case "error":
				wantErr = decodeErr
			}
			releasedAt = time.Now()
			close(release)
			switch action {
			case "repair":
				for seq := uint16(2); seq <= end+2; seq++ {
					want(seq)
				}
				r.Close()
			case "resize":
				want(9) // new generation, with no stale packets in between
				r.Close()
			}
			select {
			case err := <-result:
				if !errors.Is(err, wantErr) || len(calls) != 0 {
					t.Fatalf("unexpected exit: %v, stale deliveries: %d", err, len(calls))
				}
			case <-time.After(2 * time.Second):
				t.Fatal("blocked video reader did not exit")
			}
		})
	}
}
