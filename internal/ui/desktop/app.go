// Package desktop implements the NSGo desktop interface for FerryVNC.
package desktop

import (
	"context"
	"strconv"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/video"
	"github.com/nsgo-dev/nsgo/core"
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
	addPage
	detailPage
	removePage
)

type viewer struct {
	center            *deviceCenter
	window            *core.Window
	releaseInput      func()
	panel             *filePanel
	displayPrefs      *core.Signal[display.Preferences]
	transferLimits    *core.Signal[transferLimits]
	original          *core.Signal[bool]
	detached          *core.Signal[[]*monitorWindow]
	monitorID         *core.Signal[*uint32] // nil means the entire desktop. ID 0 is valid.
	reviews           map[app.Profile]*fileReview
	cx                *core.Scope
	life              context.Context
	msg, diagnostic   *core.Signal[string]
	progress          *core.Signal[string]
	busy              *core.Signal[bool]
	readyAt           *core.Signal[time.Time]
	prompt            *core.Signal[*loginPrompt]
	retryWithoutFiles *core.Signal[bool]
	active            *core.Signal[activeDesktop]
	warning           *core.Signal[*identityWarning]
	target            app.Profile
	openedAs          app.Profile   // Device settings at window creation, before any session-only username.
	deviceOrigin      *app.Profile  // Original login for --device or a session-only username.
	external          bool          // CLI and URL launches never update saved devices.
	gatewayLogin      *gatewayLogin // Launch options waiting for the proxy to open a VNC connection.
	pending           *pendingLogin
	passwordSaved     *core.Signal[bool] // First-frame write result shared by this login's reconnects.
	retryRequested    bool
	cancel            context.CancelFunc
	disconnecting     bool
}

func newViewer(cx *core.Scope) *viewer {
	cx.SetTheme(ferryTheme())
	return &viewer{
		cx: cx, life: cx.Context(),
		displayPrefs: core.NewSignal(cx, display.Preferences{}), original: core.NewSignal(cx, false),
		transferLimits: core.NewSignal(cx, transferLimits{}),
		detached:       core.NewSignalFunc[[]*monitorWindow](cx, nil, nil),
		monitorID:      core.NewSignal[*uint32](cx, nil),
		msg:            core.NewSignal(cx, ""), diagnostic: core.NewSignal(cx, ""), busy: core.NewSignal(cx, false),
		progress: core.NewSignal(cx, ""), readyAt: core.NewSignal(cx, time.Time{}),
		prompt: core.NewSignal[*loginPrompt](cx, nil), retryWithoutFiles: core.NewSignal(cx, false),
		active: core.NewSignal(cx, activeDesktop{}), warning: core.NewSignal[*identityWarning](cx, nil),
	}
}

func (v *viewer) ready() bool { return !v.readyAt.Get().IsZero() }

// A device form belongs to the center. Session windows never hold the
// contents of open inputs or write to another device's draft.
type connectionDraft struct {
	playback                            *core.Signal[video.Playback]
	proxy                               proxyForm
	name, host, port, user, password    *core.Signal[string]
	transport, webPath                  *core.Signal[string]
	quality, maxFPS, encoding           *core.Signal[string]
	appleHighPerformance                *core.Signal[bool]
	appleDisplays                       *core.Signal[string]
	ca                                  *core.Signal[string]
	auth                                *core.Signal[rfb.AuthMode]
	tls, files, viewOnly, autoReconnect *core.Signal[bool]
	advanced, remember                  *core.Signal[bool]
	x11VNCFiles, separateDownloads      *core.Signal[bool]
	editing                             *core.Signal[*app.Profile]
}

