package media

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"
)

type stream struct {
	conn              net.Conn // connected UDP socket
	nextReport        time.Time
	id, source        uint32
	inbound, outbound *srtp.Context
	reports           map[uint32]*reception
	authFailed        *atomic.Bool
	network           *network     // only the video path adapts its repair budget
	clockMu           sync.RWMutex // protects sender references and map insertion
	nackEpoch         time.Time
	nacks             int

	// The read loop sends receiver reports, while a decoder can request
	// recovery independently. Never reuse or race an outgoing SRTCP index.
	tx              sync.Mutex
	lastKeyframe    time.Time
	awaitingPicture atomic.Bool
}

func (s *stream) setup(keys []byte) error {
	const profile = srtp.ProtectionProfileAes256CmHmacSha1_80
	context := func(k []byte) (*srtp.Context, error) {
		return srtp.CreateContext(k[:32], k[32:], profile,
			srtp.SRTPReplayProtection(512), srtp.SRTCPReplayProtection(128))
	}
	var err error
	s.reports = make(map[uint32]*reception)
	s.outbound, err = context(keys[:keySize])
	if err != nil {
		return err
	}
	s.inbound, err = context(keys[keySize:])
	return err
}

func (s *stream) sendLocked(packets ...rtcp.Packet) error {
	plain, err := rtcp.Marshal(packets)
	if err != nil {
		return err
	}
	wire, err := s.outbound.EncryptRTCP(nil, plain, nil)
	if err != nil {
		return err
	}
	if err = s.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		return err
	}
	_, err = s.conn.Write(wire)
	return err
}

// Keep retrying on the report cadence even if this PLI is rate-limited
// or lost. A manual refresh remains a one-shot request.
func (s *stream) pictureLost() {
	s.awaitingPicture.Store(true)
	_ = s.requestKeyframe()
}

func (s *stream) requestKeyframe() error {
	s.tx.Lock()
	defer s.tx.Unlock()
	if time.Since(s.lastKeyframe) < 300*time.Millisecond {
		return nil
	}
	s.lastKeyframe = time.Now()
	err := s.sendLocked(&rtcp.PictureLossIndication{SenderSSRC: s.id, MediaSSRC: s.source})
	if err == nil && s.network != nil {
		s.network.mu.Lock()
		s.network.stats.VideoKeyframes++
		s.network.mu.Unlock()
	}
	return err
}

type reception struct {
	order                      reorder
	first, last, received      uint32
	prevExpected, prevReceived uint32
	senderTime                 uint32
	arrived                    time.Time
	clock                      senderClock
	jitter                     float64
	previous                   time.Time
	timestamp                  uint32
}

func (s *stream) stats(id uint32) *reception {
	st := s.reports[id]
	if st == nil && len(s.reports) < maxTiles {
		st = &reception{}
		if s.network != nil {
			st.order.abandon = s.abandon
		}
		s.clockMu.Lock()
		s.reports[id] = st
		s.clockMu.Unlock()
	}
	return st
}

func (s *stream) noteFailure(err error) {
	if errors.Is(err, srtp.ErrFailedToVerifyAuthTag) {
		s.authFailed.Store(true)
	}
}

func (s *stream) control(wire []byte) {
	plain, err := s.inbound.DecryptRTCP(nil, wire, nil)
	if err != nil {
		s.noteFailure(err)
		return
	}
	packets, err := rtcp.Unmarshal(plain)
	if err != nil {
		return
	}
	for _, p := range packets {
		if sr, ok := p.(*rtcp.SenderReport); ok && sr.NTPTime != 0 {
			if st := s.stats(sr.SSRC); st != nil {
				s.clockMu.Lock()
				now := time.Now()
				if now.Sub(st.arrived) > 10*time.Second {
					st.clock = senderClock{}
				}
				previousRate := st.clock.rate
				if st.clock.update(sr.NTPTime, sr.RTPTime, now, s.network == nil) {
					st.senderTime = uint32(sr.NTPTime >> 16)
					st.arrived = now
					if previousRate != 0 && previousRate != st.clock.rate {
						st.jitter = 0 // do not mix units across clock rates
					}
				}
				s.clockMu.Unlock()
			}
		}
	}
}

func (s *stream) report() error {
	rr := &rtcp.ReceiverReport{SSRC: s.id}
	for id, st := range s.reports {
		if st.received == 0 {
			continue
		}
		expected := st.last - st.first + 1
		interval := expected - st.prevExpected
		got := st.received - st.prevReceived
		st.prevExpected, st.prevReceived = expected, st.received
		r := rtcp.ReceptionReport{SSRC: id, LastSequenceNumber: st.last, LastSenderReport: st.senderTime, Jitter: uint32(st.jitter)}
		if expected > st.received {
			r.TotalLost = min(expected-st.received, 0x7fffff)
		}
		if interval > got {
			r.FractionLost = uint8(min(255, uint64(interval-got)*256/uint64(interval)))
		}
		if !st.arrived.IsZero() {
			r.Delay = uint32(time.Since(st.arrived).Seconds() * 65536)
		}
		rr.Reports = append(rr.Reports, r)
	}
	cname := rtcp.NewCNAMESourceDescription(s.id, fmt.Sprintf("%08x@FerryVNC", s.id))
	s.tx.Lock()
	defer s.tx.Unlock()
	return s.sendLocked(rr, cname)
}

