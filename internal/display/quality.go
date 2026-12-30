package display

import (
	"image"
	"math/bits"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

type Quality = video.Quality

// Quality is the fixed preference for a manual mode, or the starting
// preference for Auto.
func (m Mode) Quality() Quality {
	switch m {
	case Smooth:
		return Quality{Compression: 2, JPEG: 8, Fine: 90, Chroma: video.Full}
	case DataSaver:
		return Quality{Compression: 8, JPEG: 4, Fine: 55, Chroma: video.Quarter}
	default:
		return Quality{Compression: 6, JPEG: -1}
	}
}

// QualitySample covers one presented remote update. Bytes and Pixels are
// the received byte count and accumulated damage since the previous update.
// Work is the average receive + decode cost. UI-only stalls should throttle
// presentation without reducing the quality of the remote image.
type QualitySample struct {
	RTT, Work             time.Duration
	Bytes, Updates        uint64
	Areas                 video.Areas
	Receive, Decode       time.Duration
	Pixels, DesktopPixels int
	Behind                bool
	CanH264               bool // Usable decoder and no negative server capability.
}

// Motion estimates unique damage in the selected viewport. Overlapping
// updates to one small area must not look like full-screen motion. A fixed
// grid bounds the cost even if a peer sends thousands of tiny rectangles.
func (v Viewport) Motion(size image.Point, dirty []image.Rectangle) (pixels, area int) {
	region := v.Fit(size).Region
	if v.Original {
		window := v.visible(region.Size()).Inset(tileEdge).Add(region.Min)
		region = region.Intersect(window)
	}
	w, h := region.Dx(), region.Dy()
	if region.Empty() {
		return 0, 0
	}
	area = w * h
	var rows [64]uint64
	for _, d := range dirty {
		r := d.Intersect(region)
		if r.Empty() {
			continue
		}
		if r == region || len(dirty) == 1 {
			return r.Dx() * r.Dy(), area
		}
		pixels = min(area, pixels+r.Dx()*r.Dy())
		r = r.Sub(region.Min)
		left, right := 64*r.Min.X/w, (64*r.Max.X+w-1)/w
		mask := (^uint64(0) << left) & (uint64(1)<<right - 1)
		for y := 64 * r.Min.Y / h; y < (64*r.Max.Y+h-1)/h; y++ {
			rows[y] |= mask
		}
	}
	var cells int
	for _, row := range rows {
		cells += bits.OnesCount64(row)
	}
	return min(pixels, int((int64(cells)*int64(area)+4095)/4096)), area
}

// QualityIdle is the inactivity period before Auto returns to lossless.
const QualityIdle = 3 * time.Second

// QualityController belongs to the renderer. Auto starts lossless and tries
// video or JPEG only during sustained, large screen changes.
type QualityController struct {
	mode         Mode
	preferred    video.Codec
	level, trend int
	last         time.Time
	window       qualityWindow
	codec        codecTrial
	h264         h264Trial
}

type qualityWindow struct {
	start                 time.Time
	frames, large, behind int
	work, rtt             time.Duration
	bytes, updates        uint64
	areas                 video.Areas
	receive, decode       time.Duration
	canH264               bool
}

func NewQualityController(mode Mode) QualityController {
	return Preferences{Quality: mode}.Controller()
}

// Reset clears motion history on a view or settings change. Keep failed
// trials scoped to the connection, including across idle and focus changes.
func (q *QualityController) Reset(p Preferences) {
	next := p.Controller()
	next.h264 = q.h264.stopped()
	*q = next
}

func (q *QualityController) current() Quality {
	quality := q.mode.Quality()
	if q.h264.active {
		quality.Preferred = video.H264
		return quality
	}
	switch q.level {
	case 1:
		quality = Smooth.Quality()
	case 2:
		// Keep automatic JPEG quality above the explicit data saver setting.
		quality = Quality{Compression: 6, JPEG: 6, Fine: 75, Chroma: video.Half}
	}
	quality.Preferred = q.preferred
	if q.preferred == video.Default && q.level == 0 {
		quality.Preferred = q.codec.active
	}
	return quality
}

// Idle allows a timer to restore sharp text even if the server has stopped
// sending updates. A stale timer cannot interrupt a new burst of activity.
func (q *QualityController) Idle(now time.Time) Quality {
	if q.mode == Auto && now.Sub(q.last) >= QualityIdle {
		*q = QualityController{preferred: q.preferred, h264: q.h264.stopped()}
	}
	return q.current()
}

// Observe returns the desired encoding preference for subsequent updates.
func (q *QualityController) Observe(now time.Time, s QualitySample) Quality {
	previous := q.Idle(now)
	if s.Areas[video.H264] > 0 {
		q.h264.decoded, q.h264.ignored = true, false
	}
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
	// A moving window can occupy a small part of a 4K or multi-head
	// desktop. Cap the threshold while still ignoring tiny text changes.
	if s.Pixels > min(s.DesktopPixels/8, 512*384) {
		w.large++
	}
	if s.Behind {
		w.behind++
	}
	w.work += s.Work
	w.rtt = max(w.rtt, s.RTT)
	w.bytes += s.Bytes
	w.updates += s.Updates
	w.receive += s.Receive
	w.decode += s.Decode
	w.canH264 = s.CanH264
	for codec, n := range s.Areas {
		w.areas[codec] += n
	}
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
	// Also recognize slow transfers when the wire is busy at least half
	// of the time. Isolated repaints and idle gaps don't meet this test.
	moving := w.large*2 >= w.frames && (float64(w.large) >= 3*elapsed.Seconds() ||
		w.large >= 2 && w.work >= elapsed/2)
	behind := w.behind*3 >= w.frames && (work >= 8*time.Millisecond || rate >= 2<<20)
	busy := behind || work >= 20*time.Millisecond || w.rtt >= 50*time.Millisecond
	if q.preferred == video.Default && q.h264.observe(q.last, w, elapsed, moving) {
		q.level, q.trend, q.codec = 0, 0, codecTrial{}
		return
	}
	if q.preferred == video.Default && q.level == 0 && q.codec.observe(q.last, w, moving, busy, rate) {
		q.trend = 0
		return
	}
	busy = busy || rate >= 8<<20
	slow := behind && rate >= 8<<20 || work >= 50*time.Millisecond || w.rtt >= 120*time.Millisecond
	// Hysteresis applies independently at both transitions. Step down after
	// two consecutive busy windows, and restore detail after three calm ones.
	easing := !behind && work < 35*time.Millisecond && w.rtt < 80*time.Millisecond
	recovered := !behind && work < 12*time.Millisecond && w.rtt < 25*time.Millisecond && rate < 2<<20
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
