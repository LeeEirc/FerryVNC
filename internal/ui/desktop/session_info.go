package desktop

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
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

func (info sessionInfo) title(open *core.Signal[bool]) core.Node {
	name := core.Text{TestID: "session-name", Content: info.profile.DisplayName(), Class: ink, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle,
		Style: core.Style{FontSize: 14, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1)}}
	trigger := iconButtonSize("session-info", "连接信息", lucide.Info(), 17, 7, func() { open.Set(!open.Get()) })
	trigger.Style.FlexShrink = core.NoShrink
	trigger.Class = "text-text-muted hover:bg-surface-hover hover:text-text aria-expanded:bg-secondary aria-expanded:text-accent"
	trigger.Expanded = open.Get
	trigger.Ref = &core.Ref{}
	name.Ref = &core.Ref{}
	// Leave the overlay in the main window so it samples the remote frame.
	// Anchored overlays may be promoted to separate native windows.
	popup := core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		label, _ := name.Ref.Bounds()
		button, _ := trigger.Ref.Bounds()
		style := glassPopup(16, 15)
		style.Left, style.Top = core.Pt(label.Origin.X), core.Pt(button.Origin.Y+button.Size.Height+12)
		return core.Overlay{
			Role: core.RoleDialog, Label: trigger.Label, Class: glassSurface, Style: style,
			OnCancel: func() { open.Set(false) },
			OnPressOutside: func(at core.Point) {
				if b, ok := trigger.Ref.Bounds(); !ok || !b.Contains(at) {
					open.Set(false)
				}
			},
			Children: []core.Node{info.details(cx)},
		}
	}}
	title := row(3, name, trigger, popup)
	title.Style.FlexGrow, title.Style.FlexBasis = 1, core.Pt(0)
	return title
}

func connectionSecurity(s *session.Session) string {
	if id, ok := s.RA2Identity(); ok {
		return id.Name() + "（仅登录加密）"
	}
	switch {
	case s.TemporaryTrust():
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
	mode := "可控制"
	if profile.ViewOnly {
		mode = "只读"
	}
	reconnect := "关闭"
	if profile.AutoReconnect && !s.TemporaryTrust() {
		reconnect = "开启"
	}
	divider := core.View{Class: "bg-text/15", Style: core.Style{Height: core.Pt(1)}}
	return core.View{TestID: "session-details", Style: core.Style{Width: core.Pt(256), Gap: 10}, Children: []core.Node{
		info.liveStatus(cx),
		infoRow("地址", core.Text{TestID: "address", Content: profile.DisplayAddress(), MaxLines: 3, Selectable: core.SelectableOn}),
		infoRow("VNC 加密", core.Text{Content: connectionSecurity(s)}),
		infoRow("画面", core.Text{TestID: "dimensions", ContentFunc: info.dimensions}),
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
	value.Style = core.Style{FontSize: 13, TextAlign: core.TextAlignRight, FlexGrow: 1, FlexBasis: core.Pt(0)}
	return row(10, text(label, 13, detailLabel), value)
}
