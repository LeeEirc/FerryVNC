package main

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

var (
	ink    = core.RGB(0x172939)
	muted  = core.RGB(0x566b7b)
	line   = core.RGB(0xd9e3ea)
	soft   = core.RGB(0xeff4f7)
	white  = core.RGB(0xffffff)
	teal   = core.RGB(0x006d68)
	mint   = core.RGB(0xdff4ef)
	danger = core.RGB(0xb0393a)
	grow   = core.Style{FlexGrow: 1, FlexBasis: core.Pt(0)}
)

func icon(svg *core.SVG, size core.Points, color core.Color) core.Icon {
	return core.Icon{SVG: svg, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), Color: color, FlexShrink: core.NoShrink}}
}

func text(value string, size core.Points, color core.Color) core.Text {
	return core.Text{Content: value, Style: core.Style{FontSize: size, Color: color}}
}

func row(gap core.Points, nodes ...core.Node) core.View {
	return core.View{Style: core.Style{Direction: core.Row, Gap: gap, AlignItems: core.AlignCenter}, Children: nodes}
}

func button(id, label string, svg *core.SVG, click func()) base.Button {
	var children []core.Node
	if svg != nil {
		children = append(children, icon(svg, 16, 0))
	}
	children = append(children, core.Text{Content: label, Style: core.Style{FontSize: 13, FontWeight: core.FontWeightMedium}, MaxLines: 1})
	return base.Button{TestID: id, Label: label, OnPress: func(core.PressEvent) { click() }, Children: children,
		Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			Background: soft, Color: ink, Padding: core.Symmetric(8, 11), CornerRadius: 7, Cursor: core.CursorPointer,
			Hover: &core.Style{Background: line}, Active: &core.Style{Opacity: core.Alpha(.7)},
			Disabled: &core.Style{Opacity: core.Alpha(.45)}, FocusVisible: &core.Style{OutlineColor: teal, OutlineWidth: 2}}}
}

func primary(b base.Button) base.Button {
	b.Style.Background = teal
	b.Style.Color = white
	b.Style.Hover = &core.Style{Background: core.RGB(0x005953)}
	return b
}

func field(id, hint string, value *core.Signal[string]) core.Input {
	return core.Input{TestID: id, Placeholder: hint, Value: value.Get, OnChange: value.Set, NoAutoCorrect: true,
		Style: core.Style{Height: core.Pt(38), BorderWidth: 1, BorderColor: line, CornerRadius: 7, Background: white,
			Padding: core.Symmetric(6, 11), FontSize: 14, Color: ink, Focus: &core.Style{BorderColor: teal}}}
}

func labeled(label string, input core.Input) core.View {
	return core.View{Style: core.Style{Gap: 7, FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{text(label, 13, muted), input}}
}

func toggle(id, label string, on *core.Signal[bool], disabled func() bool) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		svg := lucide.Square()
		if on.Get() {
			svg = lucide.Check()
		}
		b := button(id, label, svg, func() { on.Set(!on.Get()) })
		b.Disabled = disabled
		b.Style.FlexGrow = 1
		if on.Get() {
			b.Style.Color = teal
			b.Style.Background = mint
		}
		return b
	})
}
