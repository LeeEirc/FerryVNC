package desktop

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/turbojpeg"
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
		report := a.Find("id:frame-report").Text
		if !strings.Contains(report, "连续推送  未确认") || strings.Contains(report, "JPEG 解码") {
			t.Fatal("unexpected capabilities or JPEG decoder before JPEG", report)
		}
		if nsgotest.Target() == "" && !strings.Contains(report, "接收 1 · 解码 1 · 提交 1 FPS") {
			t.Fatal("missing frame delivery rates", report)
		}
	})
}

func TestVideoReportJPEG(t *testing.T) {
	a, p := mockDesktop(t)
	p.SetDeadline(time.Now().Add(15 * time.Second))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	wire := binary.AppendUvarint([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 7, 0x90}, uint64(buf.Len()))
	p.Send(append(wire, buf.Bytes()...))
	p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	waitForPeerFrame(a)
	withSessionInfo(a, func() {
		a.Press("id:protocol-diagnostics")
		if a.Find("id:frame-encoding").Text != "Tight JPEG" || a.Exists("id:frame-report") {
			t.Fatal("JPEG summary should stay compact")
		}
		a.Press("id:video-details")
		want := "Go"
		if dec, err := turbojpeg.New(); err == nil {
			want = "TurboJPEG"
			dec.Close()
		}
		report := a.Find("id:frame-report").Text
		if !strings.Contains(report, "JPEG 解码  "+want) || !strings.Contains(report, "请求  24 位 · 压缩 6/9 · 无损") {
			t.Fatal("actual JPEG backend must be independent of requested quality", report)
		}
		if nsgotest.Target() != "" {
			a.ScrollIntoView("id:frame-report")
			a.Screenshot("jpeg-decoder")
		}
	})
}

func TestVideoLimitReport(t *testing.T) {
	for _, tc := range []struct {
		limit, current, background int
		reason                     string
	}{
		{24, 24, 0, ""}, {24, 15, 0, "自动调节中"}, {30, 10, 10, "窗口未聚焦"},
		{10, 2, 2, "后台限帧"}, {1, 1, 2, ""}, {30, 10, 0, ""},
	} {
		var floor time.Duration
		if tc.background != 0 {
			floor = time.Second / time.Duration(tc.background)
		}
		got := limitReport(tc.limit, time.Second/time.Duration(tc.current), floor)
		if _, reason, _ := strings.Cut(got, " · "); reason != tc.reason {
			t.Errorf("limit report %q, expected reason %q", got, tc.reason)
		}
	}
}

