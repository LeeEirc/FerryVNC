package display

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

// Try one lossless alternative before trading detail for speed. Both the
// decision and the assessment require sustained measurements. Compare work
// per source pixel so merging UI submissions doesn't change the result.
type codecTrial struct {
	active, candidate video.Codec
	windows           int
	baseline          float64
	retry             time.Time
}

func (c *codecTrial) observe(now time.Time, w qualityWindow, moving, busy bool, bytesPerSec float64) bool {
	used, pixels := w.areas.Summary()
	if !moving || pixels == 0 || w.updates < 2 || w.bytes == 0 {
		*c = codecTrial{retry: c.retry}
		return false
	}
	cost := float64(w.receive+w.decode) / float64(pixels)
	if c.active != video.Default {
		// A server can ignore SetEncodings. Stop trying if we didn't
		// actually switch or if the total time saved is less than 10%.
		if used == c.active && !busy && cost <= c.baseline*0.9 {
			c.windows = 0
			return true
		}
		c.windows++
		if c.windows < 2 {
			return true
		}
		*c = codecTrial{retry: now.Add(15 * time.Second)}
		return false
	}
	if now.Before(c.retry) {
		return false
	}

	var next video.Codec
	ratio := float64(pixels) * 4 / float64(w.bytes)
	decode := w.decode / time.Duration(w.updates)
	switch {
	case used != video.Raw && ratio <= 1.25 && bytesPerSec >= 32<<20 &&
		w.rtt > 0 && w.rtt < 10*time.Millisecond && decode >= 8*time.Millisecond && w.receive < w.decode/2:
		// Raw can cost at most 25% more on this workload. Require a
		// measured fast local link, not just a missing RTT sample.
		next = video.Raw
	case (used == video.ZRLE || used == video.Zlib) && decode >= 10*time.Millisecond && w.decode > w.receive:
		next = video.Tight
	case (used == video.Raw || used == video.Hextile || used == video.RRE) &&
		ratio < 3 && w.receive > w.decode && (busy || bytesPerSec >= 8<<20):
		next = video.ZRLE
	}
	if next == video.Default {
		c.candidate, c.windows = 0, 0
		return false
	}
	if next != c.candidate {
		c.candidate, c.windows = next, 0
	}
	c.windows++
	if c.windows >= 2 {
		c.active, c.baseline, c.windows = next, cost, 0
	}
	return true
}
