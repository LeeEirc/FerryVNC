package rfb

import (
	"encoding/binary"
	"image"
	"io"
	"time"
)

// Serialize complete messages, including extension messages, on the same stream.
func (c *Conn) send(msg []byte) error {
	if len(msg) == 0 {
		return invalid("empty message")
	}
	c.tx.Lock()
	defer c.tx.Unlock()
	return c.sendLocked(msg)
}

func (c *Conn) sendLocked(msg []byte) error {
	if c.txErr != nil {
		return c.txErr
	}
	var writer io.Writer = c.nc
	if c.apple != nil {
		writer = c.apple.control
	} else if err := c.nc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	n, err := writer.Write(msg)
	if c.traffic != nil && n > 0 {
		c.traffic.sent.Add(uint64(n))
	}
	if err == nil && n != len(msg) {
		err = io.ErrShortWrite
	}
	if n > 0 && n < len(msg) {
		// Even an Abort would become part of the unfinished message.
		// Retire the stream before another writer can acquire tx.
		c.txErr = err
		c.nc.Close()
	}
	return err
}

func (c *Conn) SendExtension(msg []byte) error { return c.send(msg) }

func pair(b []byte, x, y int) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(x))
	return binary.BigEndian.AppendUint16(b, uint16(y))
}

// ScreenRegion resolves an ExtendedDesktopSize screen against the latest
// decoded layout, even if its event is still queued behind an earlier frame.
// An empty rectangle always means the entire desktop.
func (c *Conn) ScreenRegion(id uint32) image.Rectangle {
	c.display.RLock()
	defer c.display.RUnlock()
	if len(c.layout) > 1 {
		for _, screen := range c.layout {
			if screen.ID == id {
				return screen.Rect
			}
		}
	}
	return image.Rectangle{}
}

// FramebufferUpdateRequest and EnableContinuousUpdates share a wire layout.
// Recheck the bounds in case a resize invalidated the queued rectangle.
func (c *Conn) regionMessage(kind byte, flag bool, r image.Rectangle) []byte {
	w, h := c.Size()
	screen := image.Rect(0, 0, w, h)
	if r.Empty() || !r.In(screen) {
		r = screen
	}
	b := make([]byte, 2, 10)
	b[0] = kind
	if flag {
		b[1] = 1
	}
	return pair(pair(b, r.Min.X, r.Min.Y), r.Dx(), r.Dy())
}

func (c *Conn) updateRequest(incremental bool) []byte {
	return c.regionMessage(3, incremental, image.Rectangle{})
}

func (c *Conn) RequestChanges() error { return c.RequestRegion(image.Rectangle{}, true) }
func (c *Conn) Refresh() error        { return c.RequestRegion(image.Rectangle{}, false) }

// RefreshRegion requests fresh pixels without changing the continuous
// subscription. A concurrent resize can invalidate the queued rectangle.
func (c *Conn) RefreshRegion(r image.Rectangle) error {
	return c.RequestRegion(r, false)
}

// RequestRegion sends one pull request. An empty rectangle selects all screens.
func (c *Conn) RequestRegion(r image.Rectangle, incremental bool) error {
	c.tx.Lock()
	defer c.tx.Unlock()
	if c.apple != nil {
		if !incremental {
			return c.apple.media.RequestKeyframe()
		}
		return nil
	}
	return c.sendLocked(c.regionMessage(3, incremental, r))
}

func (c *Conn) Key(keysym uint32, down bool) error {
	b := []byte{4, 0, 0, 0}
	if down {
		b[1] = 1
	}
	return c.send(binary.BigEndian.AppendUint32(b, keysym))
}

func (c *Conn) Pointer(x, y int, buttons uint8) error {
	x, y = min(65535, max(0, x)), min(65535, max(0, y))
	if c.negotiated.KasmVNC {
		return c.send(kasmPointer(x, y, buttons))
	}
	return c.send(pair([]byte{5, buttons}, x, y))
}

// SetSize requests a new resolution for a single-screen desktop. SetDesktopSize
// replaces the complete layout, so sending one screen on a multi-head server
// would remove its other screens. The server reports the result in LayoutEvent.
func (c *Conn) SetSize(w, h int) error {
	// Snapshot the layout after waiting for any earlier writers.
	c.tx.Lock()
	defer c.tx.Unlock()
	c.display.RLock()
	layout, monitors := c.layout, c.ultraMonitors
	c.display.RUnlock()
	if len(layout) != 1 || monitors > 1 || !validSize(w, h) {
		return ErrResize
	}
	screen := layout[0]
	b := pair([]byte{251, 0}, w, h)
	b = append(b, 1, 0)
	b = binary.BigEndian.AppendUint32(b, screen.ID)
	b = pair(b, 0, 0)
	b = pair(b, w, h)
	return c.sendLocked(binary.BigEndian.AppendUint32(b, screen.Flags))
}

// KasmVNC carries the persistent buttons in a 16-bit mask, then the mouse
// position and signed pixel deltas. The UI emits one press per wheel notch.
func kasmPointer(x, y int, buttons byte) []byte {
	delta := func(mask byte) int {
		switch buttons & mask {
		case 8, 32:
			return -100
		case 16, 64:
			return 100
		}
		return 0
	}
	b := pair([]byte{5, 0, buttons &^ (8 | 16 | 32 | 64)}, x, y)
	return pair(b, delta(32|64), delta(8|16))
}
