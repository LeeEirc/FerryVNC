package desktop

import (
	"encoding/binary"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func chooseDisplay(t *testing.T, a *nsgotest.App, field, label string) {
	t.Helper()
	a.Press("id:" + field)
	a.Press("role:option " + label + " >> nth=0")
	a.WaitForGone("role:option "+label, time.Second)
	if got := a.Find("id:" + field + "-current").Text; got != label {
		t.Fatalf("%s = %q, want %q", field, got, label)
	}
}

func TestAppleHighPerformanceForm(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("in-memory device list")
	}
	var saved []app.Profile
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func(next []app.Profile) error { saved = next; return nil }
		return c.view()
	})
	const option, hint = "id:apple-high-performance", "id:apple-high-performance-hint"
	const displays, current = "id:apple-displays", "id:apple-displays-current"
	a.Press("id:add-device")
	a.Type("id:host", "studio.local")
	a.Press("id:advanced")
	if a.Find(option).Props.Checked || a.Exists(hint) || a.Exists(displays) {
		t.Fatal("Apple screen sharing must be opt-in")
	}
	a.Press(option)
	if a.Find(current).Text != "1 台" {
		t.Fatal("a new Apple connection must default to a single display")
	}
	if got := a.Find(hint).Text; !strings.Contains(got, "显示器可能变黑") ||
		!strings.Contains(got, "标准 VNC") || !strings.Contains(got, "音频不可用") {
		t.Errorf("incomplete high performance warning %q", got)
	}
	chooseDisplay(t, a, "apple-displays", "2 台")
	a.Press("id:advanced")
	if !a.Exists("role:button 高级选项 · Apple 高性能（双屏）") {
		t.Fatal("collapsed form hid dual display mode")
	}
	a.Press("id:update-favorite")
	if len(saved) != 1 || !saved[0].AppleHighPerformance || saved[0].AppleDisplays != 2 || saved[0].Display != (display.Preferences{}) {
		t.Fatal("saving Apple preference changed fallback display settings")
	}
	a.Press("role:button studio.local:5900")
	a.Press("id:detail-connect")
	if !a.Find(option).Props.Checked || a.Find(current).Text != "2 台" {
		t.Fatal("saved Apple preference was not restored")
	}
	a.Press("id:tls")
	if !strings.Contains(a.Find(hint).Text, "严格 TLS") || !a.Find("id:tls").Props.Checked {
		t.Fatal("strict TLS must take precedence")
	}
	a.Press("id:tls")
	chooseAuth(t, a, "VNC 密码")
	if !strings.Contains(a.Find(hint).Text, "自动协商") {
		t.Fatal("missing authentication compatibility hint")
	}
	chooseAuth(t, a, "Apple 屏幕共享")
	if !strings.Contains(a.Find(hint).Text, "显示器可能变黑") {
		t.Fatal("Apple screen sharing should be eligible")
	}
	a.Press("id:proxy-ssh")
	if a.Exists(option) || a.Exists(displays) {
		t.Fatal("high performance offered over a proxy")
	}
	a.Press("id:proxy-direct")
	chooseTransport(t, a, "WSS")
	if a.Exists(option) || a.Exists(displays) {
		t.Fatal("high performance offered over a gateway")
	}
	a.Press("id:new")
	a.Press("id:advanced")
	if a.Find(option).Props.Checked || a.Exists(displays) {
		t.Fatal("new connection inherited a device's Apple preference")
	}
	a.Press(option)
	if a.Find(current).Text != "1 台" {
		t.Fatal("new connection inherited dual displays")
	}
	a.Resize(320, 700)
	a.ScrollIntoView(displays)
	if a.Find(displays).Frame.Size.Width < 70 || a.Find(hint).Frame.Size.Width < 120 ||
		a.Find(displays).Frame.Size.Width+a.Find(hint).Frame.Size.Width > a.Find("id:connection-form").Frame.Size.Width-48 {
		t.Fatal("virtual display picker and warning do not fit the narrow form")
	}
	chooseDisplay(t, a, "apple-displays", "2 台")
	a.Press(option)
	if a.Exists(displays) {
		t.Fatal("disabled high performance mode still shows virtual displays")
	}
	a.Press(option)
	if a.Find(current).Text != "1 台" {
		t.Fatal("re-enabling high performance mode kept a stale display count")
	}
}

