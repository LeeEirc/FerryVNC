package desktop

import (
	"strconv"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

// Apply decoder, encoding and FPS preferences in a single update.
func sessionDisplayDialog(open *core.Signal[bool], prefs *core.Signal[display.Preferences], s *session.Session) core.Node {
	return core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		apple := s.Negotiated().AppleHighPerformance()
		initial := prefs.GetUntracked()
		codec := core.NewSignal(cx, initial.Encoding)
		blocked := core.NewSignal(cx, "")
		// Only watch while the dialog is open. A resize can undo a size
		// restriction, but a decoder fallback lasts until the next login.
		refresh := func() bool {
			switch {
			case !h264.Available():
				blocked.Set("FFmpeg 解码库不可用，无法选择 H.264。")
				return false
			case s.VideoStatus().H264Disabled:
				blocked.Set("本次连接已停用 H.264，重新连接后可再试。")
				return false
			case !h264.ValidSize(s.Size()):
				blocked.Set("远端桌面过大，降低远端分辨率后可再试 H.264。")
			default:
				blocked.Set("")
			}
			return true
		}
		if !apple {
			var sample func()
			sample = func() {
				if refresh() {
					cx.AfterFunc(250*time.Millisecond, sample)
				}
			}
			sample()
		}
		hardware := core.NewSignal(cx, !initial.Playback.SoftwareOnly)
		fps := core.NewSignal(cx, "")
		if initial.MaxFPS != 0 {
			fps.Set(strconv.Itoa(initial.MaxFPS))
		}
		dismiss := func() { open.Set(false) }
		draft := func() display.Preferences {
			p := prefs.Get()
			p.Playback.SoftwareOnly = !hardware.Get()
			p.MaxFPS = display.ParseFPS(fps.Get())
			// Changing FPS or hardware must not erase the user's codec
			// preference for automatic reconnect.
			if codec.Get() != "h264" || blocked.Get() == "" {
				p.Encoding = codec.Get()
			}
			return p
		}
		invalid := func() bool { return draft().Validate() != nil }
		apply := func() {
			if !apple && codec.Get() == "h264" {
				refresh() // a fallback can precede the next sample
			}
			if !invalid() {
				prefs.Set(draft())
				dismiss()
			}
		}
		codecs := row(4)
		for _, c := range encodingChoices {
			id := c.Value
			if id == "" {
				id = "auto"
			}
			b := presetButton("codec-"+id, c.Title, c.Value, codec)
			if c.Value == "h264" {
				b.Disabled = func() bool { return blocked.Get() != "" }
			}
			b.Selected = func() bool {
				value := draft().Encoding
				if value == "h264" && blocked.Get() != "" {
					value = ""
				}
				return c.Value == value
			}
			codecs.Children = append(codecs.Children, b)
		}
		hint := core.Text{TestID: "session-codec-hint", Class: muted, Style: hintType, ContentFunc: func() string {
			if reason := blocked.Get(); reason != "" {
				return reason
			}
			switch codec.Get() {
			case "h264":
				return "H.264 适合动态画面，需要服务端支持。"
			case "raw":
				return "Raw 占用带宽较多，建议在高速局域网使用。"
			}
			return "服务端决定实际编码，可在连接诊断中查看。"
		}}
		limit := field("session-fps", "跟随画面模式", fps)
		limit.Style.Width = core.Pt(128)
		limit.Label, limit.Invalid = "帧率上限", invalid
		limit.OnSubmit = func(string) { apply() }
		rates := row(4, presetButton("fps-auto", "自动", "", fps))
		for _, value := range []string{"15", "24", "30", "60"} {
			rates.Children = append(rates.Children, presetButton("fps-"+value, value, value, fps))
		}
		validation := core.Dynamic(func(*core.Scope) core.Node {
			if invalid() {
				return text("请输入 1–60 的整数，留空跟随画面模式。", 12, danger)
			}
			return text("留空或选择自动，帧率上限将跟随画面模式。", 12, muted)
		})
		save := primary(button("apply-display", "应用", nil, apply))
		save.Disabled = invalid
		title := "编码与帧率"
		codecSection := core.View{Style: core.Style{Gap: 7}, Children: []core.Node{text("首选编码", 13, ink), codecs, hint}}
		if apple {
			title = "解码与帧率"
			codecSection.Children = []core.Node{text("Apple 高性能模式使用 HEVC，帧率上限控制本地显示。", 12, muted)}
		}
		return sessionDialog("display-dialog", title, dismiss,
			codecSection,
			core.View{Style: core.Style{Gap: 3}, Children: []core.Node{
				toggle("session-hardware", "优先使用硬件解码", hardware, nil),
				text("关闭后使用软件解码。视频流将在下个可用关键帧切换。", 12, muted)}},
			core.View{Style: core.Style{Gap: 7}, Children: []core.Node{
				row(6, text("帧率上限", 13, ink), core.View{Style: grow}, limit, text("FPS", 12, muted)), rates, validation}},
			row(6, text("仅本次会话", 12, muted), core.View{Style: grow}, button("cancel-display", "取消", nil, dismiss), save))
	}}
}

func presetButton(id, label, value string, current *core.Signal[string]) base.Button {
	b := button(id, label, nil, func() { current.Set(value) })
	b.Selected = func() bool { return current.Get() == value }
	b.Class = "bg-inset text-text selected:bg-accent selected:text-accent-text"
	b.Style.Padding = core.Symmetric(7, 3)
	b.Style.FlexGrow, b.Style.FlexBasis = 1, core.Pt(0)
	return b
}

func sessionDialog(id, title string, dismiss func(), body ...core.Node) core.Node {
	style := glassPopup(18, 15)
	style.Width, style.MaxWidth, style.MaxHeight = core.Pt(380), core.Pct(95), core.Pct(94)
	content := []core.Node{core.Text{Content: title, Style: panelType, Class: ink}}
	return base.Dialog{
		TestID: id, Label: title, DefaultOpen: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				dismiss()
			}
		},
		BackdropStyle: core.Style{Background: core.RGBA(0x061216, .28)},
		PopupClass:    "bg-surface border-border text-text", PopupStyle: style,
		Children: []core.Node{core.Scroll{Style: core.Style{MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 16}, Children: append(content, body...)}}}},
	}
}