func TestVideoReportSameTick(t *testing.T) {
	var m sessionMetrics
	var p presentationStats
	m.video.SupportsFence = true
	m.video.Bytes = 1
	if got := frameReport(m, &p); strings.Contains(got, "往返") || strings.Contains(got, "渲染提交") {
		t.Fatal("reported a timing before the first sample", got)
	}
	m.video.HasFenceRTT = true
	now := time.Unix(100, 0)
	p.record(now, now, 0)
	got := frameReport(m, &p)
	for _, want := range []string{"往返 0.0 ms", "渲染提交  0.0 ms", "排队 0.0 ms"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	m.video.HasFenceRTT = false // Expired probe, but the last submission is still valid.
	if got := frameReport(m, &p); strings.Contains(got, "往返") || !strings.Contains(got, "渲染提交") {
		t.Fatal("stale probe affected presentation timing", got)
	}
}

func TestPresentationIntervals(t *testing.T) {
	var p presentationStats
	now := time.Unix(100, 0)
	record := func(gap time.Duration) {
		now = now.Add(gap)
		p.record(now, now.Add(-22*time.Millisecond), 19*time.Millisecond)
	}
	record(0)
	for i := 1; i <= 100; i++ {
		record(time.Duration(i) * time.Millisecond)
	}
	if p95, p99 := p.percentiles(); p95 != 95*time.Millisecond || p99 != 99*time.Millisecond {
		t.Fatal(p95, p99)
	}
	for range 120 {
		record(17 * time.Millisecond)
	}
	var m sessionMetrics
	m.video.Interval, m.video.Bytes = time.Second/60, 1024
	m.video.JPEGDecoder, m.video.JPEGWorkers = "TurboJPEG", 4
	got := frameReport(m, &p)
	for _, want := range []string{"P95 17.0 ms", "P99 17.0 ms", "界面排队", "TurboJPEG · 峰值 4 块"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	record(2 * time.Second)
	if p95, p99 := p.percentiles(); p95 != 0 || p99 != 0 {
		t.Fatal("idle period counted as a missed frame")
	}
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
	fill := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 7, 128, 25, 50, 80}
	p.Send(fill)
	p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	p.Send([]byte{248, 0, 0, 0, 128, 0, 0, 0, 1, 8})
	p.Want([]byte{248, 0, 0, 0, 0, 0, 0, 0, 1, 8})
	probe := p.ReadN(25)
	probe[4] = 0
	p.Send(probe)
	p.Send(append([]byte{150}, fill...))
	push := expectVideoUpdates(t, p, 2, 2) == nil
	update, limit := "连续推送", "上限 60 FPS"
	if !push {
		update, limit = "增量请求", "上限 10 FPS"
	}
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
		checkSummary("Tight", update)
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
		check("其他编码  Raw", "24 位", "压缩 2/9", "JPEG 8/9", "Q90 4:4:4", "Fence  已确认", "往返", "读取等待", "解码", "渲染提交", limit)
		if !push {
			check("连续推送  已支持")
		}
		if report := a.Find("id:frame-report").Text; strings.Contains(report, "Tight") || push && strings.Contains(report, "连续推送") {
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

func TestVideoReportDecoderFallback(t *testing.T) {
	var m sessionMetrics
	m.video.H264Disabled = true
	if report := frameReport(m, new(presentationStats)); !strings.Contains(report, "本次连接已切回常规编码") || strings.Contains(report, "解码库不可用") {
		t.Fatal(report)
	}
}

func TestVideoReportMedia(t *testing.T) {
	var m sessionMetrics
	m.video.AppleHighPerformance = true
	m.video.VideoDecoder = "D3D11VA"
	m.video.AudioPackets = 10
	m.video.Media.AudioNegotiated = true
	p := new(presentationStats)
	if report := frameReport(m, p); !strings.Contains(report, "D3D11VA 硬件") || !strings.Contains(report, "AAC-ELD") {
		t.Fatal(report)
	}
	m.video.VideoDecoder = "FFmpeg"
	m.video.AudioUnavailable = true
	if report := frameReport(m, p); !strings.Contains(report, "FFmpeg · 软件") || !strings.Contains(report, "本机音频不可用") || strings.Contains(report, "AAC-ELD") {
		t.Fatal(report)
	}
	m.video.AudioUnavailable = false
	m.video.Media.Sync.Delay = 40 * time.Millisecond
	m.video.Media.Network.AudioRetries = 3
	m.video.Media.Network.AudioRetrying = true
	if report := frameReport(m, p); !strings.Contains(report, "接收重试中 · 已重试 3 次") || strings.Contains(report, "音画同步") {
		t.Fatal(report)
	}
	m.video.Media.Network.AudioRetrying = false
	m.video.Media.Network.AudioStopped = true
	if report := frameReport(m, p); !strings.Contains(report, "接收已停止") || strings.Contains(report, "音画同步") {
		t.Fatal(report)
	}
	m.video.Media.Network.AudioStopped = false
	if report := frameReport(m, p); !strings.Contains(report, "音画同步") || !strings.Contains(report, "AAC-ELD") {
		t.Fatal(report)
	}
	m.video.Media.AudioNegotiated = false
	if report := frameReport(m, p); strings.Contains(report, "音画同步") || strings.Contains(report, "AAC-ELD") {
		t.Fatal("stale audio track after resize", report)
	}
}
