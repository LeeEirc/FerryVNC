package playout

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

func audioSample(at time.Time, seq uint16, stamp uint32) Sample {
	return Sample{Audio: true, SSRC: 77, Arrival: at, Seq: seq, Stamp: stamp}
}

func checkDeadline(t *testing.T, p Plan, want time.Time) {
	t.Helper()
	if p.Drop || p.Reset || !p.Due.Equal(want) {
		t.Fatalf("deadline error %s, drop %t, reset %t", p.Due.Sub(want), p.Drop, p.Reset)
	}
}

func TestClockWrapAndAudioReorder(t *testing.T) {
	var c Clock
	now := time.Now()
	start := uint32(0xffffff00)
	add := func(i uint16, arrived int) Plan {
		return c.Schedule(audioSample(now.Add(time.Duration(arrived)*time.Millisecond), 65534+i, start+480*uint32(i)))
	}
	checkDeadline(t, add(0, 0), now.Add(10*time.Millisecond))
	checkDeadline(t, add(2, 20), now.Add(30*time.Millisecond))
	checkDeadline(t, add(1, 21), now.Add(20*time.Millisecond))
	if p := add(2, 22); !p.Drop || p.Reset {
		t.Fatal("duplicate audio packet changed the reference", p)
	}
	checkDeadline(t, add(3, 30), now.Add(40*time.Millisecond))
	// Unrelated video clocks cross the timestamp boundary independently.
	for i, rate := range []uint32{0, 24000, 90000, 60000} {
		v := Sample{SSRC: uint32(i + 1), Stamp: start, Arrival: now.Add(40 * time.Millisecond), VideoRate: rate}
		checkDeadline(t, c.Schedule(v), v.Arrival.Add(40*time.Millisecond))
		if rate == 0 {
			rate = 24000
		}
		v.Arrival = v.Arrival.Add(100 * time.Millisecond)
		v.Stamp += rate / 10
		checkDeadline(t, c.Schedule(v), v.Arrival.Add(40*time.Millisecond))
	}
}

func TestClockSharedSenderTimeline(t *testing.T) {
	var c Clock
	now := time.Now()
	remote := time.Unix(1600000000, 0)
	a := audioSample(now, 1, 30000000)
	a.Sender = remote
	audio := c.Schedule(a)
	if c.Stats(now).SenderClock {
		t.Fatal("audio alone cannot establish a shared sender clock")
	}
	v := Sample{SSRC: 8, Stamp: 9, Arrival: now.Add(25 * time.Millisecond), Sender: remote.Add(10 * time.Millisecond)}
	video := c.Schedule(v)
	// Despite 25 ms between arrivals the capture times are only 10 ms apart.
	checkDeadline(t, video, audio.Due.Add(deviceLead+10*time.Millisecond))
	if stats := c.Stats(v.Arrival); !stats.SenderClock || stats.Delay != 40*time.Millisecond {
		t.Fatal("missing shared sender clock", stats)
	}
	v.Arrival = now.Add(2 * time.Second)
	v.Sender = remote.Add(2 * time.Second)
	if p := c.Schedule(v); !p.Due.Equal(v.Arrival) {
		t.Fatal("video waited for stale audio", p)
	}
	if stats := c.Stats(v.Arrival); stats != (Stats{}) {
		t.Fatal("reported stale audio", stats)
	}
}

func TestClockDrift(t *testing.T) {
	for _, drift := range []time.Duration{-time.Microsecond, time.Microsecond} {
		// One microsecond per 10 ms packet is 100 ppm of clock skew.
		var c Clock
		now := time.Now()
		remote := time.Unix(1600000000, 0)
		var previous time.Time
		for i := range 20000 { // 20 ms total skew without compensation
			elapsed := time.Duration(i) * 10 * time.Millisecond
			arrival := now.Add(elapsed + time.Duration(i%5)*time.Millisecond)
			s := audioSample(arrival, uint16(i), uint32(i*480))
			s.Sender = remote.Add(elapsed + time.Duration(i)*drift)
			p := c.Schedule(s)
			skew := p.Due.Sub(now.Add(elapsed + 10*time.Millisecond))
			if p.Drop || p.Reset || skew.Abs() > 3*time.Millisecond {
				t.Fatalf("drift %s, packet %d, skew %s, plan %+v", drift, i, skew, p)
			}
			if i > 0 && (p.Due.Sub(previous)-10*time.Millisecond).Abs() > 300*time.Microsecond {
				t.Fatalf("abrupt audio correction at packet %d", i)
			}
			previous = p.Due
		}
	}
}

