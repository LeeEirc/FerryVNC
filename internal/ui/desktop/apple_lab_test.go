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
	dual := os.Getenv("FERRY_LAB_MODE") == "dual"
	if addr == "" || !dual && os.Getenv("FERRY_LAB_MODE") != "audio" {
		t.Skip("requires scripts/apple-lab with audio")
	}
	if ap, err := netip.ParseAddrPort(addr); err != nil || !ap.Addr().IsLoopback() {
		t.Fatal("expected a loopback peer")
	}
	args := []string{addr, "--username", "viewer", "--apple-high-performance"}
	if dual {
		args = append(args, "--apple-displays", "2")
	}
	req, err := launch.Parse(args, nil)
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
	a := monitorTestApp(t, func(cx *core.Scope) core.Node {
		v := newViewer(cx)
		v.active.Set(activeDesktop{session: s})
		v.diagnostic.Set(formatDiagnostic(reports, rfb.AuthAuto, false))
		return v.desktop(cx, s, req.Profile)
	})
	waitForCanvas(a, 5*time.Second)
	// A native Windows test can run in an isolated session without an
	// interactive desktop. Keep all canvas pixel and input checks active.
	screenshots := nsgotest.Target() != "" && os.Getenv("FERRY_LAB_NO_SCREENSHOTS") != "1"
	if dual {
		a.WaitUntil(3*time.Second, func() bool {
			return len(s.Screens()) == 2 && screenPixel(a.Find("id:canvas"), image.Pt(256, 64), 0, 255)
		})
		second := splitMonitor(t, a)
		a.WaitUntil(3*time.Second, func() bool {
			return screenPixel(a.Find("id:canvas"), image.Pt(128, 64), 255, 0) && screenPixel(second.Find("id:canvas"), image.Pt(128, 64), 0, 255)
		})
		second.MouseDown("id:canvas", core.MouseButtonLeft)
		second.MouseUp("id:canvas", core.MouseButtonLeft)
		second.KeyDown("a")
		second.KeyUp("a")
		if screenshots {
			a.Screenshot("apple-left")
			second.Screenshot("apple-right")
		}
		second.Close()
		a.WaitUntil(3*time.Second, func() bool {
			return len(a.Surfaces()) == 1 && screenPixel(a.Find("id:canvas"), image.Pt(256, 64), 0, 255)
		})
		if screenshots {
			a.Screenshot("apple-merged")
		}
		return
	}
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
			audio := "AAC-ELD"
			if os.Getenv("FERRY_TEST_NO_AUDIO_DEVICE") == "1" {
				audio = "本机音频不可用"
			}
			return a.Find("id:frame-encoding").Text == "HEVC" && a.Find("id:frame-update").Text == "SRTP 推送" &&
				(!sound.Available() || strings.Contains(a.Find("id:frame-report").Text, audio))
		})
		if screenshots {
			a.ScrollIntoView("id:frame-report")
			a.Screenshot("apple-session")
		}
	})
	pressDesktopAction(a, "session-audio")
	a.WaitFor("id:session-volume", 2*time.Second)
	a.Focus("id:session-volume-thumb")
	a.KeyDown("left")
	a.KeyUp("left")
	a.Press("id:session-mute")
	a.WaitUntil(3*time.Second, func() bool {
		settings := s.VideoStatus().Media.Playback
		return settings.Muted && settings.Volume() == 99
	})
	a.Press("id:close-audio")
	pressDesktopAction(a, "session-audio")
	if !a.Find("id:session-mute").Props.Checked || a.Find("id:session-level").Text != "99%" {
		t.Fatal("volume lost when reopening dialog")
	}
	a.Press("id:session-mute")
	a.Press("id:close-audio")
	pressDesktopAction(a, "session-display")
	if a.Exists("id:codec-raw") {
		t.Fatal("advertised standard encoding during Apple media")
	}
	a.Press("id:session-hardware")
	a.Press("id:apply-display")
	a.WaitUntil(3*time.Second, func() bool {
		settings := s.VideoStatus().Media.Playback
		return settings.SoftwareOnly && !settings.Muted && settings.Volume() == 99
	})
}
