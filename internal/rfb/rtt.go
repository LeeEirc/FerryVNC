package rfb

import (
	"crypto/tls"
	"net"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
)

// TCPRTT reads the kernel's smoothed round-trip time to the TCP peer.
// It sends no traffic, so an idle connection may retain an older sample.
func (c *Conn) TCPRTT() (time.Duration, bool) {
	tcp, ok := c.transport().(*net.TCPConn)
	if !ok {
		return 0, false
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return 0, false
	}
	var rtt time.Duration
	if err := raw.Control(func(fd uintptr) { rtt = socketRTT(fd) }); err != nil {
		return 0, false
	}
	return rtt, rtt > 0
}

// Only for socket options and statistics. RFB data must go through c.nc.
func (c *Conn) transport() net.Conn {
	switch nc := c.nc.(type) {
	case *tls.Conn:
		return nc.NetConn()
	case *anontls.Conn:
		return nc.Conn
	case *ra2Conn:
		return nc.Conn
	default:
		return nc
	}
}
