// Package playout schedules authenticated Apple media on the local monotonic
// clock. RTP time bases belong to individual SSRCs, never to the connection.
package playout

import (
	"sync"
	"time"
)

const (
	audioRate  = 48000
	deviceLead = 30 * time.Millisecond // three 10 ms packets prime the audio output
	maxWait    = 115 * time.Millisecond
)

type Sample struct {
	Seq             uint16
	Audio           bool
	SSRC, Stamp     uint32
	Generation      uint64
	VideoRate       uint32
	Arrival, Sender time.Time // Sender is zero until an authenticated sender report is available.
	Jitter          time.Duration
	Degraded        bool
}

type Plan struct {
	Due   time.Time
	Reset bool
	Drop  bool
}

type Stats struct {
	SenderClock bool
	Delay       time.Duration // target playout delay, not measured hardware latency
}

type track struct {
	seq                      uint16
	ssrc, stamp, rate        uint32
	arrived, local, reported time.Time
}

type Clock struct {
	mu                  sync.Mutex
	generation          uint64
	audio               track
	video               [4]track
	localRef, remoteRef time.Time
	delay               time.Duration
	lastAdjustment      time.Time
}

func (c *Clock) Stats(now time.Time) Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.audio.arrived) > time.Second {
		return Stats{}
	}
	for i := range c.video {
		v := &c.video[i]
		if now.Sub(v.arrived) < time.Second && now.Sub(v.reported) < time.Second && now.Sub(c.audio.reported) < time.Second {
			return Stats{SenderClock: true, Delay: c.delay}
		}
	}
	return Stats{Delay: c.delay}
}

// Offset the two independent RTP clocks using one shared pair of local and
// sender times. Absolute wall clock differences between hosts cancel out.
// Slowly move the origin towards the low-delay envelope of arriving packets.
func (c *Clock) mapped(s Sample) time.Time {
	if s.Sender.IsZero() {
		return time.Time{}
	}
	estimate := c.localRef.Add(s.Sender.Sub(c.remoteRef))
	delta := s.Arrival.Sub(estimate)
	if c.localRef.IsZero() || delta < -250*time.Millisecond || delta > 500*time.Millisecond {
		c.localRef, c.remoteRef = s.Arrival, s.Sender
		return s.Arrival
	}
	if delta < 0 {
		c.localRef = c.localRef.Add(max(delta, -time.Millisecond))
	} else if s.Arrival.Sub(c.localRef) > time.Second {
		// Refresh the anchor and allow for a persistent rise in path latency.
		c.localRef, c.remoteRef = estimate.Add(min(delta, time.Millisecond)), s.Sender
	}
	return c.localRef.Add(s.Sender.Sub(c.remoteRef))
}

func (c *Clock) trackFor(s Sample) *track {
	if s.Audio {
		return &c.audio
	}
	oldest := &c.video[0]
	for i := range c.video {
		v := &c.video[i]
		if v.ssrc == s.SSRC {
			return v
		}
		if v.arrived.Before(oldest.arrived) {
			oldest = v
		}
	}
	return oldest
}

// Schedule runs once per audio packet or complete video picture. An RTP
// timestamp may wrap in the middle of a frame sequence. Re-anchor after a
// restart, a long idle period, or a discontinuity instead of accumulating lag.
func (c *Clock) Schedule(s Sample) Plan {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.Generation != c.generation {
		c.audio = track{}
		c.video = [4]track{}
		c.localRef, c.remoteRef = time.Time{}, time.Time{}
		c.generation = s.Generation
		c.delay = 0
	}
	rate := s.VideoRate
	if s.Audio {
		rate = audioRate
	}
	if rate == 0 {
		rate = 24000
	}
	t := c.trackFor(s)
	previous := !t.arrived.IsZero()
	reset := !previous || t.ssrc != s.SSRC || rate != t.rate || s.Arrival.Sub(t.arrived) > time.Second
	step := time.Duration(int32(s.Stamp-t.stamp)) * time.Second / time.Duration(rate)
	if s.Audio && !reset && int16(s.Seq-t.seq) <= 0 {
		// A late audio packet must not rewind the clock. The playout queue can
		// insert it before a pending packet while there is still time to do so.
		return Plan{Due: minTime(t.local.Add(step+c.delay-deviceLead), s.Arrival.Add(maxWait)), Drop: s.Seq == t.seq || step >= 0 || step < -200*time.Millisecond}
	}
	target := c.mapped(s)
	estimate := t.local.Add(step)
	if diff := s.Arrival.Sub(estimate); diff > 250*time.Millisecond || diff < -250*time.Millisecond {
		reset = true
	}
	if reset {
		*t = track{ssrc: s.SSRC, rate: rate}
		estimate = s.Arrival
		if !target.IsZero() {
			estimate = target
		}
	}
	if !target.IsZero() {
		t.reported = s.Arrival
	} else {
		// Before SRs arrive, use RTP spacing and reject short arrival spikes.
		target = s.Arrival
	}
	correction := max(-time.Millisecond, min(time.Millisecond, target.Sub(estimate)))
	if s.Audio {
		correction = max(-300*time.Microsecond, min(300*time.Microsecond, correction))
	}
	t.seq = s.Seq
	t.arrived, t.stamp, t.local = s.Arrival, s.Stamp, estimate.Add(correction)
	// Expand faster than we shrink. Both streams see the same delay, with
	// the audio packets submitted ahead of their intended speaker time.
	desired := 40*time.Millisecond + 2*min(25*time.Millisecond, max(0, s.Jitter))
	if s.Degraded {
		desired = max(desired, 75*time.Millisecond)
	}
	if c.delay == 0 {
		c.delay = desired
		c.lastAdjustment = s.Arrival
	}
	if elapsed := s.Arrival.Sub(c.lastAdjustment); elapsed > 0 {
		c.delay += min(elapsed/5, max(-elapsed/40, desired-c.delay))
		c.lastAdjustment = s.Arrival
	}
	due := t.local.Add(c.delay)
	if s.Audio {
		due = due.Add(-deviceLead)
	} else if s.Arrival.Sub(c.audio.arrived) > time.Second {
		// A video-only connection must never wait for a nonexistent audio track.
		due = s.Arrival
	}
	return Plan{Due: minTime(due, s.Arrival.Add(maxWait)), Reset: previous && reset}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
