package rfb

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"sync/atomic"
	"time"
)

const (
	msgContinuousUpdates = 150 // Enable (client), End (server).
	msgFence             = 248
	fenceRequest         = 1 << 31
	fenceBlockBefore     = 1
	maxFencePayload      = 64
	probeTimeout         = 10 * time.Second
)

var ErrUpdateUnsupported = errors.New("rfb: update extension not confirmed")

type updateExtensions struct {
	cuSupported    atomic.Bool
	fenceSupported atomic.Bool
	pendingProbe   atomic.Pointer[fenceProbe]
	lastFence      atomic.Pointer[fenceSample]
}

// UpdateSupportEvent is delivered once per extension on first confirmation.
type UpdateSupportEvent struct{}

// ContinuousEndEvent is a subsequent EndOfContinuousUpdates. It can
// acknowledge a disable request or signal that the server stopped pushing.
type ContinuousEndEvent struct{}

// FenceRequestEvent lets the session enqueue a reply without blocking reads
// behind a network write. Each event owns its complete wire response.
type FenceRequestEvent struct{ reply []byte }

func (c *Conn) UpdateSupport() (continuous, fence bool) {
	return c.cuSupported.Load(), c.fenceSupported.Load()
}

// SetContinuousUpdates can be called again after a resize to replace the
// whole subscribed region in one message, without interrupting the stream.
func (c *Conn) SetContinuousUpdates(on bool) error {
	return c.SetContinuousRegion(on, image.Rectangle{})
}

// SetContinuousRegion replaces the subscribed rectangle in framebuffer
// coordinates. Disabling the extension always covers the entire desktop.
func (c *Conn) SetContinuousRegion(on bool, r image.Rectangle) error {
	if !c.cuSupported.Load() {
		return ErrUpdateUnsupported
	}
	c.tx.Lock()
	defer c.tx.Unlock()
	if !on {
		r = image.Rectangle{}
	}
	return c.sendLocked(c.regionMessage(msgContinuousUpdates, on, r))
}

func newFence(flags uint32, size int) []byte {
	msg := make([]byte, 9+size)
	msg[0], msg[8] = msgFence, byte(size)
	binary.BigEndian.PutUint32(msg[4:], flags)
	return msg
}

func (c *Conn) readUpdateExtension(kind byte) (Event, error) {
	if kind == msgContinuousUpdates {
		if !c.cuSupported.Swap(true) {
			return UpdateSupportEvent{}, nil
		}
		return ContinuousEndEvent{}, nil
	}
	var header [8]byte
	if _, err := io.ReadFull(c.r, header[:]); err != nil {
		return nil, err
	}
	n := int(header[7])
	if n > maxFencePayload {
		// Follow TigerVNC's CMsgReader: discard the entire oversized
		// message and retain alignment with the next one.
		_, err := c.r.Discard(n)
		return nil, err
	}
	flags := binary.BigEndian.Uint32(header[3:])
	// Previous frames have finished decoding. The reader may continue
	// before the reply is sent, so we cannot promise BlockAfter or SyncNext.
	msg := newFence(flags&fenceBlockBefore, n)
	if _, err := io.ReadFull(c.r, msg[9:]); err != nil {
		return nil, err
	}
	first := !c.fenceSupported.Swap(true)
	if flags&fenceRequest != 0 {
		if first {
			c.events = append(c.events, UpdateSupportEvent{})
		}
		return FenceRequestEvent{reply: msg}, nil
	}
	if first {
		return UpdateSupportEvent{}, nil
	}
	if flags == 0 {
		c.finishProbe(msg[9:])
	}
	return nil, nil
}

func (c *Conn) ReplyFence(e FenceRequestEvent) error {
	if !c.fenceSupported.Load() || len(e.reply) == 0 {
		return ErrUpdateUnsupported
	}
	return c.send(e.reply)
}

type fenceProbe struct {
	token [16]byte
	sent  time.Time
}

type fenceSample struct {
	at  time.Time
	rtt time.Duration
}

// ProbeFence keeps at most one probe in flight. Time only the round trip
// after acquiring the writer. The peer echoes an opaque token, so it cannot
// supply a timestamp or accidentally complete a different probe.
func (c *Conn) ProbeFence() error {
	if !c.fenceSupported.Load() {
		return ErrUpdateUnsupported
	}
	c.tx.Lock()
	defer c.tx.Unlock()
	if p := c.pendingProbe.Load(); p != nil && time.Since(p.sent) < probeTimeout {
		return nil
	}
	p := new(fenceProbe)
	rand.Read(p.token[:])
	msg := newFence(fenceRequest, len(p.token))
	copy(msg[9:], p.token[:])
	p.sent = time.Now()
	c.pendingProbe.Store(p)
	if err := c.sendLocked(msg); err != nil {
		c.pendingProbe.CompareAndSwap(p, nil)
		return err
	}
	return nil
}

func (c *Conn) finishProbe(payload []byte) {
	p := c.pendingProbe.Load()
	if p == nil || !bytes.Equal(payload, p.token[:]) || !c.pendingProbe.CompareAndSwap(p, nil) {
		return
	}
	now := time.Now()
	// A valid reply can arrive in the same clock tick as the request.
	if rtt := now.Sub(p.sent); rtt >= 0 && rtt < probeTimeout {
		c.lastFence.Store(&fenceSample{now, rtt})
	}
}

// FenceRTT includes server processing and RFB transport through any tunnel.
func (c *Conn) FenceRTT() (time.Duration, bool) {
	if s := c.lastFence.Load(); s != nil && time.Since(s.at) < 30*time.Second {
		return s.rtt, true
	}
	return 0, false
}
