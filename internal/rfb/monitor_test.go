package rfb_test

import (
	"io"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func TestUltraMonitorRequiresNegotiation(t *testing.T) {
	for _, minor := range []int{6, 8, 889} {
		// No Type 17 or MS-Logon. Message 252 must remain available
		// to other extensions even on ambiguous 3.6 peers.
		c, p := openWire(t, minor, &rfb.Config{ReadExtension: func(kind byte, r io.Reader) (rfb.Event, error) {
			b := []byte{kind, 0, 0, 0}
			_, err := io.ReadFull(r, b[1:])
			return b, err
		}})
		msg := []byte{252, 2, 0, 0}
		done := receive(c, msg, rfb.BellEvent{})
		p.Send(append(msg, 2))
		check(t, <-done)
		if c.UltraMonitors() != 0 || c.SetMonitor(0) != rfb.ErrMonitor {
			t.Fatalf("3.%d: enabled UltraVNC monitor selection", minor)
		}
	}
}
