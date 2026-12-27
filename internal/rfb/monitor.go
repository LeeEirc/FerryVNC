package rfb

import (
	"errors"
	"io"
)

// UltraVNC rfb/rfbproto.h: rfbEncodingMonitorInfo, rfbMonitorInfo and
// rfbSetMonitor. Both messages contain just one byte and two padding bytes.
const (
	encodingMonitorInfo int32 = -32763 // 0xffff8005
	monitorInfo               = 252
	setMonitor                = 254
)

var ErrMonitor = errors.New("rfb: server monitor selection unavailable")

// MonitorInfoEvent is a count, not a layout. WinVNC never identifies
// which monitor it currently captures or acknowledges SetMonitor.
type MonitorInfoEvent struct{ Count int }

func (c *Conn) ultraMonitorPeer() bool {
	n := c.negotiated
	// The legacy 3.6 banner alone may also be x11vnc. Only Type 17 or
	// an UltraVNC login identifies the private monitor protocol.
	return !c.filesOnly && (n.UltraVNC && n.Minor == 8 || isMSLogon(n.SecurityType))
}

func (c *Conn) readMonitorInfo() (Event, error) {
	var data [3]byte
	if _, err := io.ReadFull(c.r, data[:]); err != nil {
		return nil, err
	}
	count := int(data[0])
	// WinVNC keeps slots 0..98 for physical displays. Slot 99 is its
	// internal MULTI_MON_ALL sentinel, not a selectable display.
	if count > 99 {
		count = 0
	}
	c.display.Lock()
	c.ultraMonitors = count
	c.display.Unlock()
	return MonitorInfoEvent{Count: count}, nil
}

func (c *Conn) UltraMonitors() int {
	c.display.RLock()
	defer c.display.RUnlock()
	return c.ultraMonitors
}

// SetMonitor selects the zero-based display captured by WinVNC. Prefer
// local cropping when a standard multi-screen layout is available.
func (c *Conn) SetMonitor(index int) error {
	c.tx.Lock()
	defer c.tx.Unlock()
	c.display.RLock()
	allowed := c.ultraMonitors > 1 && index >= 0 && index < c.ultraMonitors && len(c.layout) <= 1
	c.display.RUnlock()
	if !allowed {
		return ErrMonitor
	}
	return c.sendLocked([]byte{setMonitor, byte(index), 0, 0})
}
