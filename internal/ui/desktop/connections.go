package desktop

import (
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const x11VNCFilesLabel = "x11vnc 文件传输兼容"

func (c *deviceCenter) connectionForm(cx *core.Scope, edit bool) core.Node {
	name := field("name", "可选", c.name)
	host, port := field("host", "主机、主机:端口或服务地址", c.host), field("port", "", c.port)
	user, pass := field("user", "", c.user), field("password", "", c.password)
	user.PlaceholderFunc = func() string {
		if c.isKasmVNC() {
			return "可在连接时填写"
		}
		if auth := c.auth.Get(); auth == rfb.AuthApple || auth == rfb.AuthMSLogon || auth == rfb.AuthTLSPlain {
			return "必填"
		}
		return "可选"
	}
	pass.PlaceholderFunc = func() string {
		if p := c.profile(); p.RememberPassword {
			if p.PasswordPending {
				return "登录成功后保存"
			}
			return "留空使用已保存密码"
		}
		return "仅用于本次连接"
	}
	pass.Masked = true
	host.AutoFocus = edit || c.editing.GetUntracked() == nil
	pass.AutoFocus = !host.AutoFocus
	c.loginFields(&name, &host, &port, &user, &pass)
	c.addressInputs(&host, &port)
	portField := labeled("端口", port)
	portField.Style.FlexBasis, portField.Style.FlexGrow = core.Pt(80), 0

	back := iconButton("show-favorites", "关闭", lucide.X(), c.closeDrawer)
	back.Disabled = c.busy.Get
	back.Class = "text-accent hover:bg-secondary"
	fresh := iconButton("new", "重置为新连接", lucide.RotateCcw(), c.newConnection)
	fresh.Disabled = c.busy.Get
	heading := core.Text{Class: "text-text", Style: panelType.Merge(core.Style{FlexGrow: 1}), ContentFunc: func() string {
		if c.page.Get() == addPage {
			return "添加设备"
		}
		if edit {
			return "编辑设备"
		}
		if c.editing.Get() != nil {
			return "连接远程桌面"
		}
		return "快速连接"
	}}
	title := row(10, icon(lucide.MonitorUp(), 22, teal), heading)
	title.Style.Margin.Bottom = 4
	var actions core.View
	if edit {
		actions = row(8, core.View{Style: grow}, button("cancel-edit", "取消", nil, c.closeDrawer),
			primary(button("update-favorite", "保存", nil, c.submit)))
	} else {
		title.Children = append(title.Children, fresh, back)
		actions = row(8, core.Dynamic(c.saveDeviceButton), core.View{Style: grow}, core.Dynamic(func(*core.Scope) core.Node {
			if c.busy.Get() {
				return button("cancel", "取消连接", lucide.X(), c.cancelDial)
			}
			return primary(button("connect", "连接", nil, c.submit))
		}))
	}
	actions.Style.Margin = core.Edges{Left: 24, Right: 24, Top: 10, Bottom: 16}
	actions.Style.FlexShrink = core.NoShrink
	status := core.Dynamic(func(*core.Scope) core.Node {
		if c.busy.Get() {
			return core.Text{TestID: "connection-stage", Class: muted, Style: hintType, ContentFunc: c.connectionStage}
		}
		if c.msg.Get() == "" {
			return nil
		}
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Text{TestID: "error", Class: "text-danger", ContentFunc: c.msg.Get, Style: core.Style{FontSize: 13}},
			core.Show{When: func() bool { return !edit && !c.busy.Get() && c.diagnostic.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return detailDisclosure("protocol-diagnostics", "协商详情", diagnosticReport(c.diagnostic.Get))
			}},
			core.Show{When: func() bool {
				return !edit && c.retryWithoutFiles.Get() && c.files.Get() && !c.viewOnly.Get() && !c.busy.Get()
			}, Then: func(*core.Scope) core.Node {
				return button("desktop-only", "仅连接桌面", lucide.Monitor(), func() { c.files.Set(false); c.submit() })
			}},
		}}
	})
	fields := core.View{StyleFunc: func() core.Style {
		style := core.Style{Gap: 14, Padding: core.Edges{Left: 24, Right: 24, Top: 24, Bottom: 4}}
		if c.advanced.Get() {
			style.Gap, style.Padding.Top = 8, 18
		}
		return style
	}, Children: []core.Node{
		title, row(12, labeled("名称", name), c.transportPicker()), row(12, labeled("主机", host), portField),
		core.Show{When: func() bool { return c.transport.Get() != "" }, Then: c.webPathField},
		c.credentialFields(cx, labeled("用户名", user), labeled("密码", pass)),
		core.Dynamic(c.rememberOption),
		core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Dynamic(c.advancedButton),
			core.Show{When: c.advanced.Get, Then: c.advancedOptions, Else: c.authHintText},
		}},
	}}
	// Keep the action row and validation feedback visible even when all
	// advanced fields are expanded on a short display.
	return core.View{TestID: "connection-form", Class: glassSurface, Style: grow, Children: []core.Node{
		core.Scroll{Style: grow, Children: []core.Node{fields}},
		core.Scroll{Style: core.Style{MaxHeight: core.Pct(30), Margin: core.Edges{Left: 24, Right: 24}}, Children: []core.Node{status}},
		core.View{Class: "bg-border", Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}},
		actions,
	}}
}

