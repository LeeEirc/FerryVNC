package playout

import (
	"context"
	"slices"
	"sync"
	"time"
)

type AudioOutput interface {
	Push([]byte) error
	Flush()
}

type packet struct {
	due  time.Time
	seq  uint16
	data []byte
}

// Audio holds at most 160 ms of AAC. The receive loop never sleeps on a
// playout deadline. A single consumer preserves order across device resets.
type Audio struct {
	mu         sync.Mutex
	wake       chan struct{}
	pending    []packet
	generation uint64
	last       uint16
	started    bool
	dropped    uint64
	out        AudioOutput
}

func NewAudio(out AudioOutput) *Audio {
	return &Audio{wake: make(chan struct{}, 1), out: out}
}

func (q *Audio) Dropped() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

// Enqueue takes ownership of the authenticated packet's payload. Push copies
// into the device queue and Flush invalidates outstanding writes, neither
// operation blocks on the audio device.
func (q *Audio) Enqueue(plan Plan, generation uint64, seq uint16, data []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if plan.Reset || q.generation != generation {
		if q.started || len(q.pending) != 0 {
			q.out.Flush()
		}
		clear(q.pending)
		q.pending = q.pending[:0]
		q.started = false
		q.generation = generation
	}
	if plan.Drop || q.started && int16(seq-q.last) <= 0 {
		q.dropped++
		return
	}
	i := len(q.pending)
	for i > 0 && int16(seq-q.pending[i-1].seq) < 0 {
		i--
	}
	if i > 0 && q.pending[i-1].seq == seq {
		q.dropped++
		return
	}
	if len(q.pending) >= 16 {
		q.dropped++
		if i == 0 {
			return
		}
		q.pending = slices.Delete(q.pending, 0, 1)
		i--
	}
	q.pending = slices.Insert(q.pending, i, packet{plan.Due, seq, data})
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *Audio) pump(now time.Time) time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.pending) > 0 {
		head := q.pending[0]
		wait := head.due.Sub(now)
		if wait > 0 {
			return wait
		}
		q.pending = slices.Delete(q.pending, 0, 1)
		if wait < -60*time.Millisecond || q.out.Push(head.data) != nil {
			q.dropped++
		}
		q.started = true
		q.last = head.seq
	}
	return -1
}

func (q *Audio) Run(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for ctx.Err() == nil {
		var due <-chan time.Time
		if wait := q.pump(time.Now()); wait >= 0 {
			timer.Reset(wait)
			due = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		case <-due:
		}
	}
}
