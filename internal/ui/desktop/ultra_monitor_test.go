package desktop

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestUltraMonitorMenu(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:enable-files")
	a.Press("id:connect")
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	nc.SetDeadline(time.Now().Add(15 * time.Second))
	p := testpeer.New(t, nc)
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{2, 17, 1})
	p.Want([]byte{17})
	p.Send([]byte{255, 255, 255, 255, 1, 1})
	p.Want([]byte{1})
	p.Send([]byte{0, 0, 0, 0})
	p.Want([]byte{1})
	p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
	p.ReadN(20)
	p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4)
	p.ReadN(10)
	a.WaitFor("id:more-menu", 3*time.Second)

	sendLayout(p, 0, 0, 2, 2, 42)
	a.Press("id:more-menu")
	a.WaitUntil(3*time.Second, func() bool { return a.Exists("id:follow-window") && !a.Find("id:follow-window").Props.Disabled })
	a.Press("id:follow-window")
	p.Send([]byte{252, 2, 0, 0})
	a.WaitFor("id:feedback", time.Second)
	a.Advance(2 * resizeDelay)
	pressDesktopAction(a, "monitors")
	if a.Exists("id:monitor-all") || a.Exists("id:follow-window") || a.Find("id:monitor-1").Props.Checked {
		t.Fatal("MonitorInfo only reports the number of displays")
	}
	a.Press("id:monitor-2")
	p.Want([]byte{254, 1, 0, 0, 3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	desktopFrame(p)
	waitForPeerFrame(a)

	// A standard multi-screen layout restores local selection.
	sendLayout(p, 0, 0, 2, 2, 0, 7)
	pressDesktopAction(a, "monitors")
	a.WaitFor("id:monitor-all", time.Second)
	a.Press("id:monitor-2")
	selected := []byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2}
	p.Want(selected)
	pressDesktopAction(a, "refresh-screen")
	p.Want(selected)
}
