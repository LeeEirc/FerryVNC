package desktop

import (
	"context"
	"net"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// The hint and the actual retry must agree even if the password write
// completes while the form is open. Respect any changes made in the center.
func (v *viewer) retryProfile(p app.Profile) app.Profile {
	if v.external || p.ID == "" || !p.RememberPassword {
		return p
	}
	saved, ok := findDevice(v.center.devices.Get(), p.ID)
	if !ok || !saved.RememberPassword || !saved.SameLogin(p) {
		p.RememberPassword, p.PasswordPending = false, false
	} else if saved.PasswordPending {
		p.PasswordPending = true
	} else if v.passwordSaved != nil {
		p.PasswordPending = !v.passwordSaved.Get()
	}
	return p
}

// Validate retry inputs inside the session without touching a center draft.
func (v *viewer) dialProfile(p app.Profile, password string, supplied bool, gatewayPassword string, acceptTLSVNC bool) {
	p = v.retryProfile(p)
	v.target = p
	address, opt, err := p.Connection(password, gatewayPassword)
	if err != nil {
		v.msg.Set(err.Error())
		return
	}
	if v.gatewayLogin != nil && opt.Dial != nil {
		// Proxy authentication can fail several times before VNC starts.
		// Once connected, only the session's own retry policy may reuse it.
		v.gatewayLogin.askPassword = false
		dial := opt.Dial
		opt.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dial(ctx, network, address)
			if err == nil {
				v.cx.Post(func() { v.gatewayLogin = nil })
			}
			return conn, err
		}
	}
	opt.AcceptTLSVNC = acceptTLSVNC
	v.beginSession(p, address, opt, supplied)
}

// Explicitly returning to settings is the only case where a failed window
// opens a device form. Neither credentials nor an old device snapshot follow it.
func (v *viewer) editConnection() {
	c := v.center
	if c.page.Get() != libraryPage {
		c.main.Focus()
		return
	}
	if saved, ok := c.savedDevice(v.target.ID); ok {
		c.choose(saved, loginPage)
	} else {
		c.newConnection()
		c.fill(v.target)
	}
	c.main.Focus()
	v.window.Close()
}

type loginReply struct{ user, password string }

type loginPrompt struct {
	username, password bool
	lookupErr          error
	reply              chan loginReply
}

func (v *viewer) promptPassword(ctx context.Context, lookupErr error) (string, error) {
	login, err := v.promptLogin(ctx, false, true, lookupErr)
	return login.password, err
}

// Keep the same handshake and server identity while the user types.
func (v *viewer) promptLogin(ctx context.Context, username, password bool, lookupErr error) (loginReply, error) {
	prompt := &loginPrompt{username: username, password: password, lookupErr: lookupErr, reply: make(chan loginReply, 1)}
	v.cx.Post(func() {
		if ctx.Err() == nil {
			v.prompt.Set(prompt)
		}
	})
	select {
	case login := <-prompt.reply:
		return login, ctx.Err()
	case <-ctx.Done():
		v.cx.Post(func() {
			if v.prompt.Get() == prompt {
				v.prompt.Set(nil)
			}
		})
		return loginReply{}, ctx.Err()
	}
}

