package desktop

import (
	"image"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// A viewport owns presentation and input only. The session's single render
// loop supplies snapshots to all open windows, including the main one.
type desktopViewport struct {
	node    core.Node
	input   *controls
	reset   func()
	view    func() display.Viewport
	floor   func() time.Duration
	present func(*display.Frame, *core.CustomCursor)
	full    core.Node
}

func newDesktopViewport(cx *core.Scope, s *session.Session, area *core.Signal[core.Size], original *core.Signal[bool], regionOf func() image.Rectangle, readOnly bool, blocked func() bool) desktopViewport {
	size := core.NewSignal(cx, image.Point{})
	frame := core.NewSignal[*display.Frame](cx, nil)
	cursor := core.NewSignal[*core.CustomCursor](cx, nil)
	var horizontal, vertical core.Ref
	scrollX := core.NewSignal(cx, core.Points(0))
	scrollY := core.NewSignal(cx, core.Points(0))
	viewportState := func() display.Viewport {
		a := area.Get()
		return display.Viewport{Width: float32(a.Width), Height: float32(a.Height),
			Original: original.Get(), PixelRatio: cx.Env().PixelRatio(), Region: regionOf()}
	}
	input := &controls{key: s.Key, pointer: s.Pointer, after: cx.AfterFunc,
		geometry: func() display.Geometry { return viewportState().Fit(size.Get()) }}
	resetViewport := func() {
		input.blur()
		horizontal.ScrollTo(core.Point{}, false)
		vertical.ScrollTo(core.Point{}, false)
		scrollX.Set(0)
		scrollY.Set(0)
	}
	var previous image.Rectangle
	core.Watch(cx, regionOf, func(region image.Rectangle) {
		if region != previous {
			previous = region
			resetViewport()
		}
	})
	cx.Cleanup(input.release)
	core.Watch(cx, cx.Env().WindowFocused, func(focused bool) {
		if !focused {
			input.release()
		} else {
			// Window focus can return without a new canvas focus event.
			input.focused = input.ref.HoldsFocus()
		}
	})
	canvas := core.View{TestID: "canvas", Ref: &input.ref,
		StyleFunc: func() core.Style {
			g := input.geometry()
			// Keep native tile sizes out of the scroll extent when scaled down.
			style := core.Style{Overflow: core.Hidden, Width: core.Pt(core.Points(g.CanvasWidth)),
				Height: core.Pt(core.Points(g.CanvasHeight))}
			if !readOnly {
				style.Cursor, style.CursorImage = core.CursorCrosshair, cursor.Get()
			}
			return style
		},
		Children: []core.Node{tileViews(cx, size.Get, frame.Get, input.geometry)},
	}
	if !readOnly {
		input.layout = keyboardLayout(cx)
		canvas.Focusable = func() bool { return !blocked() }
		canvas.OnFocus, canvas.OnBlur = func() { input.focused = true }, input.release
		canvas.OnKeyDown = func(e core.KeyEvent) bool { return input.onKey(e, true) }
		canvas.OnKeyUp = func(e core.KeyEvent) { input.onKey(e, false) }
		canvas.OnMouseDown = func(e core.MouseButtonEvent) {
			if !blocked() {
				input.mouse(e, true)
			}
		}
		canvas.OnMouseUp = func(e core.MouseButtonEvent) { input.mouse(e, false) }
		canvas.OnMouseMove = input.move
		canvas.OnWheel = func(e core.WheelEvent) bool {
			if input.focused {
				input.wheel(e)
			} else if original.Get() && e.Phase != core.GestureCancelled {
				if e.Delta.X != 0 {
					horizontal.ScrollTo(core.Point{X: scrollX.Get() - e.Delta.X}, false)
				}
				if e.Delta.Y != 0 {
					vertical.ScrollTo(core.Point{Y: scrollY.Get() - e.Delta.Y}, false)
				}
			}
			// Keep the enclosing scroll views from handling the gesture again.
			return true
		}
	}
	viewport := core.Scroll{TestID: "viewport-y", Ref: &vertical, Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Background: core.RGB(0x101921)}, OnLayout: func(b core.Bounds) { area.Set(b.Size) },
		OnScroll: func(e core.ScrollEvent) { scrollY.Set(e.Offset.Y) },
		Children: []core.Node{core.Scroll{TestID: "viewport-x", Ref: &horizontal, Horizontal: true, OnScroll: func(e core.ScrollEvent) { scrollX.Set(e.Offset.X) }, StyleFunc: func() core.Style {
			g := input.geometry()
			return core.Style{Height: core.Pt(core.Points(g.CanvasHeight))}
		}, Children: []core.Node{canvas}}}}
	full := core.Dynamic(func(*core.Scope) core.Node {
		label, symbol := "全屏", lucide.Maximize()
		if desktop.FullScreen(cx) {
			label, symbol = "退出全屏", lucide.Minimize()
		}
		return toolbarButton("fullscreen", label, symbol, func() { input.blur(); desktop.ToggleFullScreen(cx) })
	})

	return desktopViewport{
		node: viewport, input: input, reset: resetViewport, full: full,
		view: func() display.Viewport {
			view := viewportState()
			view.ScrollX, view.ScrollY = float32(scrollX.Get()), float32(scrollY.Get())
			return view
		},
		floor: func() time.Duration {
			env := cx.Env()
			return backgroundInterval(env.Lifecycle(), env.Minimized(), env.WindowFocused())
		},
		present: func(f *display.Frame, cur *core.CustomCursor) {
			size.Set(f.Size)
			frame.Set(f)
			cursor.Set(cur)
		},
	}
}