func TestDisplayDevice(t *testing.T) {
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func([]app.Profile) error { return nil }
		return c.view()
	})
	a.Press("id:add-device")
	a.Type("id:name", "Studio")
	a.Type("id:host", "studio.local")
	if !a.Exists("id:max-fps") {
		a.Press("id:advanced")
	}
	chooseDisplay(t, a, "quality", "流畅")
	chooseDisplay(t, a, "encoding", "ZRLE")
	a.Type("id:max-fps", "61")
	a.Press("id:update-favorite")
	if !strings.Contains(a.Find("id:error").Text, "帧率上限") {
		t.Fatal("invalid cap did not produce an actionable error")
	}
	a.Clear("id:max-fps")
	a.Type("id:max-fps", "24")
	a.Press("id:update-favorite")
	a.Press("role:button Studio")
	if got := a.Find("id:display-summary").Text; got != "流畅 · 24 FPS · ZRLE" {
		t.Fatalf("device summary %q", got)
	}
	a.Press("id:detail-edit")
	if a.Find("id:quality-current").Text != "流畅" || a.Find("id:max-fps").Text != "24" ||
		a.Find("id:encoding-current").Text != "ZRLE" {
		t.Fatal("display preferences were not restored for editing")
	}
	if nsgotest.Target() != "" {
		a.Screenshot("connection-preferences")
	}
	chooseDisplay(t, a, "quality", "自动")
	chooseDisplay(t, a, "encoding", "自动")
	a.Clear("id:max-fps")
	a.Press("id:update-favorite")
	a.Press("role:button Studio")
	if a.Exists("id:display-summary") {
		t.Fatal("could not reset the device to automatic settings")
	}
}

func expectEncodingHints(t *testing.T, p testpeer.Peer, first int32, hints ...int32) {
	t.Helper()
	p.Want([]byte{2, 0})
	ids := make([]int32, binary.BigEndian.Uint16(p.ReadN(2)))
	if err := binary.Read(p, binary.BigEndian, ids); err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 || ids[0] != first {
		t.Fatalf("want preferred encoding %d, got %v", first, ids)
	}
	for _, id := range append([]int32{7, 16, 0, 1}, hints...) {
		if !slices.Contains(ids, id) {
			t.Fatalf("missing %d in %v", id, ids)
		}
	}
}

func TestDisplayFirstFrameAndReconnect(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	chooseDisplay(t, a, "quality", "流畅")
	chooseDisplay(t, a, "encoding", "ZRLE")
	a.Type("id:max-fps", "24")
	a.Press("id:connect")
	connect := func(hints ...int32) testpeer.Peer {
		t.Helper()
		p := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
		p.ReadN(20)
		expectEncodingHints(t, p, 16, hints...)
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		desktopFrame(p)
		a.WaitFor("id:more-menu", 3*time.Second)
		a.WaitForGone("id:first-frame", 3*time.Second)
		pressDesktopAction(a, "frame-mode")
		if a.Find("id:mode-auto").Props.Label != "自动（15–24 FPS）" ||
			a.Find("id:mode-saver").Props.Label != "省流（24 FPS）" {
			t.Fatal("menu did not reflect explicit cap")
		}
		return p
	}
	p := connect(-254, -24, -422, -768)
	if !a.Find("id:mode-smooth").Props.Checked {
		t.Fatal("session ignored initial mode")
	}
	a.Press("id:mode-saver")
	expectEncodingHints(t, p, 16, -248, -28, -457, -767)
	p.Close()
	a.WaitFor("id:connection-stage", 3*time.Second)
	connect(-248, -28, -457, -767)
	if !a.Find("id:mode-saver").Props.Checked {
		t.Fatal("automatic retry lost the session mode")
	}
	a.Press("id:mode-saver")
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	a.Press("id:connect")
	connect(-254, -24, -422, -768)
	if !a.Find("id:mode-smooth").Props.Checked {
		t.Fatal("manual login did not restore device mode")
	}
}

func TestDisplayDraftReset(t *testing.T) {
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.fill(app.Profile{Display: display.Preferences{Quality: display.Smooth, Encoding: "raw", MaxFPS: 10}})
		c.newConnection()
		return c.view()
	})
	if a.Exists("id:max-fps") {
		t.Fatal("new draft kept advanced settings open")
	}
	a.Press("id:advanced")
	if a.Find("id:quality-current").Text != "自动" || a.Find("id:max-fps").Text != "" ||
		a.Find("id:encoding-current").Text != "自动" {
		t.Fatal("new draft inherited display preferences")
	}
}

