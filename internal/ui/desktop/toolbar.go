package desktop

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func desktopMenu(id, label string, svg *core.SVG, blur func(), items ...core.Node) base.Menu {
	trigger := button("", label, svg, nil)
	trigger.Children = append(trigger.Children, icon(lucide.ChevronDown(), 12, muted))
	trigger.Style.Gap = 5
	return base.Menu{
		TestID: id, Label: label, OnOpen: blur, Class: trigger.Class + " aria-expanded:bg-surface-hover", Style: trigger.Style, Trigger: core.Group(trigger.Children),
		Offset: 5, Margin: 8, Children: items,
		PopupClass: "bg-surface border-border text-text",
		PopupStyle: core.Style{
			Padding: core.All(5), CornerRadius: 9, BorderWidth: 1,
			ShadowColor: core.RGBA(0x000000, .15), ShadowOffset: core.Point{Y: 3}, ShadowRadius: 10,
		},
	}
}

func desktopMenuItem(id, label string, action func()) base.MenuItem {
	return base.MenuItem{
		TestID: id, Label: label, OnSelect: action, Children: []core.Node{text(label, 13, ink)},
		Class: "text-text hover:bg-surface-hover focus-visible:bg-secondary",
		Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignCenter, Width: core.Pt(176), Padding: core.Symmetric(7, 10),
			CornerRadius: 5, Cursor: core.CursorPointer, Disabled: &core.Style{Opacity: core.Alpha(.45)},
		},
	}
}

func displayMenu(cx *core.Scope, s *session.Session, input *controls, original *core.Signal[bool], feedback *core.Signal[string]) base.Menu {
	zoom := core.Dynamic(func(*core.Scope) core.Node {
		label := "原始比例"
		if original.Get() {
			label = "适应窗口"
		}
		return desktopMenuItem("zoom", label, func() { original.Set(!original.Get()) })
	})
	refreshing := core.NewSignal(cx, false)
	refresh := desktopMenuItem("refresh-screen", "刷新画面", func() {
		refreshing.Set(true)
		go func() {
			err := s.Refresh()
			cx.Post(func() {
				refreshing.Set(false)
				if err != nil {
					feedback.Set(err.Error())
				} else {
					feedback.Set("已请求刷新完整画面")
				}
			})
		}()
	})
	refresh.Disabled = refreshing.Get
	return desktopMenu("display-menu", "显示", lucide.Monitor(), input.blur, zoom, refresh)
}

func inputMenu(input *controls, clip desktopClipboard, readOnly bool) base.Menu {
	send := desktopMenuItem("send-text", "发送文本", clip.send)
	send.Disabled = func() bool { return readOnly }
	receive := core.Dynamic(func(*core.Scope) core.Node {
		label := "接收文本"
		if clip.waiting.Get() {
			label = "取消接收"
		}
		return desktopMenuItem("receive-text", label, clip.receive)
	})
	menu := desktopMenu("input-menu", "输入", lucide.Keyboard(), input.blur, send, receive)
	if readOnly {
		return menu
	}
	sync := desktopMenuItem("auto-clipboard", "自动同步文本", clip.toggle)
	sync.Checked = clip.enabled.Get
	sync.Tooltip = text("仅本次连接，自动同步 32 KiB 以内的新复制文本", 13, ink)
	sync.Style.JustifyContent = core.JustifySpaceBetween
	sync.Children = append(sync.Children, core.Show{When: sync.Checked, Then: func(*core.Scope) core.Node {
		return icon(lucide.Check(), 15, teal)
	}})
	menu.Children = append(menu.Children, sync,
		base.MenuSeparator{Class: "bg-border", Style: core.Style{Height: core.Pt(1), Margin: core.Symmetric(4, 6)}},
		core.Text{TestID: "shortcuts", Content: "组合键", Class: "text-text-muted", Style: core.Style{FontSize: 12, Margin: core.Symmetric(4, 10)}},
	)
	for _, label := range []string{"Ctrl+Alt+Delete", "Ctrl+Alt+T", "Ctrl+Shift+Escape", "Ctrl+Escape", "Alt+Tab", "Alt+F4"} {
		menu.Children = append(menu.Children, desktopMenuItem("", label, func() { input.shortcut(label) }))
	}
	return menu
}

