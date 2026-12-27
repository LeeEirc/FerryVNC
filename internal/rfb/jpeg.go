package rfb

import (
	"image"
	"net"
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
	jobs               [maxJPEGWorkers]jpegJob
	head, count, limit int
	peak               int
	backend            string
	outstanding        atomic.Int32

	// Close may race a blocked socket read. Pin handles only for the
	// duration of a decode, never while waiting for input or painting.
	handles sync.RWMutex
	closed  bool
}

// PendingJPEG counts complete payloads being decoded or awaiting
// in-order composition. It excludes incomplete network reads.
func (c *Conn) PendingJPEG() int { return int(c.batch.outstanding.Load()) }

type jpegJob struct {
	done          sync.WaitGroup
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

func (b *jpegBatch) close() {
	b.handles.Lock()
	defer b.handles.Unlock()
	b.closed = true
	for i := range b.jobs {
		j := &b.jobs[i]
		j.decoder.Close()
		j.decoder, j.tried = nil, false
	}
}

// Only the reader retires jobs. A completed later job cannot overtake
// an earlier one even when their destination rectangles overlap.
func (b *jpegBatch) pop() *jpegJob {
	j := &b.jobs[b.head]
	j.done.Wait()
	b.head = (b.head + 1) % b.limit
	b.count--
	b.outstanding.Store(int32(b.count))
	return j
}

// Truncation or a failed decode may leave other jobs in flight. Join them
// without painting. The handles and scratch storage live across updates.
func (b *jpegBatch) finish() {
	for b.count > 0 {
		b.pop()
	}
	b.jobs[0].pixels = nil // borrowed from the regular pixel decoder
	b.peak, b.backend = 0, ""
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
	} else if b.count == b.limit && b.count > 0 {
		// Make room for one new payload without waiting for the whole batch.
		if err := c.paintJPEG(); err != nil {
			return err
		}
	}
	if b.count == 0 {
		b.head, b.limit = 0, min(maxJPEGWorkers, runtime.GOMAXPROCS(0))
	}
	control, err := c.r.ReadByte()
	if err != nil {
		return err
	}
	c.decoder.resetTight(control)
	j := &b.jobs[(b.head+b.count)%b.limit]
	j.rect = rect
	j.data, err = readJPEG(c.r, j.data, w, h)
	if err != nil {
		return err
	}
	b.handles.RLock()
	if b.closed {
		b.handles.RUnlock()
		return net.ErrClosed
	}
	if j == &b.jobs[0] {
		j.pixels = c.decoder.pixels
	}
	b.count++
	b.peak = max(b.peak, b.count)
	b.outstanding.Store(int32(b.count))
	if serial || b.limit == 1 {
		j.decode()
		b.handles.RUnlock()
		return c.paintJPEG()
	}
	// Start as soon as this payload is complete. The reader can now
	// receive the next rectangle while this one is still decoding.
	j.done.Go(func() {
		defer b.handles.RUnlock()
		j.decode()
	})
	return nil
}

func (c *Conn) flushJPEG() error {
	for c.batch.count > 0 {
		if err := c.paintJPEG(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) paintJPEG() error {
	b := &c.batch
	j := b.pop()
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
	r, pixels := j.rect, j.pixels
	if j == &b.jobs[0] {
		// A full-frame paint can swap this buffer into the framebuffer.
		c.decoder.pixels, j.pixels = pixels, nil
	}
	c.paint(pixels, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
	c.compression.Store(true)
	return nil
}
