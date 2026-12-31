package rfb

import (
	"bufio"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/LeeEirc/FerryVNC/internal/h264"
)

// Open H.264, https://github.com/rfbproto/rfbproto/blob/master/rfbproto.rst#open-h264-encoding
const (
	encodingOpenH264         = 50
	resetH264                = 1
	resetAllH264             = 2
	maxH264Contexts          = 64
	maxH264Area              = 16 << 20
	encodingKasmVideo        = 17
	kasmStreamingAVCSoftware = -1027
	kasmStreamingImages      = -1025
)

type h264Context struct {
	rect    image.Rectangle
	screen  int // zero for Open H.264, Kasm screen ID + 1 otherwise
	decoder h264.Decoder
}

type h264Stream struct {
	preference h264.Preference
	advertised atomic.Bool
	disabled   atomic.Bool
	backend    string // reader only
	payload    []byte // reader only, never held under mu during socket I/O

	mu       sync.Mutex // Close can race with Receive
	closed   bool
	contexts []h264Context // least recently used first
	area     int
}

// H264Disabled reports a local decoder failure on this connection only.
// Keep the advertised bit to recognize already queued video rectangles.
func (c *Conn) H264Disabled() bool { return c.h264.disabled.Load() }

// SetSoftwareVideo updates this connection's H.264 and HEVC decoders. It
// reports a preference change, not whether the next keyframe has arrived.
func (c *Conn) SetSoftwareVideo(software bool) bool {
	return c.h264.preference.SetSoftware(software)
}

func (s *h264Stream) remove(i int) {
	ctx := s.contexts[i]
	ctx.decoder.Close()
	s.area -= ctx.rect.Dx() * ctx.rect.Dy()
	s.contexts = slices.Delete(s.contexts, i, i+1)
}

func (s *h264Stream) clear() {
	for _, ctx := range s.contexts {
		ctx.decoder.Close()
	}
	s.contexts = nil
	s.area = 0
}

func (s *h264Stream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.clear()
}

// Apply flags even for an empty payload. Unknown bits are reserved.
func (s *h264Stream) header(r io.Reader, rect image.Rectangle) (int, error) {
	if !s.advertised.Load() {
		return 0, invalid("unsolicited Open H.264 rectangle")
	}
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	length, flags := binary.BigEndian.Uint32(b[:]), binary.BigEndian.Uint32(b[4:])
	if length > h264.MaxPayload {
		return 0, invalid("oversized H.264 payload")
	}
	if flags&(resetH264|resetAllH264) != 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		if flags&resetAllH264 != 0 {
			s.clear()
		} else {
			for i, ctx := range s.contexts {
				if ctx.rect == rect {
					s.remove(i)
					break
				}
			}
		}
	}
	return int(length), nil
}

// KasmVNC 1.5.2 writes a screen ID and a codec byte. Skip frames end
// there. AVC carries an encoder kind, keyframe marker and Tight length.
func (s *h264Stream) kasmHeader(r *bufio.Reader) (size, screen int, err error) {
	if !s.advertised.Load() {
		return 0, 0, invalid("unsolicited Kasm video rectangle")
	}
	var b [4]byte
	if _, err = io.ReadFull(r, b[:2]); err != nil {
		return 0, 0, err
	}
	switch b[1] {
	case 0:
		return 0, 0, nil
	case 0x10:
	default:
		return 0, 0, invalid("unsupported Kasm video codec %d", b[1])
	}
	if _, err = io.ReadFull(r, b[2:]); err != nil {
		return 0, 0, err
	}
	if b[3] > 1 {
		return 0, 0, invalid("invalid Kasm video frame marker")
	}
	size, err = tightLength(r)
	return size, int(b[0]) + 1, err
}

func (s *h264Stream) decode(rect image.Rectangle, screen int, dst []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	for i, ctx := range s.contexts {
		if ctx.screen == screen && (screen != 0 || ctx.rect == rect) {
			if ctx.rect.Size() != rect.Size() {
				s.remove(i)
				break
			}
			ctx.rect = rect
			copy(s.contexts[i:], s.contexts[i+1:])
			s.contexts[len(s.contexts)-1] = ctx
			return s.decodeFrame(ctx.decoder, dst)
		}
	}
	if len(s.contexts) == maxH264Contexts {
		s.remove(0)
	}
	area := rect.Dx() * rect.Dy()
	if area > maxH264Area-s.area {
		return invalid("too many active H.264 pixels")
	}
	dec, err := s.preference.New(rect.Dx(), rect.Dy())
	if err != nil {
		return err
	}
	s.contexts = append(s.contexts, h264Context{rect: rect, screen: screen, decoder: dec})
	s.area += area
	return s.decodeFrame(dec, dst)
}

func (s *h264Stream) decodeFrame(dec h264.Decoder, dst []byte) error {
	if err := dec.Decode(s.payload, dst); err != nil {
		return err
	}
	s.backend = h264.Backend(dec)
	return nil
}

func (c *Conn) readH264(rect image.Rectangle, n, screen int) error {
	s := &c.h264
	w, h := rect.Dx(), rect.Dy()
	if !h264.ValidSize(w, h) {
		return invalid("oversized H.264 rectangle")
	}
	if s.disabled.Load() {
		_, err := c.r.Discard(n)
		return err
	}
	if cap(s.payload) < n {
		s.payload = make([]byte, n)
	}
	s.payload = s.payload[:n]
	if _, err := io.ReadFull(c.r, s.payload); err != nil {
		return err
	}
	pix := c.decoder.buffer(4 * w * h)
	if err := s.decode(rect, screen, pix); err != nil {
		if !errors.Is(err, h264.ErrUnavailable) {
			return invalid("H.264 decode: %v", err)
		}
		// Only a complete, bounded payload leaves the next rectangle
		// aligned. Never paint partial output or reuse stale references.
		s.disabled.Store(true)
		s.close()
		s.payload = nil
		return nil
	}
	c.paint(pix, rect.Min.X, rect.Min.Y, w, h)
	return nil
}