func newDraft(cx *core.Scope) connectionDraft {
	d := connectionDraft{
		playback: core.NewSignal(cx, video.Playback{}),
		proxy:    newProxyForm(cx),
		name:     core.NewSignal(cx, ""), host: core.NewSignal(cx, ""), port: core.NewSignal(cx, "5900"),
		transport: core.NewSignal(cx, ""), webPath: core.NewSignal(cx, ""),
		quality: core.NewSignal(cx, ""), maxFPS: core.NewSignal(cx, ""), encoding: core.NewSignal(cx, ""),
		appleHighPerformance: core.NewSignal(cx, false), appleDisplays: core.NewSignal(cx, "1"),
		user: core.NewSignal(cx, ""), password: core.NewSignal(cx, ""),
		ca:   core.NewSignal(cx, ""),
		auth: core.NewSignal(cx, rfb.AuthAuto), tls: core.NewSignal(cx, false), files: core.NewSignal(cx, true),
		viewOnly: core.NewSignal(cx, false), autoReconnect: core.NewSignal(cx, false),
		advanced: core.NewSignal(cx, false), remember: core.NewSignal(cx, false),
		x11VNCFiles: core.NewSignal(cx, false), separateDownloads: core.NewSignal(cx, false),
		editing: core.NewSignal[*app.Profile](cx, nil),
	}
	cx.Effect(func() {
		if !d.appleHighPerformance.Get() {
			d.appleDisplays.Set("1")
		}
		if !d.files.Get() {
			d.separateDownloads.Set(false)
			d.x11VNCFiles.Set(false)
		}
	})
	return d
}

func (c *deviceCenter) editingSettings() bool {
	return c.page.Get() == editPage || c.page.Get() == addPage
}

func (c *deviceCenter) profile() app.Profile {
	p := app.Profile{
		Name: c.name.Get(), Host: c.host.Get(), Port: c.port.Get(), User: c.user.Get(), TLS: c.tls.Get(), Files: c.files.Get(),
		Transport: c.transport.Get(), WebPath: c.webPath.Get(),
		Display:  c.displayDraft(),
		Auth:     c.auth.Get(),
		ViewOnly: c.viewOnly.Get(), AutoReconnect: c.autoReconnect.Get(),
		Proxy:                c.proxy.config(),
		X11VNCFiles:          c.x11VNCFiles.Get(),
		SeparateDownloads:    c.separateDownloads.Get(),
		AppleHighPerformance: c.directTCP() && c.appleHighPerformance.Get(),
	}.Normalized()
	if p.AppleHighPerformance && c.appleDisplays.Get() == "2" {
		p.AppleDisplays = 2
	}
	if c.canImportCA() {
		p.CAPEM = c.ca.Get()
	}
	p.RememberPassword = c.remember.Get()
	p.PasswordPending = p.RememberPassword
	if saved := c.editing.Get(); saved != nil {
		p.ID, p.Starred, p.LastConnected = saved.ID, saved.Starred, saved.LastConnected
		if !saved.SameLogin(p) {
			p.LastConnected = 0
			p.RememberPassword, p.PasswordPending = false, false
		} else if saved.RememberPassword && p.RememberPassword {
			p.PasswordPending = saved.PasswordPending
		}
	}
	return p
}

func (c *deviceCenter) newConnection() {
	c.fill(app.Profile{Port: "5900", Files: true})
	c.editing.Set(nil)
	c.page.Set(loginPage)
}

func (c *deviceCenter) closeDrawer() {
	c.newConnection()
	c.page.Set(libraryPage)
}

func (c *deviceCenter) choose(p app.Profile, page connectionPage) {
	c.fill(p)
	c.editing.Set(&p)
	if page == editPage {
		c.advanced.Set(true)
	}
	c.page.Set(page)
}

func (c *deviceCenter) fill(p app.Profile) {
	c.remember.Set(p.RememberPassword)
	c.name.Set(p.Name)
	c.host.Set(p.Host)
	c.port.Set(p.Port)
	c.transport.Set(p.Transport)
	c.webPath.Set(p.WebPath)
	c.playback.Set(p.Display.Playback)
	c.quality.Set(string(p.Display.Quality))
	c.encoding.Set(p.Display.Encoding)
	c.appleHighPerformance.Set(p.AppleHighPerformance)
	c.appleDisplays.Set(strconv.Itoa(max(1, p.AppleDisplays)))
	fps := ""
	if p.Display.MaxFPS != 0 {
		fps = strconv.Itoa(p.Display.MaxFPS)
	}
	c.maxFPS.Set(fps)
	c.user.Set(p.User)
	c.auth.Set(p.Auth)
	c.tls.Set(p.TLS)
	c.ca.Set(p.CAPEM)
	c.viewOnly.Set(p.ViewOnly)
	c.autoReconnect.Set(p.AutoReconnect)
	c.files.Set(p.Files)
	c.proxy.load(p.Proxy)
	c.advanced.Set(p.AppleHighPerformance || p.Display != (display.Preferences{}) || p.Proxy.Kind != "" || p.Auth != rfb.AuthAuto ||
		p.TLS || p.CAPEM != "" || p.ViewOnly || p.AutoReconnect || (p.Files && (p.X11VNCFiles || p.SeparateDownloads)))
	c.x11VNCFiles.Set(p.Files && p.X11VNCFiles)
	c.separateDownloads.Set(p.Files && p.SeparateDownloads)
	c.retryWithoutFiles.Set(false)
	c.password.Set("")
	c.diagnostic.Set("")
	c.msg.Set("")
}

