package desktop

import (
	"hash/fnv"
	"slices"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (c *deviceCenter) saveDeviceButton(*core.Scope) core.Node {
	p, previous := c.profile(), c.editing.Get()
	label := "保存为设备"
	if previous != nil {
		label = "更新设备"
	}
	save := toolbarButton("favorite", label, lucide.Save(), func() {
		if c.splitAddress() {
			next := c.profile()
			c.saveDevice(previous, &next)
		}
	})
	save.Disabled = func() bool { return c.busy.Get() || previous != nil && *previous == p }
	save.Class = "text-accent hover:bg-secondary"
	return save
}

var sections = []struct {
	id, label string
	symbol    *core.SVG
}{
	app.AllDevices:     {"devices-all", "设备", lucide.Monitor()},
	app.StarredDevices: {"devices-starred", "收藏", lucide.Star()},
	app.RecentDevices:  {"devices-recent", "最近", lucide.Clock3()},
}

func (c *deviceCenter) navigation(compact bool) core.View {
	nav := core.View{Class: "bg-surface/40 contrast-more:bg-surface", Style: core.Style{Width: core.Pt(82), Gap: 8, Padding: core.Symmetric(22, 10)}}
	if compact {
		nav.Style = core.Style{Direction: core.Row, Gap: 4, Padding: core.Symmetric(8, 12)}
	}
	for i, item := range sections {
		section := app.DeviceSection(i)
		b := buttonBase(item.id, item.label, func() { c.section.Set(section) })
		b.Children = []core.Node{icon(item.symbol, 20, ""), text(item.label, 12, "")}
		b.Selected = func() bool { return c.section.Get() == section }
		b.Class = "text-text-muted hover:bg-surface-hover selected:bg-secondary selected:text-accent"
		b.Style.Direction = core.Column
		b.Style.Padding = core.Symmetric(10, 0)
		b.Style.CornerRadius = 10
		if compact {
			b.Style.FlexGrow = 1
		}
		nav.Children = append(nav.Children, b)
	}
	quick := buttonBase("quick-connect", "快速连接", c.newConnection)
	quick.Style.Direction = core.Column
	quick.Style.Padding = core.Symmetric(10, 0)
	quick.Class = "text-text-muted hover:bg-surface-hover"
	quick.Children = []core.Node{icon(lucide.Zap(), 20, ""), text("快速连接", 12, "")}
	if compact {
		quick.Style.FlexGrow = 1
	} else {
		nav.Children = append(nav.Children, core.View{Style: grow})
	}
	nav.Children = append(nav.Children, quick)
	return nav
}

func (c *deviceCenter) searchBox(focused *core.Signal[bool]) core.View {
	search := field("device-search", "搜索名称或地址", c.query)
	search.Label = "搜索设备"
	search.Style.FlexGrow = 1
	search.Style.FlexBasis = core.Pt(0)
	search.Style.BorderWidth = 0
	search.Style.Padding = core.Symmetric(4, 0)
	search.Style.FontSize = 13
	search.Class = ink
	if focused != nil {
		search.AutoFocus = focused.GetUntracked()
		search.OnFocus = func() { focused.Set(true) }
		search.OnBlur = func() { focused.Set(false) }
		search.Style.Height = core.Pt(28)
	}
	box := row(7, icon(lucide.Search(), 16, muted), search, core.Show{When: func() bool { return c.query.Get() != "" }, Then: func(*core.Scope) core.Node {
		return iconButton("clear-search", "清空搜索", lucide.X(), func() { c.query.Set("") })
	}})
	box.Style.Width = core.Pt(230)
	box.Style.Padding = core.Symmetric(0, 10)
	box.Style.CornerRadius = 9
	box.Style.BorderWidth = 1
	box.Class = "bg-surface/70 border-border/70 contrast-more:bg-surface focus-within:border-accent"
	return box
}

func (c *deviceCenter) viewSwitcher() core.View {
	choose := func(list bool) func() {
		return func() {
			if list == c.list.Get() {
				return
			}
			c.list.Set(list)
			if err := c.saveView(list); err != nil {
				c.notice.Set("无法保存视图偏好：" + err.Error())
			}
		}
	}
	grid := iconButton("view-grid", "卡片视图", lucide.LayoutGrid(), choose(false))
	list := iconButton("view-list", "列表视图", lucide.List(), choose(true))
	grid.Selected = func() bool { return !c.list.Get() }
	list.Selected = c.list.Get
	grid.Class = "text-text-muted hover:bg-surface-hover selected:bg-surface selected:text-accent"
	list.Class = grid.Class
	grid.Style.Padding = core.Symmetric(6, 10)
	padding := core.Points(3)
	if c.main != nil {
		grid.Style.Padding = core.Symmetric(4, 8)
		padding = 2
	}
	list.Style.Padding = grid.Style.Padding
	switcher := row(2, grid, list)
	switcher.Class = "bg-inset border-border/60"
	switcher.Style.Padding = core.All(padding)
	switcher.Style.CornerRadius = 9
	switcher.Style.BorderWidth = 1
	return switcher
}

// Single-surface layouts have no desktop title bar to host these actions.
func (c *deviceCenter) header(compact bool) core.View {
	title := core.Text{Class: ink, Style: pageType.Merge(core.Style{FlexGrow: 1}), ContentFunc: func() string { return sections[c.section.Get()].label }}
	box, switcher := c.searchBox(nil), c.viewSwitcher()
	add := primary(button("add-device", "添加设备", lucide.Plus(), c.addDevice))
	add.Style.Padding = core.Symmetric(9, 14)
	add.Style.CornerRadius = 8
	if compact {
		box.Style.Width = core.Pct(100)
		return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{row(8, title, switcher, add), box}}
	}
	return row(12, title, box, switcher, add)
}

