package desktop

import (
	"fmt"
	"image"
	"path"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (v *viewer) desktop(cx *core.Scope, s *session.Session, profile app.Profile) core.Node {
	key := profile.ReviewKey()
	size := core.NewSignal(cx, image.Point{})
	area := core.NewSignal(cx, core.Size{})
	frame := core.NewSignal[*display.Frame](cx, nil)
	cursor := core.NewSignal[*core.CustomCursor](cx, nil)
	original := core.NewSignal(cx, false)
	feedback := core.NewSignal(cx, "")
	var horizontal, vertical core.Ref
	scrollX := core.NewSignal(cx, core.Points(0))
	scrollY := core.NewSignal(cx, core.Points(0))
	rescale := make(chan display.Viewport, 1)
	go renderFrames(cx, s, rescale, func(img *display.Frame, shape *core.CustomCursor) {
		size.Set(img.Size)
		frame.Set(img)
		cursor.Set(shape)
	})
	viewportState := func() display.Viewport {
		a := area.Get()
		return display.Viewport{Width: float32(a.Width), Height: float32(a.Height), Original: original.Get(), PixelRatio: cx.Env().PixelRatio()}
	}
	input := &controls{key: s.Key, pointer: s.Pointer,
		geometry: func() display.Geometry { return viewportState().Fit(size.Get()) }}
	core.Watch(cx, func() display.Viewport {
		view := viewportState()
		view.ScrollX, view.ScrollY = float32(scrollX.Get()), float32(scrollY.Get())
		return view
	}, func(view display.Viewport) {
		select {
		case <-rescale:
		default:
		}
		rescale <- view
	})
	cx.Cleanup(input.release)
	p := newPanel(cx, s, input.blur)
	v.panel = p
	covered := func() bool { return p.open.Get() && cx.Env().Window().Width < 950 }
	cx.Effect(func() {
		// A resize can turn a docked panel into a sheet while a key is held.
		if covered() {
			input.blur()
		}
	})
	canvas := core.View{TestID: "canvas", Ref: &input.ref,
		StyleFunc: func() core.Style {
			g := input.geometry()
			// Keep native tile sizes out of the scroll extent when scaled down.
			style := core.Style{Overflow: core.Hidden, Width: core.Pt(core.Points(g.CanvasWidth)),
				Height: core.Pt(core.Points(g.CanvasHeight))}
			if !key.ViewOnly {
				style.Cursor, style.CursorImage = core.CursorCrosshair, cursor.Get()
			}
			return style
		},
		Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			return tileViews(size.Get(), frame.Get, input.geometry)
		})},
	}
	if !key.ViewOnly {
		canvas.Focusable = func() bool { return !covered() }
		canvas.OnFocus, canvas.OnBlur = func() { input.focused = true }, input.release
		canvas.OnKeyDown = func(e core.KeyEvent) bool { return input.onKey(e, true) }
		canvas.OnKeyUp = func(e core.KeyEvent) { input.onKey(e, false) }
		canvas.OnMouseDown = func(e core.MouseButtonEvent) {
			if !covered() {
				input.mouse(e, true)
			}
		}
		canvas.OnMouseUp = func(e core.MouseButtonEvent) { input.mouse(e, false) }
		canvas.OnMouseMove = input.move
		canvas.OnWheel = func(e core.WheelEvent) {
			if input.focused {
				input.wheel(e)
				return
			}
			// OnWheel takes precedence over both enclosing scroll views.
			if !original.Get() || e.Phase == core.GestureCancelled {
				return
			}
			if e.Delta.X != 0 {
				horizontal.ScrollTo(core.Point{X: scrollX.Get() - e.Delta.X}, false)
			}
			if e.Delta.Y != 0 {
				vertical.ScrollTo(core.Point{Y: scrollY.Get() - e.Delta.Y}, false)
			}
		}
	}
	viewport := core.Scroll{TestID: "viewport-y", Ref: &vertical, Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Background: core.RGB(0x101921)}, OnLayout: func(b core.Bounds) { area.Set(b.Size) },
		OnScroll: func(e core.ScrollEvent) { scrollY.Set(e.Offset.Y) },
		Children: []core.Node{core.Scroll{TestID: "viewport-x", Ref: &horizontal, Horizontal: true, OnScroll: func(e core.ScrollEvent) { scrollX.Set(e.Offset.X) }, StyleFunc: func() core.Style {
			g := input.geometry()
			return core.Style{Height: core.Pt(core.Points(g.CanvasHeight))}
		}, Children: []core.Node{canvas}}}}
	var reminder string
	// Show the previous destination only on a matching file-enabled reconnect.
	review := v.reviews[key]
	if review.target == "" && review.unfinished > 0 {
		reminder = review.message()
		delete(v.reviews, key)
	} else if review.target != "" && !s.FilesAvailable() {
		reminder = "上次文件操作待核对，请在支持文件传输的连接中查看。"
	} else if review.target != "" {
		p.review = review
		p.onReviewed = func() { delete(v.reviews, key) }
		cx.Post(func() {
			p.dir.Set(path.Dir(review.target))
			p.open.Set(true)
			p.load(p.dir.Get(), nil)
		})
	}

	clip := v.clipboardActions(cx, s, feedback)
	dimensions := core.Text{TestID: "dimensions", MaxLines: 1, Class: "text-text-muted", Style: core.Style{FontSize: 12}, ContentFunc: func() string {
		sz := size.Get()
		if sz.X == 0 {
			return "等待首帧"
		}
		return fmt.Sprintf("%d × %d · %.0f%%", sz.X, sz.Y, input.geometry().Scale*100)
	}}
	full := button("fullscreen", "全屏", lucide.Maximize(), func() { input.blur(); desktop.ToggleFullScreen(cx) })
	disconnect := button("disconnect", "断开", lucide.Unplug(), func() { input.blur(); v.disconnect(s) })
	disconnect.Class += " text-danger"
	toolbar := row(4, sessionIdentity(key, s, dimensions, clip.enabled.Get),
		displayMenu(cx, s, input, original, feedback), inputMenu(input, clip, key.ViewOnly),
		filesButton(p, key.ViewOnly), full, disconnect)
	toolbar.Style.Padding = core.Symmetric(8, 14)

	// Keep both the canvas and the file list mounted across width changes.
	backdrop := core.Show{When: covered, Then: func(*core.Scope) core.Node {
		return core.View{TestID: "files-backdrop", NoFocus: true, OnPress: func(core.PressEvent) { p.toggle() },
			Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0),
				Background: core.RGBA(0x000000, .2)}}
	}}
	panel := core.Show{When: p.open.Get, Then: func(cx *core.Scope) core.Node {
		return core.View{StyleFunc: func() core.Style {
			if covered() {
				return core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(0)}
			}
			return core.Style{}
		}, Children: []core.Node{p.view(cx)}}
	}}
	content := core.View{
		Style:    core.Style{Direction: core.Row, FlexGrow: 1, FlexBasis: core.Pt(0)},
		Children: []core.Node{viewport, desktopFeedback(cx, clip, feedback, input.blur), backdrop, panel},
	}
	return core.View{Class: "bg-surface text-text", Style: core.Style{FlexGrow: 1},
		Children: []core.Node{toolbar, fileReminder(cx, reminder, input.blur), content}}
}
