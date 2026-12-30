package desktop

import (
	"cmp"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const (
	ink    = "text-text"
	muted  = "text-text-muted"
	teal   = "text-accent"
	danger = "text-danger"
)

var grow = core.Style{FlexGrow: 1, FlexBasis: core.Pt(0)}

func icon(svg *core.SVG, size core.Points, class string) core.Icon {
	return core.Icon{Class: class, SVG: svg, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink}}
}

func text(value string, size core.Points, class string) core.Text {
	return core.Text{Class: class, Content: value, Style: core.Style{FontSize: size}}
}

// Measure the single-line label itself, excluding the button's icons and padding.
// Keep its full text available to assistive technology even when the popup is hidden.
func overflowTooltip(cx *core.Scope, label *core.Text, size core.Points) core.Node {
	ref := &core.Ref{}
	label.Ref = ref
	value := label.Content
	font := core.Font{
		Family: cmp.Or(label.Style.FontFamily, uiFamily), Language: windowStyle.Language,
		Size: label.Style.FontSize, Weight: label.Style.FontWeight, Variant: label.Style.FontVariant,
	}
	// Avoid measuring every item in a directory or device list on resize.
	open := core.NewSignal(cx, false)
	return base.Tooltip{
		Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Children: []core.Node{text(value, size, ink)},
		PopupStyleFunc: func() core.Style {
			if !open.Get() {
				return core.Style{}
			}
			box, ok := ref.ContentBox()
			scaled := font
			scaled.Size *= core.Points(cx.Env().FontScale())
			if !ok || box.Size.Width <= 0 || cx.MeasureText(value, scaled).Width <= float32(box.Size.Width) {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		},
	}
}

func row(gap core.Points, nodes ...core.Node) core.View {
	return core.View{Style: core.Style{Direction: core.Row, Gap: gap, AlignItems: core.AlignCenter}, Children: nodes}
}

func button(id, label string, svg *core.SVG, click func()) base.Button {
	b := buttonBase(id, label, click)
	if svg != nil {
		b.Children = append(b.Children, icon(svg, 16, ""))
	}
	b.Children = append(b.Children, core.Text{Content: label, Style: actionType, MaxLines: 1})
	return b
}

func buttonBase(id, label string, click func()) base.Button {
	b := base.Button{Class: "text-text hover:bg-surface-hover", TestID: id, Label: label,
		Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			Padding: core.Symmetric(6, 10), CornerRadius: 6, Cursor: core.CursorPointer,
			Active:   &core.Style{Opacity: core.Alpha(.7)},
			Disabled: &core.Style{Opacity: core.Alpha(.45)}, FocusVisible: &core.Style{OutlineColor: core.RGB(0x29978a), OutlineWidth: 2}}}
	if click != nil {
		b.OnPress = func(core.PressEvent) { click() }
	}
	return b
}

func iconButton(id, label string, svg *core.SVG, click func()) base.Button {
	return iconButtonSize(id, label, svg, 16, 6, click)
}

func toolbarButton(id, label string, svg *core.SVG, click func()) base.Button {
	return iconButtonSize(id, label, svg, 18, 8, click)
}

func iconButtonSize(id, label string, svg *core.SVG, size, padding core.Points, click func()) base.Button {
	b := buttonBase(id, label, click)
	b.Children = []core.Node{icon(svg, size, "")}
	b.Style.Padding = core.All(padding)
	b.Tooltip = text(label, 12, ink)
	return b
}

func primary(b base.Button) base.Button {
	b.Class = "bg-accent text-accent-text hover:bg-accent-hover"
	b.Style.Padding = core.Symmetric(7, 22)
	return b
}

func field(id, hint string, value *core.Signal[string]) core.Input {
	return core.Input{TestID: id, Placeholder: hint, Value: value.Get, OnChange: value.Set, NoAutoCorrect: true,
		Class: "bg-surface text-text border-border focus:border-accent",
		Style: core.Style{Height: core.Pt(34), BorderWidth: 1, CornerRadius: 6,
			Padding: core.Symmetric(5, 10), FontSize: 14}}
}

func (c *deviceCenter) choiceField(id, label string, selected *core.Signal[string], items []base.SelectItem, change func(string)) core.View {
	current := func() string {
		value := selected.Get()
		for _, item := range items {
			if item.Value == value {
				return item.Title
			}
		}
		return value
	}
	style := buttonBase("", "", nil).Style
	style.JustifyContent, style.Height = core.JustifySpaceBetween, core.Pt(34)
	picker := base.Select{
		TestID: id, LabelFunc: func() string { return label + "，" + current() },
		Disabled: c.busy.Get, Value: func() *string { s := selected.Get(); return &s },
		Items: func() []base.SelectItem { return items },
		OnChange: func(value *string) {
			if value != nil {
				change(*value)
			}
		},
		Class: "bg-inset hover:bg-surface-hover text-text", Style: style,
		Trigger:    core.Group{core.Text{TestID: id + "-current", ContentFunc: current, Style: fieldLabelType}, icon(lucide.ChevronsUpDown(), 14, muted)},
		PopupClass: glassSurface, PopupStyle: glassPopup(5, 10), Margin: 8,
		ItemClass: "text-text hover:bg-surface-hover focus:bg-secondary", ItemStyle: menuItemStyle(),
		RenderItem: func(entry base.SelectEntry) core.Node {
			return core.Group{text(entry.Title, 13, ink), menuCheck(func() bool { return selected.Get() == entry.Value })}
		},
	}
	return core.View{Style: core.Style{Gap: 5, FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{
		core.Text{Content: label, Class: detailLabel, Style: fieldLabelType}, picker,
	}}
}

func labeled(label string, input core.Input) core.View {
	input.Label = label
	return core.View{Style: core.Style{Gap: 5, FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{
		core.Text{Class: detailLabel, Content: label, Style: fieldLabelType}, input,
	}}
}

func toggle(id, label string, on *core.Signal[bool], disabled func() bool) core.Node {
	return checkbox(id, label, on.Get, on.Set, disabled)
}

func checkbox(id, label string, checked func() bool, change func(bool), disabled func() bool) core.Node {
	return base.Checkbox{
		TestID: id, Label: label, Checked: checked, OnChange: change, Disabled: disabled,
		Class: "text-text", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(4, 0), Cursor: core.CursorPointer,
			Disabled: &core.Style{Opacity: core.Alpha(.5)}, FocusVisible: &core.Style{OutlineColor: core.RGB(0x29978a), OutlineWidth: 2}},
		IndicatorClass: "border-border checked:bg-accent checked:border-accent",
		IndicatorStyle: core.Style{Width: core.Pt(15), Height: core.Pt(15), BorderWidth: 1, CornerRadius: 4, JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter},
		Indicator: core.Show{When: checked, Then: func(*core.Scope) core.Node {
			return core.Icon{Class: "text-accent-text", SVG: lucide.Check(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13)}}
		}},
		Children: []core.Node{core.Text{Content: label, Style: core.Style{FontSize: 13}}},
	}
}
