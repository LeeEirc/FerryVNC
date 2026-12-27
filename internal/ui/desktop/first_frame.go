package desktop

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const firstFrameHelpDelay = 5 * time.Second

// The wait belongs to the viewport, leaving the session controls available.
// Its timer is disposed with the overlay, including on a fast first frame.
func (v *viewer) firstFrameWait(cx *core.Scope, s *session.Session) core.Node {
	delayed := core.NewSignal(cx, false)
	cx.AfterFunc(firstFrameHelpDelay, func() { delayed.Set(true) })
	cancel := button("first-frame-cancel", "取消连接", nil, func() { v.disconnect(s) })
	card := core.Dynamic(func(cx *core.Scope) core.Node {
		title := row(9, icon(lucide.Monitor(), 21, teal), core.Text{Content: "正在等待远程画面…", Style: panelType})
		box := core.View{Class: "bg-surface text-text border-border", Style: core.Style{
			MaxWidth: core.Pct(100), Padding: core.All(18), Gap: 12, CornerRadius: 14, BorderWidth: 1,
		}, Children: []core.Node{title}}
		if !delayed.Get() {
			box.Style.AlignItems = core.AlignCenter
			box.Children = append(box.Children, cancel)
			return box
		}

		box.Style.Width = core.Pt(380)
		hint := core.NewSignal(cx, "已连接到服务器，但还没收到画面。可继续等待或刷新画面。")
		pending := core.NewSignal(cx, false)
		refresh := button("first-frame-refresh", "刷新画面", lucide.RefreshCw(), func() {
			pending.Set(true)
			go func() {
				err := s.Refresh()
				cx.Post(func() {
					pending.Set(false)
					if err != nil {
						hint.Set("刷新请求发送失败，请尝试重新连接。")
						return
					}
					hint.Set("已请求刷新，正在等待服务器返回画面。")
				})
			}()
		})
		refresh.Disabled = pending.Get
		retry := button("first-frame-retry", "重新连接", nil, func() { v.retryConnection(s) })
		actions := row(6, cancel, refresh, primary(retry))
		actions.Style.Wrap, actions.Style.JustifyContent = core.Wrap, core.JustifyEnd
		report := diagnosticReport(v.diagnostic.Get)
		report.TestID = "first-frame-report"
		box.Children = append(box.Children, core.Text{Class: muted, Style: hintType, ContentFunc: hint.Get},
			detailDisclosure("first-frame-diagnostics", "连接诊断", report), actions)
		return box
	})
	return core.Scroll{TestID: "first-frame", Class: "bg-background", Style: core.Style{
		Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0),
	}, Children: []core.Node{core.View{Style: core.Style{
		MinHeight: core.Pct(100), Padding: core.All(12), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
	}, Children: []core.Node{card}}}}
}
