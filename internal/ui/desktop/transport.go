package desktop

import (
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (c *deviceCenter) isKasmVNC() bool { return c.transport.Get() == webvnc.KasmVNC }

func (c *deviceCenter) addressInputs(host, port *core.Input) {
	port.PlaceholderFunc = func() string { return webvnc.DefaultPort(c.transport.Get()) }
	// Split pasted endpoints immediately. Let typed ports finish before
	// splitting them on blur, save or submit.
	var pasted bool
	host.OnPaste = func(e core.PasteEvent) { pasted = strings.Contains(e.Text, ":") }
	host.OnChange = func(value string) {
		c.host.Set(value)
		if pasted {
			pasted = false
			c.splitAddress()
		}
	}
	host.OnBlur = func() { c.splitAddress() }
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
	if mode == webvnc.KasmVNC {
		// WSS and KasmVNC can use the same reverse-proxy route.
		endpoint := webvnc.Endpoint{Transport: mode}
		if previous == "wss" {
			endpoint.Path = c.webPath.Get()
		}
		c.webPath.Set(endpoint.EscapedPath())
		c.auth.Set(rfb.AuthAuto)
		c.tls.Set(false)
		c.files.Set(false)
		c.separateDownloads.Set(false)
		c.retryWithoutFiles.Set(false)
	} else if mode == "" || (previous == webvnc.KasmVNC && mode != "wss") {
		c.webPath.Set("")
	}
	if !c.canImportCA() {
		c.ca.Set("")
	}
	c.password.Set("")
	c.msg.Set("")
}

// Submit and save can run before a native input loses focus.
func (c *deviceCenter) splitAddress() bool {
	raw := strings.TrimSpace(c.host.Get())
	scheme, _, isURL := strings.Cut(raw, "://")
	// A bare IPv6 address has no port. Keep the separate port field for it
	// and for all other hosts without an explicit port.
	if !isURL && strings.Count(raw, ":") != 1 && !strings.Contains(raw, "]:") {
		return true
	}
	args := []string{"--host", raw}
	// A WSS URL alone does not specify whether the gateway uses KasmVNC.
	if isURL && (strings.EqualFold(scheme, "https") || (c.isKasmVNC() && strings.EqualFold(scheme, "wss"))) {
		args = append(args, "--protocol", webvnc.KasmVNC)
	}
	req, err := launch.Parse(args, nil)
	p := req.Profile
	if isURL {
		if err != nil || strings.ContainsAny(raw, "?#") {
			c.msg.Set("请填写 WS、WSS 或 KasmVNC 地址，不要包含用户名、密码、查询参数或片段。")
			return false
		}
		c.setTransport(p.Transport)
		c.webPath.Set(p.WebPath)
	} else if err != nil {
		c.msg.Set("请填写有效的主机和端口，例如 host:5900 或 [::1]:5900。")
		return false
	}
	c.host.Set(p.Host)
	c.port.Set(p.Port)
	c.password.Set("")
	c.msg.Set("")
	return true
}

func transportName(mode string) string {
	switch mode {
	case "":
		return "TCP"
	case webvnc.KasmVNC:
		return "KasmVNC"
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
			return []base.SelectItem{
				{Value: "", Title: "TCP"}, {Value: "ws", Title: "WS"},
				{Value: "wss", Title: "WSS"}, {Value: webvnc.KasmVNC, Title: "KasmVNC"},
			}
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
	return core.View{Style: core.Style{Gap: 5, Width: core.Pt(118)}, Children: []core.Node{
		core.Text{Content: "传输协议", Class: detailLabel, Style: fieldLabelType}, picker,
	}}
}

func (c *deviceCenter) webPathField(*core.Scope) core.Node {
	path := field("web-path", "", c.webPath)
	path.PlaceholderFunc = func() string {
		if c.isKasmVNC() {
			return (webvnc.Endpoint{Transport: webvnc.KasmVNC}).EscapedPath()
		}
		return "/ 或 /websockify"
	}
	c.loginFields(&path)
	return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		row(0, labeled("WebSocket 路径", path)),
		core.Text{TestID: "transport-hint", Class: muted, Style: hintType, ContentFunc: func() string {
			switch c.transport.Get() {
			case webvnc.KasmVNC:
				return "通过 WSS 直连 KasmVNC 并验证证书。默认路径为 /websockify。"
			case "wss":
				return "WSS 加密到网关并验证证书。高级选项中的 TLS 用于网关后的 VNC 服务。"
			}
			return "WS 不加密到网关的连接。仅在可信网络或加密隧道中使用。"
		}},
	}}
}
