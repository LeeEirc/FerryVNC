package playout

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type recordingOutput struct {
	writes  []byte
	flushes int
	fail    bool
	at      time.Time
}

func (o *recordingOutput) Push(payload []byte) error {
	if o.fail {
		return errors.New("output unavailable")
	}
	o.writes = append(o.writes, payload...)
	o.at = time.Now()
	return nil
}

func (o *recordingOutput) Flush() { o.flushes++ }

func TestAudioOrderAcrossWrap(t *testing.T) {
	out := &recordingOutput{}
	q := NewAudio(out)
	now := time.Now()
	add := func(i uint16) {
		due := now.Add(time.Duration(i) * 10 * time.Millisecond)
		q.Enqueue(Plan{Due: due}, 1, 65534+i, []byte{byte(i)})
	}
	for _, i := range []uint16{2, 0, 3, 1, 0, 2} {
		add(i)
	}
	if wait := q.pump(now); wait != 10*time.Millisecond {
		t.Fatal("incorrect next deadline", wait)
	}
	add(0) // already delivered
	if wait := q.pump(now.Add(30 * time.Millisecond)); wait >= 0 {
		t.Fatal("expected an empty queue", wait)
	}
	add(1) // older than the last delivered sequence after wrap
	if !bytes.Equal(out.writes, []byte{0, 1, 2, 3}) || q.Dropped() != 4 {
		t.Fatalf("received %v, dropped %d", out.writes, q.Dropped())
	}
}

func TestAudioQueueBound(t *testing.T) {
	out := &recordingOutput{}
	q := NewAudio(out)
	due := time.Now()
	for i := 1; i <= 17; i++ {
		q.Enqueue(Plan{Due: due}, 1, uint16(i), []byte{byte(i)})
	}
	q.Enqueue(Plan{Due: due}, 1, 0, []byte{0}) // too old to displace a newer packet
	q.pump(due)
	if len(out.writes) != 16 || q.Dropped() != 2 {
		t.Fatalf("received %v, dropped %d", out.writes, q.Dropped())
	}
	for i, b := range out.writes {
		if b != byte(i+2) {
			t.Fatalf("queue did not retain the most recent packets: %v", out.writes)
		}
	}
}

func TestAudioLateAndDeviceDrops(t *testing.T) {
	out := &recordingOutput{}
	q := NewAudio(out)
	now := time.Now()
	q.Enqueue(Plan{Drop: true}, 1, 1, []byte{1})
	q.Enqueue(Plan{Due: now.Add(-61 * time.Millisecond)}, 1, 2, []byte{2})
	q.Enqueue(Plan{Due: now.Add(-60 * time.Millisecond)}, 1, 3, []byte{3})
	q.pump(now)
	out.fail = true
	q.Enqueue(Plan{Due: now}, 1, 4, []byte{4})
	q.pump(now)
	out.fail = false
	q.Enqueue(Plan{Due: now}, 1, 5, []byte{5})
	q.pump(now)
	if !bytes.Equal(out.writes, []byte{3, 5}) || q.Dropped() != 3 {
		t.Fatalf("received %v, dropped %d", out.writes, q.Dropped())
	}
}

func TestAudioFlushOnResetAndGeneration(t *testing.T) {
	out := &recordingOutput{}
	q := NewAudio(out)
	now := time.Now()
	q.Enqueue(Plan{Due: now}, 1, 900, []byte{1})
	q.pump(now)
	q.Enqueue(Plan{Due: now}, 1, 901, []byte{2})
	q.Enqueue(Plan{Due: now, Reset: true}, 1, 2, []byte{3})
	q.pump(now)
	q.Enqueue(Plan{Due: now}, 1, 3, []byte{4})
	q.Enqueue(Plan{Due: now}, 2, 1, []byte{5})
	q.pump(now)
	if out.flushes != 2 || !bytes.Equal(out.writes, []byte{1, 3, 5}) {
		t.Fatalf("flushes %d, received %v", out.flushes, out.writes)
	}
}

func TestAudioRunWakesForEarlierPacket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := &recordingOutput{}
		q := NewAudio(out)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go q.Run(ctx)
		now := time.Now()
		q.Enqueue(Plan{Due: now.Add(20 * time.Millisecond)}, 1, 2, []byte{2})
		synctest.Wait()
		q.Enqueue(Plan{Due: now.Add(10 * time.Millisecond)}, 1, 1, []byte{1})
		synctest.Wait()
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()
		cancel()
		time.Sleep(20 * time.Millisecond)
		synctest.Wait()
		if !bytes.Equal(out.writes, []byte{1}) || out.at.Sub(now) != 10*time.Millisecond {
			t.Fatalf("expected only the earlier packet at 10 ms, received %v at %s", out.writes, out.at.Sub(now))
		}
	})
}