func TestDirectDisplayLaunches(t *testing.T) {
	for _, scheme := range []bool{false, true} {
		ln := directListener(t)
		args := []string{ln.Addr().String(), "--quality=saver", "--encoding=raw", "--max-fps=12"}
		if scheme {
			args = []string{"ferryvnc://" + ln.Addr().String() + "?quality=saver&encoding=raw&max-fps=12"}
		}
		r, err := launch.Parse(args, nil)
		if err != nil {
			t.Fatal(err)
		}
		a, w := directTestWindow(t, r)
		p := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
		p.ReadN(20)
		expectEncodingHints(t, p, 0, -248, -28, -457, -767)
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		desktopFrame(p)
		w.WaitFor("id:more-menu", 3*time.Second)
		w.Press("id:more-menu")
		w.Press("id:frame-mode")
		if mode := w.Find("id:mode-saver").Props; !mode.Checked || mode.Label != "省流（12 FPS）" {
			t.Fatalf("scheme %t: direct window lost display settings", scheme)
		}
		w.Close()
		a.WaitUntil(3*time.Second, func() bool { return a.Quits == 1 })
	}
}

func TestH264SessionWindow(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	chooseDisplay(t, a, "encoding", "H.264")
	a.Press("id:connect")
	p := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
	p.ReadN(20)
	var first int32 = 7
	if h264.Available() {
		first = 50
	}
	expectEncodingHints(t, p, first, -250)
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	expected, detail := "Raw", "FFmpeg 解码库不可用"
	if h264.Available() {
		expected, detail = "H.264", "H.264 解码  FFmpeg"
		red, split, _ := testpeer.H264Frames()
		for _, data := range [][]byte{red, split} {
			b := binary.BigEndian.AppendUint32([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 50}, uint32(len(data)))
			p.Send(append(binary.BigEndian.AppendUint32(b, 0), data...))
			p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		}
	} else {
		desktopFrame(p)
	}
	waitForPeerFrame(a)
	withSessionInfo(a, func() {
		a.Press("id:protocol-diagnostics")
		if got := a.Find("id:frame-encoding").Text; got != expected {
			t.Fatalf("encoding %q, want %q", got, expected)
		}
		a.Press("id:video-details")
		if report := a.Find("id:frame-report").Text; !strings.Contains(report, detail) {
			t.Fatalf("missing %q in %s", detail, report)
		}
		if nsgotest.Target() != "" {
			a.ScrollIntoView("id:frame-report")
			a.Screenshot("h264-session")
		}
	})
}

func TestSessionDisplayLive(t *testing.T) {
	a, p := mockDesktop(t)
	p.SetDeadline(time.Now().Add(15 * time.Second))
	desktopFrame(p)
	waitForPeerFrame(a)
	open := func() {
		t.Helper()
		pressDesktopAction(a, "session-display")
		a.WaitFor("id:session-fps", 2*time.Second)
	}
	open()
	a.Press("id:codec-raw")
	a.Type("id:session-fps", "61")
	if !a.Find("id:apply-display").Props.Disabled {
		t.Fatal("invalid frame rate enabled")
	}
	a.Press("id:cancel-display")
	a.WaitForGone("id:display-dialog", time.Second)
	open()
	if a.Find("id:session-fps").Text != "" {
		t.Fatal("cancelled frame rate persisted")
	}
	a.Press("id:codec-zrle")
	a.Type("id:session-fps", "27")
	if nsgotest.Target() != "" {
		a.Screenshot("session-display")
	}
	a.Press("id:apply-display")
	expectEncodingHints(t, p, 16)
	desktopFrame(p)
	pressDesktopAction(a, "frame-mode")
	if a.Find("id:mode-auto").Props.Label != "自动（15–27 FPS）" {
		t.Fatal("stale FPS cap")
	}
	a.Press("id:mode-hd")
	// Switching between auto and HD with a fixed lossless encoding may
	// not change the wire hints. Metrics still have to use the new cap.
	withSessionInfo(a, func() {
		a.Press("id:protocol-diagnostics")
		a.Press("id:video-details")
		if got := a.Find("id:frame-report").Text; !strings.Contains(got, "设定上限  27 FPS") || !strings.Contains(got, "首选编码  ZRLE") {
			t.Fatal("stale settings", got)
		}
	})
	open()
	first := int32(50)
	if h264.Available() {
		a.Press("id:codec-h264")
	} else {
		if !a.Find("id:codec-h264").Props.Disabled || !strings.Contains(a.Find("id:session-codec-hint").Text, "FFmpeg") {
			t.Fatal("offered H.264 without a decoder")
		}
		a.Press("id:codec-raw")
		first = 0
	}
	a.Press("id:fps-30")
	a.Press("id:apply-display")
	expectEncodingHints(t, p, first)
	open()
	a.Press("id:codec-auto")
	a.Press("id:fps-auto")
	a.Press("id:apply-display")
	expectEncodingHints(t, p, 7)
	desktopFrame(p)
	pressDesktopAction(a, "frame-mode")
	if a.Find("id:mode-auto").Props.Label != "自动（15–60 FPS）" || !a.Find("id:mode-hd").Props.Checked {
		t.Fatal("auto reset lost quality or retained cap")
	}
}

