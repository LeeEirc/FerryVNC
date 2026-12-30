package desktop

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// A failed first attempt can skip anonymous TLS and retry on another
// connection. Only warn if the final selection leaves pixels unencrypted.
func unencryptedFallback(reports []rfb.Diagnostics) bool {
	if len(reports) == 0 {
		return false
	}
	last := reports[len(reports)-1]
	return last.Failure == "" && last.Negotiated.SecurityType != 0 && !last.Negotiated.EncryptsDesktop() &&
		slices.ContainsFunc(reports, func(d rfb.Diagnostics) bool { return d.MissingAnonymousTLS })
}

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
		if len(reports) > 1 || d.Failure != "" {
			lines = append(lines, stage)
		}
		n := d.Negotiated
		if n.AdvertisedMajor != 0 {
			version := fmt.Sprintf("RFB %d.%d", n.AdvertisedMajor, n.AdvertisedMinor)
			if n.Minor != 0 && (n.AdvertisedMajor != 3 || n.Minor != n.AdvertisedMinor) {
				version += fmt.Sprintf(" → 3.%d", n.Minor)
			}
			lines = append(lines, version)
		}
		if n.KasmVNC {
			lines = append(lines, "KasmVNC · WSS")
		} else if len(d.Offered) > 0 {
			lines = append(lines, "服务端  "+offerNames(d.Offered, false))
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
			lines = append(lines, "已跳过匿名 TLS · "+anontls.UnavailableMessage(anontls.Check()))
		}
		if i > 0 {
			lines = append(lines, "")
		}
	}
	settings := authName(mode)
	if strict {
		settings += " · 严格 TLS"
	}
	lines = append(lines, "客户端  "+settings)
	// Only compare policy alternatives when the last handshake failed.
	if reports[len(reports)-1].Failure == "" {
		return strings.Join(lines, "\n")
	}
	switch {
	case (strict || mode == rfb.AuthVeNCrypt) && mode != rfb.AuthVNC:
		lines = append(lines, "允许  X509None、X509VNC、X509Plain")
	case strict:
		lines = append(lines, "允许  X509VNC")
	case mode == rfb.AuthAuto:
		lines = append(lines, "支持  无认证、VNC、Apple、RA2 系列、MS-Logon、Tight、VeNCrypt")
	case mode == rfb.AuthVNC:
		lines = append(lines, "允许  VNC 密码、X509VNC、TLSVNC")
	case mode == rfb.AuthMSLogon:
		lines = append(lines, "允许  MS-Logon IV、III、II 及旧版")
	case mode == rfb.AuthTLSNone || mode == rfb.AuthTLSVNC || mode == rfb.AuthTLSPlain:
		lines = append(lines, "允许  VeNCrypt · "+authName(mode))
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
		lines = append(lines, "分辨率  SetDesktopSize")
	}
	var features []string
	if s.FilesAvailable() {
		files := "UltraVNC 文件传输"
		if s.X11VNCFiles() && !s.Negotiated().UltraVNC {
			files += "（手动选择 x11vnc）"
		}
		features = append(features, files)
	}
	if s.UTF8Clipboard() {
		features = append(features, "UTF-8 剪贴板")
	}
	if len(features) > 0 {
		lines = append(lines, strings.Join(features, " · "))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n" + strings.Join(lines, "\n")
}

func diagnosticReport(report func() string) core.Text {
	return core.Text{TestID: "protocol-report", ContentFunc: report, Selectable: core.SelectableOn,
		Class: ink, Style: core.Style{FontSize: 12, LineHeight: 18}}
}

// Keep expansion local to the current visit, including when switching devices.
func detailDisclosure(id, label string, body core.Node) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		open := core.NewSignal(cx, false)
		toggle := buttonBase(id, label, func() { open.Set(!open.Get()) })
		toggle.Expanded = open.Get
		toggle.Class = teal
		toggle.Style.Padding = core.Symmetric(4, 0)
		toggle.Style.JustifyContent = core.JustifyStart
		toggle.Children = []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			if open.Get() {
				return icon(lucide.ChevronDown(), 14, "")
			}
			return icon(lucide.ChevronRight(), 14, "")
		}), text(label, 13, "")}
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			toggle, core.Show{When: open.Get, Then: func(*core.Scope) core.Node { return body }},
		}}
	})
}