func (c *deviceCenter) library(cx *core.Scope, compact bool) core.Node {
	columns := core.NewMemo(cx, func() int {
		width := cx.Env().Window().Width
		if c.list.Get() {
			if width >= 780 {
				return 2
			}
			return 1
		}
		return max(1, min(5, int((width-110)/255)))
	})
	padding := core.Points(26)
	if compact {
		padding = 14
	}
	insets := core.All(padding)
	var header core.Node
	if c.main == nil {
		header = c.header(compact)
	} else {
		insets.Top = 18
	}
	body := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Gap: 18, Padding: insets}, Children: []core.Node{
		header,
		core.Show{When: func() bool { return c.notice.Get() != "" }, Then: func(*core.Scope) core.Node {
			return row(6, core.Text{TestID: "center-notice", Class: danger, Style: core.Style{FontSize: 13, FlexGrow: 1, FlexBasis: core.Pt(0)}, ContentFunc: c.notice.Get}, iconButton("dismiss-notice", "关闭提示", lucide.X(), func() { c.notice.Set("") }))
		}},
		core.Dynamic(func(*core.Scope) core.Node { return c.collection(columns.Get()) }),
	}}
	layout := grow
	if !compact {
		layout.Direction = core.Row
	}
	return core.View{TestID: "device-center", Style: layout, Children: []core.Node{c.navigation(compact), body}}
}

func (c *deviceCenter) collection(cols int) core.Node {
	profiles := app.Devices(c.devices.Get(), c.section.Get(), c.query.Get())
	if len(profiles) == 0 {
		return c.emptyDevices()
	}
	list := c.list.Get()
	content := core.View{Style: core.Style{Gap: 16, Padding: core.Edges{Bottom: 8}}}
	id := "device-grid"
	if list {
		id = "device-list"
		content.Style.Gap = 7
		for _, p := range profiles {
			content.Children = append(content.Children, c.deviceTile(p, true, cols > 1))
		}
	} else {
		for chunk := range slices.Chunk(profiles, cols) {
			line := row(16)
			line.Style.AlignItems = core.AlignStretch
			for _, p := range chunk {
				line.Children = append(line.Children, c.deviceTile(p, false, false))
			}
			for len(line.Children) < cols {
				line.Children = append(line.Children, core.View{Style: grow})
			}
			content.Children = append(content.Children, line)
		}
	}
	return core.Scroll{TestID: id, Style: grow, Children: []core.Node{content}}
}

