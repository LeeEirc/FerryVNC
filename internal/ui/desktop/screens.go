package desktop

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type screenControls struct {
	windows     *monitorWindows
	screens     *core.Signal[[]rfb.Screen]
	ultraCount  *core.Signal[int]
	switchUltra func(int)
	monitorID   *core.Signal[*uint32]
	selected    *core.Memo[*rfb.Screen]
	follow      *core.Signal[bool]
}

func newScreenControls(cx *core.Scope, s *session.Session, area *core.Signal[core.Size], feedback *core.Signal[string], monitorID *core.Signal[*uint32]) screenControls {
	d := screenControls{
		screens:    core.NewSignalFunc(cx, s.Screens(), slices.Equal[[]rfb.Screen]),
		ultraCount: core.NewSignal(cx, s.UltraMonitors()),
		switchUltra: func(index int) {
			if err := s.SetMonitor(index); err != nil {
				feedback.Set("当前无法切换远端显示器")
				return
			}
			feedback.Set(fmt.Sprintf("已请求切换到显示器 %d", index+1))
		},
		monitorID: monitorID,
		follow:    core.NewSignal(cx, false),
	}
	// A reconnect can announce its layout after the first pixels. Only
	// reuse the ID, never coordinates from the previous framebuffer.
	d.selected = core.NewMemo(cx, func() *rfb.Screen {
		id, screens := monitorID.Get(), d.screens.Get()
		if id == nil || len(screens) < 2 {
			return nil
		}
		for i := range screens {
			if screens[i].ID == *id {
				return &screens[i]
			}
		}
		return nil
	})
	if len(d.screens.GetUntracked()) > 0 && d.selected.GetUntracked() == nil {
		monitorID.Set(nil)
	}
	ctx := cx.Context()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.Done():
				return
			case <-s.LayoutChanges():
				cx.Post(func() { d.applyLayout(s.Screens(), s.UltraMonitors(), feedback) })
			}
		}
	}()
	d.watchResolution(cx, s, area, feedback)
	return d
}

func (d screenControls) applyLayout(next []rfb.Screen, ultraCount int, feedback *core.Signal[string]) {
	hadLayout := len(d.screens.Get()) > 0
	d.screens.Set(next)
	d.ultraCount.Set(ultraCount)
	if (len(next) != 1 || ultraCount > 1) && d.follow.Get() {
		d.follow.Set(false)
		feedback.Set("显示器布局已变化，已停止跟随窗口")
	}
	if (hadLayout || len(next) > 0) && d.selected.Get() == nil {
		d.monitorID.Set(nil)
	}
}

func (d screenControls) region() image.Rectangle {
	if screen := d.selected.Get(); screen != nil {
		return screen.Rect
	}
	return image.Rectangle{}
}

const resizeDelay = 400 * time.Millisecond

func (d screenControls) watchResolution(cx *core.Scope, s *session.Session, area *core.Signal[core.Size], feedback *core.Signal[string]) {
	life := cx.Context()
	busy := core.NewSignal(cx, false)
	var last image.Point
	var generation uint64
	cx.Effect(func() {
		if !d.follow.Get() {
			// An old failure must not disable a later opt-in.
			generation++
			last = image.Point{}
			return
		}
		if busy.Get() {
			return
		}
		// Match the visible desktop in logical points. A floating toolbar
		// or sheet does not affect it, but a docked file pane does.
		a := area.Get()
		target := image.Pt(int(a.Width+0.5), int(a.Height+0.5))
		if target.X <= 0 || target.Y <= 0 || target == last {
			return
		}
		// Effect cleanup cancels the timer when the window changes again.
		// Only start another request after this one has been answered.
		cx.AfterFunc(resizeDelay, func() {
			last = target
			busy.Set(true)
			sent := generation
			go func() {
				ctx, cancel := context.WithTimeout(life, 8*time.Second)
				defer cancel()
				err := s.Resize(ctx, target)
				cx.Post(func() {
					busy.Set(false)
					if err != nil && generation == sent && d.follow.Get() {
						d.follow.Set(false)
						feedback.Set(resizeFailure(err))
					}
				})
			}()
		})
	})
}

func resizeFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "服务器未确认分辨率调整，已停止跟随窗口"
	case errors.Is(err, rfb.ErrResize):
		return "当前布局或窗口尺寸不支持调整分辨率"
	default:
		return err.Error()
	}
}

func (d screenControls) menu(readOnly bool, resetViewport func()) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		screens := d.screens.Get()
		if len(screens) > 1 {
			return d.monitorMenu(screens)
		}
		if readOnly {
			return nil
		}
		if count := d.ultraCount.Get(); count > 1 {
			return d.ultraMonitorMenu(count, resetViewport)
		}
		resize := desktopMenuItem("follow-window", "分辨率跟随窗口", func() { d.follow.Set(!d.follow.Get()) })
		resize.Checked = d.follow.Get
		resize.Children = append(resize.Children, menuCheck(resize.Checked))
		resize.Disabled = func() bool { return len(screens) != 1 }
		hint := "按窗口大小调整远端分辨率，会影响其他连接"
		if len(screens) == 0 {
			hint = "服务器未提供可调整的显示器布局"
		}
		resize.Tooltip = text(hint, 13, ink)
		return resize
	})
}

// MonitorInfo contains no geometry or active index. Offer server actions
// rather than local crops or a checkmark that the server cannot confirm.
func (d screenControls) ultraMonitorMenu(count int, resetViewport func()) base.Submenu {
	menu := base.Submenu{
		TestID: "monitors", Label: "显示器，UltraVNC 服务端切换",
		Class: menuItemClass, Style: menuItemStyle(),
		Trigger: core.Group{text("显示器", 13, ink), row(4, text("远端", 12, muted), icon(lucide.ChevronRight(), 13, muted))},
	}
	for i := range count {
		item := desktopMenuItem(fmt.Sprintf("monitor-%d", i+1), fmt.Sprintf("显示器 %d", i+1), func() {
			resetViewport()
			d.switchUltra(i)
		})
		item.Tooltip = text("由服务器切换画面，可能影响其他连接", 13, ink)
		menu.Children = append(menu.Children, item)
	}
	return menu
}

func (d screenControls) monitorMenu(screens []rfb.Screen) base.Submenu {
	current := func() string {
		for i := range screens {
			if d.selected.Get() == &screens[i] {
				return fmt.Sprintf("%d", i+1)
			}
		}
		return "全部"
	}
	menu := base.Submenu{
		TestID: "monitors", LabelFunc: func() string { return "显示器，" + current() },
		Class: menuItemClass, Style: menuItemStyle(),
		Trigger: core.Group{text("显示器", 13, ink), row(4, core.Text{ContentFunc: current, Class: muted, Style: core.Style{FontSize: 12}}, icon(lucide.ChevronRight(), 13, muted))},
	}
	add := func(id, name string, screen *rfb.Screen) {
		item := desktopMenuItem(id, name, func() {
			if screen == nil {
				d.windows.merge()
				return
			}
			if win := d.windows.existing(screen.ID); win != nil {
				win.w.Focus()
				return
			}
			id := screen.ID
			d.monitorID.Set(&id)
		})
		item.Style.Width = core.Pt(218)
		item.Role = core.RoleMenuItemRadio
		item.Checked = func() bool { return d.selected.Get() == screen }
		item.Children = append(item.Children, menuCheck(item.Checked))
		menu.Children = append(menu.Children, item)
	}
	add("monitor-all", "全部显示器", nil)
	for i, screen := range screens {
		add(fmt.Sprintf("monitor-%d", i+1), fmt.Sprintf("显示器 %d · %d × %d", i+1, screen.Rect.Dx(), screen.Rect.Dy()), &screens[i])
	}
	menu.Children = append(menu.Children, d.windows.actions(screens)...)
	return menu
}
