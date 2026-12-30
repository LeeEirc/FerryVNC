package media

import (
	"slices"
	"time"

	"github.com/pion/rtp"
)

// Wait at most two 60 Hz frame intervals after a gap, while the sender
// processes our NACK. In-order video goes straight to the depacketizer.
// Limits apply to each independently sequenced SSRC, never across tiles.
const (
	repairWait     = time.Second / 30
	maxHeldPackets = 64
	maxHeldBytes   = 128 << 10
)

type reorder struct {
	started  bool
	next     uint16
	deadline time.Time
	pending  []*rtp.Packet
	bytes    int
}

func (q *reorder) push(p *rtp.Packet, now time.Time, deliver func(*rtp.Packet, bool) error) error {
	if !q.started {
		q.started, q.next = true, p.SequenceNumber
	}
	delta := int16(p.SequenceNumber - q.next)
	if delta < 0 {
		return nil // This repair arrived after the packet was skipped.
	}
	if delta == 0 {
		q.next++
		if err := deliver(p, false); err != nil {
			return err
		}
		if len(q.pending) == 0 {
			return nil
		}
		return q.drain(false, deliver)
	}
	if len(q.pending) == 0 {
		q.deadline = now.Add(repairWait)
	}
	// Compare relative to the next expected number to handle 16-bit wrap.
	i := len(q.pending)
	for i > 0 && int16(q.pending[i-1].SequenceNumber-q.next) > delta {
		i--
	}
	q.pending = slices.Insert(q.pending, i, p)
	q.bytes += p.MarshalSize()
	if delta > maxHeldPackets || len(q.pending) >= maxHeldPackets || q.bytes >= maxHeldBytes {
		return q.drain(true, deliver)
	}
	return nil
}

// On expiry, expose any unrepaired gaps to the decoder's keyframe logic.
func (q *reorder) drain(expired bool, deliver func(*rtp.Packet, bool) error) error {
	n := 0
	for _, p := range q.pending {
		if !expired && p.SequenceNumber != q.next {
			break
		}
		q.next = p.SequenceNumber + 1
		q.bytes -= p.MarshalSize()
		n++
		if err := deliver(p, false); err != nil {
			return err
		}
	}
	q.pending = slices.Delete(q.pending, 0, n)
	if len(q.pending) == 0 {
		q.deadline = time.Time{}
	}
	return nil
}
