package desktop

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const sessionTitleHeight core.Points = 38

func sessionTitleBar(cx *core.Scope, children ...core.Node) core.View {
	return windowTitleBar(cx, "session-titlebar", sessionTitleHeight, children...)
}

func (info sessionInfo) titleControl(cx *core.Scope, open *core.Signal[bool], resolution func() string) core.Node {
	name := info.profile.DisplayName()
	trigger := buttonBase("session-info", "连接信息", func() { open.Set(!open.Get()) })
	trigger.Ref, trigger.Expanded = &core.Ref{}, open.Get
	trigger.Desktop.WindowDrag = core.WindowDragOff
	trigger.Class += " aria-expanded:bg-secondary"
	trigger.Style.Padding, trigger.Style.Gap = core.Symmetric(6, 7), 10
	trigger.Style.FlexShrink, trigger.Style.MinWidth = core.Shrink(1), core.Pt(0)
	trigger.HintFunc = func() string { return name + " · " + info.title.Get().network }
	trigger.Tooltip = core.Text{Class: ink, Style: metricType, ContentFunc: func() string {
		return trigger.HintFunc() + " · 连接信息"
	}}
	device := core.Text{TestID: "session-name", Content: name, MaxLines: 1, Style: deviceNameType(13)}
	device.Style.FlexShrink, device.Style.MinWidth, device.Style.MaxWidth = core.Shrink(1), core.Pt(0), core.Pt(240)
	// Reserve space for the changing digits so the other readings stay still.
	metric := func(id string, value func() string, width core.Points) core.Text {
		return core.Text{TestID: id, ContentFunc: value, Class: muted, MaxLines: 1,
			Style: metricType.Merge(core.Style{MinWidth: core.Pt(width), FlexShrink: core.NoShrink})}
	}
	ifFits := func(minimum core.Points, item core.Node) core.Node {
		return core.Show{When: func() bool { return titleWidth(cx) >= minimum }, Then: func(*core.Scope) core.Node { return item }}
	}
	down := row(2, icon(lucide.ArrowDown(), 13, muted), metric("title-rate", func() string { return info.title.Get().mbps }, 66))
	down.Style.FlexShrink = core.NoShrink
	trigger.Children = []core.Node{
		icon(lucide.Monitor(), 16, muted), device, titleSignal(func() int { return info.title.Get().signal }),
		ifFits(460, down),
		ifFits(650, metric("title-resolution", resolution, 0)),
		ifFits(550, metric("title-fps", func() string { return info.title.Get().fps }, 44)),
	}
	return core.Group{trigger, info.popup(open, trigger.Ref, false, true)}
}

func titleSignal(level func() int) core.View {
	bars := row(2)
	bars.TestID = "title-signal"
	bars.Style.AlignItems, bars.Style.FlexShrink = core.AlignEnd, core.NoShrink
	for i := 1; i <= 4; i++ {
		bars.Children = append(bars.Children, core.View{
			Style: core.Style{Width: core.Pt(2), Height: core.Pt(core.Points(3 * i)), CornerRadius: 1},
			ClassFunc: func() string {
				if i > level() {
					return "bg-text/20"
				}
				return "bg-success"
			},
		})
	}
	return bars
}
