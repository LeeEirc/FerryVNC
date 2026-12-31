package desktop

import (
	"fmt"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type sessionInfo struct {
	profile      app.Profile
	prefs        *core.Signal[display.Preferences]
	diagnostic   *core.Signal[string]
	files        *filePanel
	clip         desktopClipboard
	dimensions   func() string
	started      time.Time
	presentation *presentationStats
	shared       *core.Signal[sessionSample]
	title        *core.Memo[titleMetrics]
}

func (info sessionInfo) control(open *core.Signal[bool], showName bool) core.Node {
	trigger := toolbarButton("session-info", "连接信息", lucide.Info(), func() { open.Set(!open.Get()) })
	trigger.Style.FlexShrink = core.NoShrink
	trigger.Class = "text-text-muted hover:bg-surface-hover hover:text-text aria-expanded:bg-secondary aria-expanded:text-accent"
	trigger.Expanded = open.Get
	trigger.Ref = &core.Ref{}
	return core.Group{trigger, info.popup(open, trigger.Ref, showName, false)}
}

func (info sessionInfo) popup(open *core.Signal[bool], anchor *core.Ref, showName, inTitleBar bool) core.Node {
	// Leave the overlay in the main window so it samples the remote frame.
	// Anchored overlays may be promoted to separate native windows.
	return core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		position := core.NewSignal(cx, core.BoundsEvent{})
		cx.WatchBounds(func() *core.Ref { return anchor }, position.Set)
		return core.Overlay{
			Role: core.RoleDialog, Label: "连接信息", Class: glassSurface, Style: glassPopup(16, 15),
			StyleFunc: func() core.Style {
				pos := position.Get()
				width, margin := core.Points(290), core.Points(12)
				left := (pos.Host.Width - width) / 2
				top := pos.Frame.Origin.Y + pos.Frame.Size.Height + margin
				if inTitleBar {
					// The status button changes width as title metrics collapse.
					margin = 8
					width = max(width, pos.Frame.Size.Width)
					left = pos.Frame.Origin.X
					top = titleHeight(cx, sessionTitleHeight) + margin
				}
				left = max(margin, min(left, pos.Host.Width-width-margin))
				return core.Style{
					Left: core.Pt(left), Top: core.Pt(top), Width: core.Pt(width),
					MaxWidth:  core.Pt(max(0, pos.Host.Width-left-margin)),
					MaxHeight: core.Pt(max(0, pos.Host.Height-top-margin)),
				}
			},
			OnCancel: func() { open.Set(false) },
			OnPressOutside: func(at core.Point) {
				if b, ok := anchor.Bounds(); !ok || !b.Contains(at) {
					open.Set(false)
				}
			},
			Children: []core.Node{core.Scroll{TestID: "session-details",
				Style:    core.Style{MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
				Children: []core.Node{info.details(cx, showName)}}},
		}
	}}
}

// Report the selected protocol and extension, never infer a product from the desktop name.
func negotiationDetails(n rfb.Negotiation) (protocol, auth, extension string) {
	protocol = fmt.Sprintf("RFB 3.%d", n.Minor)
	if n.AdvertisedMajor != 3 || n.AdvertisedMinor != n.Minor {
		protocol += fmt.Sprintf("（服务端 %d.%d）", n.AdvertisedMajor, n.AdvertisedMinor)
	}
	switch {
	case n.KasmVNC:
		extension = "KasmVNC"
	case n.UltraVNC || n.MSLogon():
		extension = "UltraVNC"
	case n.AppleHighPerformance():
		extension = "Mac 高性能"
	case n.AdvertisedMinor == 889 || n.SecurityType == 30:
		extension = "Apple"
	}
	auth = n.Authentication()
	switch n.RA2Subtype {
	case 1:
		auth += " · 用户名和密码"
	case 2:
		auth += " · 仅密码"
	}
	if n.SecurityType == 260 || n.SecurityType == 257 {
		auth += "（免登录）"
	}
	if n.Tight {
		auth = "Tight · " + auth
	}
	if n.VeNCrypt {
		auth = "VeNCrypt · " + auth
	}
	return protocol, auth, extension
}

func connectionSecurity(s *session.Session, matched bool) string {
	if s.Negotiated().KasmVNC {
		return "WSS（已验证证书）"
	}
	inner := rfbSecurity(s, matched)
	switch s.Transport() {
	case "wss":
		return "网关 WSS · VNC " + inner
	case "ws":
		return "网关 WS · VNC " + inner
	}
	return inner
}

func rfbSecurity(s *session.Session, matched bool) string {
	trust := "（仅本次信任）"
	if matched {
		trust = "（已核对指纹）"
	}
	if id, ok := s.RA2Identity(); ok {
		if id.FullEncryption() {
			return "全程加密" + trust
		}
		return "仅登录加密"
	}
	switch {
	case s.Negotiated().AppleHighPerformance():
		return "Apple 加密控制 · SRTP 音视频"
	case s.Negotiated().AnonymousTLS():
		return "TLS（未验证身份）"
	case s.Negotiated().MSLogon():
		return "仅登录加密"
	case s.Secure() && s.TemporaryTrust():
		return "TLS" + trust
	case s.Secure():
		return "TLS"
	default:
		return "未加密"
	}
}

