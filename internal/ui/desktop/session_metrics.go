package desktop

import (
	"fmt"
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Measure UI submissions, not physical scan-out. Ignore idle gaps and sort
// a copy of the rolling window only when performance details are visible.
type presentationStats struct {
	count, merged uint64
	last          time.Time
	submit, wait  time.Duration
	intervals     [120]time.Duration
	used, next    int
}

func (p *presentationStats) record(now, start time.Time, wait time.Duration) {
	gap := now.Sub(p.last)
	if gap >= time.Second {
		p.used, p.next = 0, 0
	} else if gap > 0 {
		p.intervals[p.next] = gap
		p.next = (p.next + 1) % len(p.intervals)
		p.used = min(p.used+1, len(p.intervals))
	}
	p.count++
	p.submit, p.wait, p.last = now.Sub(start), wait, now
}

func (p *presentationStats) percentiles() (time.Duration, time.Duration) {
	if p.used < 100 {
		return 0, 0
	}
	samples := p.intervals
	slices.Sort(samples[:p.used])
	return samples[(95*p.used-1)/100], samples[(99*p.used-1)/100]
}

// Keep one baseline for the title bar and popover. Sampling uses existing
// counters and never requests a framebuffer update.
type sessionSample struct {
	titleMetrics
	at                time.Time
	desktop, download channelSample
	presented         uint64
	measured          bool
}

type channelSample struct {
	session.ChannelTraffic
	rx, tx float64 // bytes per second
}

func (c *channelSample) measure(previous channelSample, seconds float64) {
	c.rx = float64(c.Received-previous.Received) / seconds
	c.tx = float64(c.Sent-previous.Sent) / seconds
}

func (c channelSample) rates() string {
	return "↓ " + formatRate(c.rx) + " · ↑ " + formatRate(c.tx)
}

type titleMetrics struct {
	network, mbps, fps string
	signal             int // 0 means there is no end-to-end latency sample.
}

type sessionMetrics struct {
	titleMetrics
	duration, down, up string
	video              session.VideoStatus
	rates, channels    string
}

func (info sessionInfo) sample(now time.Time, previous sessionSample) sessionSample {
	s := info.files.s
	m := sessionSample{
		titleMetrics: titleMetrics{network: proxyName(info.profile.Proxy.Kind), mbps: "—", fps: "— FPS"},
		at:           now,
		presented:    info.presentation.count,
	}
	m.desktop.ChannelTraffic, m.download.ChannelTraffic = s.TrafficByChannel()
	if dt := now.Sub(previous.at).Seconds(); !previous.at.IsZero() && dt > 0 {
		m.desktop.measure(previous.desktop, dt)
		m.download.measure(previous.download, dt)
		rx, tx := m.desktop.rx+m.download.rx, m.desktop.tx+m.download.tx
		if rx == 0 && tx == 0 {
			m.network += " · 空闲"
		} else {
			m.network += " · 传输中"
		}
		m.measured = true
		m.mbps = formatMbps(rx)
		m.fps = fmt.Sprintf("%.0f FPS", float64(m.presented-previous.presented)/dt)
	}
	// A protocol echo traverses the complete route. A TCP sample to a
	// proxy would describe only the first hop, so omit it there.
	rtt, ok := s.FenceRTT()
	if !ok && info.profile.Proxy.Kind == "" {
		rtt, ok = s.TCPRTT()
	}
	if ok {
		m.signal = signalBars(rtt)
		if rtt < time.Millisecond {
			m.network += " · <1 ms"
		} else {
			m.network += fmt.Sprintf(" · %d ms", rtt.Round(time.Millisecond).Milliseconds())
		}
	}
	return m
}

func signalBars(rtt time.Duration) int {
	switch {
	case rtt < 50*time.Millisecond:
		return 4
	case rtt < 120*time.Millisecond:
		return 3
	case rtt < 250*time.Millisecond:
		return 2
	default:
		return 1
	}
}

func formatMbps(bytesPerSecond float64) string {
	mbps := bytesPerSecond * 8 / 1e6
	switch {
	case mbps == 0:
		return "0 Mbps"
	case mbps < .1:
		return "<0.1 Mbps"
	case mbps < 100:
		return fmt.Sprintf("%.1f Mbps", mbps)
	default:
		return fmt.Sprintf("%.0f Mbps", mbps)
	}
}

func formatRate(n float64) string {
	units := [...]string{"B/s", "KiB/s", "MiB/s", "GiB/s"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i != 0 && n < 100 {
		return fmt.Sprintf("%.1f %s", n, units[i])
	}
	return fmt.Sprintf("%.0f %s", n, units[i])
}

func (info *sessionInfo) watchTitle(cx *core.Scope, open *core.Signal[bool]) {
	info.shared = core.NewSignal(cx, sessionSample{})
	// Do not invalidate the title every second just because the duration changed.
	info.title = core.NewMemo(cx, func() titleMetrics { return info.shared.Get().titleMetrics })
	visible := core.NewMemo(cx, func() bool {
		// Keep readings live across independent windows. A desktop host
		// can report a background lifecycle even for a non-minimized window.
		env := cx.Env()
		return !env.Minimized() && (!env.FullScreen() || open.Get())
	})
	cx.Effect(func() {
		// Rerunning this effect cancels its previous timer and resets the
		// baseline so time spent hidden never dilutes the displayed rates.
		if visible.Get() {
			info.sampleLoop(cx, info.shared)
		}
	})
}

func (info sessionInfo) metrics(cx *core.Scope) *core.Signal[sessionMetrics] {
	samples := info.shared
	if samples == nil {
		// Without a title bar, the popover owns the timer.
		samples = core.NewSignal(cx, sessionSample{})
		info.sampleLoop(cx, samples)
	}
	// Only read decoder diagnostics while the popover is mounted. An open
	// popover gets a fresh snapshot and reuses the current title bar rates.
	var previous time.Time
	var started, decoded uint64
	values := core.NewSignal(cx, sessionMetrics{})
	cx.Effect(func() {
		sample := samples.Get()
		now := cx.Now()
		seconds := int(now.Sub(info.started) / time.Second)
		m := sessionMetrics{
			titleMetrics: sample.titleMetrics,
			video:        info.files.s.VideoStatus(),
			duration:     fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60),
			down:         "—", up: "—",
		}
		m.video.Combined += info.presentation.merged
		if sample.measured {
			m.down = formatRate(sample.desktop.rx + sample.download.rx)
			m.up = formatRate(sample.desktop.tx + sample.download.tx)
		}
		if info.profile.SeparateDownloads && info.files.s.FilesAvailable() {
			if info.files.s.DownloadPending() {
				m.channels = "独立下载  正在连接"
			} else if info.files.s.DownloadFallback() {
				m.channels = "独立下载  已回退到桌面连接"
			} else if sample.measured {
				m.channels = "桌面连接  " + sample.desktop.rates() + "\n独立下载  " + sample.download.rates()
			}
		}
		if dt := now.Sub(previous).Seconds(); !previous.IsZero() && dt > 0 {
			m.rates = fmt.Sprintf("接收 %.0f · 解码 %.0f · 提交 %s",
				float64(m.video.Started-started)/dt, float64(m.video.Updates-decoded)/dt, m.fps)
		}
		previous, started, decoded = now, m.video.Started, m.video.Updates
		values.Set(m)
	})
	return values
}

func (info sessionInfo) sampleLoop(cx *core.Scope, values *core.Signal[sessionSample]) {
	values.Set(info.sample(cx.Now(), sessionSample{}))
	var tick func()
	tick = func() {
		values.Set(info.sample(cx.Now(), values.GetUntracked()))
		cx.AfterFunc(time.Second, tick)
	}
	cx.AfterFunc(time.Second, tick)
}

func (info sessionInfo) liveStatus(values *core.Signal[sessionMetrics]) core.Group {
	number := func(id string, value func() string) core.Text {
		return core.Text{TestID: id, Class: ink, ContentFunc: value, MaxLines: 1,
			Style: metricType}
	}
	duration := number("session-duration", func() string { return values.Get().duration })
	duration.Class = detailLabel
	status := row(7, core.View{Class: "bg-accent", Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4}},
		core.Text{Content: "已连接", Class: ink, Style: sectionType.Merge(core.Style{FlexGrow: 1})}, duration)
	network := infoRow("网络", core.Text{TestID: "network-status", ContentFunc: func() string { return values.Get().network }})
	network.Tooltip = text("优先显示 Fence 往返时间，直连时可使用 TCP 往返时间", 12, ink)
	metric := func(label string, svg *core.SVG, value core.Text) core.View {
		value.LabelFunc = func() string { return label + " " + value.ContentFunc() }
		value.Style.FlexShrink = core.Shrink(1)
		cell := row(3, icon(svg, 14, teal), value)
		cell.Style.FlexGrow, cell.Style.FlexBasis = 1, core.Pt(0)
		cell.Tooltip = text(label, 12, ink)
		return cell
	}
	// Reserve stable columns as the rates cross unit boundaries.
	fps := metric("画面更新帧率", lucide.Activity(), number("frame-rate", func() string { return values.Get().fps }))
	fps.Style.FlexGrow, fps.Style.FlexBasis, fps.Style.JustifyContent = 0, core.Pt(60), core.JustifyEnd
	rates := row(4,
		metric("下行速率", lucide.ArrowDown(), number("download-rate", func() string { return values.Get().down })),
		metric("上行速率", lucide.ArrowUp(), number("upload-rate", func() string { return values.Get().up })), fps)
	rates.Class = "bg-text/5"
	rates.Style.Padding, rates.Style.CornerRadius = core.Symmetric(8, 9), 8
	return core.Group{status, network, rates}
}
