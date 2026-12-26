// Package desktop implements the NSGo desktop interface for FerryVNC.
package desktop

import (
	"context"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// Keep the active desktop bound to the settings used to dial it. Editing a
// connection draft must not remount the canvas or change the review key.
type activeDesktop struct {
	session *session.Session
	profile app.Profile
}

type connectionPage int

const (
	loginPage connectionPage = iota
	libraryPage
	editPage
)

type viewer struct {
	panel                       *filePanel
	frameMode                   display.Mode
	proxy                       proxyForm
	reviews                     map[app.Profile]fileReview
	cx                          *core.Scope
	life                        context.Context
	name, host, port, user      *core.Signal[string]
	password, msg               *core.Signal[string]
	tls, files, busy            *core.Signal[bool]
	viewOnly, autoReconnect     *core.Signal[bool]
	advanced, separateDownloads *core.Signal[bool]
	active                      *core.Signal[activeDesktop]
	warning                     *core.Signal[*identityWarning]
	favorites                   *core.Signal[[]app.Profile]
	page                        *core.Signal[connectionPage]
	editing                     *core.Signal[*app.Profile]
	cancel                      context.CancelFunc
	disconnecting               bool
}

// Root opens the saved connection list or a new connection form.
func Root(cx *core.Scope) core.Node {
	profiles, err := app.LoadProfiles()
	return connectionRoot(cx, profiles, err)
}

func connectionRoot(cx *core.Scope, profiles []app.Profile, err error) core.Node {
	desktop.SetTitle(cx, "FerryVNC")
	cx.SetTheme(ferryTheme())
	v := &viewer{
		cx: cx, life: cx.Context(), proxy: newProxyForm(cx),
		reviews: make(map[app.Profile]fileReview),
		name:    core.NewSignal(cx, ""), host: core.NewSignal(cx, ""), port: core.NewSignal(cx, ""),
		user: core.NewSignal(cx, ""), password: core.NewSignal(cx, ""),
		msg: core.NewSignal(cx, ""), busy: core.NewSignal(cx, false),
		tls: core.NewSignal(cx, false), files: core.NewSignal(cx, false),
		viewOnly: core.NewSignal(cx, false), autoReconnect: core.NewSignal(cx, false),
		advanced: core.NewSignal(cx, false), separateDownloads: core.NewSignal(cx, false),
		active: core.NewSignal(cx, activeDesktop{}), warning: core.NewSignal[*identityWarning](cx, nil),
		favorites: core.NewSignalFunc[[]app.Profile](cx, nil, nil),
		page:      core.NewSignal(cx, loginPage), editing: core.NewSignal[*app.Profile](cx, nil),
	}
	v.newConnection()
	cx.Effect(func() {
		if !v.files.Get() {
			v.separateDownloads.Set(false)
		}
	})
	if err != nil {
		v.msg.Set("无法读取收藏：" + err.Error())
	} else {
		v.favorites.Set(profiles)
		if len(profiles) > 0 {
			v.page.Set(libraryPage)
		}
	}
	page := core.Dynamic(func(cx *core.Scope) core.Node {
		if active := v.active.Get(); active.session != nil {
			return v.desktop(cx, active.session, active.profile)
		}
		if w := v.warning.Get(); w != nil {
			return v.identityPage(w)
		}
		if v.page.Get() == libraryPage {
			return v.favoriteList()
		}
		return v.connectionForm(cx, v.page.Get() == editPage)
	})
	return core.View{ClassFunc: func() string { return windowBackground(cx) }, Style: grow, Children: []core.Node{page}}
}

func (v *viewer) profile() app.Profile {
	return app.Profile{
		Name: v.name.Get(), Host: v.host.Get(), Port: v.port.Get(), User: v.user.Get(), TLS: v.tls.Get(), Files: v.files.Get(),
		ViewOnly: v.viewOnly.Get(), AutoReconnect: v.autoReconnect.Get(),
		Proxy:             v.proxy.config(),
		SeparateDownloads: v.separateDownloads.Get(),
	}.Normalized()
}

func (v *viewer) newConnection() {
	v.fill(app.Profile{Port: "5900", Files: true})
	v.editing.Set(nil)
	v.page.Set(loginPage)
}

func (v *viewer) showFavorites() {
	v.newConnection()
	v.page.Set(libraryPage)
}

func (v *viewer) choose(p app.Profile, page connectionPage) {
	v.fill(p)
	v.editing.Set(&p)
	if page == editPage {
		v.advanced.Set(true)
	}
	v.page.Set(page)
}

func (v *viewer) fill(p app.Profile) {
	v.name.Set(p.Name)
	v.host.Set(p.Host)
	v.port.Set(p.Port)
	v.user.Set(p.User)
	v.tls.Set(p.TLS)
	v.viewOnly.Set(p.ViewOnly)
	v.autoReconnect.Set(p.AutoReconnect)
	v.files.Set(p.Files)
	v.proxy.load(p.Proxy)
	v.advanced.Set(p.Proxy.Kind != "" || p.TLS || p.ViewOnly || p.AutoReconnect || (p.Files && p.SeparateDownloads))
	v.separateDownloads.Set(p.Files && p.SeparateDownloads)
	v.password.Set("")
	v.msg.Set("")
}

func (v *viewer) changeFavorite(previous, next *app.Profile) {
	list, err := app.ChangeFavorite(v.favorites.Get(), previous, next)
	if err == nil {
		err = app.SaveProfiles(list)
	}
	if err != nil {
		v.msg.Set(err.Error())
		return
	}
	v.favorites.Set(list)
	v.editing.Set(next)
	v.msg.Set("")
	if len(list) == 0 {
		v.page.Set(loginPage)
	} else if v.page.Get() == editPage {
		v.showFavorites()
	}
}

func (v *viewer) submit() {
	if v.busy.Get() || v.active.Get().session != nil {
		return
	}
	p := v.profile()
	if v.page.Get() == editPage {
		v.changeFavorite(v.editing.Get(), &p)
		return
	}
	address, options, err := p.Connection(v.password.Get(), v.proxy.password.Get())
	if err != nil {
		v.msg.Set(err.Error())
		return
	}
	v.password.Set("")
	v.proxy.password.Set("")
	// Automatic retries keep the selection. A new login starts in Auto.
	v.frameMode = display.Auto
	v.startSession(p, address, options, 0)
}

func (v *viewer) cancelDial() {
	v.cancel()
	v.warning.Set(nil)
	v.msg.Set(v.reviews[v.profile().ReviewKey()].message())
	v.busy.Set(false)
}

func (v *viewer) loginFields(fields ...*core.Input) {
	for _, f := range fields {
		f.Disabled = v.busy.Get
		f.OnSubmit = func(string) { v.submit() }
	}
}
