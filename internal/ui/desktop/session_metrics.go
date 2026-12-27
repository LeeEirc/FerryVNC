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

// Each popover owns its baseline. Time spent with the popover closed
// never dilutes a rate, and sampling needs no extra framebuffer requests.
type sessionSample struct {
	at                        time.Time
	received, sent, presented uint64
	started, decoded          uint64
}

type sessionMetrics struct {
	duration, network, down, up, fps string
	video                            session.VideoStatus
	rates                            string
}

func (info sessionInfo) sample(now time.Time, previous sessionSample) (sessionSample, sessionMetrics) {
	s := info.files.s
	received, sent := s.Traffic()
	video := s.VideoStatus()
	video.Combined += info.presentation.merged
	current := sessionSample{now, received, sent, info.presentation.count, video.Started, video.Updates}
	seconds := int(now.Sub(info.started) / time.Second)
	m := sessionMetrics{
		video:    video,
		duration: fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60),
		network:  proxyName(info.profile.Proxy.Kind),
		down:     "—", up: "—", fps: "— FPS",
	}
	if dt := now.Sub(previous.at).Seconds(); !previous.at.IsZero() && dt > 0 {
		rx, tx := received-previous.received, sent-previous.sent
		if rx == 0 && tx == 0 {
			m.network += " · 空闲"
		} else {
			m.network += " · 传输中"
		}
		m.down = formatRate(float64(rx) / dt)
		m.up = formatRate(float64(tx) / dt)
		m.fps = fmt.Sprintf("%.0f FPS", float64(current.presented-previous.presented)/dt)
		m.rates = fmt.Sprintf("接收 %.0f · 解码 %.0f · 提交 %s",
			float64(current.started-previous.started)/dt, float64(current.decoded-previous.decoded)/dt, m.fps)
	}
	// A protocol echo traverses the complete route. A TCP sample to a
	// proxy would describe only the first hop, so omit it there.
	rtt, ok := video.FenceRTT, video.HasFenceRTT
	if !ok && info.profile.Proxy.Kind == "" {
		rtt, ok = s.TCPRTT()
	}
	if ok {
		if rtt < time.Millisecond {
			m.network += " · <1 ms"
		} else {
			m.network += fmt.Sprintf(" · %d ms", rtt.Round(time.Millisecond).Milliseconds())
		}
	}
	return current, m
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

func (info sessionInfo) metrics(cx *core.Scope) *core.Signal[sessionMetrics] {
	previous, first := info.sample(cx.Now(), sessionSample{})
	values := core.NewSignal(cx, first)
	var tick func()
	tick = func() {
		current, m := info.sample(cx.Now(), previous)
		previous = current
		values.Set(m)
		cx.AfterFunc(time.Second, tick)
	}
	cx.AfterFunc(time.Second, tick)
	return values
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
