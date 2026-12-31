package display

import "time"

// Mode limits both incremental framebuffer requests and presentation.
type Mode string

const (
	Auto           Mode = ""
	HighDefinition Mode = "hd"
	Smooth         Mode = "smooth"
	DataSaver      Mode = "saver"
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
	constrained           bool
	mode                  Mode
	fps, ceiling          int
	start, last           time.Time
	work                  time.Duration
	frames, trend         int
	lastTrial, retryAfter time.Time
	backoff               time.Duration
}

func NewFrameRate(m Mode) FrameRate {
	return Preferences{Quality: m}.FrameRate()
}

// ConstrainNetwork caps automatic presentation during sustained RTP loss.
// The network controller already filters brief spikes. Keep the local rate
// estimate intact so recovery never overrides an explicit or CPU-bound cap.
func (r *FrameRate) ConstrainNetwork(limited bool) { r.constrained = limited && r.mode == Auto }

func (r *FrameRate) Interval() time.Duration {
	fps := r.fps
	if r.constrained {
		fps = min(30, fps)
	}
	return time.Second / time.Duration(fps)
}

// Observe samples only presented pixel updates. Work is the slower of
// processing the incoming updates and preparing the UI snapshot.
func (r *FrameRate) Observe(now time.Time, work, rtt time.Duration, canPush bool) {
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
	// A high-RTT server may deliver fewer than six pulls per second.
	// Even then, allow an eligible stream to try pushing again under
	// sustained low local load. A single sparse update is not enough.
	retryPush := canPush && r.ceiling > 15 && r.fps == 15 && frames >= 2
	if frames < 6 && !retryPush {
		r.trend = 0
		return
	}
	// Pull RTT limits a pull-only server, not a continuous stream or
	// one we deliberately paused due to overload.
	if !canPush {
		mean = max(mean, rtt)
	}

	// Step down after two busy windows. Step up more cautiously, only
	// when there's room for the faster rate, to avoid oscillation.
	budget := r.Interval()
	switch {
	case r.fps > 15 && mean > budget*9/10:
		r.trend = min(0, r.trend) - 1
		if r.trend == -2 {
			r.fps = max(15, r.fps/2)
			r.trend = 0
			// A heavier stream can return as soon as we leave 15 FPS.
			// Avoid toggling the subscription every few seconds.
			if canPush && r.fps == 15 && !r.lastTrial.IsZero() && now.Sub(r.lastTrial) < 10*time.Second {
				r.backoff = min(30*time.Second, max(6*time.Second, 2*r.backoff))
				r.retryAfter = now.Add(r.backoff)
			} else {
				r.backoff = 0
			}
		}
	case r.fps < r.ceiling && mean < (budget/2)*7/10 && !now.Before(r.retryAfter):
		r.trend = max(0, r.trend) + 1
		if r.trend == 3 {
			if retryPush {
				r.lastTrial = now
			}
			r.fps = min(r.ceiling, r.fps*2)
			r.trend = 0
		}
	default:
		r.trend = 0
	}
}
