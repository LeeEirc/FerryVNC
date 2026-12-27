package display

import "time"

// Quality controls Tight encoding preferences without changing pixel depth.
// Both levels range from 0 to 9. JPEG -1 requests lossless encoding only.
type Quality struct {
	Compression, JPEG int
}

// Quality is the fixed preference for a manual mode, or the starting
// preference for Auto.
func (m Mode) Quality() Quality {
	switch m {
	case Smooth:
		return Quality{Compression: 2, JPEG: 8}
	case DataSaver:
		return Quality{Compression: 8, JPEG: 4}
	default:
		return Quality{Compression: 6, JPEG: -1}
	}
}

// QualitySample covers one presented remote update. Bytes and Pixels are
// the received byte count and accumulated damage since the previous update.
// Work is the slower of decoding and presentation. RTT may be unavailable.
type QualitySample struct {
	RTT, Work             time.Duration
	Bytes                 uint64
	Pixels, DesktopPixels int
}

// QualityIdle is the inactivity period before Auto returns to lossless.
const QualityIdle = 3 * time.Second

// QualityController belongs to the renderer. Auto starts lossless and steps
// through two JPEG levels only during sustained, large screen changes.
type QualityController struct {
	mode         Mode
	level, trend int
	last         time.Time
	window       qualityWindow
}

type qualityWindow struct {
	start         time.Time
	frames, large int
	work, rtt     time.Duration
	bytes         uint64
}

func NewQualityController(mode Mode) QualityController {
	return QualityController{mode: mode}
}

func (q *QualityController) current() Quality {
	switch q.level {
	case 1:
		return Smooth.Quality()
	case 2:
		// Keep automatic JPEG quality above the explicit data saver setting.
		return Quality{Compression: 6, JPEG: 6}
	default:
		return q.mode.Quality()
	}
}

// Idle allows a timer to restore sharp text even if the server has stopped
// sending updates. A stale timer cannot interrupt a new burst of activity.
func (q *QualityController) Idle(now time.Time) Quality {
	if q.mode == Auto && now.Sub(q.last) >= QualityIdle {
		*q = NewQualityController(Auto)
	}
	return q.current()
}

// Observe returns the desired encoding preference for subsequent updates.
func (q *QualityController) Observe(now time.Time, s QualitySample) Quality {
	previous := q.Idle(now)
	if q.mode != Auto || s.Pixels <= 0 || s.DesktopPixels <= 0 || now.Before(q.last) {
		return previous
	}
	w := &q.window
	if q.last.IsZero() {
		// A first full refresh includes startup traffic and is not motion.
		w.start, q.last = now, now
		return previous
	}
	q.last = now
	w.frames++
	if s.Pixels > s.DesktopPixels/8 {
		w.large++
	}
	w.work += s.Work
	w.rtt = max(w.rtt, s.RTT)
	w.bytes += s.Bytes
	if elapsed := now.Sub(w.start); elapsed >= time.Second {
		q.adjust(elapsed)
		q.window = qualityWindow{start: now}
	}
	return q.current()
}

func (q *QualityController) adjust(elapsed time.Duration) {
	w := q.window
	work := w.work / time.Duration(w.frames)
	rate := float64(w.bytes) / elapsed.Seconds()
	// A single expensive refresh need not be motion. Require three large updates
	// per second and at least half of active frames before allowing JPEG.
	moving := float64(w.large) >= 3*elapsed.Seconds() && w.large*2 >= w.frames
	busy := work >= 20*time.Millisecond || w.rtt >= 50*time.Millisecond || rate >= 8<<20
	slow := work >= 50*time.Millisecond || w.rtt >= 120*time.Millisecond
	// Hysteresis applies independently at both transitions. Step down after
	// two consecutive busy windows, and restore detail after three calm ones.
	easing := work < 35*time.Millisecond && w.rtt < 80*time.Millisecond
	recovered := work < 12*time.Millisecond && w.rtt < 25*time.Millisecond && rate < 2<<20
	switch {
	case moving && (q.level == 0 && busy || q.level == 1 && slow):
		q.trend = max(0, q.trend) + 1
		if q.trend == 2 {
			q.level++
			q.trend = 0
		}
	case q.level > 0 && (!moving || recovered || q.level == 2 && easing):
		q.trend = min(0, q.trend) - 1
		if q.trend == -3 {
			q.level--
			if !moving {
				q.level = 0
			}
			q.trend = 0
		}
	default:
		q.trend = 0
	}
}
