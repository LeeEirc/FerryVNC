package rfb

import (
	"crypto/tls"
	"net"
	"time"
)

// TCPRTT reads the kernel's smoothed round-trip time to the TCP peer.
// It sends no traffic, so an idle connection may retain an older sample.
func (c *Conn) TCPRTT() (time.Duration, bool) {
	nc := c.nc
	if secure, ok := nc.(*tls.Conn); ok {
		nc = secure.NetConn()
	}
	tcp, ok := nc.(*net.TCPConn)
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
