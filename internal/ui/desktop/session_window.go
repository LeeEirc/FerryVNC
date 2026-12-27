package desktop

import (
	"crypto/rand"
	"maps"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (v *viewer) multipleSessions() bool {
	return v.center != nil && len(v.center.windows.Get()) > 1
}

func (c *deviceCenter) launch(p app.Profile, address string, opt session.Options) bool {
	return c.openSession(p, func(v *viewer) { v.startSession(p, address, opt, 0) })
}

func (c *deviceCenter) openSession(p app.Profile, start func(*viewer)) bool {
	key := p.ID
	if key == "" {
		key = "quick:" + rand.Text()
	} else if existing := c.windows.Get()[key]; existing != nil {
		existing.window.Focus()
		return true
	}

	// Own windows on the long-lived root scope, never on a menu or drawer.
	w := desktop.OpenWindow(c.cx, desktop.WindowOptions{
		Title: p.DisplayName(), Width: 1120, Height: 740, Material: core.WindowMaterialPopover,
		TitleBar: desktop.TitleBarHidden, TitleBarHeight: sessionTitleHeight,
		Constraints: core.WindowConstraints{MinWidth: 500, MinHeight: 360},
	}, func(cx *core.Scope) core.Node {
		v := newViewer(cx)
		v.window, v.center, v.reviews = desktop.CurrentWindow(cx), c, c.reviews
		open := maps.Clone(c.windows.GetUntracked())
		open[key] = v
		c.windows.Set(open)
		cx.Cleanup(func() {
			open := maps.Clone(c.windows.GetUntracked())
			delete(open, key)
			c.windows.Set(open)
			if len(open) == 0 && !c.main.Visible() {
				if c.sessionOnly {
					c.cx.Quit()
				} else {
					c.main.Focus()
				}
			}
		})
		v.window.OnClosing(cx, func(e *core.WindowClosing) {
			if s := v.active.Get().session; s != nil {
				// Keep the surface alive until input is released and file
				// transfers have reported their final state.
				e.Cancel()
				v.disconnect(s)
			}
		})
		start(v)
		return v.sessionView(p)
	})
	if w == nil {
		c.msg.Set("无法打开远程桌面窗口")
		return false
	}
	return true
}

func (v *viewer) sessionView(p app.Profile) core.Node {
	return core.View{ClassFunc: func() string { return windowBackground(v.cx) }, Style: windowStyle, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			if active := v.active.Get(); active.session != nil {
				return v.desktop(cx, active.session, active.profile)
			}
			// Even during the handshake, keep the system controls and a drag
			// handle clear of the connection and identity prompts.
			handle := core.Show{When: func() bool { return !desktop.FullScreen(cx) }, Then: func(cx *core.Scope) core.Node {
				return sessionTitleBar(cx)
			}}
			if warning := v.warning.Get(); warning != nil {
				return core.Group{handle, v.identityPage(warning)}
			}
			if v.direct != nil && (v.direct.prompt.Get() != nil || !v.busy.Get()) {
				return core.Group{handle, v.directForm(cx)}
			}
			return core.Group{handle, core.View{TestID: "connecting", Style: core.Style{FlexGrow: 1, Padding: core.All(24), Gap: 12, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{
					icon(lucide.Monitor(), 36, teal), core.Text{Content: p.DisplayName(), Class: ink, Style: deviceNameType(20)},
					core.Text{Class: muted, Style: core.Style{FontSize: 13}, ContentFunc: func() string {
						if msg := v.msg.Get(); msg != "" {
							return msg
						}
						return "正在连接…"
					}},
					button("cancel", "取消连接", nil, v.cancelDial),
				}}}
		}),
	}}
}

func (v *viewer) returnToCenter(p app.Profile) {
	if v.window == nil {
		return
	}
	c := v.center
	if msg := v.msg.Get(); msg != "" {
		if v.direct != nil {
			// Direct sessions own their login and retry UI. Never replace an
			// open device form when a link fails in a different window.
			return
		}
		if c.page.Get() == libraryPage {
			// A failed quick connection is still a draft. A saved device
			// may have been edited while the old window was open.
			if p.ID == "" {
				c.newConnection()
				c.fill(p)
			} else {
				for _, saved := range c.devices.Get() {
					if saved.ID == p.ID {
						p = saved
						break
					}
				}
				c.choose(p, loginPage)
			}
			c.retryWithoutFiles.Set(v.retryWithoutFiles.Get())
			c.msg.Set(msg)
			c.diagnostic.Set(v.diagnostic.Get())
			c.main.Focus()
		} else {
			c.notice.Set(p.DisplayName() + " · " + msg)
		}
	}
	v.window.Close()
}

func (v *viewer) cancelDial() {
	v.cancel()
	if v.window != nil {
		v.window.Close()
		return
	}
	v.warning.Set(nil)
	v.msg.Set(v.reviews[v.center.profile().ReviewKey()].message())
	v.busy.Set(false)
}
