package desktop

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestBackgroundVideo(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses simulated lifecycle transitions")
	}
	for _, tc := range []struct {
		name      string
		life      core.Lifecycle
		minimized bool
		interval  time.Duration
	}{
		{"inactive", core.LifecycleInactive, false, time.Second / 10},
		{"background", core.LifecycleBackground, false, time.Second / 2},
		{"minimized", core.LifecycleActive, true, time.Second / 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if backgroundInterval(tc.life, tc.minimized) != tc.interval || backgroundInterval(core.LifecycleActive, false) != 0 {
				t.Fatal("wrong frame interval")
			}
			a, p := mockDesktop(t)
			p.SetDeadline(time.Now().Add(5 * time.Second))
			desktopFrame(p)
			waitForPeerFrame(a)
			enable := []byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2}
			p.Send([]byte{150})
			p.Want(enable)
			a.SetWindowEnvironment("", func(e *core.Environment) { e.Lifecycle, e.Minimized = tc.life, tc.minimized })
			p.Want([]byte{150, 0, 0, 0, 0, 0, 0, 2, 0, 2})
			p.Send([]byte{150})
			p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
			a.SetWindowEnvironment("", func(e *core.Environment) { e.Lifecycle, e.Minimized = core.LifecycleActive, false })
			p.Want(enable)
		})
	}
}

// After advertising ContinuousUpdates and sending pixels, expect either a
// subscription or (only on a native host that can be inactive) a pull.
// Native test windows don't take focus away from the user's active app.
func expectVideoUpdates(t *testing.T, p testpeer.Peer, w, h uint16) (pull []byte) {
	t.Helper()
	msg := []byte{150, 1, 0, 0, 0, 0}
	msg = binary.BigEndian.AppendUint16(msg, w)
	msg = binary.BigEndian.AppendUint16(msg, h)
	got := p.ReadN(len(msg))
	if bytes.Equal(got, msg) {
		return nil
	}
	msg[0] = 3
	if nsgotest.Target() == "" || !bytes.Equal(got, msg) {
		t.Fatalf("unexpected update request %x", got)
	}
	return msg
}
