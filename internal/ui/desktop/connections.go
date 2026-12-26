package desktop

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (v *viewer) connectionForm(cx *core.Scope, edit bool) core.Node {
	name := field("name", "可选", v.name)
	host, port := field("host", "主机名或 IP 地址", v.host), field("port", "5900", v.port)
	user, pass := field("user", "可选", v.user), field("password", "仅用于本次连接", v.password)
	pass.Masked = true
	host.AutoFocus = edit || v.editing.GetUntracked() == nil
	pass.AutoFocus = !host.AutoFocus
	v.loginFields(&name, &host, &port, &user, &pass)
	portField := labeled("端口", port)
	portField.Style.FlexBasis, portField.Style.FlexGrow = core.Pt(80), 0

	back := button("show-favorites", "收藏的连接", lucide.ChevronLeft(), v.showFavorites)
	back.Disabled = v.busy.Get
	back.Class = "text-accent hover:bg-secondary"
	fresh := iconButton("new", "重置为新连接", lucide.RotateCcw(), v.newConnection)
	fresh.Disabled = v.busy.Get
	heading := core.Text{Class: "text-text", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold, FlexGrow: 1}, ContentFunc: func() string {
		if edit {
			return "编辑连接"
		}
		if v.editing.Get() != nil {
			return "连接远程桌面"
		}
		return "新建连接"
	}}
	title := row(10, icon(lucide.MonitorUp(), 22, teal), heading)
	title.Style.Margin.Bottom = 4
	var actions core.View
	if edit {
		actions = row(8, core.View{Style: grow}, button("cancel-edit", "取消", nil, v.showFavorites),
			primary(button("update-favorite", "更新收藏", nil, v.submit)))
	} else {
		title.Children = append(title.Children, fresh)
		actions = row(8, core.Dynamic(v.favoriteButton), core.View{Style: grow}, core.Dynamic(func(*core.Scope) core.Node {
			if v.busy.Get() {
				return button("cancel", "连接中 · 取消", lucide.X(), v.cancelDial)
			}
			return primary(button("connect", "连接", nil, v.submit))
		}))
	}
	actions.Style.Margin.Top = 4
	errorBox := core.Show{When: func() bool { return v.msg.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Text{TestID: "error", Class: "text-danger", ContentFunc: v.msg.Get, Style: core.Style{FontSize: 13}},
			core.Show{When: func() bool { return !edit && v.files.Get() && !v.viewOnly.Get() && !v.busy.Get() }, Then: func(*core.Scope) core.Node {
				return button("desktop-only", "仅连接桌面", lucide.Monitor(), func() { v.files.Set(false); v.submit() })
			}},
		}}
	}}
	form := core.View{TestID: "connection-form", Class: glassSurface, Style: core.Style{
		Gap: 14, Padding: core.All(24), CornerRadius: 14, BorderWidth: 1, ShadowColor: core.RGBA(0x142337, .05), ShadowRadius: 10, ShadowOffset: core.Point{Y: 3},
	}, Children: []core.Node{
		title, row(0, labeled("名称", name)), row(12, labeled("主机", host), portField),
		v.credentialFields(cx, labeled("用户名", user), labeled("密码", pass)),
		core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Dynamic(v.advancedButton),
			core.Show{When: v.advanced.Get, Then: v.advancedOptions},
			core.Text{Class: "text-text-muted", Style: core.Style{FontSize: 12}, ContentFunc: func() string {
				if v.tls.Get() {
					return "严格模式下只连接证书受信任的 TLS 服务器。"
				}
				return "优先使用 TLS。普通 VNC 仅适用于可信网络或加密隧道。"
			}},
		}},
		errorBox, actions,
	}}
	return core.Scroll{Style: grow, Children: []core.Node{
		core.View{Style: core.Style{MinHeight: core.Pct(100), Padding: core.All(16), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(460), Gap: 8}, Children: []core.Node{
				core.Show{When: func() bool { return !edit && len(v.favorites.Get()) > 0 }, Then: func(*core.Scope) core.Node { return row(0, back) }},
				form,
			}},
		}},
	}}
}

// Stack narrow fields without remounting inputs on resize.
func (v *viewer) credentialFields(cx *core.Scope, user, password core.View) core.View {
	if v.page.Get() == editPage {
		return row(0, user)
	}
	return core.View{StyleFunc: func() core.Style {
		if cx.Env().Window().Width < 430 {
			return core.Style{Gap: 12}
		}
		return core.Style{Direction: core.Row, Gap: 12}
	}, Children: []core.Node{user, password}}
}

func (v *viewer) advancedButton(*core.Scope) core.Node {
	label, chevron := "高级选项", lucide.ChevronRight()
	if v.advanced.Get() {
		chevron = lucide.ChevronDown()
	} else {
		if kind := v.proxy.kind.Get(); kind != "" {
			label += " · " + proxyName(kind)
		}
		if v.viewOnly.Get() {
			label += " · 只读"
		} else if v.separateDownloads.Get() {
			label += " · 独立下载已开启"
		}
		if v.autoReconnect.Get() {
			label += " · 自动重连"
		}
	}
	show := button("advanced", label, chevron, func() { v.advanced.Set(!v.advanced.Get()) })
	show.Disabled = v.busy.Get
	show.Expanded = v.advanced.Get
	show.Style.JustifyContent = core.JustifyStart
	show.Style.Padding = core.Symmetric(5, 0)
	show.Class = "text-accent"
	return show
}

func (v *viewer) advancedOptions(*core.Scope) core.Node {
	return core.View{Style: core.Style{Gap: 10, Margin: core.Edges{Bottom: 8}}, Children: []core.Node{
		core.Dynamic(v.proxyOptions),
		core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
			toggle("tls", "仅允许受信任的 TLS 连接", v.tls, v.busy.Get),
			row(22, toggle("view-only", "只读查看", v.viewOnly, v.busy.Get), toggle("auto-reconnect", "自动重连", v.autoReconnect, v.busy.Get)),
			core.Show{When: v.autoReconnect.Get, Then: func(*core.Scope) core.Node {
				return text("本次会话保留凭据。断线后每 2 秒重试，最多 3 次。临时信任时需手动重连，文件任务不会自动恢复。", 12, muted)
			}},
		}},
		core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if v.viewOnly.Get() {
					return toggle("enable-files", "只读查看已停用文件传输", core.NewSignal(cx, false), func() bool { return true })
				}
				return toggle("enable-files", "x11vnc 文件传输", v.files, v.busy.Get)
			}),
			core.Show{When: func() bool { return v.files.Get() && !v.viewOnly.Get() }, Then: func(*core.Scope) core.Node {
				return core.View{Style: core.Style{Margin: core.Edges{Left: 22}, Gap: 4}, Children: []core.Node{
					toggle("separate-downloads", "独立下载连接（需 x11vnc -shared）", v.separateDownloads, v.busy.Get),
					core.Show{When: v.separateDownloads.Get, Then: func(*core.Scope) core.Node {
						return text("使用相同凭据再次连接，减少下载时的画面延迟。若服务器不允许共享，可能断开桌面连接。", 12, muted)
					}},
				}}
			}},
		}},
	}}
}
