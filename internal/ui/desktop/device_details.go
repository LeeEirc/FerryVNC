package desktop

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (c *deviceCenter) deviceDetails(cx *core.Scope, p app.Profile, remove bool) core.Node {
	heading := "设备信息"
	if remove {
		heading = "删除设备"
	}
	title := core.Text{Content: heading, Class: ink, Style: panelType.Merge(core.Style{FlexGrow: 1})}
	closePanel := iconButton("close-details", "关闭", lucide.X(), c.closeDrawer)
	content := core.View{Style: core.Style{Gap: 18, FlexGrow: 1}, Children: []core.Node{row(8, title, closePanel)}}
	if !remove {
		content.Children = append(content.Children, core.View{
			Style:    core.Style{CornerRadius: 12, Overflow: core.Hidden},
			Children: []core.Node{deviceArt(c.artIndex(p), 114)},
		})
	}
	name, address := p.DisplayName(), p.DisplayAddress()
	identity := core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
		core.Text{Content: name, Class: ink, Selectable: core.SelectableOn, MaxLines: 2, EllipsizeMode: core.EllipsizeMiddle,
			Style: deviceNameType(22)},
	}}
	if address != name {
		identity.Children = append(identity.Children, core.Text{Content: address, Class: muted, Selectable: core.SelectableOn,
			Style: addressType})
	}
	if remove && p.User != "" {
		identity.Children = append(identity.Children, infoRow("用户名", core.Text{Content: p.User, MaxLines: 2}))
	}
	if remove && p.Proxy.Kind != "" {
		identity.Children = append(identity.Children, deviceRouteRow(p))
	}
	content.Children = append(content.Children, identity)
	if remove {
		content.Children = append(content.Children, text("将从 FerryVNC 删除这台设备的连接设置。远程电脑和文件不受影响。", 14, ink))
		if p.RememberPassword {
			content.Children = append(content.Children, text("如果没有其他设备记住这份 VNC 密码，FerryVNC 也会从系统凭据库中删除它。", 13, muted))
		}
	} else {
		content.Children = append(content.Children, deviceSettingsSummary(p))
		if p.CAPEM != "" {
			content.Children = append(content.Children, infoRow("自定义 CA", core.Text{Content: p.CAName(), MaxLines: 2}))
		}
		if p.Identity.Fingerprint != "" {
			forget := button("forget-identity", "忘记指纹", nil, func() {
				c.updateDevice(p.ID, func(current *app.Profile) {
					if current.Identity == p.Identity {
						current.Identity = app.ServerIdentity{}
					}
				})
				if saved, ok := c.savedDevice(p.ID); ok {
					c.showDetails(saved)
				}
			})
			content.Children = append(content.Children, core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
				row(8, text(p.Identity.Method+" · SHA-256", 13, muted), core.View{Style: grow}, forget),
				core.Text{TestID: "saved-fingerprint", Content: p.Identity.Fingerprint, Selectable: core.SelectableOn, Style: core.Style{FontFamily: monoFamily, FontSize: 13}},
			}})
		}
	}
	message := core.Show{When: func() bool { return c.msg.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{TestID: "detail-error", Class: danger, ContentFunc: c.msg.Get, Style: core.Style{FontSize: 13}}
	}}
	actions := core.Dynamic(func(*core.Scope) core.Node {
		window := c.windows.Get()[p.ID]
		open := window != nil
		label := "连接"
		footer := core.View{Style: core.Style{Gap: 12}}
		if open && !window.openedAs.SameLogin(p) {
			label = "查看原窗口"
			note := text("原窗口仍使用 "+window.openedAs.DisplayAddress()+" 的原登录设置。关闭原窗口后重新连接，新设置才会生效。", 13, muted)
			note.TestID = "original-window"
			footer.Children = append(footer.Children, note)
		} else if open {
			label = "显示窗口"
			footer.Children = append(footer.Children, text("编辑将在下次连接时生效。请先关闭设备窗口再删除。", 13, muted))
		}
		if remove {
			cancel := button("cancel-remove", "取消", nil, func() { c.showDetails(p) })
			confirm := primary(button("confirm-remove", "删除设备", nil, func() { c.removeDevice(p) }))
			confirm.Class = "bg-danger text-surface hover:bg-danger/90"
			confirm.Disabled = func() bool { return c.deviceOpen(p) }
			footer.Children = append(footer.Children, row(10, core.View{Style: grow}, cancel, confirm))
			return footer
		}
		edit := toolbarButton("detail-edit", "编辑设备", lucide.Pencil(), func() { c.editDevice(p) })
		copyDevice := toolbarButton("detail-copy", "复制设备", lucide.Copy(), func() { c.duplicateDevice(p) })
		trash := toolbarButton("detail-remove", "删除设备", lucide.Trash(), func() { c.confirmRemoval(p) })
		trash.Class = "text-danger hover:bg-danger/10"
		trash.Disabled = func() bool { return c.deviceOpen(p) }
		connect := primary(button("detail-connect", label, lucide.ArrowUpRight(), func() { c.connectDevice(p) }))
		footer.Children = append(footer.Children, row(6, edit, copyDevice, trash, core.View{Style: grow}, connect))
		return footer
	})
	return core.Scroll{TestID: "device-details", Style: grow, Children: []core.Node{
		core.View{Style: core.Style{MinHeight: core.Pct(100), Padding: core.All(24), Gap: 18},
			Children: []core.Node{content, message, actions}},
	}}
}

