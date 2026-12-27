package desktop

import (
	"fmt"
	"image"
	"path"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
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
	screens := newScreenControls(cx, s, area, feedback)
	var horizontal, vertical core.Ref
	scrollX := core.NewSignal(cx, core.Points(0))
	scrollY := core.NewSignal(cx, core.Points(0))
	mode := core.NewSignal(cx, v.frameMode)
	settings := make(chan renderSettings, 1)
	var presentation presentationStats // Read and written only on the UI thread.
	go renderFrames(cx, s, settings, profile.Proxy.Kind == "", func(p submission) {
		wait := time.Since(p.posted)
		size.Set(p.frame.Size)
		frame.Set(p.frame)
		cursor.Set(p.cursor)
		if p.updated {
			// Size and cursor announcements can precede any remote pixels.
			if !v.ready.GetUntracked() {
				v.markReady(s, profile, feedback)
			}
			presentation.merged += p.merged
			presentation.record(time.Now(), p.started, wait)
		}
	})
	viewportState := func() display.Viewport {
		a := area.Get()
		return display.Viewport{Width: float32(a.Width), Height: float32(a.Height),
			Original: original.Get(), PixelRatio: cx.Env().PixelRatio(), Region: screens.region()}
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
	core.Watch(cx, screens.region, func(region image.Rectangle) {
		if region != previous {
			previous = region
			resetViewport()
		}
	})
	core.Watch(cx, func() renderSettings {
		view := viewportState()
		view.ScrollX, view.ScrollY = float32(scrollX.Get()), float32(scrollY.Get())
		return renderSettings{view: view, mode: mode.Get(), floor: backgroundInterval(cx.Env().Lifecycle(), cx.Env().Minimized())}
	}, func(next renderSettings) {
		v.frameMode = next.mode
		select {
		case <-settings:
		default:
		}
		settings <- next
	})
	v.releaseInput = input.release
	cx.Cleanup(input.release)
	p := newPanel(cx, s, input.blur)
	v.panel = p
	infoOpen := core.NewSignal(cx, false)
	covered := func() bool { return p.open.Get() && (!p.pinned.Get() || !p.canPin()) }
	blocked := func() bool { return !v.ready.Get() || infoOpen.Get() || covered() }
	cx.Effect(func() {
		// A resize can turn a docked panel into a sheet while a key is held.
		if blocked() {
			input.blur()
		}
	})
	cx.Effect(func() {
		if cx.Env().Lifecycle() != core.LifecycleActive {
			infoOpen.Set(false)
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
		Children: []core.Node{tileViews(cx, size.Get, frame.Get, input.geometry)},
	}
	if !key.ViewOnly {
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
	dimensions := func() string {
		g := input.geometry()
		sz := g.Region.Size()
		if sz.X == 0 {
			return "等待首帧"
		}
		return fmt.Sprintf("%d × %d · %.0f%%", sz.X, sz.Y, g.Scale*100)
	}
	full := core.Dynamic(func(*core.Scope) core.Node {
		label, symbol := "全屏", lucide.Maximize()
		if desktop.FullScreen(cx) {
			label, symbol = "退出全屏", lucide.Minimize()
		}
		return toolbarButton("fullscreen", label, symbol, func() { input.blur(); desktop.ToggleFullScreen(cx) })
	})
	actions := displayActions(cx, s, original, feedback, mode, screens.menu(key.ViewOnly, resetViewport))
	more := moreMenu(input.blur, func() { v.disconnect(s) }, actions, inputActions(input, clip, key.ViewOnly, v.ready.Get))
	identity := sessionInfo{profile: profile, diagnostic: v.diagnostic, files: p, clip: clip, dimensions: dimensions, started: cx.Now(), presentation: &presentation}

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
	// A desktop popover lets outside presses through. Consume the first
	// click over the desktop so dismissing details never clicks the remote.
	infoBackdrop := core.Show{When: infoOpen.Get, Then: func(*core.Scope) core.Node {
		return core.View{TestID: "info-backdrop", NoFocus: true, OnPress: func(core.PressEvent) { infoOpen.Set(false) },
			Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0)}}
	}}
	waiting := core.Show{When: func() bool { return !v.ready.Get() }, Then: func(cx *core.Scope) core.Node {
		return v.firstFrameWait(cx, s)
	}}
	screen := core.View{Style: grow, Children: []core.Node{viewport, waiting}}
	content := core.View{
		Style:    core.Style{Direction: core.Row, FlexGrow: 1, FlexBasis: core.Pt(0)},
		Children: []core.Node{screen, backdrop, desktopFeedback(cx, clip, feedback, input.blur), panel, infoBackdrop},
	}
	surface := core.View{TestID: "session-desktop", Class: "text-text", Style: core.Style{FlexGrow: 1},
		Children: []core.Node{fileReminder(cx, reminder, input.blur), content}}
	files := filesButton(p, key.ViewOnly, false)
	menuOpen := core.NewSignal(cx, false)
	var title core.Node
	if v.window != nil {
		more.OnOpenChange = func(open bool, _ base.Reason) { menuOpen.Set(open) }
		if !v.center.sessionOnly {
			more.Children = append([]core.Node{desktopMenuItem("show-center", "设备中心", v.center.main.Focus)}, more.Children...)
		}
		identity.watchTitle(cx, infoOpen)
		status := identity.titleControl(cx, infoOpen, func() string {
			sz := input.geometry().Region.Size()
			if sz.X == 0 {
				return "—"
			}
			return fmt.Sprintf("%d × %d", sz.X, sz.Y)
		})
		tools := row(2, filesButton(p, key.ViewOnly, true), full, more)
		tools.Desktop.WindowDrag, tools.Style.FlexShrink = core.WindowDragOff, core.NoShrink
		title = sessionTitleBar(cx, status, core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(44)}}, tools)
		// A system shortcut can also change modes with a popup open. Its
		// old anchor is about to leave the tree.
		core.Watch(cx, func() bool { return desktop.FullScreen(cx) }, func(bool) {
			infoOpen.Set(false)
			menuOpen.Set(false)
		})
	}
	info := identity.control(infoOpen, v.window == nil)
	divider := core.View{Class: "bg-text/15", Style: core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 2)}}
	bar := row(3, info, divider, files, full, more)
	if v.window == nil {
		// A narrow file sheet reaches the center of the window. Keep its
		// header clear until the user closes it with the sheet's own button.
		bar.StyleFunc = func() core.Style {
			if covered() && cx.Env().Window().Width < 800 {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}
	}
	// The gaps between buttons belong to the toolbar, too.
	bar.OnMouseDown = func(core.MouseButtonEvent) { input.blur() }
	bar.OnWheel = func(core.WheelEvent) {}
	return withSessionToolbar(cx, surface, bar, title, func() bool { return infoOpen.Get() || menuOpen.Get() })
}
