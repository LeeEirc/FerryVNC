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
			r.Observe(now, 80*time.Millisecond, func() (time.Duration, bool) {
				t.Fatal("fixed mode sampled RTT")
				return 0, false
			})
			now = now.Add(time.Second / 10)
		}
		if r.Interval() != time.Second/time.Duration(fps) {
			t.Errorf("mode %d: interval %v, want %d FPS", mode, r.Interval(), fps)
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
	r.Observe(now, time.Second, nil) // slow first frame
	var calls int
	sample := func(work, delay time.Duration) {
		for range 10 {
			now = now.Add(100 * time.Millisecond)
			r.Observe(now, work, func() (time.Duration, bool) {
				calls++
				return delay, delay > 0
			})
		}
	}
	sample(0, 40*time.Millisecond)
	check(60) // a single busy window is not enough
	sample(0, 40*time.Millisecond)
	check(30)
	if calls != 2 {
		t.Fatalf("sampled RTT %d times in two seconds", calls)
	}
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
	r.Observe(now, 0, nil)
	busy := func() {
		for range 10 {
			now = now.Add(100 * time.Millisecond)
			r.Observe(now, 50*time.Millisecond, nil)
		}
	}
	busy()
	now = now.Add(time.Minute)
	r.Observe(now, time.Second, nil)
	busy()
	for range 12 {
		now = now.Add(500 * time.Millisecond)
		r.Observe(now, 100*time.Millisecond, nil)
	}
	if r.Interval() != time.Second/60 {
		t.Fatal("idle or sparse updates triggered a downgrade")
	}
}
