package desktop

import (
	"errors"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

var authChoices = [...]struct {
	mode rfb.AuthMode
	name string
}{
	{rfb.AuthAuto, "自动协商"},
	{rfb.AuthVNC, "VNC 密码"},
	{rfb.AuthApple, "Apple 屏幕共享"},
	{rfb.AuthRA2ne, "RA2ne"},
	{rfb.AuthRA2ne256, "RA2ne_256"},
	{rfb.AuthVeNCrypt, "VeNCrypt"},
}

func authName(mode rfb.AuthMode) string {
	for _, c := range authChoices {
		if c.mode == mode {
			return c.name
		}
	}
	return "未知认证方式"
}

func (c *deviceCenter) authOptions(cx *core.Scope) core.Node {
	current := func() string { return authName(c.auth.Get()) }
	style := buttonBase("", "", nil).Style
	style.JustifyContent = core.JustifySpaceBetween
	style.Width = core.Pt(166)
	item := menuItemStyle()
	item.Width = core.Pct(100)
	picker := base.Select{
		TestID: "auth-mode", LabelFunc: func() string { return "认证方式，" + current() },
		Disabled: c.busy.Get, Value: func() *string { s := string(c.auth.Get()); return &s },
		Items: func() []base.SelectItem {
			strict := c.tls.Get()
			items := make([]base.SelectItem, 0, len(authChoices))
			for _, c := range authChoices {
				items = append(items, base.SelectItem{Value: string(c.mode), Title: c.name, Disabled: strict && !c.mode.SupportsTLS()})
			}
			return items
		},
		OnChange: func(value *string) {
			if value != nil {
				c.auth.Set(rfb.AuthMode(*value))
				c.msg.Set("")
			}
		},
		Class: "bg-inset hover:bg-surface-hover text-text", Style: style,
		Trigger:    core.Group{core.Text{TestID: "auth-current", ContentFunc: current, Style: core.Style{FontSize: 13}}, icon(lucide.ChevronsUpDown(), 14, muted)},
		PopupClass: glassSurface, PopupStyle: glassPopup(5, 10), Margin: 8,
		ItemClass: "text-text hover:bg-surface-hover focus:bg-secondary", ItemStyle: item,
		RenderItem: func(entry base.SelectEntry) core.Node {
			return core.Group{text(entry.Title, 13, ink), menuCheck(func() bool { return string(c.auth.Get()) == entry.Value })}
		},
	}
	tls := toggle("tls", "仅允许受信任的 TLS 连接", c.tls, func() bool {
		return c.busy.Get() || !c.tls.Get() && !c.auth.Get().SupportsTLS()
	})
	return core.View{Style: core.Style{Gap: 3}, Children: []core.Node{
		row(8, text("认证方式", 13, muted), core.View{Style: grow}, picker),
		tls, c.authHintText(cx), c.rememberOption(),
	}}
}

// Only a saved favorite can own a password. Changing the destination, route,
// user or authentication settings requires updating the favorite first.
func (c *deviceCenter) rememberOption() core.Node {
	return core.Show{When: func() bool {
		p := c.editing.Get()
		return c.page.Get() == loginPage && p != nil && p.SameLogin(c.profile())
	}, Then: func(*core.Scope) core.Node {
		return checkbox("remember-password", "登录成功后将密码存入系统凭据库", func() bool {
			return c.profile().RememberPassword
		}, func(on bool) {
			saved := c.editing.Get()
			next := *saved
			next.RememberPassword = on
			c.saveDevice(saved, &next)
		}, c.busy.Get)
	}}
}

func (c *deviceCenter) authHintText(*core.Scope) core.Node {
	return core.Text{TestID: "auth-hint", Class: muted, Style: core.Style{FontSize: 12}, ContentFunc: c.authHint}
}

func (c *deviceCenter) authHint() string {
	mode := c.auth.Get()
	switch mode {
	case rfb.AuthApple:
		return "请填写 Mac 用户名和密码。VNC 画面未加密。"
	case rfb.AuthRA2ne, rfb.AuthRA2ne256:
		return "仅登录过程加密。连接前请核对服务器公钥指纹。"
	case rfb.AuthVeNCrypt:
		if !c.tls.Get() {
			return "仅使用 VeNCrypt 的 X509 子类型，全程使用 TLS。"
		}
	}
	if mode == rfb.AuthVNC || mode == rfb.AuthAuto && len(c.password.Get()) > 8 {
		if c.tls.Get() {
			return "仅允许受信任的 TLS。VNC 密码认证只使用前 8 字节。"
		}
		return "优先使用 TLS。VNC 密码认证只使用前 8 字节。"
	}
	if c.tls.Get() {
		return "严格模式下只连接证书受信任的 TLS 服务器。"
	}
	return "优先使用 TLS。普通 VNC 仅适用于可信网络或加密隧道。"
}

func loginError(err error, mode rfb.AuthMode) string {
	switch {
	case errors.Is(err, rfb.ErrUsernameRequired):
		return "服务器要求用户名，请填写用户名后重试。"
	case errors.Is(err, rfb.ErrAuth):
		return "认证失败，请检查用户名、密码和认证方式。"
	case errors.Is(err, rfb.ErrSecurity):
		if mode != rfb.AuthAuto {
			return "无法协商" + authName(mode) + "，请检查服务器设置和高级选项。"
		}
		return "没有可用的认证方式，请检查服务器设置。"
	default:
		return err.Error()
	}
}
