package desktop

import (
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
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
	{rfb.AuthMSLogon, "MS-Logon"},
	{rfb.AuthTight, "Tight"},
	{rfb.AuthRA2, "RA2"},
	{rfb.AuthRA2_256, "RA2_256"},
	{rfb.AuthRA2ne, "RA2ne"},
	{rfb.AuthRA2ne256, "RA2ne_256"},
	{rfb.AuthVeNCrypt, "VeNCrypt"},
	{rfb.AuthTLSNone, "TLSNone"},
	{rfb.AuthTLSVNC, "TLSVNC"},
	{rfb.AuthTLSPlain, "TLSPlain"},
}

func authName(mode rfb.AuthMode) string {
	for _, c := range authChoices {
		if c.mode == mode {
			return c.name
		}
	}
	return "未知认证方式"
}

func profileAuthName(p app.Profile) string {
	if p.Transport == webvnc.KasmVNC {
		return "HTTPS Basic"
	}
	return authName(p.Auth)
}

func (c *deviceCenter) kasmAuthOptions(cx *core.Scope) core.Node {
	return core.View{Style: core.Style{Gap: 3}, Children: []core.Node{c.authHintText(cx), c.caOption(cx)}}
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
		ListStyle: core.Style{MaxHeight: core.Pt(288)},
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
		tls, c.authHintText(cx), core.Show{When: c.canImportCA, Then: c.caOption},
	}}
}

func (c *deviceCenter) canImportCA() bool {
	return c.tls.Get() || c.transport.Get() == "wss" || c.isKasmVNC()
}

func (c *deviceCenter) caOption(cx *core.Scope) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		if cert := c.ca.Get(); cert != "" {
			remove := button("remove-ca", "移除", nil, func() {
				c.ca.Set("")
				c.msg.Set("")
			})
			remove.Disabled = c.busy.Get
			name := app.Profile{TLS: true, CAPEM: cert}.CAName()
			return row(8, core.Text{TestID: "ca-name", Content: "CA · " + name, Class: muted, MaxLines: 2, Style: grow}, remove)
		}
		pick := button("import-ca", "导入 CA 证书", lucide.FolderOpen(), func() {
			cx.PickFiles(core.PickFilesOptions{Title: "选择 PEM 或 DER 格式的 CA 证书", Button: "导入"}, func(files []core.File, err error) {
				if err != nil {
					c.msg.Set("无法打开证书选择器")
				} else if len(files) > 0 {
					cert, err := app.ImportCA(files[0].Path)
					if err != nil {
						c.msg.Set(err.Error())
						return
					}
					c.ca.Set(cert)
					c.msg.Set("")
				}
			})
		})
		pick.Disabled = c.busy.Get
		return row(8, pick, text("可选，仅此设备使用", 12, muted))
	})
}

func (c *deviceCenter) rememberOption(*core.Scope) core.Node {
	saved := c.editing.Get()
	if saved != nil && !saved.SameLogin(c.profile()) {
		return text("登录信息已更改，保存设备后可重新选择记住密码。", 12, muted)
	}
	label := "记住密码"
	if c.editingSettings() {
		if saved == nil || !saved.RememberPassword || saved.PasswordPending {
			label = "下次登录成功后记住密码"
		}
	} else if saved == nil {
		label = "保存设备并记住密码"
	} else {
		// Saved devices can also forget a password without starting a session.
		return checkbox("remember-password", label, c.remember.Get, func(on bool) {
			next := *saved
			next.RememberPassword, next.PasswordPending = on, on
			c.saveDevice(saved, &next)
		}, c.busy.Get)
	}
	return toggle("remember-password", label, c.remember, c.busy.Get)
}

func (c *deviceCenter) authHintText(*core.Scope) core.Node {
	return core.Text{TestID: "auth-hint", Class: muted, Style: hintType, ContentFunc: c.authHint}
}

