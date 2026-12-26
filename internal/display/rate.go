package display

import "time"

// Mode limits both incremental framebuffer requests and presentation.
type Mode uint8

const (
	Auto Mode = iota
	HighDefinition
	Smooth
	DataSaver
)

func (m Mode) MaxFPS() int {
	switch m {
	case HighDefinition:
		return 30
	case DataSaver:
		return 15
	default:
		return 60
	}
}

// Pacer keeps a steady cadence across small timer overruns. The network
// writer and the renderer each own one; neither blocks the other.
type Pacer struct{ last time.Time }

func (p *Pacer) Delay(now time.Time, interval time.Duration) time.Duration {
	return max(0, interval-now.Sub(p.last))
}

func (p *Pacer) Mark(now time.Time, interval time.Duration) {
	due := p.last.Add(interval)
	// Correct small scheduling errors, but never catch up after a stall
	// or carry over time spent idle to the next burst of activity.
	if late := now.Sub(due); late >= 0 && late < interval/3 {
		p.last = due
	} else {
		p.last = now
	}
}

// FrameRate is owned by the renderer. A fresh automatic session starts
// at full speed, then backs off on sustained network or rendering load.
type FrameRate struct {
	mode          Mode
	fps           int
	start, last   time.Time
	work          time.Duration
	frames, trend int
}

func NewFrameRate(m Mode) FrameRate {
	return FrameRate{mode: m, fps: m.MaxFPS()}
}

func (r *FrameRate) Interval() time.Duration { return time.Second / time.Duration(r.fps) }

// Observe samples only presented pixel updates. The reader and renderer
// can run concurrently, so work is the slower stage, excluding idle time
// and pacing. Read the direct TCP RTT at most once per active second.
func (r *FrameRate) Observe(now time.Time, work time.Duration, rtt func() (time.Duration, bool)) {
	if r.mode != Auto {
		return
	}
	if r.last.IsZero() || now.Sub(r.last) >= time.Second {
		// Ignore the first (often full-screen) update after an idle period.
		r.start, r.last, r.frames, r.work, r.trend = now, now, 0, 0, 0
		return
	}
	r.last = now
	r.work += work
	r.frames++
	if now.Sub(r.start) < time.Second {
		return
	}
	frames, mean := r.frames, r.work/time.Duration(r.frames)
	r.start, r.frames, r.work = now, 0, 0
	if frames < 6 {
		r.trend = 0
		return
	}
	if rtt != nil {
		if delay, ok := rtt(); ok {
			mean = max(mean, delay)
		}
	}

	// Step down after two busy windows. Step up more cautiously, only
	// when there's room for the faster rate, to avoid oscillation.
	budget := r.Interval()
	switch {
	case r.fps > 15 && mean > budget*9/10:
		r.trend = min(0, r.trend) - 1
		if r.trend == -2 {
			r.fps /= 2
			r.trend = 0
		}
	case r.fps < 60 && mean < (budget/2)*7/10:
		r.trend = max(0, r.trend) + 1
		if r.trend == 3 {
			r.fps *= 2
			r.trend = 0
		}
	default:
		r.trend = 0
	}
}