func (info sessionInfo) clipboardStatus() string {
	switch {
	case info.clip.prepared.Get() != "":
		return "等待确认"
	case info.clip.waiting.Get():
		return "等待远端文本"
	case !info.clip.caps.Send && !info.clip.caps.Receive:
		return "不可用"
	case !info.clip.caps.Receive:
		return "仅发送"
	case !info.clip.caps.Send || info.profile.ViewOnly:
		return "仅接收"
	case info.clip.conflict():
		return "多窗口 · 仅手动收发"
	case info.clip.enabled() && info.clip.paused():
		return "同步已暂停"
	case info.clip.enabled() && info.clip.multiple():
		return "仅同步此窗口"
	case info.clip.enabled():
		return "同步中"
	default:
		return "手动"
	}
}

func (info sessionInfo) fileStatus() string {
	if status := info.files.activity(); status != "" {
		return status
	}
	switch {
	case !info.profile.Files || info.profile.ViewOnly:
		return "关闭"
	case !info.files.s.FilesAvailable():
		return "不可用"
	case info.files.s.DownloadPending():
		return "独立下载连接中"
	case info.files.s.DownloadFallback():
		return "共用桌面连接"
	case info.profile.SeparateDownloads:
		return "独立下载"
	default:
		return "可用"
	}
}

const detailLabel = "text-text/75 contrast-more:text-text"

func (info sessionInfo) details(cx *core.Scope, showName bool) core.Node {
	profile, s := info.profile, info.files.s
	var name core.Node
	if showName {
		name = core.Text{TestID: "session-name", Content: profile.DisplayName(), Class: ink,
			MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: deviceNameType(15)}
	}
	negotiated := negotiationRows(s, profile.Identity.Fingerprint != "")
	mode := "可控制"
	if profile.ViewOnly {
		mode = "只读"
	}
	reconnect := "关闭"
	if profile.AutoReconnect && !s.TemporaryTrust() {
		reconnect = "开启"
	} else if profile.AutoReconnect {
		reconnect = "本次不可用"
	}
	divider := core.View{Class: "bg-text/15", Style: core.Style{Height: core.Pt(1)}}
	metrics := info.metrics(cx)
	summary := core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
		name, info.liveStatus(metrics),
		infoRow("地址", core.Text{TestID: "address", Style: addressType, Content: profile.DisplayAddress(), MaxLines: 3, Selectable: core.SelectableOn}),
		negotiated,
		infoRow("画面", core.Text{TestID: "dimensions", Style: core.Style{FontVariant: core.FontTabularNums}, ContentFunc: info.dimensions}),
		infoRow("权限", core.Text{Content: mode}),
		divider,
		infoRow("文件传输", core.Text{ContentFunc: info.fileStatus}),
		infoRow("剪贴板", core.Text{ContentFunc: info.clipboardStatus}),
		infoRow("自动重连", core.Text{Content: reconnect}),
	}}
	if info.diagnostic == nil || info.diagnostic.Get() == "" {
		return summary
	}
	showDetails := core.NewSignal(cx, false)
	return core.Dynamic(func(*core.Scope) core.Node {
		label, symbol := "连接诊断", lucide.ChevronRight()
		if showDetails.Get() {
			label, symbol = "连接信息", lucide.ChevronLeft()
		}
		link := button("protocol-diagnostics", label, symbol, func() { showDetails.Set(!showDetails.Get()) })
		link.Style.Padding = core.Symmetric(4, 0)
		link.Style.JustifyContent = core.JustifyStart
		link.Class = teal
		if !showDetails.Get() {
			return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{summary, link}}
		}
		report := diagnosticReport(func() string { return info.diagnostic.Get() + capabilityDetails(s, profile) })
		return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			link, negotiated, detailDisclosure("negotiation-details", "协商详情", report), divider, info.videoReport(cx, metrics),
		}}
	})
}

// Show just the selected version and login method. The server greeting and
// credential subtype remain available on hover and in the copyable report.
func negotiationRows(s *session.Session, matched bool) core.Group {
	n := s.Negotiated()
	fullProtocol, fullAuth, extension := negotiationDetails(n)
	protocol := fmt.Sprintf("RFB 3.%d", n.Minor)
	showProtocolDetail := fullProtocol != protocol
	if s.X11VNCFiles() && !n.UltraVNC {
		protocol += " · " + x11VNCFilesLabel
		fullProtocol += " · 手动选择 " + x11VNCFilesLabel
		showProtocolDetail = true
	} else if extension != "" {
		protocol += " · " + extension
	}
	auth := n.Authentication()
	switch {
	case n.Tight:
		auth = "Tight · " + auth
	case n.VeNCrypt && !n.AnonymousTLS() && !s.Secure():
		auth = "VeNCrypt · " + auth
	case n.VeNCrypt && !n.UsesPassword():
		auth += "（免登录）"
	}
	version := infoRow("协议", core.Text{TestID: "protocol", Content: protocol, MaxLines: 2})
	if showProtocolDetail {
		version.Tooltip = text(fullProtocol, 12, ink)
	}
	login := infoRow("认证", core.Text{TestID: "authentication", Content: auth})
	if fullAuth != auth {
		login.Tooltip = text(fullAuth, 12, ink)
	}
	return core.Group{version, login, infoRow("加密", core.Text{TestID: "encryption", Content: connectionSecurity(s, matched), MaxLines: 2})}
}

func infoRow(label string, value core.Text) core.View {
	value.Class = ink
	value.MaxLines, value.EllipsizeMode = max(1, value.MaxLines), core.EllipsizeMiddle
	value.Style = core.Style{FontSize: 13, TextAlign: core.TextAlignRight, FlexGrow: 1, FlexBasis: core.Pt(0)}.Merge(value.Style)
	return row(10, core.Text{Content: label, Class: detailLabel, Style: fieldLabelType}, value)
}
