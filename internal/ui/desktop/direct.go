package desktop

import (
	"fmt"
	"os"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// Direct uses the hidden root only to own the independent session windows.
// It never mounts the library or writes a stale snapshot of saved devices.
func Direct(cx *core.Scope, req launch.Request) core.Node {
	c := newDeviceCenter(cx, nil, nil)
	c.sessionOnly = true
	c.listenForLinks()
	cx.Post(func() {
		c.openDirect(req)
		req = launch.Request{}
	})
	return nil
}

func (c *deviceCenter) listenForLinks() {
	if c.main == nil {
		return
	}
	// On macOS the launch event can arrive with no command-line arguments.
	// Allow AppKit to deliver pending openURLs before showing the library.
	dedicated := c.sessionOnly
	waiting := !dedicated && !c.main.Visible()
	if waiting {
		c.cx.AfterFunc(100*time.Millisecond, func() {
			if waiting {
				waiting = false
				c.main.Focus()
			}
		})
	}
	desktop.OnOpenLinks(c.cx, func(links []string) {
		for _, raw := range links {
			req, err := launch.ParseURL(raw)
			if err != nil {
				if !c.sessionOnly {
					c.notice.Set(err.Error())
				}
				continue
			}
			if waiting {
				waiting = false
				c.sessionOnly = true
			}
			c.openDirect(req)
		}
	})
	desktop.OnReopen(c.cx, func() {
		if dedicated {
			for _, v := range c.windows.GetUntracked() {
				v.window.Focus()
				return
			}
			return
		}
		// An explicit app reopen after a cold URL launch requests the library.
		waiting, c.sessionOnly = false, false
		c.main.Focus()
	})
}

// Only keep the original launch options until the proxy opens the tunnel.
// An explicitly empty VNC password still overrides the saved device password.
type gatewayLogin struct {
	password               string
	supplied, acceptTLSVNC bool
	askPassword            bool
}

func (c *deviceCenter) openDirect(req launch.Request) {
	p := req.Profile
	if !c.openSession(p, func(v *viewer) {
		v.external = true
		// Startup has already resolved --device and cleared the selector.
		// Only a saved profile has an ID. URLs and direct addresses do not.
		if p.ID != "" {
			v.deviceOrigin = &p
			g := p.Proxy
			needsPassword := g.Kind == proxy.SOCKS5 && g.User != "" ||
				g.Kind == proxy.SSH && g.KeyFile == "" && os.Getenv("SSH_AUTH_SOCK") == ""
			// Give an SSH key or agent a chance before asking. A locked
			// key or an unavailable agent can still require a password.
			if needsPassword || g.Kind == proxy.SSH && (req.HasPassword || req.AcceptTLSVNC) {
				v.gatewayLogin = &gatewayLogin{
					password: req.Password, supplied: req.HasPassword,
					acceptTLSVNC: req.AcceptTLSVNC, askPassword: needsPassword,
				}
				v.cx.Cleanup(func() { v.gatewayLogin = nil })
			}
			if needsPassword {
				v.target = p
				req = launch.Request{}
				return
			}
		}
		v.dialProfile(p, req.Password, req.HasPassword, "", req.AcceptTLSVNC)
		req = launch.Request{}
	}) {
		if c.sessionOnly {
			fmt.Fprintln(os.Stderr, "FerryVNC:", c.msg.Get())
			c.cx.Quit()
		} else {
			c.notice.Set(c.msg.Get())
		}
	}
}