func filesButton(p *filePanel, readOnly bool) base.Button {
	files := button("files", "文件", lucide.PanelRight(), func() { p.blur(); p.toggle() })
	files.Selected = p.open.Get
	files.Class += " selected:bg-secondary selected:text-accent"
	if readOnly || !p.s.FilesAvailable() {
		files.Disabled = func() bool { return true }
		files.Tooltip = text("请启用文件传输并连接 RFB 3.6 的 x11vnc", 13, ink)
		if readOnly {
			files.Tooltip = text("只读模式下无法使用文件传输", 13, ink)
		}
	} else {
		files.Children = append(files.Children, core.Show{When: func() bool {
			return !p.open.Get() && p.activity() != ""
		}, Then: func(*core.Scope) core.Node {
			return core.Text{TestID: "file-activity", ContentFunc: p.activity, Class: "text-accent", Style: core.Style{FontSize: 12}}
		}})
	}
	return files
}

func sessionIdentity(key app.Profile, s *session.Session, dimensions core.Text, syncing func() bool) core.Node {
	address, _ := key.Address()
	security := "未加密"
	if s.TemporaryTrust() {
		security = "TLS 已加密（仅本次信任）"
	} else if s.Secure() {
		security = "TLS 已加密"
	}
	if key.Proxy.Kind != "" {
		if !s.Secure() {
			security = "VNC 未加密"
		}
		security = proxyName(key.Proxy.Kind) + " · " + security
	}
	host := core.Text{TestID: "address", Content: address, Class: "text-text", MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle,
		Style: core.Style{FontSize: 14, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1)}}
	title := row(8, host)
	if key.ViewOnly {
		title.Children = append(title.Children, text("只读", 12, teal))
	} else {
		title.Children = append(title.Children, core.Show{When: syncing, Then: func(*core.Scope) core.Node {
			return text("剪贴板同步中", 12, teal)
		}})
	}
	info := row(10, text("已连接 · "+security, 12, muted), dimensions)
	return core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Gap: 2}, Children: []core.Node{title, info}}
}

func fileReminder(cx *core.Scope, message string, blur func()) core.Node {
	if message == "" {
		return nil
	}
	shown := core.NewSignal(cx, true)
	return core.Show{When: shown.Get, Then: func(*core.Scope) core.Node {
		note := text(message, 13, danger)
		note.Style.FlexGrow, note.Style.FlexBasis = 1, core.Pt(0)
		bar := row(10, note, button("dismiss-reminder", "知道了", nil, func() { blur(); shown.Set(false) }))
		bar.Style.Padding = core.Symmetric(4, 14)
		bar.Class = "bg-inset"
		return bar
	}}
}

func desktopFeedback(cx *core.Scope, clip desktopClipboard, feedback *core.Signal[string], blur func()) core.Node {
	cx.Effect(func() {
		if feedback.Get() != "" {
			cx.AfterFunc(5*time.Second, func() { feedback.Set("") })
		}
	})
	// Refreshes and other temporary messages cannot obscure a pending copy.
	message := func() string {
		if clip.waiting.Get() {
			return "等待远端文本，首次连接可能需要约 15 秒"
		}
		return feedback.Get()
	}
	return core.Show{When: func() bool { return message() != "" }, Then: func(*core.Scope) core.Node {
		card := row(10, core.Text{TestID: "feedback", ContentFunc: message, Style: core.Style{FontSize: 13}},
			core.Show{When: clip.waiting.Get, Then: func(*core.Scope) core.Node {
				return button("cancel-receive", "取消接收", nil, func() { blur(); clip.cancel() })
			}})
		card.Style.Position, card.Style.Left, card.Style.Bottom = core.Absolute, core.Pt(14), core.Pt(14)
		card.Class = "bg-surface text-text"
		card.Style.Padding, card.Style.CornerRadius = core.Symmetric(8, 12), 8
		card.Style.ShadowColor, card.Style.ShadowRadius = core.RGBA(0x000000, .2), 6
		return card
	}}
}
