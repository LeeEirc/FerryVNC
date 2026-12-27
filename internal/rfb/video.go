package rfb

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// EncodingQuality is a pair of RFB hints, not a report from the encoder.
// JPEG -1 omits the lossy quality pseudo-encoding entirely.
type EncodingQuality struct {
	Compression, JPEG int
}

// SetEncodings replaces the complete preference list, including extensions.
// Keep the same pixel format and all decoder histories across changes.
func (c *Conn) appendEncodings(dst []byte, q EncodingQuality) []byte {
	// Tight, ZRLE, Zlib, Hextile, CopyRect, RRE, Raw.
	prefs := []int32{7, 16, 6, 5, 1, 2, 0, -239, -223, -308, -1063131698, -224,
		-312, -313, int32(-256 + q.Compression)}
	if q.JPEG >= 0 {
		prefs = append(prefs, int32(-32+q.JPEG))
	}
	if c.ultraMonitorPeer() {
		prefs = append(prefs, encodingMonitorInfo)
	}
	dst = append(dst, 2, 0, 0, byte(len(prefs)))
	for _, id := range prefs {
		dst = binary.BigEndian.AppendUint32(dst, uint32(id))
	}
	return dst
}

func (c *Conn) SetEncodingQuality(q EncodingQuality) error {
	if c.filesOnly || q.Compression < 0 || q.Compression > 9 || q.JPEG < -1 || q.JPEG > 9 {
		return errors.New("rfb: invalid framebuffer encoding settings")
	}
	c.tx.Lock()
	defer c.tx.Unlock()
	if err := c.sendLocked(c.appendEncodings(nil, q)); err != nil {
		return err
	}
	c.video.mu.Lock()
	c.video.stats.Requested = q
	c.video.mu.Unlock()
	return nil
}

// Measure only reads made while processing a framebuffer message. Use the
// buffered byte count to exclude read-ahead into other messages or files.
type videoReader struct {
	io.Reader
	measuring bool
	bytes     uint64
	wait      time.Duration
}

func (r *videoReader) Read(p []byte) (int, error) {
	if !r.measuring {
		return r.Reader.Read(p)
	}
	start := time.Now()
	n, err := r.Reader.Read(p)
	r.wait += time.Since(start)
	r.bytes += uint64(n)
	return n, err
}

var encodingNames = [...]string{"Raw", "CopyRect", "RRE", "Hextile", "Zlib", "Tight", "Tight JPEG", "ZRLE"}

type pixelCounts [len(encodingNames)]uint64

func (a *pixelCounts) add(code int32, jpeg bool, pixels int) {
	var index int
	switch code {
	case 0, 1, 2:
		index = int(code)
	case 5:
		index = 3
	case 6:
		index = 4
	case 7:
		index = 5
		if jpeg {
			index = 6
		}
	case 16:
		index = 7
	default:
		return
	}
	a[index] += uint64(pixels)
}

type FrameStats struct {
	Requested       EncodingQuality
	Bytes           uint64        // cumulative, pixel updates only
	Updates         uint64        // fully decoded pixel updates
	Receive, Decode time.Duration // last pixel update, excluding idle time
	JPEGDecoder     string        // actual backend for the last update containing JPEG
	JPEGWorkers     int           // peak occupied JPEG slots, including ordered paint waits
	latest, total   pixelCounts
}

// Encodings returns the largest encoding by area in the last pixel update,
// and all other pixel encodings observed during this desktop connection.
func (s FrameStats) Encodings() (primary string, others []string) {
	var most uint64
	for i, n := range s.latest {
		if n > most {
			primary, most = encodingNames[i], n
		}
	}
	for i, n := range s.total {
		if n != 0 && encodingNames[i] != primary {
			others = append(others, encodingNames[i])
		}
	}
	return
}

type videoStats struct {
	started atomic.Uint64
	mu      sync.Mutex
	stats   FrameStats
}

// UpdatesStarted counts the first pixel header, before reading its data.
// Cursor-only and layout-only messages do not affect the rate.
func (c *Conn) UpdatesStarted() uint64 { return c.video.started.Load() }

func (c *Conn) FrameStats() FrameStats {
	c.video.mu.Lock()
	defer c.video.mu.Unlock()
	return c.video.stats
}

func (c *Conn) recordFrame(elapsed time.Duration, pixels pixelCounts) {
	c.video.mu.Lock()
	defer c.video.mu.Unlock()
	stats := &c.video.stats
	stats.Updates++
	if c.batch.backend != "" {
		stats.JPEGDecoder, stats.JPEGWorkers = c.batch.backend, max(1, c.batch.peak)
	}
	stats.Bytes += c.input.bytes - uint64(c.r.Buffered())
	stats.Receive, stats.Decode = c.input.wait, elapsed-c.input.wait
	stats.latest = pixels
	for i, n := range pixels {
		stats.total[i] += n
	}
}
