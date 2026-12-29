package desktop

import (
	"strconv"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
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
	return modeName(p.Quality) + " · " + strconv.Itoa(p.FPS()) + " FPS · " + encoding
}

func (c *deviceCenter) displayDraft() display.Preferences {
	return display.Preferences{Quality: display.Mode(c.quality.Get()), MaxFPS: display.ParseFPS(c.maxFPS.Get()), Encoding: c.encoding.Get()}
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
