package desktop

import (
	"strconv"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/video"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

var frameModes = [...]struct {
	value    display.Mode
	id, name string
}{
	{display.Auto, "mode-auto", "自动"},
	{display.HighDefinition, "mode-hd", "高清"},
	{display.Smooth, "mode-smooth", "流畅"},
	{display.DataSaver, "mode-saver", "省流"},
}

var encodingChoices = []base.SelectItem{
	{Value: "", Title: "自动"}, {Value: "tight", Title: "Tight"},
	{Value: "zrle", Title: "ZRLE"}, {Value: "raw", Title: "Raw"},
	{Value: "h264", Title: "H.264"},
}

func modeName(mode display.Mode) string {
	for _, choice := range frameModes {
		if choice.value == mode {
			return choice.name
		}
	}
	return string(mode)
}

func displaySummary(p display.Preferences) string {
	encoding := "自动编码"
	for _, choice := range encodingChoices {
		if p.Encoding != "" && p.Encoding == choice.Value {
			encoding = choice.Title
		}
	}
	summary := modeName(p.Quality) + " · " + strconv.Itoa(p.FPS()) + " FPS · " + encoding
	if p.Playback.SoftwareOnly {
		summary += " · 软件解码"
	}
	if p.Playback.Muted {
		summary += " · 静音"
	} else if p.Playback.Attenuation > 0 {
		summary += " · 音量 " + strconv.Itoa(p.Playback.Volume()) + "%"
	}
	return summary
}

func (c *deviceCenter) displayDraft() display.Preferences {
	playback := c.playback.Get()
	if !c.appleHighPerformance.Get() || !c.directTCP() {
		playback = video.Playback{SoftwareOnly: playback.SoftwareOnly}
	}
	return display.Preferences{Playback: playback, Quality: display.Mode(c.quality.Get()), MaxFPS: display.ParseFPS(c.maxFPS.Get()), Encoding: c.encoding.Get()}
}

func (c *deviceCenter) directTCP() bool {
	return c.transport.Get() == "" && c.proxy.kind.Get() == ""
}

func (c *deviceCenter) applePerformanceOption(*core.Scope) core.Node {
	return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
		toggle("apple-high-performance", "Apple 高性能屏幕共享（HEVC）", c.appleHighPerformance, c.busy.Get),
		core.Show{When: c.appleHighPerformance.Get, Then: func(*core.Scope) core.Node {
			displays := c.choiceField("apple-displays", "虚拟显示器", c.appleDisplays, []base.SelectItem{
				{Value: "1", Title: "1 台"}, {Value: "2", Title: "2 台"},
			}, c.appleDisplays.Set)
			displays.Style = core.Style{Gap: 5, Width: core.Pt(88)}
			hint := core.Text{TestID: "apple-high-performance-hint", Class: muted, Style: hintType.Merge(grow), ContentFunc: func() string {
				if auth := c.auth.Get(); c.tls.Get() || auth != rfb.AuthAuto && auth != rfb.AuthApple {
					return "高性能模式需使用自动协商或 Apple 屏幕共享认证，且不支持严格 TLS。按当前设置将使用标准 VNC。"
				}
				return "远端显示器可能变黑。本机音频不可用时仍可查看画面。高性能模式不可用时自动回退到标准 VNC，标准 Apple 认证不加密画面。"
			}}
			return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{row(12, displays, hint), audioControls("device", c.playback.Get, c.playback.Set, c.busy.Get)}}
		}},
	}}
}

func (c *deviceCenter) displayFields() core.View {
	modes := make([]base.SelectItem, 0, len(frameModes))
	for _, mode := range frameModes {
		modes = append(modes, base.SelectItem{Value: string(mode.value), Title: mode.name})
	}
	quality := c.choiceField("quality", "画面模式", c.quality, modes, c.quality.Set)
	encoding := c.choiceField("encoding", "首选编码", c.encoding, encodingChoices, c.encoding.Set)
	fps := field("max-fps", "", c.maxFPS)
	fps.PlaceholderFunc = func() string {
		return "默认 " + strconv.Itoa(display.Mode(c.quality.Get()).MaxFPS())
	}
	c.loginFields(&fps)
	return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{
		row(10, quality, labeled("帧率上限", fps), encoding),
		checkbox("device-hardware", "优先使用硬件解码（H.264 / HEVC）", func() bool { return !c.playback.Get().SoftwareOnly }, func(on bool) { p := c.playback.GetUntracked(); p.SoftwareOnly = !on; c.playback.Set(p) }, c.busy.Get),
		core.Text{Class: muted, Style: hintType, ContentFunc: func() string {
			switch c.encoding.Get() {
			case "h264":
				if !h264.Available() {
					return "未找到可用的 FFmpeg 解码库，本次将使用常规编码。"
				}
				if c.isKasmVNC() {
					return "需在 KasmVNC 启用 H.264 软件编码，否则使用常规编码。"
				}
				return "H.264 为有损视频，服务端需支持 Open H.264。"
			case "raw":
				return "Raw 占用带宽较多，建议仅在高速局域网使用。"
			}
			return "帧率可填 1–60，留空跟随模式。实际编码由服务器选择。"
		}},
	}}
}
