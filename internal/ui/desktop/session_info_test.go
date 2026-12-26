package desktop

import (
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSessionInfo(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Type("id:name", "工作室")
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:session-info", 3*time.Second)
	if a.Find("id:session-name").Text != "工作室" || a.Find("id:session-info").Props.Label != "连接信息" ||
		a.Exists("id:address") || a.Exists("id:dimensions") || a.Exists("text:未加密") || a.Exists("text:连接信息") {
		t.Fatal("collapsed toolbar should show just the name and the info icon on the left", a.Dump())
	}
	before := a.Find("id:viewport-y").Frame
	a.Press("id:session-info")
	a.WaitFor("id:session-details", time.Second)
	if a.Find("id:address").Text != ln.Addr().String() || !a.Exists("text:未加密") || !a.Exists("text:可控制") ||
		!a.Exists("text:开启") || a.Find("id:dimensions").Text != "等待首帧" {
		t.Fatal("missing session details", a.Dump())
	}
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 7, 128, 4, 56, 255, 255, 255, 33})
	p.ReadN(10)
	a.WaitUntil(3*time.Second, func() bool { return strings.Contains(a.Find("id:dimensions").Text, "1920 × 1080") })
	if a.Find("id:viewport-y").Frame != before {
		t.Fatal("popover changed the desktop viewport")
	}
	if nsgotest.Target() != "" {
		a.Screenshot("session-info")
	} else {
		a.Advance(2100 * time.Millisecond)
		if a.Find("id:session-duration").Text != "00:00:02" {
			t.Fatal("connection duration did not advance", a.Dump())
		}
	}
	a.Press("id:session-info")
	a.WaitForGone("id:session-details", time.Second)
	if nsgotest.Target() != "" {
		a.Screenshot("session-name")
	}
}

func TestSessionInfoDismissal(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulate held keys and outside presses")
	}
	a, p := mockDesktop(t)
	if a.Find("id:session-name").Text != p.LocalAddr().String() {
		t.Fatal("missing fallback address")
	}
	desktopFrame(p)
	waitForPeerFrame(a)
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	p.ReadN(12)
	a.KeyDown("a")
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})
	a.Press("id:session-info")
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'a'})
	a.KeyUp("a")
	a.Key("Escape")
	a.WaitForGone("id:session-details", time.Second)
	a.Advance(3 * time.Second)
	a.Press("id:session-info")
	if a.Find("id:session-duration").Text != "00:00:03" {
		t.Fatal("popup reset the session clock")
	}
	a.Press("id:info-backdrop")
	a.WaitForGone("id:session-details", time.Second)
	pressDesktopAction(a, "refresh-screen")
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
}

func TestSessionLongName(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulate a narrow mobile viewport")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Type("id:name", strings.Repeat("工作室", 30))
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:session-info", 3*time.Second)
	a.Resize(360, 640)
	name := a.Find("id:session-name").Frame
	icon := a.Find("id:session-info").Frame
	group := a.Find("id:session-name").Parent.Frame
	if name.Size.Width <= 0 || name.Size.Height >= 30 || name.Size.Width > icon.Origin.X ||
		icon.Size.Width < 30 || icon.Origin.X+icon.Size.Width > group.Size.Width ||
		group.Origin.X+group.Size.Width > a.Find("id:files").Frame.Origin.X {
		t.Fatal("long name displaced the toolbar buttons", a.Dump())
	}
	a.Press("id:session-info")
	popup := a.Find("id:session-details").Parent
	if popup.Frame.Origin.X < 0 || popup.Frame.Origin.X+popup.Frame.Size.Width > 360 {
		t.Fatal("narrow screen clipped connection details", a.Dump())
	}
	a.SetEnvironment(core.Environment{OS: "macos", Lifecycle: core.LifecycleInactive})
	a.WaitForGone("id:session-details", time.Second)
}

func TestSessionMetrics(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("advance the simulated UI clock")
	}
	a, p := mockDesktop(t)
	check := func(network, down, up, fps string) {
		t.Helper()
		if !strings.Contains(a.Find("id:network-status").Text, network) ||
			a.Find("id:download-rate").Text != down || a.Find("id:upload-rate").Text != up ||
			a.Find("id:frame-rate").Text != fps {
			t.Fatal("unexpected live metrics", a.Dump())
		}
	}
	a.Press("id:session-info")
	check("直连", "—", "—", "— FPS")
	desktopFrame(p)
	waitForPeerFrame(a)
	a.Advance(1050 * time.Millisecond)
	check("传输中", "20 B/s", "10 B/s", "1 FPS")

	// A cursor update moves bytes, but does not present remote pixels.
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 255, 255, 255, 17, 0, 0, 0, 0, 128})
	p.ReadN(10)
	a.WaitUntil(time.Second, func() bool { return a.Find("id:canvas").Style.CursorImage != nil })
	a.Advance(1050 * time.Millisecond)
	check("传输中", "21 B/s", "10 B/s", "0 FPS")
	a.Advance(1050 * time.Millisecond)
	check("空闲", "0 B/s", "0 B/s", "0 FPS")

	a.Press("id:session-info")
	if a.Exists("id:network-status") || a.Exists("id:frame-rate") {
		t.Fatal("metrics escaped the popup")
	}
	a.Advance(5 * time.Second)
	a.Press("id:session-info")
	check("直连", "—", "—", "— FPS")
	a.Advance(1050 * time.Millisecond)
	check("空闲", "0 B/s", "0 B/s", "0 FPS")
	a.Press("id:session-info")
	// The peer should have received no traffic from sampling.
	pressDesktopAction(a, "refresh-screen")
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
}

func TestFormatRate(t *testing.T) {
	for n, want := range map[float64]string{
		0: "0 B/s", 120: "120 B/s", 1536: "1.5 KiB/s", 512 << 10: "512 KiB/s",
		1 << 20: "1.0 MiB/s", 3 << 30: "3.0 GiB/s",
	} {
		if got := formatRate(n); got != want {
			t.Errorf("formatRate(%v) = %q, want %q", n, got, want)
		}
	}
}
