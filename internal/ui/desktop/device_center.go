package desktop

import (
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// deviceCenter owns the saved profiles and the connection draft. A desktop
// window gets a separate viewer, independent of the currently selected device.
type deviceCenter struct {
	*viewer
	connectionDraft
	devices        *core.Signal[[]app.Profile]
	page           *core.Signal[connectionPage]
	main           *core.Window
	sessionOnly    bool
	toolsLeft      *core.Signal[core.Points]
	section        *core.Signal[app.DeviceSection]
	query, notice  *core.Signal[string]
	list           *core.Signal[bool]
	windows        *core.Signal[map[string]*viewer]
	clipboardOwner *core.Signal[*viewer]
	clipboardPeers clipboardPeers
	save           func([]app.Profile) error
	saveView       func(bool) error
}

func Root(cx *core.Scope) core.Node {
	profiles, err := app.LoadProfiles()
	c := newDeviceCenter(cx, profiles, err)
	list, viewErr := app.LoadListView()
	if viewErr != nil && err == nil {
		c.notice.Set("无法读取视图偏好：" + viewErr.Error())
	}
	c.list.Set(list)
	c.listenForLinks()
	return c.view()
}

func newDeviceCenter(cx *core.Scope, profiles []app.Profile, err error) *deviceCenter {
	desktop.SetTitle(cx, "FerryVNC")
	c := &deviceCenter{
		viewer: newViewer(cx), connectionDraft: newDraft(cx),
		main: desktop.CurrentWindow(cx), devices: core.NewSignalFunc(cx, profiles, nil),
		page:    core.NewSignal(cx, libraryPage),
		section: core.NewSignal(cx, app.AllDevices), query: core.NewSignal(cx, ""),
		notice: core.NewSignal(cx, ""), list: core.NewSignal(cx, false),
		windows:        core.NewSignalFunc(cx, map[string]*viewer{}, nil),
		clipboardOwner: core.NewSignal[*viewer](cx, nil),
		save:           app.SaveProfiles, saveView: app.SaveListView,
	}
	c.center = c
	c.reviews = make(map[app.Profile]fileReview)
	if err != nil {
		c.notice.Set("无法读取设备列表：" + err.Error())
		// Keep quick connect available without overwriting unreadable data.
		c.save = func([]app.Profile) error { return err }
	}
	c.watchClipboardPeers()
	if c.main != nil {
		c.toolsLeft = core.NewSignal(cx, core.Points(0))
		c.main.OnClosing(cx, func(e *core.WindowClosing) {
			if len(c.windows.Get()) > 0 {
				e.Cancel()
				c.main.Hide()
			}
		})
	}
	return c
}

func (c *deviceCenter) view() core.Node {
	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if c.main == nil {
			// Single-surface platforms present the session in place.
			if active := c.active.Get(); active.session != nil {
				return c.desktop(cx, active.session, active.profile)
			}
			if w := c.warning.Get(); w != nil {
				return c.identityPage(w)
			}
			if c.prompt.Get() != nil {
				return c.sessionLogin(cx)
			}
		}
		// Reflow only when a breakpoint changes. Keep the form mounted
		// independently so a resize cannot reset its input focus.
		compact := core.NewMemo(cx, func() bool { return c.main == nil && cx.Env().Window().Width < 650 })
		var title core.Node
		if c.main != nil {
			title = c.titleBar(cx)
		}
		return core.Group{title, core.Dynamic(func(cx *core.Scope) core.Node { return c.library(cx, compact.Get()) }), core.Dynamic(c.drawer)}
	})
	return core.View{ClassFunc: func() string { return windowBackground(c.cx) }, Style: windowStyle, Children: []core.Node{content}}
}

