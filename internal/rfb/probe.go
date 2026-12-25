package rfb

import (
	"encoding/binary"
	"io"
)

// AnswerRateProbe lets x11vnc finish its initial bandwidth measurement on
// an otherwise file-only connection. rates.c waits for a screen request,
// then times three small updates. Leave room for intervening changes.
// Called once, only if desktop feedback has stalled.
func (c *Conn) AnswerRateProbe() error {
	if !c.filesOnly {
		return invalid("rate probe requires a file channel")
	}
	c.probeUpdates.Store(8)
	setup := []byte{
		0, 0, 0, 0, 8, 8, 0, 1, 0, 7, 0, 7, 0, 3, 5, 2, 0, 0, 0, 0, // RGB332
		2, 0, 0, 2, 0, 0, 0, 16, 0, 0, 0, 0, // ZRLE, Raw
	}
	return c.send(append(setup, c.updateRequest(false)...))
}

// Both encodings allow skipping a rectangle without another 4K frame or
// decompressor. Never publish these pixels to the desktop.
func (c *Conn) skipProbeRect(code int32, w, h int) error {
	if !validSize(w, h) {
		return invalid("probe rectangle %dx%d", w, h)
	}
	n := w * h
	switch code {
	case 0: // one byte per pixel
	case 16:
		var length [4]byte
		if _, err := io.ReadFull(c.r, length[:]); err != nil {
			return err
		}
		size := binary.BigEndian.Uint32(length[:])
		if size > uint32(2*n+65536) {
			return invalid("probe rectangle length %d", size)
		}
		n = int(size)
	default:
		return invalid("unexpected probe encoding %d", code)
	}
	_, err := c.r.Discard(n)
	return err
}
