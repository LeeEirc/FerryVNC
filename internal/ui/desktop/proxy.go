package desktop

import (
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type proxyForm struct {
	kind, host, port, user, password, keyFile *core.Signal[string]
}

func newProxyForm(cx *core.Scope) proxyForm {
	return proxyForm{
		kind: core.NewSignal(cx, ""), host: core.NewSignal(cx, ""), port: core.NewSignal(cx, ""),
		user: core.NewSignal(cx, ""), password: core.NewSignal(cx, ""), keyFile: core.NewSignal(cx, ""),
	}
}

func (f proxyForm) config() proxy.Config {
	return proxy.Config{
		Kind: f.kind.Get(), Host: strings.TrimSpace(f.host.Get()), Port: strings.TrimSpace(f.port.Get()),
		User: strings.TrimSpace(f.user.Get()), KeyFile: strings.TrimSpace(f.keyFile.Get()),
	}
}

func (f proxyForm) load(p proxy.Config) {
	f.password.Set("")
	f.host.Set(p.Host)
	f.port.Set(p.Port)
	f.user.Set(p.User)
	f.keyFile.Set(p.KeyFile)
	f.kind.Set(p.Kind)
}

func proxyName(kind string) string {
	switch kind {
	case "":
		return "直连"
	case proxy.SOCKS5:
		return "SOCKS5"
	case proxy.SSH:
		return "SSH"
	default:
		return "未知代理"
	}
}

func (v *viewer) proxyOptions(cx *core.Scope) core.Node {
	f := v.proxy
	kind := f.kind.Get()
	choice := func(id, mode, port string) core.Node {
		b := button("proxy-"+id, proxyName(mode), nil, func() {
			if mode != kind {
				f.load(proxy.Config{Kind: mode, Port: port})
				v.msg.Set("")
			}
		})
		b.Disabled = v.busy.Get
		b.Style.FlexGrow = 1
		b.Style.FlexBasis = core.Pt(0)
		if mode == kind {
			b.Class = "bg-secondary text-accent"
			b.Selected = func() bool { return true }
		}
		return b
	}
	modes := row(4, text("连接方式", 13, muted), choice("direct", "", ""),
		choice("socks5", proxy.SOCKS5, "1080"), choice("ssh", proxy.SSH, "22"))
	if kind == "" {
		return modes
	}

	userHint, passwordLabel := "可选", "代理密码"
	if kind == proxy.SSH {
		userHint, passwordLabel = "必填", "SSH 密码或私钥口令"
	}
	host := field("proxy-host", "主机名或 IP 地址", f.host)
	port := field("proxy-port", "端口", f.port)
	user := field("proxy-user", userHint, f.user)
	pass := field("proxy-password", "仅用于本次连接", f.password)
	pass.Masked = true
	v.loginFields(&host, &port, &user, &pass)
	portField := labeled("端口", port)
	portField.Style.FlexBasis, portField.Style.FlexGrow = core.Pt(80), 0
	form := core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		modes, row(12, labeled(proxyName(kind)+" 服务器", host), portField),
		v.credentialFields(cx, labeled("代理用户名", user), labeled(passwordLabel, pass)),
	}}
	if kind == proxy.SSH {
		key := field("proxy-key", "可选，例如 ~/.ssh/id_ed25519", f.keyFile)
		key.OnChange = func(path string) {
			// Never send a key passphrase as a login password after removing the key.
			if strings.TrimSpace(path) == "" && strings.TrimSpace(f.keyFile.Get()) != "" {
				f.password.Set("")
			}
			f.keyFile.Set(path)
		}
		v.loginFields(&key)
		pick := button("proxy-browse", "选择私钥", lucide.FolderOpen(), func() {
			cx.PickFiles(core.PickFilesOptions{Title: "选择 SSH 私钥", Button: "选择"}, func(files []core.File, err error) {
				if err != nil {
					v.msg.Set(err.Error())
				} else if len(files) > 0 {
					f.keyFile.Set(files[0].Path)
				}
			})
		})
		pick.Disabled = v.busy.Get
		key.Style.FlexGrow, key.Style.FlexBasis = 1, core.Pt(0)
		form.Children = append(form.Children, row(10, key, pick))
		if v.page.Get() != editPage {
			form.Children = append(form.Children, text("密码和私钥均留空时使用 SSH Agent。首次连接或密钥变化时请核对指纹。", 12, muted))
		}
	} else if v.page.Get() != editPage {
		form.Children = append(form.Children, text("SOCKS5 不加密代理密码。仅在可信网络使用，匿名代理请留空账号和密码。", 12, muted))
	}
	return form
}
