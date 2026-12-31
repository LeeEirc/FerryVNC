package media

import (
	"slices"
	"time"

	"github.com/pion/rtp"
)

// Begin with two 60 Hz frame intervals to allow a repair. Subsequent gaps
// use the measured window. In-order video goes straight to the decoder.
// Limits apply to each independently sequenced SSRC, never across tiles.
const (
	repairWait     = time.Second / 30
	maxHeldPackets = 192
	maxHeldBytes   = 256 << 10
)

type arrival struct {
	*rtp.Packet
	at time.Time
}

type reorder struct {
	started  bool
	next     uint16
	deadline time.Time
	gap      time.Time
	wait     time.Duration
	abandon  func(uint16)
	pending  []arrival
	bytes    int
}

func (q *reorder) push(p *rtp.Packet, now time.Time, deliver func(arrival) error) error {
	if !q.started {
		q.started, q.next = true, p.SequenceNumber
	}
	delta := int16(p.SequenceNumber - q.next)
	if delta < 0 {
		return nil // This repair arrived after the packet was skipped.
	}
	if delta == 0 {
		q.next++
		if err := deliver(arrival{p, now}); err != nil {
			return err
		}
		if len(q.pending) == 0 {
			return nil
		}
		return q.drain(false, deliver)
	}
	if len(q.pending) == 0 {
		q.gap = now
		wait := q.wait
		if wait == 0 {
			wait = repairWait
		}
		q.deadline = now.Add(wait)
	}
	// Compare relative to the next expected number to handle 16-bit wrap.
	i := len(q.pending)
	for i > 0 && int16(q.pending[i-1].SequenceNumber-q.next) > delta {
		i--
	}
	q.pending = slices.Insert(q.pending, i, arrival{p, now})
	q.bytes += p.MarshalSize()
	if delta > maxHeldPackets || len(q.pending) >= maxHeldPackets || q.bytes >= maxHeldBytes {
		return q.drain(true, deliver)
	}
	return nil
}

// On expiry, expose any unrepaired gaps to the decoder's keyframe logic.
func (q *reorder) drain(expired bool, deliver func(arrival) error) error {
	n := 0
	for _, p := range q.pending {
		if !expired && p.SequenceNumber != q.next {
			break
		}
		if p.SequenceNumber != q.next && q.abandon != nil {
			q.abandon(p.SequenceNumber - q.next)
		}
		q.next = p.SequenceNumber + 1
		q.bytes -= p.MarshalSize()
		n++
		if err := deliver(p); err != nil {
			return err
		}
	}
	q.pending = slices.Delete(q.pending, 0, n)
	if len(q.pending) == 0 {
		q.gap = time.Time{}
		q.deadline = time.Time{}
	}
	return nil
}