// Stack narrow fields without remounting inputs on resize.
func (c *deviceCenter) credentialFields(cx *core.Scope, user, password core.View) core.View {
	if c.editingSettings() {
		return row(0, user)
	}
	return core.View{StyleFunc: func() core.Style {
		if cx.Env().Window().Width < 430 {
			return core.Style{Gap: 12}
		}
		return core.Style{Direction: core.Row, Gap: 12}
	}, Children: []core.Node{user, password}}
}

func (c *deviceCenter) advancedButton(*core.Scope) core.Node {
	label, chevron := "高级选项", lucide.ChevronRight()
	if c.advanced.Get() {
		chevron = lucide.ChevronDown()
	} else {
		if auth := c.auth.Get(); auth != rfb.AuthAuto {
			label += " · " + authName(auth)
		}
		if kind := c.proxy.kind.Get(); kind != "" {
			label += " · " + proxyName(kind)
		}
		if c.directTCP() && c.appleHighPerformance.Get() {
			label += " · Apple 高性能"
			if c.appleDisplays.Get() == "2" {
				label += "（双屏）"
			}
		}
		if c.viewOnly.Get() {
			label += " · 只读"
		} else if c.files.Get() {
			if c.x11VNCFiles.Get() {
				label += " · " + x11VNCFilesLabel
			}
			if c.separateDownloads.Get() {
				label += " · 独立下载已开启"
			}
		}
		if c.autoReconnect.Get() {
			label += " · 自动重连"
		}
		if p := c.displayDraft(); p != (display.Preferences{}) && p.Validate() == nil {
			label += " · " + displaySummary(p)
		}
	}
	show := buttonBase("advanced", label, func() { c.advanced.Set(!c.advanced.Get()) })
	show.Children = []core.Node{icon(chevron, 16, ""), core.Text{
		Content: label, MaxLines: 1, EllipsizeMode: core.EllipsizeTail,
		Style: actionType.Merge(core.Style{FlexShrink: core.Shrink(1)}),
	}}
	show.Disabled = c.busy.Get
	show.Expanded = c.advanced.Get
	show.Style.JustifyContent = core.JustifyStart
	show.Style.Padding = core.Symmetric(5, 0)
	show.Class = "text-accent"
	return show
}

func (c *deviceCenter) advancedOptions(cx *core.Scope) core.Node {
	return core.View{Style: core.Style{Gap: 7}, Children: []core.Node{
		core.Dynamic(c.proxyOptions),
		core.Show{When: c.isKasmVNC, Then: c.kasmAuthOptions, Else: c.authOptions},
		c.displayFields(),
		core.Show{When: c.directTCP, Then: c.applePerformanceOption},
		core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
			row(22, toggle("view-only", "只读查看", c.viewOnly, c.busy.Get), toggle("auto-reconnect", "自动重连", c.autoReconnect, c.busy.Get)),
			core.Show{When: c.autoReconnect.Get, Then: func(*core.Scope) core.Node {
				return text("本次会话保留凭据。断线后每 2 秒重试，最多 3 次。临时信任时需手动重连，文件任务不会自动恢复。", 12, muted)
			}},
		}},
		core.Show{When: func() bool { return !c.isKasmVNC() }, Then: c.fileOptions},
	}}
}

func (c *deviceCenter) fileOptions(*core.Scope) core.Node {
	return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			if c.viewOnly.Get() {
				return toggle("enable-files", "只读查看已停用文件传输", core.NewSignal(cx, false), func() bool { return true })
			}
			return toggle("enable-files", "UltraVNC 文件传输", c.files, c.busy.Get)
		}),
		core.Show{When: func() bool { return c.files.Get() && !c.viewOnly.Get() }, Then: func(*core.Scope) core.Node {
			return core.View{Style: core.Style{Margin: core.Edges{Left: 22}, Gap: 4}, Children: []core.Node{
				toggle("x11vnc-files", x11VNCFilesLabel, c.x11VNCFiles, c.busy.Get),
				core.Show{When: c.x11VNCFiles.Get, Then: func(*core.Scope) core.Node {
					return text("仅用于已开启 -ultrafilexfer 的 x11vnc。登录后首次使用文件传输时查询权限，不改变认证和加密设置。", 12, muted)
				}},
				toggle("separate-downloads", "独立下载连接（需允许多连接）", c.separateDownloads, c.busy.Get),
				core.Show{When: c.separateDownloads.Get, Then: func(*core.Scope) core.Node {
					return text("使用相同凭据再次连接，减少下载时的画面延迟。若服务器不允许共享，可能断开桌面连接。", 12, muted)
				}},
			}}
		}},
	}}
}
