package desktop

import (
	"fmt"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type sessionInfo struct {
	profile    app.Profile
	files      *filePanel
	clip       desktopClipboard
	dimensions func() string
	started    time.Time
	presented  *uint64
}

func (info sessionInfo) control(open *core.Signal[bool], inline bool) core.Node {
	var name core.Node
	if inline {
		name = core.Text{TestID: "session-name", Content: info.profile.DisplayName(), Class: ink, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle,
			Style: deviceNameType(15).Merge(core.Style{FlexShrink: core.Shrink(1)})}
	}
	trigger := toolbarButton("session-info", "连接信息", lucide.Info(), func() { open.Set(!open.Get()) })
	trigger.Style.FlexShrink = core.NoShrink
	trigger.Class = "text-text-muted hover:bg-surface-hover hover:text-text aria-expanded:bg-secondary aria-expanded:text-accent"
	trigger.Expanded = open.Get
	trigger.Ref = &core.Ref{}
	var anchor core.Ref
	// Leave the overlay in the main window so it samples the remote frame.
	// Anchored overlays may be promoted to separate native windows.
	popup := core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		const width = 290
		bounds, _ := anchor.Bounds()
		top := bounds.Origin.Y + bounds.Size.Height + 12
		style := glassPopup(16, 15)
		style.Top, style.Width = core.Pt(top), core.Pt(width)
		return core.Overlay{
			Role: core.RoleDialog, Label: trigger.Label, Class: glassSurface, Style: style,
			StyleFunc: func() core.Style {
				window := cx.Env().Window()
				left := bounds.Origin.X
				if !inline {
					left = max(12, (window.Width-width)/2)
				}
				return core.Style{Left: core.Pt(left), MaxWidth: core.Pt(max(0, window.Width-left-12)), MaxHeight: core.Pt(max(0, window.Height-top-12))}
			},
			OnCancel: func() { open.Set(false) },
			OnPressOutside: func(at core.Point) {
				if b, ok := trigger.Ref.Bounds(); !ok || !b.Contains(at) {
					open.Set(false)
				}
			},
			Children: []core.Node{core.Scroll{TestID: "session-details",
				Style:    core.Style{MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
				Children: []core.Node{info.details(cx)}}},
		}
	}}
	title := row(3, name, trigger, popup)
	title.Ref = &anchor
	if inline {
		title.Style.FlexGrow, title.Style.FlexBasis = 1, core.Pt(0)
	}
	return title
}

// Report the selected protocol and extension, never infer a product from the desktop name.
func negotiationDetails(n rfb.Negotiation) (protocol, auth, extension string) {
	protocol = fmt.Sprintf("RFB 3.%d", n.Minor)
	if n.AdvertisedMinor != n.Minor {
		protocol += fmt.Sprintf("（服务端 3.%d）", n.AdvertisedMinor)
	}
	switch {
	case n.UltraVNC:
		extension = "UltraVNC"
	case n.AdvertisedMinor == 889 || n.SecurityType == 30:
		extension = "Apple"
	}
	switch n.SecurityType {
	case 1:
		auth = "无认证"
	case 2:
		auth = "VNC 密码"
	case 6, 130:
		auth = rfb.RA2Identity{SecurityType: n.SecurityType}.Name()
		switch n.RA2Subtype {
		case 1:
			auth += " · 用户名和密码"
		case 2:
			auth += " · 仅密码"
		}
	case 30:
		auth = "Apple 屏幕共享"
	case 260:
		auth = "X509None（免登录）"
	case 261:
		auth = "X509VNC"
	case 262:
		auth = "X509Plain"
	default:
		auth = fmt.Sprintf("类型 %d", n.SecurityType)
	}
	if n.VeNCrypt {
		auth = "VeNCrypt · " + auth
	}
	return protocol, auth, extension
}

func connectionSecurity(s *session.Session) string {
	if _, ok := s.RA2Identity(); ok {
		return "仅登录加密"
	}
	switch {
	case s.Secure() && s.TemporaryTrust():
		return "TLS（仅本次信任）"
	case s.Secure():
		return "TLS"
	default:
		return "未加密"
	}
}

func (info sessionInfo) clipboardStatus() string {
	switch {
	case info.clip.enabled.Get():
		return "同步中"
	case info.clip.waiting.Get():
		return "等待远端文本"
	case info.profile.ViewOnly:
		return "仅接收"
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
	case info.files.s.DownloadFallback():
		return "共用桌面连接"
	case info.profile.SeparateDownloads:
		return "独立下载"
	default:
		return "可用"
	}
}

const detailLabel = "text-text/75 contrast-more:text-text"

func (info sessionInfo) details(cx *core.Scope) core.Node {
	profile, s := info.profile, info.files.s
	protocol, auth, extension := negotiationDetails(s.Negotiated())
	var extensionRow core.Node
	if extension != "" {
		extensionRow = infoRow("服务端扩展", core.Text{TestID: "server-extension", Content: extension})
	}
	mode := "可控制"
	if profile.ViewOnly {
		mode = "只读"
	}
	reconnect := "关闭"
	if profile.AutoReconnect && !s.TemporaryTrust() {
		reconnect = "开启"
	}
	divider := core.View{Class: "bg-text/15", Style: core.Style{Height: core.Pt(1)}}
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
		info.liveStatus(cx),
		infoRow("地址", core.Text{TestID: "address", Style: addressType, Content: profile.DisplayAddress(), MaxLines: 3, Selectable: core.SelectableOn}),
		infoRow("协议", core.Text{TestID: "protocol", Content: protocol, MaxLines: 2}),
		extensionRow,
		infoRow("认证方式", core.Text{TestID: "authentication", Content: auth, MaxLines: 2}),
		infoRow("VNC 加密", core.Text{TestID: "encryption", Content: connectionSecurity(s)}),
		infoRow("画面", core.Text{TestID: "dimensions", Style: core.Style{FontVariant: core.FontTabularNums}, ContentFunc: info.dimensions}),
		infoRow("权限", core.Text{Content: mode}),
		divider,
		infoRow("文件传输", core.Text{ContentFunc: info.fileStatus}),
		infoRow("剪贴板", core.Text{ContentFunc: info.clipboardStatus}),
		infoRow("自动重连", core.Text{Content: reconnect}),
	}}
}

func infoRow(label string, value core.Text) core.View {
	value.Class = ink
	value.MaxLines, value.EllipsizeMode = max(1, value.MaxLines), core.EllipsizeMiddle
	value.Style = core.Style{FontSize: 13, TextAlign: core.TextAlignRight, FlexGrow: 1, FlexBasis: core.Pt(0)}.Merge(value.Style)
	return row(10, core.Text{Content: label, Class: detailLabel, Style: fieldLabelType}, value)
}
