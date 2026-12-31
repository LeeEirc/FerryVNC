package rfb

import (
	"encoding/binary"
	"image"
	"io"
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/h264"
)

const maxPixels = 64 << 20

func u16(b []byte) int { return int(binary.BigEndian.Uint16(b)) }

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 65535 && h <= 65535 && w <= maxPixels/h
}

// Receive processes complete wire messages. A single update can carry both
// pseudo-rectangles (cursor, screen layout) and changed pixels.
func (c *Conn) Receive() (Event, error) {
	if c.apple != nil {
		return c.apple.receive(c)
	}
	for len(c.events) == 0 {
		kind, err := c.r.ReadByte()
		if err != nil {
			return nil, err
		}
		switch kind {
		case 0:
			if c.filesOnly && c.probeUpdates.Load() == 0 {
				return nil, invalid("unexpected frame on file channel")
			}
			if err := c.update(); err != nil {
				return nil, err
			}
		case 1:
			// SetColourMapEntries is irrelevant to a true-colour viewer.
			var b [5]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			if _, err := c.r.Discard(6 * u16(b[3:])); err != nil {
				return nil, err
			}
		case 2:
			return BellEvent{}, nil
		case 3:
			event, err := c.cutText()
			if event != nil || err != nil {
				return event, err
			}
		case msgContinuousUpdates, msgFence:
			if !c.filesOnly {
				event, err := c.readUpdateExtension(kind)
				if event != nil || err != nil {
					return event, err
				}
				continue
			}
			fallthrough
		default:
			if c.negotiated.KasmVNC && (kind == 253 || kind == 254) {
				// A shared desktop sends a length-prefixed user joined/left
				// notice to the other viewers. Never retain the remote username.
				var b [4]byte
				if _, err := io.ReadFull(c.r, b[:]); err != nil {
					return nil, err
				}
				n := binary.BigEndian.Uint32(b[:])
				if n > 1<<20 {
					return nil, invalid("oversized KasmVNC membership notice")
				}
				if _, err := c.r.Discard(int(n)); err != nil {
					return nil, err
				}
				continue
			}
			if kind == msgKasmClipboard && c.negotiated.KasmVNC {
				event, err := c.readKasmClipboard()
				if event != nil || err != nil {
					return event, err
				}
				continue
			}
			if kind == monitorInfo && c.ultraMonitorPeer() {
				return c.readMonitorInfo()
			}
			if c.extension == nil {
				return nil, invalid("server message %d", kind)
			}
			return c.extension(kind, c.r)
		}
	}
	ev := c.events[0]
	c.events[0] = nil
	c.events = c.events[1:]
	return ev, nil
}

func (c *Conn) resize(w, h int, screens []Screen) error {
	if !validSize(w, h) {
		return invalid("desktop %dx%d", w, h)
	}
	c.display.Lock()
	defer c.display.Unlock()
	c.layout = screens
	if w == c.width && h == c.height {
		return nil
	}
	if c.h264.advertised.Load() && !c.H264Disabled() && !h264.ValidSize(w, h) {
		c.h264.disable()
	}
	if !c.filesOnly {
		c.frame = make([]byte, 4*w*h)
		c.decoder.recycle(nil)
		c.lossyImages, c.lossyVideo = nil, nil
	}
	c.width, c.height = w, h
	return nil
}

// Read every record before validating the layout. Overlapping screens are
// legal, but a partial layout could turn a multi-screen desktop into a single
// screen on the next SetDesktopSize. Fall back to the full framebuffer.
func (c *Conn) readLayout(w, h int) ([]Screen, error) {
	var header [4]byte
	if _, err := io.ReadFull(c.r, header[:]); err != nil {
		return nil, err
	}
	n := int(header[0])
	if n == 0 {
		return nil, nil
	}
	data := make([]byte, n*16)
	if _, err := io.ReadFull(c.r, data); err != nil {
		return nil, err
	}
	screens := make([]Screen, n)
	seen := make(map[uint32]bool, n)
	for i := range screens {
		b := data[i*16:]
		id := binary.BigEndian.Uint32(b)
		x, y := u16(b[4:]), u16(b[6:])
		r := image.Rect(x, y, x+u16(b[8:]), y+u16(b[10:]))
		if seen[id] || r.Empty() || r.Max.X > w || r.Max.Y > h {
			return nil, nil
		}
		seen[id] = true
		screens[i] = Screen{ID: id, Rect: r, Flags: binary.BigEndian.Uint32(b[12:])}
	}
	return screens, nil
}

