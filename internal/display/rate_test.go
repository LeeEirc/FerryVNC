package display

import (
	"testing"
	"time"
)

func TestFramePacing(t *testing.T) {
	const interval = time.Second / 60
	var p Pacer
	start := time.Unix(0, 0)
	if wait := p.Delay(start, interval); wait != 0 {
		t.Fatalf("first frame delayed by %v", wait)
	}
	p.Mark(start, interval)
	now := start
	for range 60 {
		now = now.Add(p.Delay(now, interval) + 2*time.Millisecond)
		p.Mark(now, interval)
	}
	if elapsed := now.Sub(start); elapsed != 60*interval+2*time.Millisecond {
		t.Fatalf("timer jitter accumulated over one second: %v", elapsed)
	}
	now = now.Add(time.Second)
	p.Mark(now, interval)
	if delay := p.Delay(now, interval); delay != interval {
		t.Fatalf("catch-up after stall: %v", delay)
	}
}

func TestFixedFrameRates(t *testing.T) {
	for mode, fps := range map[Mode]int{HighDefinition: 30, Smooth: 60, DataSaver: 15} {
		r := NewFrameRate(mode)
		now := time.Unix(0, 0)
		for range 100 {
			r.Observe(now, 80*time.Millisecond, time.Second, true)
			now = now.Add(time.Second / 10)
		}
		if r.Interval() != time.Second/time.Duration(fps) {
			t.Errorf("mode %q: interval %v, want %d FPS", mode, r.Interval(), fps)
		}
	}
}

func TestAutomaticFrameRate(t *testing.T) {
	r := NewFrameRate(Auto)
	now := time.Unix(0, 0)
	check := func(fps int) {
		t.Helper()
		if r.Interval() != time.Second/time.Duration(fps) {
			t.Fatalf("at %v: interval %v, want %d FPS", now, r.Interval(), fps)
		}
	}
	check(60)
	r.Observe(now, time.Second, 0, false) // slow first frame
	sample := func(work, delay time.Duration) {
		for range 10 {
			now = now.Add(100 * time.Millisecond)
			r.Observe(now, work, delay, false)
		}
	}
	sample(0, 40*time.Millisecond)
	check(60) // a single busy window is not enough
	sample(0, 40*time.Millisecond)
	check(30)
	// Missing RTT should still allow slow reads or rendering to limit FPS.
	sample(45*time.Millisecond, 0)
	sample(45*time.Millisecond, 0)
	check(15)
	for range 2 {
		sample(4*time.Millisecond, 0)
	}
	check(15)
	sample(4*time.Millisecond, 0)
	check(30)
	for range 4 {
		sample(13*time.Millisecond, 0) // within the hysteresis band
	}
	check(30)
	for range 3 {
		sample(time.Millisecond, 0)
	}
	check(60)
}

func TestIdleFrameRate(t *testing.T) {
	r := NewFrameRate(Auto)
	now := time.Unix(0, 0)
	r.Observe(now, 0, 0, false)
	busy := func() {
		for range 10 {
			now = now.Add(100 * time.Millisecond)
			r.Observe(now, 50*time.Millisecond, 0, false)
		}
	}
	busy()
	now = now.Add(time.Minute)
	r.Observe(now, time.Second, 0, false)
	busy()
	for range 12 {
		now = now.Add(500 * time.Millisecond)
		r.Observe(now, 100*time.Millisecond, 0, false)
	}
	if r.Interval() != time.Second/60 {
		t.Fatal("idle or sparse updates triggered a downgrade")
	}
}

func TestPushRecovery(t *testing.T) {
	for _, rtt := range []time.Duration{10 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond, 220 * time.Millisecond} {
		t.Run(rtt.String(), func(t *testing.T) {
			r := NewFrameRate(Auto)
			now := time.Unix(0, 0)
			r.Observe(now, 0, rtt, true)
			run := func(n int, step, work time.Duration) {
				for range n {
					now = now.Add(step)
					r.Observe(now, work, rtt, true)
				}
			}
			check := func(fps int) {
				t.Helper()
				if r.Interval() != time.Second/time.Duration(fps) {
					t.Fatalf("at %v, got %v, want %d fps", now, r.Interval(), fps)
				}
			}
			run(40, 100*time.Millisecond, 45*time.Millisecond)
			check(15)
			step := max(100*time.Millisecond, rtt)
			window := int((time.Second + step - 1) / step)
			run(3*window, step, 4*time.Millisecond)
			check(30)
			// If the stream immediately overwhelms the receiver, back off.
			run(20, 100*time.Millisecond, 45*time.Millisecond)
			check(15)
			run(3*window, step, 4*time.Millisecond)
			check(15)
			run(6*window, step, 4*time.Millisecond)
			check(30)
			run(30, 100*time.Millisecond, 4*time.Millisecond)
			check(60)
		})
	}
}

func TestPullOnlyRTTLimit(t *testing.T) {
	r := NewFrameRate(Auto)
	for i := range 201 {
		r.Observe(time.Unix(0, int64(i)*int64(100*time.Millisecond)), 4*time.Millisecond, 80*time.Millisecond, false)
	}
	if r.Interval() != time.Second/15 {
		t.Fatal("pull-only RTT no longer limits the request rate")
	}
}

func TestConstrainedPresentation(t *testing.T) {
	for _, tc := range []struct {
		p    Preferences
		want int
	}{
		{Preferences{}, 30}, {Preferences{MaxFPS: 20}, 20}, {Preferences{Quality: Smooth}, 60},
	} {
		r := tc.p.FrameRate()
		base := r.Interval()
		r.ConstrainNetwork(true)
		if r.Interval() != time.Second/time.Duration(tc.want) {
			t.Fatal(tc, r.Interval())
		}
		r.ConstrainNetwork(false)
		if r.Interval() != base {
			t.Fatal("lost original frame rate")
		}
	}
}
