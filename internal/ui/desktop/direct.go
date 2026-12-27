package desktop

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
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

func (c *deviceCenter) openDirect(req launch.Request) {
	p := req.Profile
	if !c.openSession(p, func(v *viewer) {
		v.direct = &directLogin{profile: p, prompt: core.NewSignal[chan string](v.cx, nil)}
		v.dialDirect(p, req.Password, req.HasPassword, "")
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

// Never share a form, a password, or a server trust decision across launches.
type directLogin struct {
	profile app.Profile
	prompt  *core.Signal[chan string]
}

func (v *viewer) dialDirect(p app.Profile, password string, supplied bool, gatewayPassword string) {
	address, opt, err := p.Connection(password, gatewayPassword)
	if err != nil {
		v.msg.Set(err.Error())
		return
	}
	v.direct.profile = p
	if !supplied {
		v.useSavedPassword(p, &opt)
		if opt.SavedPassword == nil {
			// The matching download channel and opted-in reconnects share
			// this one answer. The session discards it along with its options.
			opt.PromptPassword = func(ctx context.Context) (string, error) {
				if !supplied {
					var err error
					password, err = v.promptPassword(ctx)
					if err != nil {
						return "", err
					}
					supplied = true
				}
				return password, nil
			}
		}
	}
	// CLI credentials and any interactive correction are session-only.
	p.RememberPassword, p.PasswordPending = false, false
	v.retryWithoutFiles.Set(false)
	v.startSession(p, address, opt, 0)
}

// Keep the same handshake and server identity while the user types.
func (v *viewer) promptPassword(ctx context.Context) (string, error) {
	reply := make(chan string, 1)
	v.cx.Post(func() {
		if ctx.Err() == nil {
			v.direct.prompt.Set(reply)
		}
	})
	select {
	case password := <-reply:
		return password, nil
	case <-ctx.Done():
		v.cx.Post(func() {
			if v.direct.prompt.Get() == reply {
				v.direct.prompt.Set(nil)
			}
		})
		return "", ctx.Err()
	}
}

func (v *viewer) directForm(cx *core.Scope) core.Node {
	p := v.direct.profile
	prompt := v.direct.prompt.Get()
	user := core.NewSignal(cx, p.User)
	password := core.NewSignal(cx, "")
	gateway := core.NewSignal(cx, "")
	submit := func() {
		if prompt != nil {
			if v.direct.prompt.Get() == prompt {
				v.direct.prompt.Set(nil)
				prompt <- password.Get()
				password.Set("")
			}
			return
		}
		if v.busy.Get() {
			return
		}
		p.User = user.Get()
		v.dialDirect(p, password.Get(), true, gateway.Get())
		password.Set("")
		gateway.Set("")
	}
	input := func(id, label string, value *core.Signal[string], masked bool) core.View {
		f := field(id, "", value)
		f.Masked = masked
		f.AutoFocus = id == "password"
		f.OnSubmit = func(string) { submit() }
		return labeled(label, f)
	}
	card := core.View{TestID: "direct-login", Class: "bg-surface text-text border-border", Style: core.Style{
		Width: core.Pct(100), MaxWidth: core.Pt(420), Padding: core.All(24), Gap: 12, CornerRadius: 14, BorderWidth: 1,
	}, Children: []core.Node{
		row(10, icon(lucide.Monitor(), 22, teal), core.Text{Content: "连接远程桌面", Style: panelType}),
		text(p.DisplayAddress(), 14, ink),
	}}
	if prompt == nil {
		card.Children = append(card.Children, input("user", "用户名", user, false))
		if p.Proxy.Kind != "" {
			label := "代理密码"
			if p.Proxy.Kind == proxy.SSH {
				label = "SSH 密码或私钥口令"
			}
			card.Children = append(card.Children, input("proxy-password", label, gateway, true))
		}
	} else if p.User != "" {
		card.Children = append(card.Children, text(p.User, 14, muted))
	}
	card.Children = append(card.Children, input("password", "密码", password, true))
	if prompt == nil {
		card.Children = append(card.Children, core.Text{TestID: "error", Class: danger, ContentFunc: v.msg.Get, Style: hintType})
		if v.diagnostic.Get() != "" {
			card.Children = append(card.Children, detailDisclosure("protocol-diagnostics", "协商详情", diagnosticReport(v.diagnostic.Get)))
		}
		if v.retryWithoutFiles.Get() && p.Files && !p.ViewOnly {
			card.Children = append(card.Children, button("desktop-only", "仅连接桌面", lucide.Monitor(), func() {
				p.Files = false
				submit()
			}))
		}
	}
	card.Children = append(card.Children, row(8, core.View{Style: grow},
		button("cancel", "取消", nil, v.window.Close), primary(button("connect", "连接", nil, submit))))
	return core.Scroll{Style: grow, Children: []core.Node{core.View{
		Style:    core.Style{MinHeight: core.Pct(100), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(16)},
		Children: []core.Node{card},
	}}}
}