func (c *deviceCenter) drawer(cx *core.Scope) core.Node {
	page := c.page.Get()
	if page == libraryPage {
		return nil
	}
	var body core.Node
	if page == detailPage || page == removePage {
		body = c.deviceDetails(cx, *c.editing.Get(), page == removePage)
	} else {
		body = c.connectionForm(cx, c.editingSettings())
	}
	closeDrawer := func() {
		if !c.busy.Get() {
			c.closeDrawer()
		}
	}
	panel := glassPopup(0, 0)
	panel.Width, panel.MaxWidth = core.Pt(438), core.Pct(100)
	var handle core.Node
	if c.main != nil {
		handle = c.drawerTitleBar(cx, closeDrawer)
	}
	return core.Modal{Role: core.RoleDialog, Label: "设备", OnRequestClose: func(string) { closeDrawer() },
		Children: []core.Node{handle, core.View{
			Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexBasis: core.Pt(0), Background: core.RGBA(0x0b1928, .16)},
			Children: []core.Node{
				core.View{Style: grow, OnPress: func(core.PressEvent) { closeDrawer() }},
				core.View{TestID: "device-drawer", Class: glassSurface, Style: panel, Children: []core.Node{body}},
			},
		}}}
}

func (c *deviceCenter) addDevice() {
	c.newConnection()
	c.page.Set(addPage)
}
func (c *deviceCenter) showDetails(p app.Profile) { c.choose(p, detailPage) }
func (c *deviceCenter) editDevice(p app.Profile)  { c.choose(p, editPage) }
func (c *deviceCenter) duplicateDevice(p app.Profile) {
	p.Name = p.DisplayName() + " 副本"
	p.ID, p.LastConnected, p.Starred = "", 0, false
	p.RememberPassword, p.PasswordPending = false, false
	c.addDevice()
	c.fill(p)
}
func (c *deviceCenter) confirmRemoval(p app.Profile) { c.choose(p, removePage) }
func (c *deviceCenter) removeDevice(p app.Profile) {
	if !c.deviceOpen(p) {
		c.saveDevice(&p, nil)
	}
}
func (c *deviceCenter) deviceOpen(p app.Profile) bool { return c.windows.Get()[p.ID] != nil }

func autoLogin(p app.Profile) bool {
	return p.CanUseSavedPassword() && p.LastConnected > 0 && p.Proxy.Kind == ""
}

func (c *deviceCenter) connectDevice(p app.Profile) {
	if v := c.windows.Get()[p.ID]; v != nil {
		c.closeDrawer()
		v.window.Focus()
		return
	}
	c.choose(p, loginPage)
	if autoLogin(p) {
		c.submit()
	}
}

func (c *deviceCenter) savedDevice(id string) (app.Profile, bool) {
	return findDevice(c.devices.GetUntracked(), id)
}

func findDevice(devices []app.Profile, id string) (app.Profile, bool) {
	for _, p := range devices {
		if p.ID == id {
			return p, true
		}
	}
	return app.Profile{}, false
}

// Merge metadata into the latest snapshot so a background connection
// finishing after an edit cannot restore old settings.
func (c *deviceCenter) updateDevice(id string, change func(*app.Profile)) {
	if id == "" {
		return
	}
	list := slices.Clone(c.devices.Get())
	for i := range list {
		if list[i].ID != id {
			continue
		}
		change(&list[i])
		if err := c.save(list); err != nil {
			c.notice.Set("无法保存设备：" + err.Error())
			return
		}
		c.devices.Set(list)
		// A login form or editor may still be open when the first frame
		// arrives. Refresh the saved status without resetting form inputs.
		if saved := c.editing.Get(); saved != nil && saved.ID == id &&
			saved.PasswordPending != list[i].PasswordPending && saved.SameLogin(list[i]) {
			next := *saved
			next.PasswordPending = list[i].PasswordPending
			c.editing.Set(&next)
		}
		return
	}
}
func (c *deviceCenter) connected(p app.Profile, device *deviceApproval) {
	c.updateDevice(p.ID, func(current *app.Profile) {
		if current.SameLogin(p) {
			current.LastConnected = time.Now().Unix()
			if device != nil && device.approved.Fingerprint != "" && current.Identity == device.saved.Identity {
				current.Identity = device.approved
			}
			if current.RememberPassword && p.RememberPassword {
				current.PasswordPending = p.PasswordPending
			}
		}
	})
}
