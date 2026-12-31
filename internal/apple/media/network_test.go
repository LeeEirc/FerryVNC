package media

import (
	"crypto/rand"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestAdaptiveRepairAndOffer(t *testing.T) {
	r, err := New(control{}, 800, 600, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	v, a := listener(t), listener(t)
	ports := make([]byte, 20)
	ports[1] = 1
	binary.BigEndian.PutUint16(ports[8:], uint16(a.LocalAddr().(*net.UDPAddr).Port))
	binary.BigEndian.PutUint16(ports[14:], uint16(v.LocalAddr().(*net.UDPAddr).Port))
	offer, err := r.Handle(ports)
	if err != nil {
		t.Fatal(err)
	}
	check := func(b []byte, bitRate uint64, fps60 bool) {
		t.Helper()
		if len(b) < 220 || (binary.BigEndian.Uint32(b[6:])&1 != 0) != fps60 || binary.BigEndian.Uint32(b[6:])&4 == 0 {
			t.Fatal("invalid video offer flags")
		}
		start := 128 + int(binary.BigEndian.Uint16(b[10:]))
		tier, err := description(b[start+92:], 9)
		if err != nil || tier.n[1] != 0 || tier.n[2] != bitRate || tier.n[3] != 1<<18 {
			t.Fatal("wrong video tier", err)
		}
		sound, err := description(b[128:start], 3)
		if err != nil || sound.n[4] != 24000 {
			t.Fatal("video policy changed audio", err)
		}
		if reply, err := r.Handle(testAnswer(t, message{}.number(1, 77), true)); err != nil || reply != nil {
			t.Fatal("answer not accepted", err)
		}
	}
	check(offer, 60_000_000, true)
	base := time.Unix(1000, 0)
	seq := uint16(1)
	// Ten packets per second. Exercise a real sequence gap, expiration and
	// keyframe request without forcing the test to wait for a network timer.
	push := func(i int, gap bool) {
		t.Helper()
		s := &r.current.video
		st := s.stats(77)
		now := base.Add(time.Duration(i) * 100 * time.Millisecond)
		if gap {
			seq++
		}
		p := &rtp.Packet{Header: rtp.Header{SSRC: 77, Timestamp: uint32(i * 2400), SequenceNumber: seq}}
		seq++
		s.note(st, p, false, now)
		deliver := func(arrival) error { return nil }
		if err := st.order.push(p, now, deliver); err != nil {
			t.Fatal(err)
		}
		if gap {
			if st.order.deadline.Sub(now) != r.NetworkStats().RepairWindow {
				t.Fatal("wrong loss deadline")
			}
			if err := st.order.drain(true, deliver); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i <= 20; i++ {
		push(i, i == 2 || i == 12)
		if i < 20 && r.NetworkStats().Degraded {
			t.Fatal("degraded after a single interval")
		}
	}
	poor := r.NetworkStats()
	if !poor.Degraded || poor.VideoLost != 2 || poor.VideoNACKs != 2 || poor.VideoKeyframes == 0 || poor.RepairWindow <= repairWait || poor.RepairWindow > maxRepair {
		t.Fatal("loss did not increase the repair window", poor)
	}
	if r.generation != 1 {
		t.Fatal("loss alone restarted the stream")
	}
	lower, err := r.Resize(640, 480)
	if err != nil {
		t.Fatal(err)
	}
	check(lower, 15_000_000, false)
	for i := 21; i <= 60; i++ {
		push(i, false)
		if i < 60 && !r.NetworkStats().Degraded {
			t.Fatal("recovered too early")
		}
	}
	healthy := r.NetworkStats()
	if healthy.Degraded || healthy.RepairWindow >= poor.RepairWindow || healthy.RepairWindow < minRepair || healthy.VideoPackets != 61 {
		t.Fatal("quality did not recover", healthy)
	}
	restored, err := r.Resize(800, 600)
	if err != nil {
		t.Fatal(err)
	}
	check(restored, 60_000_000, true)
}

func TestJitterReportAndFeedbackBudget(t *testing.T) {
	r, err := New(control{}, 800, 600, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	v := listener(t)
	offer, err := r.start(0, v.LocalAddr().(*net.UDPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	rx := serverContext(t, offer[128+int(binary.BigEndian.Uint16(offer[10:])):])
	feedback(t, v, rx)
	s := &r.current.video
	st := s.stats(77)
	base := time.Now()
	// A 10 ms transit variation is 240 ticks, averaged by 1/16.
	s.note(st, &rtp.Packet{Header: rtp.Header{SSRC: 77, Timestamp: 0xffffff80}}, false, base)
	p := &rtp.Packet{Header: rtp.Header{SSRC: 77, Timestamp: 112, SequenceNumber: 1}}
	s.note(st, p, false, base.Add(20*time.Millisecond))
	if err := s.report(); err != nil {
		t.Fatal(err)
	}
	_, packet := feedback(t, v, rx)
	rr, ok := packet.(*rtcp.ReceiverReport)
	if !ok || len(rr.Reports) != 1 || rr.Reports[0].Jitter != 15 || r.NetworkStats().VideoJitter != 625*time.Microsecond {
		t.Fatal("wrong RR jitter", packet)
	}
	for i := range 50 {
		p.SequenceNumber += 2
		s.note(st, p, false, base.Add(time.Duration(21+i)*time.Millisecond))
	}
	if n := r.NetworkStats().VideoNACKs; n != 32 {
		t.Fatal("unbounded feedback", n)
	}
	p.SequenceNumber += 2
	s.note(st, p, false, base.Add(2*time.Second))
	if n := r.NetworkStats().VideoNACKs; n != 33 {
		t.Fatal("feedback did not resume", n)
	}
}

func TestAuthenticatedSenderTime(t *testing.T) {
	r := &Receiver{current: &streams{}}
	// This NTP timestamp is in the era after the 2036 seconds wrap.
	at := time.Date(2040, 1, 1, 0, 0, 0, 500_000_000, time.UTC)
	ntp := uint64(uint32(at.Unix()+2208988800))<<32 | 1<<31
	for _, audio := range []bool{false, true} {
		s := &r.current.video
		rate := uint32(VideoClockRate)
		if audio {
			s = &r.current.audio
			rate = audioClockRate
		} else {
			s.network = &r.network
		}
		s.authFailed = &r.authFailed
		key := make([]byte, 2*keySize)
		rand.Read(key)
		if err := s.setup(key); err != nil {
			t.Fatal(err)
		}
		sender := serverContext(t, key[keySize:])
		send := func(stamp uint64, ts uint32, damaged bool) {
			t.Helper()
			plain, err := rtcp.Marshal([]rtcp.Packet{&rtcp.SenderReport{SSRC: 42, NTPTime: stamp, RTPTime: ts}})
			if err != nil {
				t.Fatal(err)
			}
			wire, err := sender.EncryptRTCP(nil, plain, nil)
			if err != nil {
				t.Fatal(err)
			}
			if damaged {
				wire[len(wire)-1] ^= 1
			}
			s.control(wire)
		}
		start := uint32(0xfffffff0)
		send(ntp, start, true)
		if _, ok := r.SenderTime(audio, 42, start); ok {
			t.Fatal("unauthenticated sender clock")
		}
		send(ntp, start, false)
		if v, ok := r.SenderTime(audio, 42, start+rate/10); !ok || !v.Equal(at.Add(100*time.Millisecond)) {
			t.Fatal("wrong sender time", v)
		}
		if !audio {
			send(ntp+1<<32, start+90000, false)
			send(ntp, start+9000, false) // older report arriving out of order
			if v, ok := r.SenderTime(false, 42, start+99000); !ok || !v.Equal(at.Add(1100*time.Millisecond)) {
				t.Fatal("90 kHz clock not detected", v)
			}
			p := &rtp.Packet{Header: rtp.Header{SSRC: 42, Timestamp: start + 99000}}
			s.note(s.stats(42), p, false, time.Now())
			if r.NetworkStats().VideoClockRate != 90_000 {
				t.Fatal("estimated clock rate was not published")
			}
		}
		s.reports[42].arrived = time.Now().Add(-time.Minute)
		if _, ok := r.SenderTime(audio, 42, start); ok {
			t.Fatal("expired reference accepted")
		}
	}
}