func deviceRouteRow(p app.Profile) core.Node {
	via := proxyName(p.Proxy.Kind)
	if gateway, err := p.Proxy.Gateway(); err == nil && gateway != "" {
		via += " · " + gateway
	}
	return infoRow("连接方式", core.Text{Content: via, MaxLines: 2})
}

func deviceSettingsSummary(p app.Profile) core.Node {
	last := "尚未连接"
	if p.LastConnected > 0 {
		last = time.Unix(p.LastConnected, 0).Format("2006-01-02 15:04")
	}
	auth := profileAuthName(p)
	if p.TLS {
		auth += " · 严格 TLS"
	}
	mode := "允许控制"
	if p.ViewOnly {
		mode = "只读查看"
	}
	files := "关闭"
	if p.Files && !p.ViewOnly {
		files = "开启"
		if p.X11VNCFiles {
			files += " · " + x11VNCFilesLabel
		}
		if p.SeparateDownloads {
			files += " · 独立下载"
		}
	}
	reconnect := "关闭"
	if p.AutoReconnect {
		reconnect = "开启"
	}
	summary := core.View{Style: core.Style{Gap: 11}, Children: []core.Node{
		infoRow("最近连接", core.Text{Content: last, Style: core.Style{FontVariant: core.FontTabularNums}}),
		core.View{Class: "bg-border", Style: core.Style{Height: core.Pt(1)}},
	}}
	if p.User != "" {
		summary.Children = append(summary.Children, infoRow("用户名", core.Text{Content: p.User, Selectable: core.SelectableOn}))
	}
	if p.Transport != "" {
		summary.Children = append(summary.Children, infoRow("传输协议", core.Text{Content: transportName(p.Transport)}))
	}
	if p.Display != (display.Preferences{}) {
		summary.Children = append(summary.Children, infoRow("画面偏好", core.Text{TestID: "display-summary", Content: displaySummary(p.Display)}))
	}
	summary.Children = append(summary.Children,
		infoRow("认证偏好", core.Text{Content: auth, MaxLines: 2}),
		deviceRouteRow(p),
		infoRow("操作模式", core.Text{Content: mode}),
		infoRow("文件传输", core.Text{Content: files}),
		infoRow("自动重连", core.Text{Content: reconnect}))
	return summary
}
