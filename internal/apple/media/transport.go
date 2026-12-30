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
	conn              *net.UDPConn
	id, source        uint32
	inbound, outbound *srtp.Context
	reports           map[uint32]*reception
	authFailed        *atomic.Bool

	// The read loop sends receiver reports, while a decoder can request
	// recovery independently. Never reuse or race an outgoing SRTCP index.
	tx           sync.Mutex
	lastKeyframe time.Time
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

func (s *stream) requestKeyframe() error {
	s.tx.Lock()
	defer s.tx.Unlock()
	if time.Since(s.lastKeyframe) < 300*time.Millisecond {
		return nil
	}
	s.lastKeyframe = time.Now()
	return s.sendLocked(&rtcp.PictureLossIndication{SenderSSRC: s.id, MediaSSRC: s.source})
}

type reception struct {
	order                      reorder
	first, last, received      uint32
	prevExpected, prevReceived uint32
	senderTime                 uint32
	arrived                    time.Time
}

func (s *stream) stats(id uint32) *reception {
	st := s.reports[id]
	if st == nil && len(s.reports) < maxTiles {
		st = &reception{}
		s.reports[id] = st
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
		if sr, ok := p.(*rtcp.SenderReport); ok {
			if st := s.stats(sr.SSRC); st != nil {
				st.senderTime = uint32(sr.NTPTime >> 16)
				st.arrived = time.Now()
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
		r := rtcp.ReceptionReport{SSRC: id, LastSequenceNumber: st.last, LastSenderReport: st.senderTime}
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

func (s *stream) note(st *reception, p *rtp.Packet, audio bool) {
	seq := p.SequenceNumber
	st.received++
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
	// One bounded generic NACK covers a missing run of up to 17 packets.
	missing := rtcp.NackPair{PacketID: seq - uint16(delta) + 1, LostPackets: rtcp.PacketBitmap(1<<(delta-2) - 1)}
	s.tx.Lock()
	defer s.tx.Unlock()
	_ = s.sendLocked(&rtcp.TransportLayerNack{SenderSSRC: s.id, MediaSSRC: p.SSRC, Nacks: []rtcp.NackPair{missing}})
}

func (s *stream) receive(audio bool, deliver func(*rtp.Packet, bool) error) error {
	pt := byte(videoPT)
	if audio {
		pt = audioPT
	}
	buf := make([]byte, 65536)
	var next, deadline time.Time
	for {
		now := time.Now()
		if !now.Before(next) {
			if err := s.report(); err != nil {
				return err
			}
			if !audio && next.IsZero() {
				_ = s.requestKeyframe()
			}
			next = now.Add(time.Second)
		}
		// Wake even when the lost fragment was at the end of a burst and
		// no further packets arrive. No extra goroutines touch the decoder.
		if !now.Before(deadline) {
			deadline = next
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
		s.note(st, &p, audio)
		if audio {
			if err = deliver(&p, true); err != nil {
				return err
			}
			continue
		}
		if err = st.order.push(&p, time.Now(), deliver); err != nil {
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