func (c *Conn) update() error {
	started := time.Now()
	var pixels pixelCounts
	var pipelined bool
	var skipCopies bool
	var startedPixels bool
	wasDisabled := c.H264Disabled()
	defer c.batch.finish()
	c.input.measuring = !c.filesOnly
	c.input.bytes = 1 + uint64(c.r.Buffered()) // include the message type
	c.input.wait = 0
	defer func() { c.input.measuring = false }()
	var header [12]byte
	if _, err := io.ReadFull(c.r, header[:3]); err != nil {
		return err
	}
	var damage []image.Rectangle
	resized := false
	for left := u16(header[1:]); left > 0; left-- {
		if _, err := io.ReadFull(c.r, header[:]); err != nil {
			return err
		}
		x, y := u16(header[:]), u16(header[2:])
		w, h := u16(header[4:]), u16(header[6:])
		code := int32(binary.BigEndian.Uint32(header[8:]))
		if c.filesOnly {
			if err := c.skipProbeRect(code, w, h); err != nil {
				return err
			}
			continue
		}
		if code == -224 {
			break
		} // LastRect
		// CopyRect and resize in particular must see all earlier writes.
		if code != 7 && c.batch.count != 0 {
			if err := c.flushJPEG(); err != nil {
				return err
			}
		}
		switch code {
		case encodingSupportedEncodings:
			if err := c.readSupportedEncodings(x, y, w, h); err != nil {
				return err
			}
		case -239: // RichCursor
			cur, err := c.cursor(x, y, w, h)
			if err != nil {
				return err
			}
			c.events = append(c.events, cur)
		case -308, -223: // ExtendedDesktopSize, DesktopSize
			var layout LayoutEvent
			if code == -308 {
				screens, err := c.readLayout(w, h)
				if err != nil {
					return err
				}
				layout = LayoutEvent{Screens: screens, Reason: x, Status: y}
				if x == 1 && y != 0 {
					// A rejected or forwarded request has undefined geometry.
					layout.Screens = slices.Clone(c.layout)
					c.events = append(c.events, layout)
					continue
				}
			}
			changed := w != c.width || h != c.height
			if err := c.resize(w, h, slices.Clone(layout.Screens)); err != nil {
				return err
			}
			if changed {
				damage = nil
				resized = true
				c.events = append(c.events, ResizeEvent{Width: w, Height: h})
			}
			c.events = append(c.events, layout)
		default:
			var videoLength, videoScreen int
			if code == encodingOpenH264 || code == encodingKasmVideo {
				var err error
				switch {
				case code == encodingOpenH264 && !c.negotiated.KasmVNC:
					videoLength, err = c.h264.header(c.r, image.Rect(x, y, x+w, y+h))
				case code == encodingKasmVideo && c.negotiated.KasmVNC:
					videoLength, videoScreen, err = c.h264.kasmHeader(c.r)
				default:
					return invalid("unexpected video encoding %d", code)
				}
				if err != nil {
					return err
				}
				if videoLength == 0 {
					continue // Reset-only or skipped frame, no damage.
				}
			}
			if w == 0 || h == 0 || x+w > c.width || y+h > c.height {
				return invalid("rectangle (%d,%d) %dx%d outside desktop", x, y, w, h)
			}
			rect := image.Rect(x, y, x+w, y+h)
			// A rejected CopyRect already schedules a replacement request.
			// Check its four-byte source before pipelining an increment.
			var from image.Point
			if code == 1 {
				var b [4]byte
				if _, err := io.ReadFull(c.r, b[:]); err != nil {
					return err
				}
				from = image.Pt(u16(b[:]), u16(b[2:]))
				src := image.Rectangle{Min: from, Max: from.Add(rect.Size())}
				if src.Max.X > c.width || src.Max.Y > c.height {
					return invalid("CopyRect source out of bounds")
				}
				if skipCopies || c.allowCopy != nil && !c.allowCopy(rect, src) {
					// Later copies in this update could depend on the rejected one.
					skipCopies = true
					pipelined = true
					continue
				}
			}
			if !startedPixels {
				c.video.started.Add(1)
				startedPixels = true
			}
			// A valid pixel header consumes the previous request. Let the
			// asynchronous writer request its successor while this payload
			// is still arriving. Never advance a second time for this update.
			if !resized && !pipelined && c.queueUpdate != nil {
				c.queueUpdate(false)
				pipelined = true
			}
			var mode byte
			if code == 7 {
				control, err := c.r.Peek(1)
				if err != nil {
					return err
				}
				mode = control[0] >> 4
			}
			switch {
			case mode == tightJPEG && c.jpeg == nil:
				if err := c.queueJPEG(rect); err != nil {
					return err
				}
			case code == 1:
				c.copyRect(rect, from)
			case videoLength > 0:
				if err := c.readH264(rect, videoLength, videoScreen); err != nil {
					return err
				}
				if c.H264Disabled() {
					skipCopies = true // Later copies can depend on the missing pixels.
					continue
				}
			default:
				if err := c.flushJPEG(); err != nil {
					return err
				}
				pix, err := c.decoder.decode(c.r, code, w, h, c.jpeg)
				if err != nil {
					return err
				}
				if mode == tightJPEG {
					c.batch.backend = "Custom"
				}
				c.paint(pix, x, y, w, h)
				if code == 6 || code == 7 || code == 16 {
					c.compression.Store(true)
				}
			}
			// Track in wire order. Publish only after every queued JPEG
			// has decoded successfully, including overlapping rectangles.
			switch {
			case videoLength > 0:
				c.lossyImages.erase(rect)
				c.lossyVideo.add(rect)
			case c.decoder.tightLossy(mode):
				c.lossyImages.add(rect)
				c.lossyVideo.erase(rect)
			case code != 1:
				c.lossyImages.erase(rect)
				c.lossyVideo.erase(rect)
			}
			pixels.add(code, mode, w*h)
			damage = append(damage, rect)
		}
	}
	if c.filesOnly && c.probeUpdates.Add(-1) == 0 {
		return nil
	}
	if err := c.flushJPEG(); err != nil {
		return err
	}
	if len(damage) > 0 {
		c.recordFrame(time.Since(started), pixels)
		images := c.lossyImages.bounds()
		c.events = append(c.events, UpdateEvent{
			Rects: damage, Lossy: images.Union(c.lossyVideo.bounds()), LossyImages: images,
		})
	}
	// After a local decoder failure replace the incremental base once.
	// The session writer coalesces SetEncodings and the full request.
	fallback := !wasDisabled && c.H264Disabled()
	if !c.filesOnly && c.queueUpdate != nil {
		if !pipelined || resized || fallback {
			c.queueUpdate(resized || fallback)
		}
		return nil
	}
	if resized || fallback {
		q := c.FrameStats().Requested
		if fallback || c.H264Deferred(q) && c.useH264(false) {
			if err := c.SetEncodingQuality(q); err != nil {
				return err
			}
		}
		return c.Refresh()
	}
	return c.RequestChanges()
}

