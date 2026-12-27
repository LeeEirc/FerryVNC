package desktop

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// The window manager may put controls on either side, or split them. Use
// the same insets for layout and for deciding what will fit.
func titlePadding(cx *core.Scope) core.Edges {
	controls, safe := desktop.TitleBar(cx), core.Insets(cx)
	return core.Edges{Top: safe.Top, Left: controls.Left + safe.Left + 8, Right: controls.Right + safe.Right + 8}
}

func titleWidth(cx *core.Scope) core.Points {
	p := titlePadding(cx)
	return cx.Env().Window().Width - p.Left - p.Right
}

func titleHeight(cx *core.Scope, height core.Points) core.Points {
	return max(height, desktop.TitleBar(cx).Top) + core.Insets(cx).Top
}

func windowTitleBar(cx *core.Scope, id string, height core.Points, children ...core.Node) core.View {
	return core.View{
		TestID: id, Class: "bg-surface/40 contrast-more:bg-surface text-text",
		Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn},
		StyleFunc: func() core.Style {
			return core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink,
				Height: core.Pt(titleHeight(cx, height)), Padding: titlePadding(cx),
			}
		},
		Children: children,
	}
}