func (c *deviceCenter) authHint() string {
	if c.isKasmVNC() {
		return "使用 HTTPS Basic 认证，用户名和密码可在连接时补填。"
	}
	mode := c.auth.Get()
	switch mode {
	case rfb.AuthApple:
		return "请填写 Mac 用户名和密码。标准 Apple 认证不加密桌面画面。"
	case rfb.AuthMSLogon:
		return "请填写 Windows 用户名和密码。仅加密登录信息，无法验证服务器身份。"
	case rfb.AuthTight:
		return "由 Tight 协商 VNC 密码或免登录。VNC 画面未加密。"
	case rfb.AuthRA2, rfb.AuthRA2_256:
		return "登录与会话全程加密。连接前请核对服务器公钥指纹。"
	case rfb.AuthRA2ne, rfb.AuthRA2ne256:
		return "仅登录过程加密。连接前请核对服务器公钥指纹。"
	case rfb.AuthVeNCrypt:
		if c.tls.Get() {
			return "仅使用 VeNCrypt 的 X.509 子类型，按系统信任列表和导入的 CA 验证证书。"
		}
		return "仅使用 VeNCrypt 的 X.509 子类型，全程使用 TLS。"
	case rfb.AuthTLSNone:
		return anonymousHint("匿名 TLS 免登录，无法验证服务器身份。")
	case rfb.AuthTLSVNC:
		return anonymousHint("匿名 TLS 无法验证服务器身份。VNC 密码只使用前 8 字节。")
	case rfb.AuthTLSPlain:
		return anonymousHint("匿名 TLS 无法验证服务器身份。请填写用户名和密码。")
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

func anonymousHint(hint string) string {
	if err := anontls.Check(); err != nil {
		return hint + anontls.UnavailableMessage(err) + "。"
	}
	return hint
}

// Only explain a specific incompatibility when the final offer is unambiguous.
// Never display a server-supplied reason as part of a login error.
func negotiationError(err error, mode rfb.AuthMode, reports []rfb.Diagnostics) string {
	if mode == rfb.AuthAuto && len(reports) > 0 && errors.Is(err, rfb.ErrSecurity) && !errors.Is(err, anontls.ErrUnavailable) {
		d := reports[len(reports)-1]
		if d.Negotiated.SecurityType == 0 {
			if hint := unsupportedOffer(d); hint != "" {
				return hint
			}
		}
	}
	return loginError(err, mode)
}

func unsupportedOffer(d rfb.Diagnostics) string {
	switch {
	case d.Tight != nil:
		if len(d.Tight) == 1 && d.Tight[0] == 129 {
			return "Tight 仅提供 UnixLogin，当前不支持。请确认服务器是否可启用 VncAuth。"
		}
	case d.VeNCrypt != nil:
		if len(d.VeNCrypt) == 1 && d.VeNCrypt[0] == 256 {
			return "VeNCrypt 仅提供未加密的 Plain。请在服务器上启用 X509Plain。"
		}
	default:
		codes := d.Offered
		if len(d.Continue) > 0 {
			codes = d.Continue
		}
		if n := d.Negotiated; len(codes) == 0 && n.AdvertisedMajor > 3 && n.Minor == 8 {
			return "服务器未提供 RFB 3.8 认证方式。请向管理员确认是否允许标准 VNC 直连。"
		}
		if len(codes) == 2 && slices.Contains(codes, 13) && slices.Contains(codes, 133) {
			return "服务器仅提供 RA2 和 RA2_256 两步认证。当前版本不支持这两种方式，请使用支持两步认证的客户端。"
		}
		if len(codes) == 1 {
			switch codes[0] {
			case 18:
				return "服务器仅提供独立 TLS（类型 18），请确认是否可启用 VeNCrypt 的 X.509 认证。"
			case 13, 133, 20, 22, 112, 114, 115:
				return "服务器仅提供 " + rfb.SecurityName(codes[0]) + "，当前不支持。请向管理员确认可用的 VNC 认证方式。"
			}
		}
	}
	return ""
}

func loginError(err error, mode rfb.AuthMode) string {
	switch {
	case errors.Is(err, session.ErrSeparateDownloads):
		return session.ErrSeparateDownloads.Error()
	case errors.Is(err, webvnc.ErrLogin):
		return webvnc.ErrLogin.Error()
	case errors.Is(err, rfb.ErrUsernameRequired):
		return "服务器要求用户名，请填写用户名后重试。"
	case errors.Is(err, rfb.ErrAuth):
		return "认证失败，请检查用户名、密码和认证方式。"
	case errors.Is(err, anontls.ErrUnavailable):
		return anontls.UnavailableMessage(err)
	case errors.Is(err, rfb.ErrSecurity):
		if mode != rfb.AuthAuto {
			return "无法协商" + authName(mode) + "，请检查服务器设置和高级选项。"
		}
		return "没有可用的认证方式，请检查服务器设置。"
	case errors.Is(err, rfb.ErrProtocol):
		return "服务器响应不符合 VNC 协议，请检查端口和服务端设置。"
	case errors.Is(err, rfb.ErrTLS):
		return "TLS 握手失败，请检查服务器的 TLS 设置。"
	}
	// The SSH dialer wraps failures as "localized step：%w". Keep that
	// context without displaying the underlying address or private key path.
	if cause := errors.Unwrap(err); cause != nil {
		if step, ok := strings.CutSuffix(err.Error(), "："+cause.Error()); ok {
			return step
		}
	}
	// Winsock errors use native codes, distinct from Go's POSIX constants.
	winsock := func(code syscall.Errno) bool { return runtime.GOOS == "windows" && errors.Is(err, code) }
	var op *net.OpError
	var dns *net.DNSError
	var network net.Error
	switch {
	case errors.As(err, &op) && op.Op == "socks connect":
		return "SOCKS5 代理连接失败，请检查代理设置和目标地址。"
	case errors.As(err, &dns):
		return "无法解析主机名，请检查主机名和 DNS 设置。"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout(), winsock(10060):
		return "连接超时，请检查网络和防火墙设置。"
	case errors.Is(err, syscall.ECONNREFUSED), winsock(10061):
		return "目标主机拒绝连接，请确认 VNC 服务已启动且端口正确。"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH), winsock(10051), winsock(10065):
		return "无法到达目标主机，请检查地址和网络连接。"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.ErrClosedPipe),
		errors.Is(err, syscall.ECONNRESET), winsock(10054):
		return "服务器在协商期间断开连接，请检查 VNC 服务和端口。"
	case op != nil:
		return "网络连接失败，请检查目标地址和网络设置。"
	default:
		return err.Error()
	}
}
