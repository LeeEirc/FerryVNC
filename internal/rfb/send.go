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
	if err := c.nc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	n, err := c.nc.Write(msg)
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

func regionRequest(r image.Rectangle, incremental bool) []byte {
	b := make([]byte, 2, 10)
	b[0] = 3
	if incremental {
		b[1] = 1
	}
	return pair(pair(b, r.Min.X, r.Min.Y), r.Dx(), r.Dy())
}

func (c *Conn) updateRequest(incremental bool) []byte {
	w, h := c.Size()
	return regionRequest(image.Rect(0, 0, w, h), incremental)
}

func (c *Conn) RequestChanges() error { return c.send(c.updateRequest(true)) }
func (c *Conn) Refresh() error        { return c.send(c.updateRequest(false)) }

// RefreshRegion requests fresh pixels without changing the continuous
// subscription. A concurrent resize can invalidate the queued rectangle.
func (c *Conn) RefreshRegion(r image.Rectangle) error {
	w, h := c.Size()
	screen := image.Rect(0, 0, w, h)
	if r.Empty() || !r.In(screen) {
		r = screen
	}
	return c.send(regionRequest(r, false))
}

func (c *Conn) Key(keysym uint32, down bool) error {
	b := []byte{4, 0, 0, 0}
	if down {
		b[1] = 1
	}
	return c.send(binary.BigEndian.AppendUint32(b, keysym))
}

func (c *Conn) Pointer(x, y int, buttons uint8) error {
	return c.send(pair([]byte{5, buttons}, min(65535, max(0, x)), min(65535, max(0, y))))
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