func (c *deviceCenter) saveDevice(previous, next *app.Profile) bool {
	list, err := app.ChangeFavorite(c.devices.Get(), previous, next)
	if err == nil {
		err = c.save(list)
	}
	if err != nil {
		c.msg.Set(err.Error())
		return false
	}
	c.devices.Set(list)
	if next != nil && previous == nil {
		next = &list[len(list)-1]
	}
	c.editing.Set(next)
	if next != nil {
		c.remember.Set(next.RememberPassword)
	}
	c.msg.Set("")
	if previous != nil && previous.RememberPassword {
		store := c.cx.Secrets()
		go func() {
			if err := previous.ForgetPassword(store, list); err != nil {
				c.cx.Post(func() { c.notice.Set(err.Error()) })
			}
		}()
	}
	if next != nil && previous == nil {
		c.section.Set(app.AllDevices)
		c.query.Set("")
	}
	if next == nil || c.editingSettings() {
		c.closeDrawer()
	}
	return true
}

func (c *deviceCenter) submit() {
	if c.busy.Get() || c.active.Get().session != nil {
		return
	}
	if !c.splitAddress() {
		return
	}
	p := c.profile()
	c.diagnostic.Set("")
	c.retryWithoutFiles.Set(false)
	if c.editingSettings() {
		c.saveDevice(c.editing.Get(), &p)
		return
	}
	if saved := c.editing.Get(); saved != nil && !saved.SameLogin(p) {
		// An unsaved change of target is a one-off connection.
		p.ID, p.Starred, p.LastConnected = "", false, 0
	}
	address, options, err := p.Connection(c.password.Get(), c.proxy.password.Get())
	if err != nil {
		c.msg.Set(err.Error())
		return
	}
	// Quick connect only creates a device when explicitly requested. Give
	// the session a stable ID before opening its window or saving a password.
	if c.editing.Get() == nil && p.RememberPassword {
		if !c.saveDevice(nil, &p) {
			return
		}
		p = *c.editing.Get()
	}
	c.password.Set("")
	c.proxy.password.Set("")
	if c.main != nil {
		if c.launch(p, address, options) {
			c.closeDrawer()
		}
		return
	}
	c.beginSession(p, address, options, options.Password != "")
}

// All entry points defer credential lookup or prompting until the negotiated
// method requires it. An explicitly supplied empty CLI password stays empty.
func (v *viewer) beginSession(p app.Profile, address string, opt session.Options, supplied bool) {
	// Only automatic retries of this login keep local session choices.
	v.displayPrefs.Set(p.Display)
	v.transferLimits.Set(transferLimits{})
	v.original.Set(false)
	v.monitorID.Set(nil)
	v.passwordSaved = nil
	if !supplied {
		opt.PromptPassword = v.promptPassword
		if p.CanUseSavedPassword() {
			saved, store := p, v.cx.Secrets()
			opt.SavedPassword = func(n rfb.Negotiation) (string, error) {
				return saved.LoadPassword(store, n)
			}
		}
	}
	if v.external {
		p.RememberPassword, p.PasswordPending = false, false
	}
	v.retryWithoutFiles.Set(false)
	v.startSession(p, address, opt, 0, p.RememberPassword)
}

func (c *deviceCenter) loginFields(fields ...*core.Input) {
	for _, f := range fields {
		f.Disabled = c.busy.Get
		f.OnSubmit = func(string) { c.submit() }
	}
}
