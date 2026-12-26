package desktop

import (
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (v *viewer) favoriteButton(*core.Scope) core.Node {
	p, previous := v.profile(), v.editing.Get()
	label, symbol := "收藏", lucide.Star()
	next := &p
	if previous != nil {
		if p == *previous {
			label, symbol, next = "取消收藏", lucide.StarCheck(), nil
		} else {
			label, symbol = "更新收藏", lucide.Save()
		}
	}
	save := toolbarButton("favorite", label, symbol, func() { v.changeFavorite(previous, next) })
	save.Disabled = v.busy.Get
	save.Class = "text-accent hover:bg-secondary selected:bg-secondary"
	if next == nil {
		save.Selected = func() bool { return true }
	} else {
		save.Tooltip = text(label+"（不保存密码）", 12, ink)
	}
	return save
}

func (v *viewer) favoriteList() core.Node {
	title := core.Text{Content: "收藏的连接", Class: "text-text", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold, FlexGrow: 1}}
	add := toolbarButton("new", "新建连接", lucide.Plus(), v.newConnection)
	add.Class = "text-accent hover:bg-secondary"
	header := row(12, title, add)
	header.Style.Margin = core.Symmetric(4, 10)
	return core.Scroll{TestID: "favorites", Style: grow, Class: "bg-surface/40 contrast-more:bg-surface", Children: []core.Node{
		core.View{Style: core.Style{AlignItems: core.AlignCenter, Padding: core.Symmetric(24, 12)}, Children: []core.Node{
			core.View{Style: core.Style{MaxWidth: core.Pt(720), Width: core.Pct(100), Gap: 12}, Children: []core.Node{
				header, core.Show{When: func() bool { return v.msg.Get() != "" }, Then: func(*core.Scope) core.Node {
					return core.Text{Class: "text-danger", ContentFunc: v.msg.Get, Style: core.Style{FontSize: 13}}
				}},
				core.Dynamic(func(*core.Scope) core.Node {
					var rows core.Group
					for i, p := range v.favorites.Get() {
						rows = append(rows, v.favoriteRow(p, i))
					}
					return rows
				}),
			}},
		}},
	}}
}

func (v *viewer) favoriteRow(p app.Profile, i int) core.Node {
	name, address := p.DisplayName(), p.DisplayAddress()
	var info []string
	if name != address {
		info = append(info, address)
	}
	if p.User != "" {
		info = append(info, p.User)
	}
	via := proxyName(p.Proxy.Kind)
	if p.Proxy.Kind != "" {
		via += " " + p.Proxy.Host
	}
	info = append(info, via)
	if p.ViewOnly {
		info = append(info, "只读")
	}
	if p.TLS {
		info = append(info, "严格 TLS")
	}
	if p.SeparateDownloads {
		info = append(info, "独立下载")
	}
	if p.AutoReconnect {
		info = append(info, "自动重连")
	}
	choose := func() { v.choose(p, loginPage) }
	pick := button("", name, nil, choose)
	pick.Style.FlexGrow = 1
	pick.Style.FlexBasis = core.Pt(0)
	pick.Style.JustifyContent = core.JustifyStart
	pick.Style.Gap = 12
	pick.Style.Padding = core.Symmetric(10, 12)
	pick.Children = []core.Node{
		core.Icon{Class: "text-accent", SVG: lucide.Monitor(), Style: core.Style{Width: core.Pt(24), Height: core.Pt(24)}},
		core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Gap: 3}, Children: []core.Node{
			core.Text{Content: name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 14, FontWeight: core.FontWeightMedium}},
			core.Text{Content: strings.Join(info, " · "), Class: "text-text-muted", MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 12}},
		}},
	}
	pick.Tooltip = text(address, 12, ink)
	connect := iconButton("", "连接", lucide.ArrowRight(), choose)
	connect.Class = "text-accent hover:bg-secondary"
	more := desktopMenu("", "更多操作", lucide.Ellipsis(), nil,
		desktopMenuItem("", "编辑连接", func() { v.choose(p, editPage) }),
		desktopMenuItem("", "移除收藏", func() { v.changeFavorite(&p, nil) }))
	more.Align = core.AlignEnd
	entry := row(6, pick, connect, more)
	entry.Style.Padding.Right = 8
	entry.Style.CornerRadius = 8
	if i%2 == 1 {
		entry.Class = "bg-background/65 contrast-more:bg-background"
	}
	return entry
}