func (c *deviceCenter) emptyDevices() core.Node {
	label, symbol := "添加第一台设备", lucide.MonitorUp()
	action := button("empty-quick", "快速连接", lucide.Zap(), c.newConnection)
	if strings.TrimSpace(c.query.Get()) != "" {
		label, symbol = "未找到匹配的设备", lucide.SearchX()
		action = button("empty-clear", "清空搜索", nil, func() { c.query.Set("") })
	} else if c.section.Get() != app.AllDevices {
		label, symbol = "还没有收藏的设备", lucide.Star()
		if c.section.Get() == app.RecentDevices {
			label, symbol = "还没有最近连接的设备", lucide.Clock3()
		}
		action = button("empty-all", "查看全部设备", nil, func() { c.section.Set(app.AllDevices) })
	} else {
		add := primary(button("empty-add", "添加设备", lucide.Plus(), c.addDevice))
		return core.View{TestID: "empty-devices", Style: core.Style{FlexGrow: 1, Gap: 16, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			Children: []core.Node{icon(symbol, 48, teal), text(label, 18, ink), row(8, action, add)}}
	}
	action.Class = "text-accent hover:bg-secondary"
	return core.View{TestID: "empty-devices", Style: core.Style{FlexGrow: 1, Gap: 12, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		Children: []core.Node{icon(symbol, 46, muted), text(label, 17, ink), action}}
}

// Keep the same cover when filtering, renaming or sorting a device.
func (c *deviceCenter) artIndex(p app.Profile) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(p.ID))
	return int(h.Sum32() % uint32(len(deviceCovers)))
}

func deviceLine(value string, style core.Style, class string) core.Text {
	return core.Text{Content: value, Class: class, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: style}
}