func (s *stream) note(st *reception, p *rtp.Packet, audio bool, now time.Time) {
	seq := p.SequenceNumber
	st.received++
	rate := st.clock.rate
	if rate == 0 {
		rate = VideoClockRate
		if audio {
			rate = audioClockRate
		}
	}
	// RFC 3550 interarrival jitter is in RTP clock units, independently
	// for each SSRC. A long pause in an idle desktop is not congestion.
	if dt := now.Sub(st.previous); dt >= 0 && dt < time.Second {
		diff := float64(dt)*float64(rate)/float64(time.Second) - float64(int32(p.Timestamp-st.timestamp))
		if diff < 0 {
			diff = -diff
		}
		st.jitter += (diff - st.jitter) / 16
	} else {
		st.jitter = 0
	}
	st.previous, st.timestamp = now, p.Timestamp
	if s.network != nil {
		st.order.wait = s.network.packet(st, now, seq, rate)
	}
	if st.received == 1 {
		st.first, st.last = uint32(seq), uint32(seq)
		return
	}
	delta := int16(seq - uint16(st.last))
	if delta <= 0 {
		return // Late packets are counted but do not move the high-water mark.
	}
	st.last += uint32(delta)
	if audio || delta == 1 {
		return
	}
	if delta > 18 {
		_ = s.requestKeyframe()
		return
	}
	// Bound feedback on a badly damaged stream. Unrepaired gaps still
	// trigger the rate-limited keyframe path when the wait expires.
	if now.Sub(s.nackEpoch) >= time.Second {
		s.nackEpoch, s.nacks = now, 0
	}
	if s.nacks >= 32 {
		return
	}
	s.nacks++
	// One bounded generic NACK covers a missing run of up to 17 packets.
	missing := rtcp.NackPair{PacketID: seq - uint16(delta) + 1, LostPackets: rtcp.PacketBitmap(1<<(delta-2) - 1)}
	s.tx.Lock()
	defer s.tx.Unlock()
	if err := s.sendLocked(&rtcp.TransportLayerNack{SenderSSRC: s.id, MediaSSRC: p.SSRC, Nacks: []rtcp.NackPair{missing}}); err == nil && s.network != nil {
		s.network.mu.Lock()
		s.network.stats.VideoNACKs++
		s.network.mu.Unlock()
	}
}

func (s *stream) receive(audio bool, deliver func(arrival) error) error {
	pt := byte(videoPT)
	if audio {
		pt = audioPT
	}
	buf := make([]byte, 65536)
	var deadline time.Time
	for {
		now := time.Now()
		if !now.Before(s.nextReport) {
			// Keep the feedback cadence across retries. A failed audio report
			// must not prevent us from reading on the next attempt.
			first := s.nextReport.IsZero()
			s.nextReport = now.Add(time.Second)
			if err := s.report(); err != nil {
				return err
			}
			if !audio && (first || s.awaitingPicture.Load()) {
				_ = s.requestKeyframe()
			}
		}
		// Wake even when the lost fragment was at the end of a burst and
		// no further packets arrive. No extra goroutines touch the decoder.
		if !now.Before(deadline) {
			deadline = s.nextReport
			for _, st := range s.reports {
				if due := st.order.deadline; !due.IsZero() {
					if !now.Before(due) {
						if err := st.order.drain(true, deliver); err != nil {
							return err
						}
					} else if due.Before(deadline) {
						deadline = due
					}
				}
			}
			if err := s.conn.SetReadDeadline(deadline); err != nil {
				return err
			}
		}
		n, err := s.conn.Read(buf)
		arrived := time.Now()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil {
			return err
		}
		if n < 2 || buf[0]>>6 != 2 {
			continue
		}
		if buf[1] >= 192 && buf[1] <= 223 { // RFC 5761, RTCP multiplexing
			s.control(buf[:n])
			continue
		}
		if buf[1]&127 != pt {
			continue
		}
		// Authenticate and apply per-SSRC replay checks before updating any
		// local state or passing bytes to the decoder. Drop invalid datagrams.
		plain, err := s.inbound.DecryptRTP(nil, buf[:n], nil)
		if err != nil {
			s.noteFailure(err)
			continue
		}
		var p rtp.Packet
		if p.Unmarshal(plain) != nil || len(p.Payload) == 0 {
			continue
		}
		st := s.stats(p.SSRC)
		if st == nil {
			continue
		}
		s.note(st, &p, audio, arrived)
		if audio {
			if err = deliver(arrival{&p, arrived}); err != nil {
				return err
			}
			continue
		}
		if err = st.order.push(&p, arrived, deliver); err != nil {
			return err
		}
		if due := st.order.deadline; !due.IsZero() && due.Before(deadline) {
			deadline = due
			if err = s.conn.SetReadDeadline(deadline); err != nil {
				return err
			}
		}
	}
}
