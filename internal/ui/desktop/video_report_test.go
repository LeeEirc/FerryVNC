package desktop

import (
	"encoding/binary"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestVideoReportWaitingForPixels(t *testing.T) {
	a, p := mockDesktop(t)
	p.SetDeadline(time.Now().Add(15 * time.Second))
	withSessionInfo(a, func() {
		a.Press("id:protocol-diagnostics")
		if a.Find("id:frame-encoding").Text != "等待首帧" || a.Find("id:frame-update").Text != "增量请求" {
			t.Fatal("diagnostics should wait for measured encoding")
		}
		desktopFrame(p)
		waitForPeerFrame(a)
		a.Advance(1100 * time.Millisecond)
		if a.Find("id:frame-encoding").Text != "Raw" || a.Exists("id:frame-report") {
			t.Fatal("compact rows should update while performance details stay closed")
		}
		a.Press("id:video-details")
		if !strings.Contains(a.Find("id:frame-report").Text, "连续推送  未确认") {
			t.Fatal("performance details should distinguish unconfirmed push support")
		}
	})
}

func TestVideoReport(t *testing.T) {
	a, p := mockDesktop(t)
	p.SetDeadline(time.Now().Add(15 * time.Second))
	desktopFrame(p)
	waitForPeerFrame(a)
	pressDesktopAction(a, "frame-mode")
	a.Press("id:mode-smooth")
	p.Want([]byte{2, 0})
	prefs := make([]int32, binary.BigEndian.Uint16(p.ReadN(2)))
	if err := binary.Read(p, binary.BigEndian, prefs); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(prefs, -24) || !slices.Contains(prefs, -254) {
		t.Fatal("expected smooth JPEG and compression hints", prefs)
	}

	// Even with JPEG requested, this particular update is a Tight solid fill.
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 7, 128, 25, 50, 80})
	p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	p.Send([]byte{248, 0, 0, 0, 128, 0, 0, 0, 1, 8})
	p.Want([]byte{248, 0, 0, 0, 0, 0, 0, 0, 1, 8})
	probe := p.ReadN(25)
	probe[4] = 0
	p.Send(probe)
	p.Send([]byte{150})
	p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	withSessionInfo(a, func() {
		if a.Exists("id:frame-report") || a.Exists("id:frame-encoding") {
			t.Fatal("diagnostic should be collapsed")
		}
		a.Press("id:protocol-diagnostics")
		checkSummary := func(encoding, update string) {
			t.Helper()
			if a.Find("id:frame-encoding").Text != encoding || a.Find("id:frame-update").Text != update {
				t.Fatalf("expected %s and %s in the compact video report", encoding, update)
			}
		}
		checkSummary("Tight", "连续推送")
		if a.Exists("id:frame-report") || a.Find("id:video-details").Props.Expanded {
			t.Fatal("performance details should start collapsed")
		}
		if nsgotest.Target() != "" {
			a.ScrollIntoView("id:video-details")
			a.Screenshot("frame-report")
		}
		a.Press("id:video-details")
		if a.Find("id:frame-report").Props.Selectable != core.SelectableOn {
			t.Fatal("performance details should be selectable")
		}
		check := func(parts ...string) {
			t.Helper()
			got := a.Find("id:frame-report").Text
			for _, p := range parts {
				if !strings.Contains(got, p) {
					t.Fatalf("missing %q in %q", p, got)
				}
			}
		}
		check("其他编码  Raw", "24 位", "压缩 2/9", "JPEG 8/9", "Fence  已确认", "往返", "读取等待", "解码", "渲染提交", "上限 60 FPS")
		if report := a.Find("id:frame-report").Text; strings.Contains(report, "Tight") || strings.Contains(report, "连续推送") {
			t.Fatal("performance details repeated the summary", report)
		}
		if nsgotest.Target() != "" {
			a.ScrollIntoView("id:frame-report")
			a.Screenshot("frame-report-expanded")
		} else {
			p.Send([]byte{150}) // The server stops pushing while the report stays open.
			p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
			desktopFrame(p)
			a.Advance(1100 * time.Millisecond)
			checkSummary("Raw", "增量请求")
			check("其他编码  Tight", "连续推送  已支持")
			a.Press("id:video-details")
			if a.Exists("id:frame-report") {
				t.Fatal("performance details did not collapse")
			}
			checkSummary("Raw", "增量请求")
		}
	})
}
