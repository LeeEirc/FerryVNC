package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"
	"howett.net/plist"
)

type control struct{ net.Conn }

func (control) LocalAddr() net.Addr  { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 42000} }
func (control) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5900} }

func testAnswer(t *testing.T, v message, sound bool) []byte {
	t.Helper()
	var a []byte
	var err error
	if sound {
		a, err = offerOptions(8, message{}.number(1, 13))
		if err != nil {
			t.Fatal(err)
		}
	}
	video, err := offerOptions(7, v)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 18)
	b[1], b[3] = 2, 2
	binary.BigEndian.PutUint16(b[8:], uint16(len(a)))
	binary.BigEndian.PutUint16(b[10:], uint16(len(video)))
	return append(append(b, a...), video...)
}

func TestOffer(t *testing.T) {
	var previous []byte
	for _, sound := range []bool{false, true} {
		s := new(streams)
		b, err := s.offer(1600, 900, sound)
		if err != nil {
			t.Fatal(err)
		}
		u16 := func(i int) int { return int(binary.BigEndian.Uint16(b[i:])) }
		if b[0] != 28 || u16(2) != len(b)-4 || u16(4) != 3 || binary.BigEndian.Uint32(b[6:])&1 == 0 || len(b) != 220+u16(10)+u16(12) {
			t.Fatal("wrong offer envelope")
		}
		start := 128 + u16(10)
		if previous != nil && bytes.Equal(previous[20:128], b[20:128]) {
			t.Fatal("offer reused session ID and keys")
		}
		previous = b
		var seen = map[string]bool{}
		for _, i := range []int{36, 82, start, start + 46} {
			key := string(b[i : i+46])
			if seen[key] || key == string(make([]byte, 46)) {
				t.Fatal("non-independent media keys")
			}
			seen[key] = true
		}
		for mode, raw := range map[uint64][]byte{8: b[128:start], 7: b[start+92:]} {
			var o options
			format, err := plist.Unmarshal(raw, &o)
			if err != nil || format != plist.BinaryFormat || o.Mode != mode || len(o.Call) != 36 || len(o.Endpoint) == 0 {
				t.Fatal("unexpected media plist", err)
			}
			if mode == 8 {
				a, err := description(raw, 3)
				if err != nil || a.n[1] != uint64(s.audio.id) || (a.n[4] > 5000) != sound {
					t.Fatal("bad audio section", err)
				}
				continue
			}
			v, err := description(raw, 5)
			if err != nil || v.n[1] != uint64(s.video.id) || v.n[4] != 1600 || v.n[5] != 900 || v.n[6] != 1 {
				t.Fatal("bad video section", err)
			}
			p, err := parseFields(v.data[3])
			if err != nil || p.n[1] != 100 {
				t.Fatal("offer did not request HEVC", err)
			}
		}
	}
}

