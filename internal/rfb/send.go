package rfb

import (
	"encoding/binary"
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

func (c *Conn) updateRequest(incremental bool) []byte {
	b := []byte{3, 0, 0, 0, 0, 0}
	if incremental {
		b[1] = 1
	}
	w, h := c.Size()
	return pair(b, w, h)
}

func (c *Conn) RequestChanges() error { return c.send(c.updateRequest(true)) }
func (c *Conn) Refresh() error        { return c.send(c.updateRequest(false)) }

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

// SetSize keeps the first screen's identity and flags in the requested layout.
func (c *Conn) SetSize(w, h int) error {
	c.display.RLock()
	screen := c.layout
	c.display.RUnlock()
	if screen == nil || !validSize(w, h) {
		return ErrResize
	}
	b := pair([]byte{251, 0}, w, h)
	b = append(b, 1, 0)
	b = binary.BigEndian.AppendUint32(b, screen.id)
	b = pair(b, 0, 0)
	b = pair(b, w, h)
	return c.send(binary.BigEndian.AppendUint32(b, screen.flags))
}
