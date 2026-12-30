package desktop

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSessionNegotiation(t *testing.T) {
	for _, tc := range []struct {
		n                         rfb.Negotiation
		protocol, auth, extension string
	}{
		{rfb.Negotiation{AdvertisedMajor: 5, AdvertisedMinor: 0, Minor: 8, SecurityType: 129, RA2Subtype: 1}, "RFB 3.8（服务端 5.0）", "RA2_256 · 用户名和密码", ""},
		{rfb.Negotiation{AdvertisedMajor: 4, AdvertisedMinor: 1, Minor: 8, SecurityType: 5, RA2Subtype: 2}, "RFB 3.8（服务端 4.1）", "RA2 · 仅密码", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 6, Minor: 3, SecurityType: 1, UltraVNC: true}, "RFB 3.3（服务端 3.6）", "无认证", "UltraVNC"},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 7, Minor: 7, SecurityType: 2}, "RFB 3.7", "VNC 密码", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 889, Minor: 889, SecurityType: 36}, "RFB 3.889", "Apple SRP", "Mac 高性能"},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 889, Minor: 8, SecurityType: 30}, "RFB 3.8（服务端 3.889）", "Apple 屏幕共享", "Apple"},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 889, Minor: 8, SecurityType: 2}, "RFB 3.8（服务端 3.889）", "VNC 密码", "Apple"},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 9, Minor: 8, SecurityType: 6}, "RFB 3.8（服务端 3.9）", "RA2ne", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 130, RA2Subtype: 1, UltraVNC: true}, "RFB 3.8", "RA2ne_256 · 用户名和密码", "UltraVNC"},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 6, RA2Subtype: 2}, "RFB 3.8", "RA2ne · 仅密码", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 2, VeNCrypt: true}, "RFB 3.8", "VeNCrypt · VNC 密码", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 260, VeNCrypt: true}, "RFB 3.8", "VeNCrypt · X509None（免登录）", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 261, VeNCrypt: true}, "RFB 3.8", "VeNCrypt · X509VNC", ""},
		{rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 262, VeNCrypt: true}, "RFB 3.8", "VeNCrypt · X509Plain", ""},
	} {
		protocol, auth, extension := negotiationDetails(tc.n)
		if protocol != tc.protocol || auth != tc.auth || extension != tc.extension {
			t.Errorf("%+v: got %q, %q, %q", tc.n, protocol, auth, extension)
		}
	}
}

func TestSessionInfo(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Type("id:name", "工作室")
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:session-info", 3*time.Second)
	if a.Exists("id:session-name") || a.Exists("text:工作室") || a.Find("id:session-info").Props.Label != "连接信息" ||
		a.Exists("id:address") || a.Exists("id:dimensions") || a.Exists("text:未加密") || a.Exists("text:连接信息") {
		t.Fatal("collapsed toolbar should keep connection details behind the info icon", a.Dump())
	}
	before := a.Find("id:viewport-y").Frame
	withSessionInfo(a, func() {
		if a.Find("id:session-name").Text != "工作室" {
			t.Fatal("missing connection name in the popup", a.Dump())
		}
		if a.Find("id:protocol").Text != "RFB 3.3 · UltraVNC" || a.Exists("id:server-extension") ||
			a.Find("id:authentication").Text != "无认证" || a.Find("id:encryption").Text != "未加密" {
			t.Fatal("missing negotiated connection details", a.Dump())
		}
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
	})
	if a.Exists("id:session-name") {
		t.Fatal("connection name remained visible after closing the popup")
	}
	if nsgotest.Target() != "" {
		a.Screenshot("session-centered")
	}
}

func TestSessionInfoTooltips(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("advance the simulated hover clock")
	}
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	w := a.Surface("title:工作室")
	w.WaitFor("id:session-info", 4*time.Second)
	hover := func(id string) {
		w.Hover("id:" + id)
		a.Advance(time.Second)
	}
	for _, id := range []string{"session-name", "title-signal", "title-rate", "title-resolution", "title-fps"} {
		hover(id)
		if strings.Contains(w.Dump(), " · 连接信息") || w.Exists("id:session-details") {
			t.Fatal("hovering the title should not reveal connection details", id)
		}
	}
	if props := w.Find("id:session-info").Props; props.Label != "连接信息" || !strings.Contains(props.Hint, "工作室") {
		t.Fatal("missing accessible connection status")
	}
	w.Press("id:session-info")
	hover("protocol")
	if !w.Exists("text:RFB 3.3（服务端 3.6）") {
		t.Fatal("missing server version on hover", w.Dump())
	}
	hover("authentication")
	if len(w.Query("text:无认证")) != 1 {
		t.Fatal("hover repeated the login method", w.Dump())
	}
	checkMetric := func(id, label string) {
		t.Helper()
		hover(id)
		value := w.Find("id:" + id)
		if w.Exists("text:"+label) || value.Props.Label != label+" "+value.Text {
			t.Fatalf("%s should label the reading for accessibility only", label)
		}
	}
	checkMetric("download-rate", "下行速率")
	checkMetric("upload-rate", "上行速率")
	checkMetric("frame-rate", "画面更新帧率")
	hover("network-status")
	if strings.Contains(w.Dump(), "Fence") {
		t.Fatal("latency details escaped diagnostics")
	}
	w.Press("id:protocol-diagnostics")
	w.Press("id:video-details")
	if !strings.Contains(w.Find("id:frame-report").Text, "延迟测量  优先使用 Fence") {
		t.Fatal("missing latency source in performance details")
	}
}