func TestAnswer(t *testing.T) {
	v := message{}.number(1, 42).number(6, 4)
	b := testAnswer(t, v, false)
	got, err := answer(b, 1440, 900)
	if err != nil || got != (configuration{1440, 900, 4, 42, 0}) {
		t.Fatal("missing geometry fallback", got, err)
	}
	for _, invalid := range [][]byte{
		b[:17], b[:len(b)-1],
		testAnswer(t, v.number(6, maxTiles+1), false),
		testAnswer(t, v.number(4, 900), false),
		testAnswer(t, v.number(4, 65535).number(5, 65535), false),
		testAnswer(t, v.data(3, message{}.number(1, 123)), false),
		testAnswer(t, v.data(9, make([]byte, 65536)), false),
	} {
		if _, err := answer(invalid, 1440, 900); err == nil {
			t.Fatal("accepted malformed or unsupported answer")
		}
	}
	r, err := New(control{}, 1, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, b := range [][]byte{nil, {0, 1, 0, 1}, make([]byte, 36), {0, 3, 0, 1}, b} {
		if _, err := r.Handle(b); err == nil {
			t.Fatal("accepted out-of-order media message")
		}
	}
}

func listener(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err = c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return c
}

func serverContext(t *testing.T, k []byte) *srtp.Context {
	t.Helper()
	ctx, err := srtp.CreateContext(k[:32], k[32:46], srtp.ProtectionProfileAes256CmHmacSha1_80, srtp.SRTCPReplayProtection(128))
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func feedback(t *testing.T, c *net.UDPConn, ctx *srtp.Context) (*net.UDPAddr, rtcp.Packet) {
	t.Helper()
	var buf [1500]byte
	n, from, err := c.ReadFromUDP(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	plain, err := ctx.DecryptRTCP(nil, buf[:n], nil)
	if err != nil {
		t.Fatal(err)
	}
	pp, err := rtcp.Unmarshal(plain)
	if err != nil || len(pp) == 0 {
		t.Fatal("empty RTCP", err)
	}
	return from, pp[0]
}

func TestSecureLoopback(t *testing.T) {
	r, err := New(control{}, 800, 600, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, v := listener(t), listener(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	packets := make(chan *rtp.Packet, 24)
	go func() {
		result <- r.Run(ctx, func(p *rtp.Packet, sound bool) error {
			if sound != (p.PayloadType == 101) {
				t.Error("wrong stream")
			}
			packets <- p
			return nil
		})
	}()
	ports := make([]byte, 36)
	ports[1], ports[3], ports[13], ports[19] = 1, 1, 1, 1
	binary.BigEndian.PutUint16(ports[8:], uint16(a.LocalAddr().(*net.UDPAddr).Port))
	binary.BigEndian.PutUint16(ports[14:], uint16(v.LocalAddr().(*net.UDPAddr).Port))
	offer, err := r.Handle(ports)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := r.Handle(ports); err != nil || b != nil {
		t.Fatal("duplicate announcement restarted negotiation")
	}
	audioKeys := offer[36:128]
	videoKeys := offer[128+int(binary.BigEndian.Uint16(offer[10:])):]
	aFeedback, vFeedback := serverContext(t, audioKeys), serverContext(t, videoKeys)
	aTarget, _ := feedback(t, a, aFeedback)
	vTarget, initial := feedback(t, v, vFeedback)
	if _, ok := initial.(*rtcp.ReceiverReport); !ok {
		t.Fatalf("unexpected initial feedback %T", initial)
	}
	cfg := message{}.number(1, 77).number(4, 1200).number(5, 720).number(6, 1).data(3, message{}.number(1, 100))
	if _, err = r.Handle(testAnswer(t, cfg, true)); err != nil {
		t.Fatal(err)
	}
	w, h, tiles, sound := r.Info()
	if w != 1200 || h != 720 || tiles != 1 || !sound || r.VideoSSRC() != 77 {
		t.Fatal("wrong negotiated state")
	}
	feedback(t, v, vFeedback)
	_, request := feedback(t, v, vFeedback)
	if pli, ok := request.(*rtcp.PictureLossIndication); !ok || pli.MediaSSRC != 77 {
		t.Fatalf("expected PLI, got %T", request)
	}

	for _, isAudio := range []bool{false, true} {
		c, target, key, pt, id := v, vTarget, videoKeys[46:], byte(100), uint32(77)
		if isAudio {
			c, target, key, pt, id = a, aTarget, audioKeys[46:], 101, 13
		}
		tx := serverContext(t, key)
		for i, seq := range []uint16{65534, 65535, 0, 2} {
			p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SequenceNumber: seq, SSRC: id}, Payload: []byte{byte(i), pt}}
			raw, err := p.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			wire, err := tx.EncryptRTP(nil, raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			bad := bytes.Clone(wire)
			bad[len(bad)-1] ^= 0x80
			for _, b := range [][]byte{bad, wire, wire} {
				if _, err := c.WriteToUDP(b, target); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case got := <-packets:
				if got.SSRC != id || got.SequenceNumber != seq || !bytes.Equal(got.Payload, p.Payload) {
					t.Fatal("wrong packet or duplicate delivery")
				}
			case err := <-result:
				t.Fatal("early termination", err)
			case <-time.After(2 * time.Second):
				t.Fatal("no authenticated packet")
			}
		}
		if !isAudio {
			// Sequence 2 was delivered after the repair window. A late
			// original for the skipped sequence is counted but not decoded.
			p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SequenceNumber: 1, SSRC: id}, Payload: []byte{42}}
			raw, err := p.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			wire, err := tx.EncryptRTP(nil, raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.WriteToUDP(wire, target); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, loss := feedback(t, v, vFeedback)
	if nack, ok := loss.(*rtcp.TransportLayerNack); !ok || len(nack.Nacks) != 1 || nack.Nacks[0].PacketID != 1 {
		t.Fatal("missing gap feedback")
	}
	// Lose the middle fragment on a separate SSRC. Return the original
	// protected packet only after receiving the authenticated NACK.
	tx := serverContext(t, videoKeys[46:])
	var fragments [3][]byte
	for i, flag := range []byte{128, 0, 64} {
		p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 100, SSRC: 78,
			SequenceNumber: uint16(100 + i), Marker: i == 2}, Payload: []byte{98, 1, flag | 1, 0, 5, byte(i)}}
		raw, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		fragments[i], err = tx.EncryptRTP(nil, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, i := range []int{0, 2, 1} {
		if i == 1 {
			_, lost := feedback(t, v, vFeedback)
			nack, ok := lost.(*rtcp.TransportLayerNack)
			if !ok || nack.MediaSSRC != 78 || len(nack.Nacks) != 1 || nack.Nacks[0].PacketID != 101 {
				t.Fatal("unexpected fragment feedback")
			}
		}
		if _, err := v.WriteToUDP(fragments[i], vTarget); err != nil {
			t.Fatal(err)
		}
	}
	for i := range fragments {
		select {
		case got := <-packets:
			if got.SSRC != 78 || got.SequenceNumber != uint16(100+i) {
				t.Fatal("video fragments delivered out of order")
			}
		case <-time.After(time.Second):
			t.Fatal("video repair stalled")
		}
	}
	stats := r.NetworkStats()
	if stats.VideoPackets != 8 || stats.VideoLost != 1 || stats.VideoRecovered != 1 || stats.VideoLate != 1 ||
		stats.VideoNACKs != 2 || stats.VideoKeyframes == 0 || stats.RepairWindow <= repairWait {
		t.Fatal("incorrect statistics for authenticated, repaired, late or replayed packets", stats)
	}
	if next, err := r.Handle(ports); err != nil || bytes.Equal(next[20:128], offer[20:128]) {
		t.Fatal("renegotiation did not refresh keys")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UDP readers did not exit")
	}
	if !r.AuthFailed() {
		t.Fatal("SRTP verification failure did not survive Close")
	}
	if len(packets) != 0 {
		t.Fatal("received an extra packet")
	}
}

func TestSenderReports(t *testing.T) {
	var r Receiver
	s := stream{authFailed: &r.authFailed}
	keys := make([]byte, 2*keySize)
	rand.Read(keys)
	if err := s.setup(keys); err != nil {
		t.Fatal(err)
	}
	server := serverContext(t, keys[keySize:])
	const id = 99
	const stamp = 0x123456781234
	plain, err := rtcp.Marshal([]rtcp.Packet{&rtcp.SenderReport{SSRC: id, NTPTime: stamp}})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := server.EncryptRTCP(nil, plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(wire)
	corrupt[len(corrupt)-1] ^= 1
	s.control(corrupt)
	if len(s.reports) != 0 || !r.AuthFailed() {
		t.Fatal("unverified report was accepted")
	}
	s.control(wire)
	if s.reports[id] == nil || s.reports[id].senderTime != stamp>>16 {
		t.Fatal("missing sender report")
	}
	s.reports[id].senderTime = 0
	r.authFailed.Store(false)
	s.control(wire)
	if s.reports[id].senderTime != 0 || r.AuthFailed() {
		t.Fatal("report replay accepted")
	}
}
