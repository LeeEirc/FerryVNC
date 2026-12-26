package rfb

import (
	"encoding/binary"
	"image"
	"io"
	"time"
)

const maxPixels = 64 << 20

func u16(b []byte) int { return int(binary.BigEndian.Uint16(b)) }

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 65535 && h <= 65535 && w <= maxPixels/h
}

// Receive processes complete wire messages. A single update can carry both
// pseudo-rectangles (cursor, screen layout) and changed pixels.
func (c *Conn) Receive() (Event, error) {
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
		default:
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

func (c *Conn) resize(w, h int) error {
	if !validSize(w, h) {
		return invalid("desktop %dx%d", w, h)
	}
	c.display.Lock()
	defer c.display.Unlock()
	if w == c.width && h == c.height {
		return nil
	}
	if !c.filesOnly {
		c.frame = make([]byte, 4*w*h)
		c.decoder.recycle(nil)
	}
	c.width, c.height = w, h
	return nil
}

type screen struct{ id, flags uint32 }

// ExtendedDesktopSize includes all screens, even on a failed resize request.
// Consume the entire layout before deciding whether to apply it.
func (c *Conn) readLayout(reason, status int) (bool, error) {
	var b [16]byte
	if _, err := io.ReadFull(c.r, b[:4]); err != nil {
		return false, err
	}
	n := int(b[0])
	var first *screen
	for i := 0; i < n; i++ {
		if _, err := io.ReadFull(c.r, b[:]); err != nil {
			return false, err
		}
		if i == 0 {
			first = &screen{binary.BigEndian.Uint32(b[:]), binary.BigEndian.Uint32(b[12:])}
		}
	}
	if reason == 1 && status != 0 {
		return false, nil
	}
	c.display.Lock()
	c.layout = first
	c.display.Unlock()
	return true, nil
}

func (c *Conn) update() error {
	started := time.Now()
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
		switch code {
		case -239: // RichCursor
			cur, err := c.cursor(x, y, w, h)
			if err != nil {
				return err
			}
			c.events = append(c.events, cur)
		case -308, -223: // ExtendedDesktopSize, DesktopSize
			if code == -308 {
				ok, err := c.readLayout(x, y)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if w != c.width || h != c.height {
				if err := c.resize(w, h); err != nil {
					return err
				}
				damage = nil
				resized = true
				c.events = append(c.events, ResizeEvent{Width: w, Height: h})
			}
		default:
			if w == 0 || h == 0 || x+w > c.width || y+h > c.height {
				return invalid("rectangle (%d,%d) %dx%d outside desktop", x, y, w, h)
			}
			if code == 1 {
				if err := c.copyRect(x, y, w, h); err != nil {
					return err
				}
			} else {
				pix, err := c.decoder.decode(c.r, code, w, h, c.jpeg)
				if err != nil {
					return err
				}
				c.paint(pix, x, y, w, h)
				if code == 7 || code == 16 {
					c.compression.Store(true)
				}
			}
			damage = append(damage, image.Rect(x, y, x+w, y+h))
		}
	}
	if c.filesOnly && c.probeUpdates.Add(-1) == 0 {
		return nil
	}
	if len(damage) > 0 {
		c.frameTime.Store(int64(time.Since(started)))
		c.events = append(c.events, UpdateEvent{Rects: damage})
	}
	// A new framebuffer has no valid base for incremental updates.
	if !c.filesOnly && c.queueUpdate != nil {
		c.queueUpdate(resized)
		return nil
	}
	if resized {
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

func (c *Conn) copyRect(x, y, w, h int) error {
	var b [4]byte
	if _, err := io.ReadFull(c.r, b[:]); err != nil {
		return err
	}
	sx, sy := u16(b[:]), u16(b[2:])
	if sx+w > c.width || sy+h > c.height {
		return invalid("CopyRect source out of bounds")
	}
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
	return nil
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