func TestSessionInfoDismissal(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulate held keys and outside presses")
	}
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	p.ReadN(12)
	a.KeyDown("a")
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})
	a.Press("id:session-info")
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'a'})
	if a.Find("id:session-name").Text != p.LocalAddr().String() {
		t.Fatal("missing fallback address")
	}
	a.KeyUp("a")
	a.Key("Escape")
	a.WaitForGone("id:session-details", time.Second)
	a.Advance(3 * time.Second)
	a.Press("id:session-info")
	if a.Find("id:session-duration").Text != "00:00:03" {
		t.Fatal("popup reset the session clock")
	}
	// The centered popup covers the middle of the backdrop.
	b := a.Find("id:info-backdrop").Frame.Size
	a.PressAt("id:info-backdrop", core.Point{X: b.Width / 2, Y: b.Height - 12})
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
	longName := strings.Repeat("工作室", 30)
	a.Type("id:name", longName)
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:session-info", 3*time.Second)
	a.Resize(360, 640)
	checkCentered := func(b core.Bounds) {
		t.Helper()
		width := a.Find("id:session-desktop").Frame.Size.Width
		x := b.Origin.X + b.Size.Width/2
		if x < width/2-1 || x > width/2+1 || b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
			t.Fatalf("expected a centered overlay within %v points, got %v", width, b)
		}
	}
	bar := a.Find("id:session-toolbar").Frame
	checkCentered(bar)
	if bar.Size.Width > 220 || a.Exists("id:session-name") {
		t.Fatal("long name displaced the compact toolbar", a.Dump())
	}
	for _, id := range []string{"session-info", "files", "fullscreen", "more-menu"} {
		button := a.Find("id:" + id).Bounds()
		if button.Size.Width < 30 || button.Origin.X < bar.Origin.X || button.Origin.X+button.Size.Width > bar.Origin.X+bar.Size.Width {
			t.Fatalf("button %s outside the narrow toolbar: %v", id, button)
		}
	}
	a.Press("id:session-info")
	details := a.Find("id:session-details")
	popup := details.Parent
	checkCentered(popup.Frame)
	name := a.Find("id:session-name")
	if name.Text != longName || name.Frame.Size.Width <= 0 || name.Frame.Size.Width > details.Frame.Size.Width || name.Frame.Size.Height >= 30 {
		t.Fatal("long name should fit in one row of the popup", a.Dump())
	}
	if details.Content.Height > details.Frame.Size.Height+1 || popup.Frame.Size.Height > 460 {
		t.Fatal("ordinary windows should fit all rows in a compact popup", a.Dump())
	}
	a.Resize(280, 260)
	b := a.Find("id:session-details").Parent.Frame
	checkCentered(a.Find("id:session-toolbar").Frame)
	checkCentered(b)
	if b.Origin.Y+b.Size.Height > 260 {
		t.Fatal("resizing clipped the open popup", b)
	}
	a.Scroll("id:session-details", 400)
	details = a.Find("id:session-details")
	if details.Offset.Y == 0 || details.Offset.Y+details.Frame.Size.Height+1 < details.Content.Height || !a.Exists("text:自动重连") {
		t.Fatal("short window cannot reach the last session row", a.Dump())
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

func TestSeparateDownloadMetrics(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a simulated file picker and clock")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:separate-downloads")
	a.Press("id:connect")
	main := testpeer.Accept(t, ln, 6)
	aux := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
	a.WaitFor("id:files", 3*time.Second)
	a.Press("id:files")
	main.Request(7)
	main.FT(14, 0, 1, "")
	listReport(main, 200)
	a.WaitFor("role:button report", 3*time.Second)
	a.Press("role:button report")
	dst := filepath.Join(t.TempDir(), "report")
	a.SaveFile = func(nsgotest.FileSave) string { return dst }
	a.Press("id:download")
	aux.Request(7)
	aux.FT(14, 0, 1, "")
	aux.Request(3)
	aux.FT(4, 0, 200, "C:\\report")
	aux.Send([]byte{0, 0, 0, 0})
	aux.Request(4)
	a.Press("id:close-files")
	a.WaitFor("id:file-activity", 2*time.Second)
	aux.FT(5, 0, 0, strings.Repeat("a", 100))
	// The first burst may stop before the next progress interval.
	a.WaitFor("text:下载中 50%", 2*time.Second)
	a.Press("id:session-info")
	a.Press("id:protocol-diagnostics")
	a.Press("id:video-details")
	report := func() string { return a.Find("id:frame-report").Text }
	if strings.Contains(report(), "独立下载") {
		t.Fatal("reported rates before first sample")
	}
	// 20 bytes on the desktop and a 100-byte block plus two 12-byte
	// headers on the independent connection. The summary includes both.
	desktopFrame(main)
	waitForPeerFrame(a)
	aux.FT(5, 0, 0, strings.Repeat("b", 100))
	aux.FT(6, 0, 0, "")
	a.WaitForGone("id:file-activity", 2*time.Second)
	a.Advance(1050 * time.Millisecond)
	if !strings.Contains(report(), "桌面连接  ↓ 20 B/s · ↑ 10 B/s\n独立下载  ↓ 124 B/s · ↑ 0 B/s") {
		t.Fatal("unexpected channel rates", report())
	}
	a.Press("id:protocol-diagnostics")
	if got := a.Find("id:download-rate").Text; got != "144 B/s" {
		t.Fatal("unexpected aggregate download rate", got)
	}
	aux.Close()
	a.WaitFor("text:共用桌面连接", 2*time.Second)
	a.Advance(1050 * time.Millisecond)
	a.Press("id:protocol-diagnostics")
	a.Press("id:video-details")
	if !strings.Contains(report(), "独立下载  已回退到桌面连接") || strings.Contains(report(), "独立下载  ↓") {
		t.Fatal("stale rates after fallback", report())
	}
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

func TestTitleMetrics(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("advance the simulated UI clock")
	}
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 3)
	w := a.Surface("title:工作室")
	w.WaitFor("id:title-rate", 4*time.Second)
	check := func(rate, fps string) {
		t.Helper()
		if got := w.Find("id:title-rate").Text; got != rate {
			t.Fatalf("title download rate = %q, want %q", got, rate)
		}
		if got := w.Find("id:title-fps").Text; got != fps {
			t.Fatalf("title frame rate = %q, want %q", got, fps)
		}
	}
	check("—", "— FPS")
	desktopFrame(p)
	w.WaitUntil(time.Second, func() bool {
		tiles := w.Find("id:canvas").Children
		return len(tiles) == 1 && tiles[0].Image.Source.Pixels != nil
	})
	pixels := w.Find("id:canvas").Children[0].Image.Source.Pixels
	a.Advance(1050 * time.Millisecond)
	check("<0.1 Mbps", "1 FPS")
	w.Press("id:session-info")
	if w.Find("id:download-rate").Text != "20 B/s" || w.Find("id:frame-rate").Text != "1 FPS" {
		t.Fatal("opening connection details should reuse the title sample")
	}
	a.Advance(1050 * time.Millisecond)
	check("0 Mbps", "0 FPS")
	if w.Find("id:download-rate").Text != "0 B/s" || w.Find("id:frame-rate").Text != "0 FPS" {
		t.Fatal("details did not advance with the title")
	}
	w.Press("id:session-info")
	check("0 Mbps", "0 FPS")
	if w.Find("id:canvas").Children[0].Image.Source.Pixels != pixels {
		t.Fatal("sampling replaced the remote frame")
	}
	a.SetWindowEnvironment("工作室", func(env *core.Environment) { env.Minimized = true })
	a.Advance(3 * time.Second)
	a.SetWindowEnvironment("工作室", func(env *core.Environment) { env.Minimized = false })
	check("—", "— FPS")
	a.Advance(1050 * time.Millisecond)
	check("0 Mbps", "0 FPS")
}

func TestTitleRateAndLatency(t *testing.T) {
	for n, want := range map[float64]string{
		0: "0 Mbps", 120: "<0.1 Mbps", 12500: "0.1 Mbps",
		125000: "1.0 Mbps", 1 << 20: "8.4 Mbps", 12500000: "100 Mbps",
	} {
		if got := formatMbps(n); got != want {
			t.Errorf("formatMbps(%v) = %q, want %q", n, got, want)
		}
	}
	for ms, want := range map[time.Duration]int{0: 4, 49: 4, 50: 3, 119: 3, 120: 2, 249: 2, 250: 1} {
		if got := signalBars(ms * time.Millisecond); got != want {
			t.Errorf("signalBars(%d ms) = %d, want %d", ms, got, want)
		}
	}
}