func (c *deviceCenter) deviceTile(p app.Profile, list, wide bool) core.View {
	name, address := p.DisplayName(), p.DisplayAddress()
	pick := buttonBase("device-info-"+p.ID, name, func() { c.showDetails(p) })
	pick.Style.Padding = core.All(0)
	pick.Style.Gap = 0
	pick.Style.CornerRadius = 0
	pick.Style.Direction = core.Column
	pick.Style.AlignItems = core.AlignStretch
	size := core.Points(16)
	if list {
		size = 14
	}
	title := deviceLine(name, deviceNameType(size), ink)
	detail := deviceLine(address, addressType, muted)
	if name == address {
		detail = deviceLine(proxyName(p.Proxy.Kind), fieldLabelType, muted)
		pick.Tooltip = overflowTooltip(c.cx, &title, 12)
	} else {
		pick.Tooltip = overflowTooltip(c.cx, &detail, 12)
	}
	// Chinese names, IP addresses and route labels use different faces.
	// Reserve matching lines to align the action rows across each card grid.
	title.Style.LineHeight, detail.Style.LineHeight = size+6, 18
	identity := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Gap: 2}, Children: []core.Node{title, detail}}
	copyRow := row(12, icon(lucide.Monitor(), 20, muted), identity)
	copyRow.Style.Padding = core.Symmetric(10, 14)
	if list {
		pick.Style.FlexGrow, pick.Style.FlexBasis = 1, core.Pt(0)
		if wide {
			title.Style.FlexGrow, title.Style.FlexBasis = 1, core.Pt(0)
			detail.Style.FlexGrow, detail.Style.FlexBasis = 1, core.Pt(0)
			auth := deviceLine(profileAuthName(p), fieldLabelType, muted)
			auth.Style.Width, auth.Style.TextAlign = core.Pt(110), core.TextAlignRight
			identity = row(12, title, detail, auth)
			identity.Style.FlexGrow, identity.Style.FlexBasis = 1, core.Pt(0)
			copyRow.Children[1] = identity
		}
	} else {
		pick.Children = []core.Node{deviceArt(c.artIndex(p), 118), core.Dynamic(func(*core.Scope) core.Node {
			v := c.windows.Get()[p.ID]
			if v == nil || !v.ready() || !v.openedAs.SameLogin(p) {
				return nil
			}
			dot := core.View{Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3, Background: core.RGB(0x75eda2)}}
			label := text("已连接", 11, "")
			label.Style.Color = core.RGB(0xffffff)
			live := row(6, dot, label)
			live.TestID = "device-live-" + p.ID
			live.Style.Position, live.Style.Top, live.Style.Left = core.Absolute, core.Pt(10), core.Pt(10)
			live.Style.Background, live.Style.CornerRadius = core.RGBA(0x08172d, .84), 6
			live.Style.Padding = core.Symmetric(4, 9)
			return live
		})}
		copyRow.Style.Padding = core.Edges{Top: 14, Left: 16, Right: 16, Bottom: 5}
	}
	pick.Children = append(pick.Children, copyRow)
	starLabel, starSymbol := "收藏", lucide.Star()
	if p.Starred {
		starLabel, starSymbol = "取消收藏", lucide.StarCheck()
	}
	star := toolbarButton("device-star-"+p.ID, starLabel, starSymbol, func() { c.updateDevice(p.ID, func(d *app.Profile) { d.Starred = !d.Starred }) })
	star.Selected = func() bool { return p.Starred }
	star.Class = "text-text-muted hover:bg-surface-hover selected:text-accent selected:bg-secondary"
	del := desktopMenuItem("device-remove-"+p.ID, "删除设备", func() { c.confirmRemoval(p) })
	del.Disabled = func() bool { return c.deviceOpen(p) }
	more := desktopMenu("device-more-"+p.ID, "更多操作", lucide.Ellipsis(), nil,
		desktopMenuItem("device-edit-"+p.ID, "编辑设备", func() { c.editDevice(p) }),
		desktopMenuItem("device-copy-"+p.ID, "复制设备", func() { c.duplicateDevice(p) }), del)
	if autoLogin(p) {
		manual := desktopMenuItem("manual-login-"+p.ID, "手动登录", func() { c.choose(p, loginPage) })
		manual.Disabled = func() bool { return c.deviceOpen(p) }
		more.Children = append([]core.Node{manual}, more.Children...)
	}
	more.Align = core.AlignEnd
	more.Class = "text-text-muted hover:bg-surface-hover aria-expanded:bg-secondary"
	connect := core.Dynamic(func(*core.Scope) core.Node {
		label := "连接"
		var symbol *core.SVG
		if v := c.windows.Get()[p.ID]; v != nil {
			label, symbol = "显示窗口", lucide.ArrowUpRight()
			if list {
				label = "查看"
				symbol = nil
			}
			switch {
			case !v.openedAs.SameLogin(p):
				label = "查看原窗口"
			case v.ready():
			case v.prompt.Get() != nil || v.warning.Get() != nil:
				label = "待确认"
			case v.busy.Get():
				label = "连接中"
			case v.active.Get().session != nil:
				label = "等待画面"
			default:
				label = "查看错误"
			}
		}
		b := button("device-connect-"+p.ID, label, symbol, func() { c.connectDevice(p) })
		b.Class = "text-accent bg-surface border-border/80 hover:bg-secondary"
		b.Style.Padding = core.Symmetric(5, 14)
		b.Style.BorderWidth = 1
		if list && c.deviceOpen(p) {
			b.Class = "text-accent bg-secondary border-accent/40 hover:bg-surface-hover"
		}
		return b
	})
	tile := core.View{TestID: "device-" + p.ID, Class: glassSurface, Style: core.Style{Overflow: core.Hidden, CornerRadius: 11, BorderWidth: 1}}
	if list {
		tile.Style.Direction, tile.Style.AlignItems = core.Row, core.AlignCenter
		tile.Style.Padding = core.Edges{Top: 5, Bottom: 5, Right: 10}
		tile.Children = []core.Node{pick, star, more, connect}
	} else {
		tile.Style.FlexGrow, tile.Style.FlexBasis = 1, core.Pt(0)
		actions := row(3, star, more, core.View{Style: grow}, connect)
		actions.Style.Padding = core.Edges{Left: 8, Right: 12, Top: 4, Bottom: 10}
		tile.Children = []core.Node{pick, actions}
	}
	return tile
}
