package rfb

import (
	"image"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/LeeEirc/FerryVNC/internal/turbojpeg"
)

// Only consecutive Tight JPEG rectangles can be decoded independently.
// All socket reads, stream resets and framebuffer writes stay on the reader.
// Cap scratch space per parallel worker at 4 MiB of pixels. Larger rectangles
// use the existing serial decoder's storage, including its full-frame swap.
const (
	maxJPEGWorkers = 4
	maxJobPixels   = 1 << 20
)

type jpegBatch struct {
	jobs        [maxJPEGWorkers]jpegJob
	count, peak int
	backend     string
	outstanding atomic.Int32
}

// PendingJPEG counts complete JPEG payloads waiting for or undergoing
// decode. It excludes network data that hasn't reached the reader.
func (c *Conn) PendingJPEG() int { return int(c.batch.outstanding.Load()) }

type jpegJob struct {
	rect          image.Rectangle
	data, pixels  []byte
	decoder       *turbojpeg.Decoder
	tried, native bool
	err           error
}

func resizeBytes(buf []byte, n int) []byte {
	if cap(buf) < n {
		return make([]byte, n)
	}
	return buf[:n]
}

// Release native state even on truncated messages. The bounded Go scratch
// buffers are reused across updates. No worker survives a flush.
func (b *jpegBatch) finish() {
	if b.count > 0 {
		b.outstanding.Store(0)
	}
	for i := range b.peak {
		j := &b.jobs[i]
		j.decoder.Close()
		j.decoder, j.tried = nil, false
	}
	b.count, b.peak, b.backend = 0, 0, ""
}

func (j *jpegJob) decode() {
	w, h := j.rect.Dx(), j.rect.Dy()
	if !j.tried {
		j.decoder, _ = turbojpeg.New()
		j.tried = true
	}
	j.pixels = resizeBytes(j.pixels, 4*w*h)
	j.native = j.decoder != nil && j.decoder.Decode(j.data, j.pixels, w, h) == nil
	j.err = nil
	if !j.native {
		p := pixelRect{j.pixels, w, h, 4 * w}
		j.err = p.jpeg(j.data, nil)
	}
}

func (c *Conn) queueJPEG(rect image.Rectangle) error {
	b := &c.batch
	w, h := rect.Dx(), rect.Dy()
	serial := w*h > maxJobPixels || w*h < 4096 || w == c.width && h == c.height
	if serial && b.count != 0 {
		if err := c.flushJPEG(); err != nil {
			return err
		}
	}
	control, err := c.r.ReadByte()
	if err != nil {
		return err
	}
	c.decoder.resetTight(control)
	j := &b.jobs[b.count]
	j.rect = rect
	j.data, err = readJPEG(c.r, j.data, w, h)
	if err != nil {
		return err
	}
	b.count++
	b.outstanding.Store(int32(b.count))
	if serial || b.count >= min(maxJPEGWorkers, runtime.GOMAXPROCS(0)) {
		return c.flushJPEG()
	}
	return nil
}

func (c *Conn) flushJPEG() error {
	b := &c.batch
	n := b.count
	if n == 0 {
		return nil
	}
	b.count = 0
	b.peak = max(b.peak, n)
	jobs := b.jobs[:n]
	// The first lane always uses the regular decoder's scratch buffer. This
	// avoids reallocating when a parallel run ends in one trailing rectangle.
	jobs[0].pixels = c.decoder.pixels
	if n == 1 {
		jobs[0].decode()
	} else {
		var wg sync.WaitGroup
		for i := 1; i < n; i++ {
			wg.Go(jobs[i].decode)
		}
		jobs[0].decode()
		wg.Wait()
	}
	b.outstanding.Store(0)
	c.decoder.pixels = jobs[0].pixels
	defer func() { jobs[0].pixels = nil }() // paint may swap it into the framebuffer
	for i := range jobs {
		j := &jobs[i]
		if j.err != nil {
			return j.err
		}
		backend := "Go"
		if j.native {
			backend = "TurboJPEG"
		}
		if b.backend == "" {
			b.backend = backend
		} else if b.backend != backend {
			b.backend = "TurboJPEG + Go"
		}
		r := j.rect
		c.paint(j.pixels, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
	}
	c.compression.Store(true)
	return nil
}
