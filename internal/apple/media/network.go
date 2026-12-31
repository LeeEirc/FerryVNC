package media

import (
	"sync"
	"time"
)

// VideoClockRate is the initial rate used by Swipt screen sharing.
// Successive authenticated sender reports can also identify a 90 kHz clock.
const (
	VideoClockRate = 24_000
	audioClockRate = 48_000
	minRepair      = 12 * time.Millisecond
	maxRepair      = 100 * time.Millisecond
)

// NetworkStats accumulates counters over the life of one receiver.
// Lost counts gaps abandoned by the reorder buffer. Recovered includes
// out-of-order originals as well as retransmissions received before expiry.
// Late arrivals count as packets, but no longer reach the decoder.
// NACKs and Keyframes count successful feedback writes (including startup).
type NetworkStats struct {
	VideoPackets, VideoLost, VideoRecovered, VideoLate uint64
	VideoNACKs, VideoKeyframes                         uint64
	VideoClockRate                                     uint32
	VideoJitter, RepairWindow                          time.Duration
	Degraded                                           bool
	// AudioRetrying clears on the next valid audio packet. AudioStopped
	// indicates a terminal failure of this audio stream, not a muted device.
	AudioRetrying, AudioStopped bool
	AudioRetries                uint64
}

type network struct {
	mu                    sync.Mutex
	stats                 NetworkStats
	start                 time.Time
	prevPackets, prevLost uint64
	peak                  time.Duration
	bad, good             int
}

func (r *Receiver) NetworkStats() NetworkStats {
	n := &r.network
	n.mu.Lock()
	defer n.mu.Unlock()
	v := n.stats
	if v.RepairWindow == 0 {
		v.RepairWindow = repairWait
	}
	if v.VideoClockRate == 0 {
		v.VideoClockRate = VideoClockRate
	}
	return v
}

// Use one-second traffic intervals, never idle time, to enter and leave
// constrained mode. Fast growth protects repairs, slow decay avoids bouncing
// between delay targets when the path is marginal.
func (n *network) evaluate(now time.Time) {
	if n.start.IsZero() {
		n.start = now
		return
	}
	dt := now.Sub(n.start)
	if dt < time.Second {
		return
	}
	st := &n.stats
	packets, lost := st.VideoPackets-n.prevPackets, st.VideoLost-n.prevLost
	switch {
	case dt > 2*time.Second || packets == 0:
		n.bad, n.good = 0, 0
	case n.peak >= 20*time.Millisecond || lost*100 >= 2*(packets+lost):
		n.good = 0
		n.bad++
		if n.bad >= 2 {
			st.Degraded = true
		}
	case n.peak <= 8*time.Millisecond && lost*200 < packets+lost:
		n.bad = 0
		n.good++
		if n.good >= 4 {
			st.Degraded = false
		}
		target := minRepair + 4*n.peak
		if st.RepairWindow > target {
			st.RepairWindow -= (st.RepairWindow - target) / 4
		}
	default:
		n.bad, n.good = 0, 0
	}
	n.start, n.prevPackets, n.prevLost, n.peak = now, st.VideoPackets, st.VideoLost, 0
}

func (n *network) packet(st *reception, now time.Time, seq uint16, rate uint32) time.Duration {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.evaluate(now)
	v := &n.stats
	v.VideoPackets++
	v.VideoClockRate = rate
	v.VideoJitter = time.Duration(st.jitter * float64(time.Second) / float64(rate))
	n.peak = max(n.peak, v.VideoJitter)
	if v.RepairWindow == 0 {
		v.RepairWindow = repairWait
	}
	target := minRepair + 4*v.VideoJitter
	if st.received > 1 && int16(seq-uint16(st.last)) < 0 {
		if int16(seq-st.order.next) < 0 {
			v.VideoLate++
		} else if !st.order.gap.IsZero() {
			v.VideoRecovered++
			lag := now.Sub(st.order.gap)
			target = max(target, lag+lag/2)
		}
	}
	v.RepairWindow = min(maxRepair, max(target, v.RepairWindow))
	return v.RepairWindow
}

func (s *stream) abandon(count uint16) {
	n := s.network
	n.mu.Lock()
	n.stats.VideoLost += uint64(count)
	window := n.stats.RepairWindow
	n.stats.RepairWindow = min(maxRepair, window+window/2)
	n.mu.Unlock()
	_ = s.requestKeyframe()
}

// SenderTime estimates the capture time on the sender's clock for an RTP
// timestamp. Only compare timestamps from the same peer. No local network
// delay estimate is assumed, and there is no mapping before a valid SR.
func (r *Receiver) SenderTime(audio bool, ssrc, timestamp uint32) (time.Time, bool) {
	r.mu.Lock()
	pair := r.playing
	if pair == nil {
		pair = r.current
	}
	r.mu.Unlock()
	if pair == nil {
		return time.Time{}, false
	}
	s := &pair.video
	if audio {
		s = &pair.audio
	}
	s.clockMu.RLock()
	defer s.clockMu.RUnlock()
	st := s.reports[ssrc]
	if st == nil || st.clock.time.IsZero() || time.Since(st.arrived) > 10*time.Second {
		return time.Time{}, false
	}
	c := st.clock
	delta := time.Duration(int32(timestamp-c.rtp)) * time.Second / time.Duration(c.rate)
	if delta < -10*time.Second || delta > 10*time.Second {
		return time.Time{}, false
	}
	return c.time.Add(delta), true
}

type senderClock struct {
	time      time.Time
	rtp, rate uint32
}

func (c *senderClock) update(ntp uint64, rtp uint32, arrived time.Time, audio bool) bool {
	const unixOffset = 2208988800
	// Pick the NTP era nearest the local clock, including the 2036 wrap.
	delta := int32(uint32(ntp>>32) - uint32(arrived.Unix()+unixOffset))
	at := time.Unix(arrived.Unix()+int64(delta), int64(uint64(uint32(ntp))*1_000_000_000>>32)).UTC()
	if !at.After(c.time) {
		return false // A reordered sender report must not move a live clock back.
	}
	if audio {
		c.rate = audioClockRate
	} else {
		if c.rate == 0 {
			c.rate = VideoClockRate
		}
		if elapsed := at.Sub(c.time); elapsed >= 100*time.Millisecond && elapsed <= 10*time.Second {
			observed := int64(int32(rtp-c.rtp)) * int64(time.Second) / int64(elapsed)
			for _, rate := range []int64{VideoClockRate, 90_000} {
				if observed >= rate*9/10 && observed <= rate*11/10 {
					c.rate = uint32(rate)
				}
			}
		}
	}
	c.rtp, c.time = rtp, at
	return true
}
