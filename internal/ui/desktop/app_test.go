package desktop

import (
	"bytes"
	"image"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	_ "github.com/nsgo-dev/nsgo" // Link the native test host.
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }
func startUI(t *testing.T, root func(*core.Scope) core.Node) *nsgotest.App {
	t.Helper()
	opts := []nsgotest.Option{nsgotest.Environment(core.Environment{OS: "macos"}), nsgotest.Size(1120, 740)}
	if os.Getenv("FERRY_UI_LARGE") == "1" {
		opts = append(opts, nsgotest.Measure())
	}
	return nsgotest.Start(t, root, opts...)
}
func TestConnectRetry(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	go func() {
		for range 2 {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	a := startUI(t, newConnectionRoot)
	if nsgotest.Target() != "" {
		a.Screenshot("connect")
	}
	a.Type("id:host", "127.0.0.1")
	a.Clear("id:port")
	a.Type("id:port", port)
	for range 2 {
		a.Press("id:connect")
		a.WaitFor("id:error", 4*time.Second)
		if !strings.Contains(a.Find("id:error").Text, "连接失败") {
			t.Fatal(a.Dump())
		}
	}
}

func TestGeometryAndInput(t *testing.T) {
	var keys []bool
	var masks []byte
	c := controls{focused: true, key: func(_ uint32, down bool) { keys = append(keys, down) }, pointer: func(_, _ int, m byte) { masks = append(masks, m) },
		geometry: func() display.Geometry {
			return (display.Viewport{Width: 500, Height: 300, Original: true}).Fit(image.Pt(640, 480))
		}}
	c.onKey(core.KeyEvent{Key: "ctrl"}, true)
	c.wheel(core.WheelEvent{Position: core.Point{X: 12, Y: 12}, Delta: core.Point{Y: 99}})
	c.wheel(core.WheelEvent{Position: core.Point{X: 12, Y: 12}, Delta: core.Point{Y: -1}})
	c.buttons = 1
	c.mouse(core.MouseButtonEvent{Button: core.MouseButtonLeft, Position: core.Point{X: 901, Y: -1}, Clicks: 1}, false)
	c.buttons = 4
	c.release()
	if len(keys) != 2 || !keys[0] || keys[1] || !bytes.Equal(masks, []byte{8, 0, 16, 0, 0, 0}) || c.x != 639 || c.y != 0 {
		t.Fatal(keys, masks, c.x, c.y)
	}
	for key, want := range map[string]uint32{"a": 97, "left": 0xff51, "f12": 0xffc9, "meta": 0xffeb, "7": 55} {
		if keysym(core.KeyEvent{Key: key}) != want {
			t.Fatal(key)
		}
	}
}

func TestTouchpadWheel(t *testing.T) {
	var masks []byte
	c := controls{
		focused: true, buttons: 1,
		geometry: func() display.Geometry { return (display.Viewport{Width: 10, Height: 10}).Fit(image.Pt(10, 10)) },
		pointer:  func(_, _ int, mask byte) { masks = append(masks, mask) },
	}
	scroll := func(y core.Points, phase core.GesturePhase) {
		c.wheel(core.WheelEvent{Touchpad: true, Delta: core.Point{Y: y}, Phase: phase})
	}
	for range 79 {
		scroll(0.5, core.GestureChanged)
	}
	if len(masks) != 0 {
		t.Fatal("sub-line deltas flooded the pointer queue", masks)
	}
	scroll(41, core.GestureChanged)
	scroll(-40, core.GestureChanged)
	if !bytes.Equal(masks, []byte{9, 1, 9, 1, 17, 1}) {
		t.Fatal("wheel direction, distance or held button", masks)
	}
	c.release()
	masks = nil
	scroll(40, core.GestureChanged) // Unfocused.
	c.focused = true
	scroll(39, core.GestureChanged)
	c.release()
	c.focused = true
	scroll(1, core.GestureChanged)
	scroll(0, core.GestureEnded)
	scroll(39, core.GestureChanged)
	scroll(0, core.GestureCancelled)
	scroll(1, core.GestureChanged)
	if len(masks) != 0 {
		t.Fatal("carried a partial step across gestures or focus changes", masks)
	}
	scroll(4000, core.GestureBegan)
	if !bytes.Equal(masks, bytes.Repeat([]byte{8, 0}, 4)) {
		t.Fatal("unexpected scroll burst", masks)
	}
}

func TestSeparateDownloadOption(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use a temporary favorites folder in the headless process")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	a := startUI(t, newConnectionRoot)
	const option = "id:separate-downloads"
	checkDefaults := func() {
		t.Helper()
		if !a.Exists("role:button 高级选项") || a.Exists(option) || a.Exists("id:tls") {
			t.Fatal("expected file transfer on and independent downloads off")
		}
	}
	checkDefaults()
	a.Type("id:host", "localhost")
	a.Type("id:password", "test-only")
	a.Press("id:advanced")
	a.Press(option)
	a.Press("id:advanced")
	if a.Exists(option) || !a.Exists("role:button 高级选项 · 独立下载已开启") {
		t.Fatal("hiding settings silently hid the second login")
	}
	a.Press("id:favorite")
	saved, err := app.LoadProfiles()
	if err != nil || len(saved) != 1 || !saved[0].Files || !saved[0].SeparateDownloads {
		t.Fatal(saved, err)
	}
	name, err := config.Path(app.FavoritesFile)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(name)
	if err != nil || bytes.Contains(data, []byte("test-only")) {
		t.Fatal("password in favorites or unreadable file", err)
	}
	a.Press("id:new")
	checkDefaults()
	a.Press("id:show-favorites")
	a.Press("role:button localhost:5900")
	a.Press("id:detail-connect")
	if !a.Exists(option) {
		t.Fatal("favorite hid the second login")
	}
	a.Press("id:enable-files")
	// Strict TLS must remain available and survive saving a desktop-only profile.
	a.Press("id:tls")
	a.Press("id:favorite")
	a.Press("id:new")
	checkDefaults()
	a.Press("id:show-favorites")
	a.Press("role:button localhost:5900")
	a.Press("id:detail-connect")
	if !a.Exists("id:tls") || a.Exists(option) || !a.Exists("text:严格模式下只连接证书受信任的 TLS 服务器。") {
		t.Fatal("desktop-only favorite lost its strict TLS settings")
	}
	a.Press("id:tls")
	a.Press("id:enable-files")
	a.Press("id:advanced")
	checkDefaults()
	a.Press("id:favorite")
	if saved, err := app.LoadProfiles(); err != nil || len(saved) != 1 || !saved[0].Files || saved[0].SeparateDownloads || saved[0].TLS {
		t.Fatal("re-enabling file transfer should use one connection", err)
	}
}

// Wait for a rendered tile without opening a popup or changing input focus.
func waitForCanvas(a *nsgotest.App, timeout time.Duration) {
	a.WaitUntil(timeout, func() bool {
		tiles := a.Find("id:canvas").Children
		return len(tiles) > 0 && tiles[0].Image.Source.Pixels != nil
	})
}

func waitForPeerFrame(a *nsgotest.App) {
	a.WaitUntil(3*time.Second, func() bool {
		tiles := a.Find("id:canvas").Children
		if len(tiles) != 1 {
			return false
		}
		img := tiles[0].Image.Source.Pixels
		return img != nil && img.Bounds().Size() == image.Pt(2, 2)
	})
}

func zoomToOriginal4K(a *nsgotest.App) {
	waitForCanvas(a, 3*time.Second)
	pressDesktopAction(a, "zoom")
	a.WaitUntil(3*time.Second, func() bool {
		return a.Find("id:canvas").Frame.Size == (core.Size{Width: 3840, Height: 2160})
	})
}

func withSessionInfo(a *nsgotest.App, check func()) {
	a.Press("id:session-info")
	a.WaitFor("id:session-details", time.Second)
	defer func() {
		a.Press("id:session-info")
		a.WaitForGone("id:session-details", time.Second)
	}()
	check()
}

func TestX11VNCDesktop(t *testing.T) {
	addr := os.Getenv("FERRY_UI_ADDR")
	if addr == "" {
		t.Skip("no isolated display")
	}
	pw, err := os.ReadFile(os.Getenv("FERRY_TEST_PASSWORD_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	separate := os.Getenv("FERRY_TEST_SEPARATE_DOWNLOADS") == "1"
	var reports []rfb.Diagnostics
	s, err := session.Dial(t.Context(), addr, session.Options{
		Files: true, Password: strings.TrimRight(string(pw), "\n\r"),
		SeparateDownloads: separate,
		Report:            func(d rfb.Diagnostics) { reports = append(reports, d) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.WaitForDownloads(t.Context()); err != nil {
		t.Fatal(err)
	}
	if separate && s.DownloadFallback() {
		t.Fatal("expected a separate download connection")
	}
	var panel *filePanel
	a := startUI(t, func(cx *core.Scope) core.Node {
		v := newViewer(cx)
		v.active.Set(activeDesktop{session: s})
		v.diagnostic.Set(formatDiagnostic(reports, rfb.AuthAuto, false))
		node := v.desktop(cx, s, app.Profile{Host: "localhost", Port: "5900", Files: true, SeparateDownloads: separate})
		panel = v.panel
		return node
	})
	waitForCanvas(a, 12*time.Second)
	if nsgotest.Target() != "" {
		a.Screenshot("desktop")
	}
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	a.KeyDown("a")
	a.KeyUp("a")
	pressDesktopAction(a, "zoom")
	withSessionInfo(a, func() {
		if !strings.Contains(a.Find("id:dimensions").Text, "100%") {
			t.Fatal(a.Dump())
		}
	})
	if nsgotest.Target() != "" {
		a.Screenshot("original")
	}
	pressDesktopAction(a, "zoom")
	if dir := os.Getenv("FERRY_UI_DIR"); dir != "" {
		testLivePanel(t, a, dir)
		if os.Getenv("FERRY_UI_LARGE") == "1" && nsgotest.Target() != "" {
			testLargeTransfer(t, a, panel, dir)
		}
	}
}

func TestScrollToOffscreenUpdate(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulated scroll offsets run headless")
	}
	a, p := mockDesktop(t)
	// DesktopSize changes the peer's 2×2 desktop to 3840×2160.
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 15, 0, 8, 112, 255, 255, 255, 33})
	p.ReadN(10)
	zoomToOriginal4K(a)
	last := func() *image.RGBA {
		views := a.Find("id:canvas").Children
		return views[len(views)-1].Image.Source.Pixels
	}
	a.WaitUntil(3*time.Second, func() bool { return last() == nil })
	// Update just the bottom-right pixel while it is out of view.
	p.Send([]byte{0, 0, 0, 1, 14, 255, 8, 111, 0, 1, 0, 1, 0, 0, 0, 0, 1, 2, 3, 0})
	p.ReadN(10)
	a.ScrollTo("id:viewport-x", core.Point{X: 2720})
	a.ScrollTo("id:viewport-y", core.Point{Y: 1520})
	a.WaitUntil(3*time.Second, func() bool {
		img := last()
		return img != nil && bytes.Equal(img.Pix[len(img.Pix)-4:], []byte{3, 2, 1, 255})
	})
	pressDesktopAction(a, "zoom")
	a.WaitUntil(3*time.Second, func() bool { return a.Find("id:canvas").Children[0].Image.Source.Pixels != nil })
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 2*time.Second)
}