func TestClockConcurrentTracks(t *testing.T) {
	var c Clock
	now := time.Now()
	c.Schedule(audioSample(now, 0, 0))
	var wg sync.WaitGroup
	// The receiver can submit audio and queued video concurrently, while
	// the desktop reads status. Keep the arrival timestamps on one timeline.
	for _, audio := range []bool{true, false} {
		wg.Go(func() {
			for i := 1; i <= 50; i++ {
				at := now.Add(time.Duration(i) * 10 * time.Millisecond)
				s := Sample{SSRC: 42, Stamp: uint32(i * 240), Arrival: at}
				want := at.Add(40 * time.Millisecond)
				if audio {
					s = audioSample(at, uint16(i), uint32(i*480))
					want = want.Add(-deviceLead)
				}
				if p := c.Schedule(s); p.Drop || p.Reset || !p.Due.Equal(want) {
					t.Errorf("audio=%t packet %d plan %+v", audio, i, p)
					return
				}
				if c.Stats(at).Delay != 40*time.Millisecond {
					t.Error("delay changed without jitter")
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestClockResetAndGeneration(t *testing.T) {
	var c Clock
	now := time.Now()
	v := Sample{SSRC: 1, Arrival: now, Generation: 1, VideoRate: 24000}
	checkDeadline(t, c.Schedule(v), now)
	v.VideoRate = 90000
	if !c.Schedule(v).Reset {
		t.Fatal("clock rate change was not re-anchored")
	}
	a := audioSample(now, 1, 0)
	a.Generation, a.Jitter = 1, time.Second
	c.Schedule(a)
	a.SSRC++
	if !c.Schedule(a).Reset {
		t.Fatal("audio source change kept old references")
	}
	a.Arrival = a.Arrival.Add(2 * time.Second)
	if !c.Schedule(a).Reset {
		t.Fatal("idle track did not re-anchor")
	}
	a.Seq++
	a.Stamp += audioRate
	if !c.Schedule(a).Reset {
		t.Fatal("forward timestamp discontinuity did not re-anchor")
	}
	a.Generation, a.Jitter = 2, 0
	checkDeadline(t, c.Schedule(a), a.Arrival.Add(10*time.Millisecond))
	if stats := c.Stats(a.Arrival); stats != (Stats{Delay: 40 * time.Millisecond}) {
		t.Fatal("previous generation's delay leaked", stats)
	}
}

func TestClockAdaptiveDelayAndBounds(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		jitter   time.Duration
		degraded bool
		want     time.Duration
	}{
		{-time.Second, false, 40 * time.Millisecond},
		{0, true, 75 * time.Millisecond},
		{time.Duration(1<<63 - 1), false, 90 * time.Millisecond},
	} {
		var c Clock
		a := audioSample(now, 1, 0)
		a.Jitter, a.Degraded = tc.jitter, tc.degraded
		checkDeadline(t, c.Schedule(a), now.Add(tc.want-deviceLead))
	}
	var c Clock
	for i, want := range []time.Duration{40 * time.Millisecond, 60 * time.Millisecond, 80 * time.Millisecond, 90 * time.Millisecond, 87500 * time.Microsecond} {
		at := now.Add(time.Duration(i) * 100 * time.Millisecond)
		a := audioSample(at, uint16(i), uint32(i*4800))
		if i > 0 && i < 4 {
			a.Jitter = 100 * time.Millisecond
		}
		c.Schedule(a)
		if got := c.Stats(at).Delay; got != want {
			t.Fatalf("packet %d, delay %s, expected %s", i, got, want)
		}
	}
}

func TestClockBoundedReorderedDeadline(t *testing.T) {
	var c Clock
	now := time.Now()
	c.Schedule(audioSample(now, 0, 0))
	// Even if the sender runs temporarily ahead of the receiver, reordered
	// packets must have the same absolute wait limit as in-order packets.
	for _, i := range []uint16{20, 19} {
		a := audioSample(now.Add(10*time.Millisecond), i, 480*uint32(i))
		p := c.Schedule(a)
		if p.Drop || p.Reset || p.Due.Sub(a.Arrival) > maxWait {
			t.Fatalf("packet %d waiting %s, plan %+v", i, p.Due.Sub(a.Arrival), p)
		}
	}
}

func TestClockStaleAudioDoesNotFlush(t *testing.T) {
	var c Clock
	now := time.Now()
	out := &recordingOutput{}
	q := NewAudio(out)
	enqueue := func(s Sample) Plan {
		p := c.Schedule(s)
		q.Enqueue(p, s.Generation, s.Seq, []byte{byte(s.Seq)})
		return p
	}
	enqueue(audioSample(now, 100, 48000))
	p := enqueue(audioSample(now.Add(time.Millisecond), 70, 33600))
	if !p.Drop || p.Reset {
		t.Fatal("300 ms old audio packet reset playout", p)
	}
	next := audioSample(now.Add(10*time.Millisecond), 101, 48480)
	checkDeadline(t, enqueue(next), now.Add(20*time.Millisecond))
	q.pump(now.Add(20 * time.Millisecond))
	if q.Dropped() != 1 || out.flushes != 0 || !bytes.Equal(out.writes, []byte{100, 101}) {
		t.Fatal("stale packet displaced live audio", out)
	}
}
