package desktop

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// CenterTitleHeight also centers the system window controls on the first frame.
const CenterTitleHeight core.Points = 44

func (c *deviceCenter) titleBar(cx *core.Scope) core.View {
	name := core.Text{TestID: "center-name", Content: "FerryVNC", MaxLines: 1, Style: deviceNameType(14)}
	name.Style.Margin.Left = 7
	space := core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(56)}}

	switcher := c.viewSwitcher()
	switcher.Style.FlexShrink = core.NoShrink
	add := iconButtonSize("add-device", "添加设备", lucide.Plus(), 18, 6, c.addDevice)
	add.Class = "bg-accent text-accent-text hover:bg-accent-hover"
	add.Style.CornerRadius, add.Style.FlexShrink = 8, core.NoShrink
	tools := row(10, c.titleSearch(cx), switcher, add)
	tools.TestID = "center-tools"
	tools.Desktop.WindowDrag = core.WindowDragOff
	tools.Style.FlexShrink, tools.Style.MinWidth = core.Shrink(1), core.Pt(0)
	tools.OnLayout = func(b core.Bounds) { c.toolsLeft.Set(b.Origin.X) }
	return windowTitleBar(cx, "center-titlebar", CenterTitleHeight, name, space, tools)
}

func (c *deviceCenter) titleSearch(cx *core.Scope) core.Node {
	// Never collapse an active field, including an in-progress IME composition.
	focused := core.NewSignal(cx, false)
	return core.Show{When: func() bool {
		return titleWidth(cx) >= 480 || focused.Get() || c.query.Get() != ""
	}, Then: func(*core.Scope) core.Node {
		box := c.searchBox(focused)
		box.TestID = "center-search"
		box.Style.Height, box.Style.FlexShrink = core.Pt(30), core.Shrink(1)
		box.StyleFunc = func() core.Style {
			return core.Style{Width: core.Pt(min(230, max(140, titleWidth(cx)-320)))}
		}
		return box
	}, Else: func(*core.Scope) core.Node {
		return iconButton("expand-search", "搜索设备", lucide.Search(), func() { focused.Set(true) })
	}}
}

// The modal covers the whole window. Mirror the title's draggable area on
// its top layer, and let clicks over the dimmed tools dismiss only the drawer.
func (c *deviceCenter) drawerTitleBar(cx *core.Scope, closeDrawer func()) core.View {
	return core.View{TestID: "drawer-titlebar", StyleFunc: func() core.Style {
		return core.Style{Direction: core.Row, Height: core.Pt(titleHeight(cx, CenterTitleHeight)), FlexShrink: core.NoShrink}
	}, Children: []core.Node{
		core.View{TestID: "drawer-drag", Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn},
			NoFocus: true, OnPress: func(core.PressEvent) {},
			StyleFunc: func() core.Style { return core.Style{Width: core.Pt(c.toolsLeft.Get())} }},
		core.View{TestID: "drawer-tools", Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style: grow, Class: "bg-background/40", NoFocus: true, OnPress: func(core.PressEvent) { closeDrawer() }},
	}}
}