func TestSessionDisplayH264Fallback(t *testing.T) {
	if !h264.Available() {
		t.Skip("requires FFmpeg")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	p.SetDeadline(time.Now().Add(20 * time.Second))
	desktopFrame(p)
	waitForPeerFrame(a)
	open := func() {
		t.Helper()
		pressDesktopAction(a, "session-display")
		a.WaitFor("id:session-codec-hint", 2*time.Second)
	}
	resize := func(width uint16, fallback bool) {
		t.Helper()
		hi, lo := byte(width>>8), byte(width)
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, hi, lo, 0, 2, 255, 255, 255, 33})
		if fallback {
			expectEncodingHints(t, p, 7)
		}
		p.Want([]byte{3, 0, 0, 0, 0, 0, hi, lo, 0, 2})
		a.Advance(300 * time.Millisecond) // sample the new size on the dialog's clock
	}
	disabled := func() bool { return a.Find("id:codec-h264").Props.Disabled }
	// An uncommitted choice becomes unavailable while the dialog is open.
	open()
	a.Press("id:codec-h264")
	resize(8193, false)
	if !disabled() || !a.Find("id:codec-auto").Props.Selected || !strings.Contains(a.Find("id:session-codec-hint").Text, "桌面过大") {
		t.Fatal("oversized desktop did not invalidate H.264 draft")
	}
	a.Press("id:apply-display")
	// No video has been advertised yet. A smaller canvas restores the choice.
	open()
	resize(2, false)
	if disabled() {
		t.Fatal("a temporary size restriction survived resizing back")
	}
	a.Press("id:codec-h264")
	a.Press("id:apply-display")
	expectEncodingHints(t, p, 50)

	// After an actual fallback, only a new connection can advertise H.264.
	open()
	resize(8193, true)
	if !disabled() || !strings.Contains(a.Find("id:session-codec-hint").Text, "重新连接") {
		t.Fatal("fallback did not update the open dialog")
	}
	resize(2, false)
	a.Press("id:fps-24")
	a.Press("id:session-hardware")
	a.Press("id:apply-display")
	open()
	if !disabled() || a.Find("id:codec-h264").Props.Selected || !strings.Contains(a.Find("id:session-codec-hint").Text, "重新连接") {
		t.Fatal("missing per-connection H.264 fallback")
	}
	a.Press("id:cancel-display")
	p.Close()
	a.WaitFor("id:connection-stage", 3*time.Second)
	// Native dialog transitions can consume the first accept's deadline.
	// Give the automatic reconnect its own window, starting at disconnect.
	if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	next := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
	next.ReadN(20)
	expectEncodingHints(t, next, 50)
	next.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	desktopFrame(next)
	a.WaitFor("id:canvas", 2*time.Second)
	waitForPeerFrame(a)
	open()
	if disabled() || !a.Find("id:codec-h264").Props.Selected || a.Find("id:session-fps").Text != "24" || a.Find("id:session-hardware").Props.Checked {
		t.Fatal("reconnect lost display preferences or retained the H.264 lockout")
	}
}

func TestSessionDisplayReconnect(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	desktopFrame(p)
	a.WaitFor("id:canvas", 2*time.Second)
	waitForPeerFrame(a)
	pressDesktopAction(a, "session-display")
	a.Press("id:codec-raw")
	a.Press("id:fps-24")
	a.Press("id:apply-display")
	expectEncodingHints(t, p, 0)
	p.Close()
	a.WaitFor("id:connection-stage", 2*time.Second)
	rejoin := func(code int32, fps string) {
		t.Helper()
		next := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
		next.ReadN(20)
		expectEncodingHints(t, next, code)
		next.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		desktopFrame(next)
		a.WaitFor("id:canvas", 2*time.Second)
		waitForPeerFrame(a)
		pressDesktopAction(a, "session-display")
		if got := a.Find("id:session-fps").Text; got != fps {
			t.Fatalf("reconnect FPS %q, want %q", got, fps)
		}
		a.Key("Escape")
		a.WaitForGone("id:display-dialog", time.Second)
	}
	rejoin(0, "24")
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 2*time.Second)
	a.Press("id:connect")
	rejoin(7, "")
}
