package session

import (
	"errors"
	"image"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func (p peer) monitorCount(s *Session, count byte, want int) {
	p.t.Helper()
	p.Send([]byte{252, count, 0, 0})
	select {
	case <-s.LayoutChanges():
		if got := s.UltraMonitors(); got != want {
			p.t.Fatalf("monitor count %d, want %d", got, want)
		}
	case <-time.After(time.Second):
		p.t.Fatal("missing monitor count notification")
	}
}

func TestUltraMonitorSwitch(t *testing.T) {
	// Type 17 with file transfer disabled still supports monitor switching.
	s, p := modernSession(t, Options{}, 8, true, nil)
	reject := func(index int) {
		t.Helper()
		if err := s.SetMonitor(index); !errors.Is(err, rfb.ErrMonitor) {
			t.Fatalf("SetMonitor(%d): %v", index, err)
		}
	}
	reject(0) // Server hasn't confirmed MonitorInfo yet.
	p.layout(s, 0, 2, 1)
	p.monitorCount(s, 2, 2)
	reject(-1)
	reject(2)
	if err := s.Resize(t.Context(), image.Pt(4, 2)); !errors.Is(err, rfb.ErrResize) {
		t.Fatal("should not resize a multi-monitor server", err)
	}
	if err := s.conn.SetSize(4, 2); !errors.Is(err, rfb.ErrResize) {
		t.Fatal("unexpected SetDesktopSize", err)
	}
	s.Key('a', false)
	if err := s.SetMonitor(1); err != nil {
		t.Fatal(err)
	}
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'a'}) // Release before switching.
	p.Want([]byte{254, 1, 0, 0, 3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	p.frame(s)
	p.layout(s, 0, 2, 2)
	reject(1) // Prefer local crops when the server provides geometry.
	p.layout(s, 0, 2, 1)
	p.monitorCount(s, 1, 1)
	reject(0)
	p.monitorCount(s, 255, 0)
	reject(1)
	p.frame(s)
}

func TestUltraMonitorReadOnly(t *testing.T) {
	s, p := modernSession(t, Options{ViewOnly: true}, 8, true, nil)
	p.monitorCount(s, 2, 2)
	if err := s.SetMonitor(0); !errors.Is(err, rfb.ErrMonitor) {
		t.Fatalf("view-only switch: %v", err)
	}
	p.frame(s)
}

func TestUltraMonitorUnplugWhileQueued(t *testing.T) {
	s, p := modernSession(t, Options{}, 8, true, nil)
	p.monitorCount(s, 2, 2)
	func() {
		s.dispatch.Lock()
		defer s.dispatch.Unlock()
		if err := s.SetMonitor(1); err != nil {
			t.Fatal(err)
		}
		p.monitorCount(s, 1, 1)
	}()
	// The stale request should be dropped without ending the session.
	p.frame(s)
}
