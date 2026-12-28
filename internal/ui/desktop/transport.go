package desktop

import (
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (c *deviceCenter) addressInputs(host, port *core.Input) {
	port.PlaceholderFunc = func() string { return webvnc.DefaultPort(c.transport.Get()) }
	// Split complete pasted URLs immediately, without rewriting a hostname
	// while the user is still typing it.
	var pastedURL bool
	host.OnPaste = func(e core.PasteEvent) { pastedURL = strings.Contains(e.Text, "://") }
	host.OnChange = func(value string) {
		c.host.Set(value)
		if pastedURL {
			pastedURL = false
			c.splitWebAddress()
		}
	}
	host.OnBlur = func() { c.splitWebAddress() }
}

func (c *deviceCenter) setTransport(mode string) {
	previous := c.transport.Get()
	if previous == mode {
		return
	}
	if port := c.port.Get(); port == "" || port == webvnc.DefaultPort(previous) {
		c.port.Set(webvnc.DefaultPort(mode))
	}
	c.transport.Set(mode)
	if mode == "" {
		c.webPath.Set("")
	}
	if !c.canImportCA() {
		c.ca.Set("")
	}
	c.password.Set("")
	c.msg.Set("")
}

// Submit and save can run before a native input loses focus.
func (c *deviceCenter) splitWebAddress() bool {
	raw := strings.TrimSpace(c.host.Get())
	if !strings.Contains(raw, "://") {
		return true
	}
	req, err := launch.Parse([]string{raw}, nil)
	p := req.Profile
	if err != nil || (p.Transport != "ws" && p.Transport != "wss") || strings.ContainsAny(raw, "?#") {
		c.msg.Set("请填写 WS 或 WSS 地址，不要包含用户名、密码、查询参数或片段。")
		return false
	}
	c.setTransport(p.Transport)
	c.host.Set(p.Host)
	c.port.Set(p.Port)
	c.webPath.Set(p.WebPath)
	c.password.Set("")
	c.msg.Set("")
	return true
}

func transportName(mode string) string {
	if mode == "" {
		return "TCP"
	}
	return strings.ToUpper(mode)
}

func (c *deviceCenter) transportPicker() core.View {
	current := func() string { return transportName(c.transport.Get()) }
	style := buttonBase("", "", nil).Style
	style.JustifyContent, style.Height = core.JustifySpaceBetween, core.Pt(34)
	picker := base.Select{
		TestID: "transport", LabelFunc: func() string { return "传输协议，" + current() },
		Disabled: c.busy.Get, Value: func() *string { s := c.transport.Get(); return &s },
		Items: func() []base.SelectItem {
			return []base.SelectItem{{Value: "", Title: "TCP"}, {Value: "ws", Title: "WS"}, {Value: "wss", Title: "WSS"}}
		},
		OnChange: func(value *string) {
			if value != nil {
				c.setTransport(*value)
			}
		},
		Class: "bg-inset hover:bg-surface-hover text-text", Style: style,
		Trigger:    core.Group{core.Text{TestID: "transport-current", ContentFunc: current, Style: fieldLabelType}, icon(lucide.ChevronsUpDown(), 14, muted)},
		PopupClass: glassSurface, PopupStyle: glassPopup(5, 10), Margin: 8,
		ItemClass: "text-text hover:bg-surface-hover focus:bg-secondary", ItemStyle: menuItemStyle(),
		RenderItem: func(entry base.SelectEntry) core.Node {
			return core.Group{text(entry.Title, 13, ink), menuCheck(func() bool { return c.transport.Get() == entry.Value })}
		},
	}
	return core.View{Style: core.Style{Gap: 5, Width: core.Pt(108)}, Children: []core.Node{
		core.Text{Content: "传输协议", Class: detailLabel, Style: fieldLabelType}, picker,
	}}
}

func (c *deviceCenter) webPathField(*core.Scope) core.Node {
	path := field("web-path", "/ 或 /websockify", c.webPath)
	c.loginFields(&path)
	return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		row(0, labeled("WebSocket 路径", path)),
		core.Text{TestID: "transport-hint", Class: muted, Style: hintType, ContentFunc: func() string {
			if c.transport.Get() == "wss" {
				return "WSS 加密到网关并验证证书。高级选项中的 TLS 用于网关后的 VNC 服务。"
			}
			return "WS 不加密到网关的连接。仅在可信网络或加密隧道中使用。"
		}},
	}}
}
