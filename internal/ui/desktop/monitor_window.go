package desktop

import (
	"fmt"
	"image"
	"slices"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Monitor windows are owned by a connected desktop, not by the device
// library. They share its input queue, media, clipboard and connection.
type monitorWindows struct {
	cx       *core.Scope
	session  *session.Session
	profile  app.Profile
	ready    func() bool
	layout   *core.Signal[[]rfb.Screen]
	primary  *core.Signal[*uint32]
	feedback *core.Signal[string]
	open     *core.Signal[[]*monitorWindow]
	// Restore the all-screens view only if the user has not selected
	// another primary since splitting. Each selection owns a new pointer.
	automatic *uint32
}

type monitorWindow struct {
	id       uint32
	cx       *core.Scope
	w        *desktop.Window
	viewport desktopViewport
}

func (v *viewer) newMonitorWindows(cx *core.Scope, s *session.Session, p app.Profile, screens screenControls, feedback *core.Signal[string]) *monitorWindows {
	m := &monitorWindows{cx: cx, session: s, profile: p, ready: v.ready, layout: screens.screens, primary: screens.monitorID,
		feedback: feedback, open: v.detached}
	cx.Cleanup(func() { m.open.Set(nil) })
	core.WatchFunc(cx, screens.screens.Get, slices.Equal[[]rfb.Screen], func(layout []rfb.Screen) {
		open := m.open.GetUntracked()
		if len(open) == 0 {
			return
		}
		if id := m.primary.GetUntracked(); id == nil || screenIndex(layout, *id) < 0 {
			// If the primary screen disappears, show the surviving desktop
			// together instead of duplicating it in detached windows.
			m.merge()
			return
		}
		for _, win := range open {
			if len(layout) < 2 || screenIndex(layout, win.id) < 0 {
				win.w.Close()
			}
		}
	})
	return m
}

func screenIndex(screens []rfb.Screen, id uint32) int {
	return slices.IndexFunc(screens, func(s rfb.Screen) bool { return s.ID == id })
}

func (m *monitorWindows) release() {
	for _, win := range m.open.GetUntracked() {
		win.viewport.input.release()
	}
}

func (m *monitorWindows) settings(main desktopViewport, prefs display.Preferences) renderSettings {
	cfg := renderSettings{view: main.view(), prefs: prefs, floor: main.floor()}
	for _, win := range m.open.Get() {
		if win.w.Closed() {
			continue
		}
		view := win.viewport.view()
		if view.Region.Empty() {
			continue
		}
		cfg.extra = append(cfg.extra, monitorView{win, view})
		// Keep a focused monitor responsive even if the main one is minimized.
		cfg.floor = min(cfg.floor, win.viewport.floor())
	}
	return cfg
}

func (m *monitorWindows) merge() {
	m.automatic = nil
	m.primary.Set(nil)
	for _, win := range m.open.GetUntracked() {
		win.w.Close()
	}
}

func (m *monitorWindows) existing(id uint32) *monitorWindow {
	for _, win := range m.open.GetUntracked() {
		if win.id == id {
			return win
		}
	}
	return nil
}

func (m *monitorWindows) detach(id uint32) {
	if win := m.existing(id); win != nil {
		win.w.Focus()
		return
	}
	layout := m.layout.GetUntracked()
	index := screenIndex(layout, id)
	if index < 0 || len(layout) < 2 || m.cx.Disposed() {
		return
	}
	current := m.primary.GetUntracked()
	var replacement *uint32
	if current == nil || *current == id {
		for _, screen := range layout {
			if screen.ID != id && m.existing(screen.ID) == nil {
				replacement = &screen.ID
				break
			}
		}
		if replacement == nil {
			return
		}
	}
	win := &monitorWindow{id: id}
	win.w = desktop.OpenWindow(m.cx, desktop.WindowOptions{
		Title: fmt.Sprintf("%s · 显示器 %d", m.profile.DisplayName(), index+1), Width: 980, Height: 660,
		TitleBar: desktop.TitleBarHidden, TitleBarHeight: sessionTitleHeight, Material: core.WindowMaterialPopover,
		Constraints: core.WindowConstraints{MinWidth: 360, MinHeight: 240},
	}, func(cx *core.Scope) core.Node {
		cx.Cleanup(func() {
			if m.cx.Disposed() {
				return
			}
			list := m.open.GetUntracked()
			if i := slices.Index(list, win); i >= 0 {
				m.open.Set(slices.Delete(slices.Clone(list), i, i+1))
				if len(list) == 1 && m.automatic != nil {
					if m.primary.GetUntracked() == m.automatic {
						m.primary.Set(nil)
					}
					m.automatic = nil
				}
			}
		})
		win.cx = cx
		return m.content(cx, win)
	})
	if win.w == nil {
		m.feedback.Set("无法打开独立显示器窗口")
		return
	}
	if replacement != nil {
		m.primary.Set(replacement)
		if current == nil || current == m.automatic {
			m.automatic = replacement
		}
	}
	m.open.Set(append(slices.Clone(m.open.GetUntracked()), win))
}

func (m *monitorWindows) content(cx *core.Scope, win *monitorWindow) core.Node {
	region := func() image.Rectangle {
		screens := m.layout.Get()
		if i := screenIndex(screens, win.id); i >= 0 {
			return screens[i].Rect
		}
		return image.Rectangle{}
	}
	title := func() string {
		i := screenIndex(m.layout.Get(), win.id)
		return fmt.Sprintf("%s · 显示器 %d", m.profile.DisplayName(), i+1)
	}
	core.Watch(cx, title, cx.SetTitle)
	area := core.NewSignal(cx, core.Size{})
	original := core.NewSignal(cx, false)
	win.viewport = newDesktopViewport(cx, m.session, area, original, region, m.profile.ViewOnly, func() bool {
		r := region()
		return !m.ready() || r.Empty() || win.viewport.input.geometry().Region != r
	})
	view := win.viewport
	tools := func() core.View {
		zoom := core.Dynamic(func(*core.Scope) core.Node {
			label, symbol := "原始比例", lucide.ZoomIn()
			if original.Get() {
				label, symbol = "适应窗口", lucide.ZoomOut()
			}
			return toolbarButton("zoom", label, symbol, func() { view.reset(); original.Set(!original.Get()) })
		})
		bar := row(2, zoom, view.full)
		bar.Desktop.WindowDrag = core.WindowDragOff
		bar.OnMouseDown = func(core.MouseButtonEvent) { view.input.blur() }
		bar.OnWheel = func(core.WheelEvent) bool { return true }
		return bar
	}
	heading := core.Text{TestID: "monitor-name", ContentFunc: title, Class: ink, MaxLines: 1, EllipsizeMode: core.EllipsizeTail,
		Style: deviceNameType(13).Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}
	bar := sessionTitleBar(cx, heading, tools())
	surface := core.View{TestID: "monitor-desktop", Class: "text-text", Style: grow, Children: []core.Node{view.node}}
	return core.View{Style: windowStyle, ClassFunc: func() string { return windowBackground(cx) }, Children: []core.Node{
		withSessionToolbar(cx, surface, tools(), bar, func() bool { return false }),
	}}
}

func (m *monitorWindows) actions(screens []rfb.Screen) core.Group {
	var items core.Group
	add := func(id, label string, fn func()) {
		item := desktopMenuItem(id, label, fn)
		item.Style.Width = core.Pt(218)
		items = append(items, item)
	}
	open := m.open.Get()
	if len(screens) == 2 && len(open) == 0 {
		add("monitor-split", "分为两个窗口", func() {
			other := 1
			if selected := m.primary.GetUntracked(); selected != nil && *selected == screens[1].ID {
				other = 0
			}
			m.detach(screens[other].ID)
		})
	}
	if len(screens) > 2 && len(open) < len(screens)-1 {
		for i, screen := range screens {
			if m.existing(screen.ID) != nil {
				continue
			}
			add(fmt.Sprintf("monitor-open-%d", i+1), fmt.Sprintf("在独立窗口打开显示器 %d", i+1), func() { m.detach(screen.ID) })
		}
	}
	if len(open) > 0 {
		add("monitor-merge", "合并到主窗口", m.merge)
	}
	return items
}
