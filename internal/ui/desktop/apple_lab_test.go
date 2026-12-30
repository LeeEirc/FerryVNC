package desktop

import (
	"image"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/apple/sound"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAppleSessionWindowLab(t *testing.T) {
	addr := os.Getenv("FERRY_LAB_ADDR")
	if addr == "" || os.Getenv("FERRY_LAB_MODE") != "audio" {
		t.Skip("requires scripts/apple-lab with audio")
	}
	if ap, err := netip.ParseAddrPort(addr); err != nil || !ap.Addr().IsLoopback() {
		t.Fatal("expected a loopback peer")
	}
	req, err := launch.Parse([]string{addr, "--username", "viewer", "--apple-high-performance"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, opt, err := req.Profile.Connection(os.Getenv("FERRY_LAB_PASSWORD"), "")
	if err != nil {
		t.Fatal(err)
	}
	var reports []rfb.Diagnostics
	opt.Report = func(d rfb.Diagnostics) { reports = append(reports, d) }
	s, err := app.Dial(t.Context(), endpoint, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := startUI(t, func(cx *core.Scope) core.Node {
		v := newViewer(cx)
		v.active.Set(activeDesktop{session: s})
		v.diagnostic.Set(formatDiagnostic(reports, rfb.AuthAuto, false))
		return v.desktop(cx, s, req.Profile)
	})
	waitForCanvas(a, 5*time.Second)
	img := a.Find("id:canvas").Children[0].Image.Source.Pixels
	if img.Bounds().Size() != image.Pt(128, 64) {
		t.Fatalf("wrong image %s", img.Bounds())
	}
	r, g, b, _ := img.At(64, 32).RGBA()
	if r < 0xf000 || g > 0x1000 || b > 0x1000 {
		t.Fatalf("canvas RGB: %d,%d,%d", r, g, b)
	}
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	a.KeyDown("a")
	a.KeyUp("a")
	withSessionInfo(a, func() {
		a.Press("id:protocol-diagnostics")
		a.Press("id:video-details")
		a.WaitUntil(3*time.Second, func() bool {
			return a.Find("id:frame-encoding").Text == "HEVC" && a.Find("id:frame-update").Text == "SRTP 推送" &&
				(!sound.Available() || strings.Contains(a.Find("id:frame-report").Text, "AAC-ELD"))
		})
		if nsgotest.Target() != "" {
			a.ScrollIntoView("id:frame-report")
			a.Screenshot("apple-session")
		}
	})
}
