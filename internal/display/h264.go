package display

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

// A server can send a full video frame for a small damaged region, so
// compare work and bytes per update, not per transmitted source pixel.
type h264Trial struct {
	active, ignored, decoded bool
	retry                    time.Time
	windows, misses          int
	fps                      float64
	work                     time.Duration
	bytes                    uint64
}

func (h h264Trial) stopped() h264Trial {
	return h264Trial{ignored: h.ignored, decoded: h.decoded, retry: h.retry}
}

func (h *h264Trial) backoff(now time.Time) {
	*h = h.stopped()
	h.retry = now.Add(15 * time.Second)
}

func (h *h264Trial) observe(now time.Time, w qualityWindow, elapsed time.Duration, moving bool) bool {
	_, pixels := w.areas.Summary()
	if !w.canH264 || h.ignored || now.Before(h.retry) || !moving || pixels == 0 || w.updates < 2 || w.bytes == 0 {
		*h = h.stopped()
		return false
	}

	fps := float64(w.frames) / elapsed.Seconds()
	work := (w.receive + w.decode) / time.Duration(w.updates)
	bytes := w.bytes / w.updates
	if !h.active {
		// Average both motion windows to avoid using one burst as the baseline.
		if h.windows == 0 {
			h.fps, h.work, h.bytes, h.windows = fps, work, bytes, 1
			return false
		}
		h.fps, h.work, h.bytes = (h.fps+fps)/2, (h.work+work)/2, (h.bytes+bytes)/2
		h.active, h.windows = true, 0
		return true
	}

	// Allow in-flight images. Only rule out an unresponsive peer if we
	// have never decoded video here. Some peers mix images and video.
	if w.areas[video.H264] == 0 {
		h.misses++
		h.windows = 0
		if h.misses >= 2 {
			h.backoff(now)
			h.ignored = !h.decoded
		}
		return h.active
	}
	h.misses = 0

	// A slower source alone is not evidence of a slower codec. Look for
	// sustained decoder pressure, more costly updates or a loss of both
	// throughput and compression. Don't react to a single large keyframe.
	decode := w.decode / time.Duration(w.updates)
	slower := fps < h.fps*0.9
	costly := work > h.work+h.work/3 && work > 25*time.Millisecond
	overloaded := decode > 35*time.Millisecond && (slower || w.behind*3 >= w.frames)
	larger := bytes > h.bytes+h.bytes/10 && slower || bytes > h.bytes+h.bytes/2 && fps <= h.fps*1.1
	if costly || overloaded || larger {
		h.windows++
		if h.windows >= 2 {
			h.backoff(now)
		}
	} else {
		h.windows = 0
	}
	return h.active
}
