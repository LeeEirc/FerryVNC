package desktop

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// Keep the desktop pixels and text opaque. Only tint the surfaces around them.
const glassSurface = "bg-surface/80 border-border/70 text-text contrast-more:bg-surface contrast-more:border-border"

func windowBackground(cx *core.Scope) string {
	if desktop.ShowsMaterial(cx) && !cx.Env().IncreaseContrast() {
		return "bg-background/30"
	}
	return "bg-background"
}

func glassPopup(padding, radius core.Points) core.Style {
	return core.Style{
		Padding: core.All(padding), CornerRadius: radius, BorderWidth: 1,
		BackdropFilters: []core.Filter{core.Blur(18)}, GlassEffect: core.GlassRegular,
		ShadowColor: core.RGBA(0x0a1925, .16), ShadowOffset: core.Point{Y: 4}, ShadowRadius: 12,
	}
}

// Class colors follow the window's appearance without remounting the session.
func ferryTheme() *core.Theme {
	t := core.DefaultTheme()
	t.Light.Background = core.RGB(0xf5f6f7)
	t.Light.Surface = core.RGB(0xffffff)
	t.Light.Text = core.RGB(0x202426)
	t.Light.TextMuted = core.RGB(0x61686c)
	t.Light.Border = core.RGB(0xd9dcde)
	t.Light.Accent = core.RGB(0x006e67)
	t.Light.AccentText = core.RGB(0xffffff)
	t.Light.AccentHover = core.RGB(0x005c56)
	t.Light.Danger = core.RGB(0xb33434)
	t.Light.SetColor("inset", core.RGB(0xedf0f1))
	t.Light.SetColor("secondary", core.RGB(0xe1f3ef))
	t.Dark.Background = core.RGB(0x1e2022)
	t.Dark.Surface = core.RGB(0x292b2d)
	t.Dark.Text = core.RGB(0xf1f3f4)
	t.Dark.TextMuted = core.RGB(0xb7bdbf)
	t.Dark.Border = core.RGB(0x484d50)
	t.Dark.Accent = core.RGB(0x78d9c9)
	t.Dark.AccentText = core.RGB(0x102826)
	t.Dark.AccentHover = core.RGB(0x8fe7d8)
	t.Dark.Danger = core.RGB(0xff9b97)
	t.Dark.SetColor("inset", core.RGB(0x35393c))
	t.Dark.SetColor("secondary", core.RGB(0x204440))
	return t
}
