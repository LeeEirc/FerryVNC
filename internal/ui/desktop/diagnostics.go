package desktop

import (
	"fmt"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Tight authentication numbers are a separate namespace. In particular,
// 129 means UnixLogin here, not the RFB RSA-AES-256 method.
func offerNames(codes []uint32, tight bool) string {
	const limit = 12
	if tight && len(codes) == 0 {
		return "隐式免认证"
	}
	var names []string
	for i, code := range codes {
		if i == limit {
			names = append(names, fmt.Sprintf("… 共 %d 项", len(codes)))
			break
		}
		name := rfb.SecurityName(code)
		if tight && code != 1 && code != 2 {
			name = fmt.Sprintf("类型 %d", code)
			if code == 129 {
				name = "UnixLogin"
			}
		}
		if !strings.HasPrefix(name, "类型 ") {
			name += fmt.Sprintf(" (%d)", code)
		}
		names = append(names, name)
	}
	return strings.Join(names, "、")
}

// A certificate exception or a VeNCrypt fallback can require another
// connection. Keep the offers separate and show the final attempt first.
func formatDiagnostic(reports []rfb.Diagnostics, mode rfb.AuthMode, strict bool) string {
	if len(reports) == 0 {
		return ""
	}
	var lines []string
	for i := len(reports) - 1; i >= 0; i-- {
		d := reports[i]
		stage := d.Stage
		if d.Failure != "" {
			stage += " · " + d.Failure
		}
		if len(reports) > 1 {
			stage = fmt.Sprintf("第 %d 次 · %s", i+1, stage)
		}
		lines = append(lines, stage)
		n := d.Negotiated
		if n.AdvertisedMajor != 0 {
			version := fmt.Sprintf("服务端 RFB %d.%d", n.AdvertisedMajor, n.AdvertisedMinor)
			if n.Minor != 0 {
				version += fmt.Sprintf(" → 3.%d", n.Minor)
			}
			lines = append(lines, version)
		}
		if len(d.Offered) > 0 {
			lines = append(lines, "服务端提供  "+offerNames(d.Offered, false))
		}
		if len(d.Continue) > 0 {
			lines = append(lines, "AuthContinue  "+offerNames(d.Continue, false))
		}
		if d.VeNCrypt != nil {
			lines = append(lines, "VeNCrypt  "+offerNames(d.VeNCrypt, false))
		}
		if d.Tight != nil {
			lines = append(lines, "Tight  "+offerNames(d.Tight, true))
		}
		if n.SecurityType != 0 {
			_, auth, _ := negotiationDetails(n)
			lines = append(lines, "本次选择  "+auth)
		}
		if d.MissingAnonymousTLS {
			lines = append(lines, "匿名 TLS 不可用，请安装 GnuTLS")
		}
		lines = append(lines, "")
	}
	settings := authName(mode)
	if strict {
		settings += " · 严格 TLS"
	}
	lines = append(lines, "客户端设置  "+settings)
	switch {
	case (strict || mode == rfb.AuthVeNCrypt) && mode != rfb.AuthVNC:
		lines = append(lines, "允许  X509None、X509VNC、X509Plain")
	case strict:
		lines = append(lines, "允许  X509VNC")
	case mode == rfb.AuthAuto:
		lines = append(lines, "支持  无认证、VNC 密码、Apple、RA2 / RA2ne（含 256）、MS-Logon II / III / IV、Tight、VeNCrypt X.509 和匿名 TLS（需 GnuTLS）")
	case mode == rfb.AuthVNC:
		lines = append(lines, "允许  VNC 密码、Tight 或 VeNCrypt 内的 VNC 密码、X509VNC、TLSVNC（需 GnuTLS）")
	case mode == rfb.AuthMSLogon:
		lines = append(lines, "允许  MS-Logon IV、III、II 及旧版")
	case mode == rfb.AuthTight:
		lines = append(lines, "允许  Tight 内的 VNC 密码或免认证")
	}
	return strings.Join(lines, "\n")
}

func capabilityDetails(s *session.Session, p app.Profile) string {
	var lines []string
	screens, monitors := len(s.Screens()), s.UltraMonitors()
	if screens > 0 {
		lines = append(lines, fmt.Sprintf("ExtendedDesktopSize · %d 屏", screens))
	}
	if monitors > 0 {
		lines = append(lines, fmt.Sprintf("UltraVNC MonitorInfo · %d 屏", monitors))
	}
	switch {
	case screens > 1:
		lines = append(lines, "切屏  本地裁剪")
	case monitors > 1 && !p.ViewOnly:
		lines = append(lines, "切屏  远端 SetMonitor")
	case screens == 1 && monitors <= 1 && !p.ViewOnly:
		lines = append(lines, "分辨率  可请求 SetDesktopSize")
	case screens == 0 && monitors == 0:
		lines = append(lines, "尚未收到显示器布局")
	}
	if s.FilesAvailable() {
		lines = append(lines, "UltraVNC 文件传输已启用")
	}
	if s.UTF8Clipboard() {
		lines = append(lines, "剪贴板支持 UTF-8")
	}
	return "\n\n" + strings.Join(lines, "\n")
}

// In the small session popover replace the summary while inspecting the
// report. On the connection form expand inline below the error.
func diagnosticDisclosure(cx *core.Scope, report func() string, summary core.Node) core.Node {
	open := core.NewSignal(cx, false)
	return core.Dynamic(func(*core.Scope) core.Node {
		chevron := lucide.ChevronRight()
		var preview, details core.Node
		if open.Get() {
			chevron = lucide.ChevronDown()
			details = core.Text{TestID: "protocol-report", ContentFunc: report, Selectable: core.SelectableOn, Class: ink, Style: core.Style{FontSize: 12, LineHeight: 18}}
		} else {
			preview = summary
		}
		toggle := button("protocol-diagnostics", "协议能力诊断", chevron, func() { open.Set(!open.Get()) })
		toggle.Expanded = open.Get
		toggle.Style.Padding = core.Symmetric(3, 0)
		toggle.Style.JustifyContent = core.JustifyStart
		toggle.Class = teal
		return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{preview, toggle, details}}
	})
}
