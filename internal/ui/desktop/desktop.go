package desktop

import (
	"fmt"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

func (v *viewer) desktop(cx *core.Scope, s *session.Session, profile app.Profile) core.Node {
	key := profile.ReviewKey()

	area := core.NewSignal(cx, core.Size{})
	feedback := core.NewSignal(cx, "")
	screens := newScreenControls(cx, s, area, feedback, v.monitorID)
	screens.windows = v.newMonitorWindows(cx, s, profile, screens, feedback)
	infoOpen := core.NewSignal(cx, false)
	editDisplay, editAudio := core.NewSignal(cx, false), core.NewSignal(cx, false)
	var blocked func() bool
	main := newDesktopViewport(cx, s, area, v.original, screens.region, key.ViewOnly, func() bool { return blocked() })
	input := main.input
	p := newPanel(cx, s, input.blur, v.transferLimits)
	v.panel = p
	covered := func() bool { return p.open.Get() && (!p.pinned.Get() || !p.canPin()) }
	blocked = func() bool { return !v.ready() || infoOpen.Get() || covered() || editDisplay.Get() || editAudio.Get() }
	v.releaseInput = func() {
		input.release()
		screens.windows.release()
	}
	settings := make(chan renderSettings, 1)
	var presentation presentationStats // Read and written only on the UI thread.
	go renderFrames(cx, s, settings, profile.Proxy.Kind == "", func(p submission) {
		wait := time.Since(p.posted)
		main.present(p.frame, p.cursor)
		for _, part := range p.extra {
			if !part.window.w.Closed() {
				part.window.viewport.present(part.frame, p.cursor)
			}
		}
		if p.updated {
			// Size and cursor announcements can precede any remote pixels.
			if v.readyAt.GetUntracked().IsZero() {
				v.markReady(s, profile, feedback)
			}
			presentation.merged += p.merged
			presentation.record(time.Now(), p.started, wait)
		}
	})

	core.WatchFunc(cx, func() renderSettings {
		return screens.windows.settings(main, v.displayPrefs.Get())
	}, nil, func(next renderSettings) {
		select {
		case <-settings:
		default:
		}
		settings <- next
	})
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
	clip := v.clipboardActions(cx, s, feedback)
	dimensions := func() string {
		g := input.geometry()
		sz := g.Region.Size()
		if sz.X == 0 {
			return "等待首帧"
		}
		return fmt.Sprintf("%d × %d · %.0f%%", sz.X, sz.Y, g.Scale*100)
	}
	full := main.full
	apple := s.Negotiated().AppleHighPerformance()
	actions := displayActions(cx, s, v.original, feedback, v.displayPrefs, editDisplay, editAudio, screens.menu(key.ViewOnly, main.reset))
	more := moreMenu(input.blur, func() { v.disconnect(s) }, actions, inputActions(input, clip, key.ViewOnly, v.ready))
	identity := sessionInfo{profile: profile, prefs: v.displayPrefs, diagnostic: v.diagnostic, files: p, clip: clip, dimensions: dimensions, started: cx.Now(), presentation: &presentation}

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
	waiting := core.Show{When: func() bool { return !v.ready() }, Then: func(cx *core.Scope) core.Node {
		return v.firstFrameWait(cx, s)
	}}
	screen := core.View{Style: grow, Children: []core.Node{main.node, waiting}}
	content := core.View{
		Style:    core.Style{Direction: core.Row, FlexGrow: 1, FlexBasis: core.Pt(0)},
		Children: []core.Node{screen, backdrop, desktopFeedback(cx, clip, feedback, input.blur), panel, infoBackdrop},
	}
	surface := core.View{TestID: "session-desktop", Class: "text-text", Style: core.Style{FlexGrow: 1},
		Children: []core.Node{content, v.restoreFileReview(key, p), sessionDisplayDialog(editDisplay, v.displayPrefs, apple), sessionAudioDialog(editAudio, v.displayPrefs)}}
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
	bar.OnWheel = func(core.WheelEvent) bool { return true }
	return withSessionToolbar(cx, surface, bar, title, func() bool { return infoOpen.Get() || menuOpen.Get() })
}