func (v *viewer) sessionLogin(cx *core.Scope) core.Node {
	p := v.target
	prompt := v.prompt.Get()
	user := core.NewSignal(cx, p.User)
	password := core.NewSignal(cx, "")
	gateway := core.NewSignal(cx, "")
	needUser := prompt != nil && prompt.username
	needKasmPassword := p.Transport == webvnc.KasmVNC && prompt != nil && prompt.password
	gatewayOnly := v.gatewayLogin != nil && v.gatewayLogin.askPassword
	missingInput := func() bool {
		return needUser && strings.TrimSpace(user.Get()) == "" ||
			needKasmPassword && password.Get() == "" || gatewayOnly && gateway.Get() == ""
	}
	submit := func() {
		if missingInput() {
			return
		}
		if prompt != nil {
			if v.prompt.Get() == prompt {
				v.prompt.Set(nil)
				prompt.reply <- loginReply{user.Get(), password.Get()}
				password.Set("")
			}
			return
		}
		if v.busy.Get() {
			return
		}
		secret, supplied, acceptTLSVNC := password.Get(), password.Get() != "", false
		if p.User != user.Get() || supplied {
			v.gatewayLogin = nil
		} else if g := v.gatewayLogin; g != nil {
			secret, supplied, acceptTLSVNC = g.password, g.supplied, g.acceptTLSVNC
		}
		if p.User != user.Get() {
			// Changing the username is a one-off login, not a device edit.
			p.User = user.Get()
			p.RememberPassword, p.PasswordPending = false, false
		}
		v.dialProfile(p, secret, supplied, gateway.Get(), acceptTLSVNC)
		password.Set("")
		gateway.Set("")
	}
	var passwordField core.Ref
	input := func(id, label string, value *core.Signal[string], masked bool) core.View {
		f := field(id, "", value)
		f.Masked = masked
		f.AutoFocus = needUser && id == "user" || gatewayOnly && id == "proxy-password" ||
			!needUser && !gatewayOnly && id == "password"
		f.OnSubmit = func(string) { submit() }
		if id == "password" {
			f.Ref = &passwordField
		} else if id == "user" && needUser && prompt.password {
			f.OnSubmit = func(string) {
				if strings.TrimSpace(user.Get()) != "" {
					passwordField.Focus()
				}
			}
		}
		return labeled(label, f)
	}
	title := "输入 VNC 密码"
	if p.Transport == webvnc.KasmVNC {
		title = "登录 KasmVNC"
	}
	if gatewayOnly {
		title = "输入代理密码"
	} else if prompt == nil {
		title = "重新连接"
	} else if needUser && p.Transport != webvnc.KasmVNC {
		title = "输入 VNC 登录信息"
	}
	if p.Name != "" {
		title = p.DisplayName()
	}
	card := core.View{TestID: "session-login", Class: "bg-surface text-text border-border", Style: core.Style{
		Width: core.Pct(100), MaxWidth: core.Pt(420), Padding: core.All(24), Gap: 12, CornerRadius: 14, BorderWidth: 1,
	}, Children: []core.Node{
		row(10, icon(lucide.Monitor(), 22, teal), core.Text{Content: title, MaxLines: 1, EllipsizeMode: core.EllipsizeTail,
			Style: panelType.Merge(core.Style{FlexShrink: core.Shrink(1)})}),
		text(p.DisplayAddress(), 14, ink),
	}}
	if prompt == nil {
		if !gatewayOnly || v.msg.Get() != "" {
			card.Children = append(card.Children, core.Text{TestID: "error", Class: danger, ContentFunc: v.msg.Get, Style: hintType})
		}
		if gatewayOnly {
			address, _ := p.Proxy.Gateway()
			card.Children = append(card.Children, text("代理账号  "+p.Proxy.User+"@"+address, 13, muted))
		} else {
			card.Children = append(card.Children, input("user", "用户名", user, false))
		}
		if p.Proxy.Kind != "" {
			label := "代理密码"
			if p.Proxy.Kind == proxy.SSH {
				label = "SSH 密码或私钥口令"
			}
			card.Children = append(card.Children, input("proxy-password", label, gateway, true))
		}
	} else if needUser {
		card.Children = append(card.Children, text("服务器要求用户名。本次登录不会修改设备的账号和密码。", 13, muted),
			input("user", "用户名", user, false))
	} else if p.User != "" {
		card.Children = append(card.Children, text(p.User, 14, muted))
	}
	if prompt != nil && prompt.lookupErr != nil {
		card.Children = append(card.Children, core.Text{TestID: "password-notice", Class: danger, Content: prompt.lookupErr.Error(), Style: hintType})
	}
	if !gatewayOnly && (prompt == nil || prompt.password) {
		card.Children = append(card.Children, input("password", "密码", password, true))
		if v.gatewayLogin != nil && v.gatewayLogin.supplied {
			card.Children = append(card.Children, text("VNC 密码留空时使用启动时提供的密码。更换用户名后需重新输入。", 13, muted))
		}
	}
	if !needUser && p.RememberPassword && !v.external {
		card.Children = append(card.Children, core.Text{TestID: "password-hint", Class: muted, Style: hintType, ContentFunc: func() string {
			if p.User != user.Get() {
				return "本次使用其他用户名，不更新设备密码"
			}
			current := v.retryProfile(p)
			if !current.RememberPassword {
				return "本次登录不记住密码"
			}
			if prompt == nil && current.CanUseSavedPassword() {
				return "留空使用已保存密码，输入新密码将在显示桌面后更新"
			}
			return "显示桌面后保存密码"
		}})
	}
	if prompt == nil {
		if v.diagnostic.Get() != "" {
			card.Children = append(card.Children, detailDisclosure("protocol-diagnostics", "协商详情", diagnosticReport(v.diagnostic.Get)))
		}
		if v.retryWithoutFiles.Get() && p.Files && !p.ViewOnly {
			card.Children = append(card.Children, button("desktop-only", "仅连接桌面", lucide.Monitor(), func() {
				p.Files = false
				p = p.Normalized()
				submit()
			}))
		}
	}
	action := "继续连接"
	var actions []core.Node
	if prompt == nil && !gatewayOnly {
		action = "重新连接"
		if !v.external {
			edit := button("edit-connection", "修改连接", nil, v.editConnection)
			edit.Disabled = func() bool { return v.center.page.Get() != libraryPage }
			actions = append(actions, edit)
		}
	}
	connect := primary(button("connect", action, nil, submit))
	connect.Disabled = missingInput
	actions = append(actions, core.View{Style: grow}, button("cancel", "取消", nil, v.cancelDial), connect)
	card.Children = append(card.Children, row(8, actions...))
	return core.Scroll{Style: grow, Children: []core.Node{core.View{
		Style:    core.Style{MinHeight: core.Pct(100), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(16)},
		Children: []core.Node{card},
	}}}
}