// Socket reads and decoding happen before taking the display lock. Exchange
// buffers on a full repaint, including the first 4K frame.
func (c *Conn) paint(pixels []byte, x, y, w, h int) {
	c.display.Lock()
	defer c.display.Unlock()
	if w == c.width && h == c.height {
		c.decoder.recycle(c.frame)
		c.frame = pixels
		return
	}
	for row := range h {
		i := 4 * ((y+row)*c.width + x)
		copy(c.frame[i:i+4*w], pixels[row*4*w:])
	}
}

func (c *Conn) copyRect(rect image.Rectangle, from image.Point) {
	x, y, w, h := rect.Min.X, rect.Min.Y, rect.Dx(), rect.Dy()
	sx, sy := from.X, from.Y
	c.lossyImages.copyRect(rect, from)
	c.lossyVideo.copyRect(rect, from)
	c.display.Lock()
	defer c.display.Unlock()
	for i := range h {
		row := i
		if sy < y {
			row = h - 1 - i
		} // Move down from the last row; copy handles horizontal overlap.
		dst, src := 4*((y+row)*c.width+x), 4*((sy+row)*c.width+sx)
		copy(c.frame[dst:dst+4*w], c.frame[src:src+4*w])
	}
}

func (c *Conn) cursor(x, y, w, h int) (CursorEvent, error) {
	cur := CursorEvent{Width: w, Height: h, HotX: x, HotY: y}
	if w == 0 || h == 0 {
		return cur, nil
	}
	if w > 1024 || h > 1024 {
		return cur, invalid("cursor %dx%d", w, h)
	}
	cur.Pix = make([]byte, 4*w*h)
	if _, err := io.ReadFull(c.r, cur.Pix); err != nil {
		return cur, err
	}
	mask := make([]byte, (w+7)/8)
	for row := range h {
		if _, err := io.ReadFull(c.r, mask); err != nil {
			return cur, err
		}
		for col := range w {
			a := 4*(row*w+col) + 3
			cur.Pix[a] = 0
			if mask[col/8]&(0x80>>(col%8)) != 0 {
				cur.Pix[a] = 255
			}
		}
	}
	return cur, nil
}
