package desktop

import (
	"strconv"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

const (
	toolbarRevealDelay = 160 * time.Millisecond
	toolbarHideDelay   = 380 * time.Millisecond
)

func withSessionToolbar(cx *core.Scope, surface, bar core.View, title core.Node, popupOpen func() bool) core.View {
	bar.TestID, bar.Class = "session-toolbar", glassSurface
	bar.Style = bar.Style.Merge(glassPopup(4, 15))
	bar.Style.Position, bar.Style.Top, bar.Style.AlignSelf = core.Absolute, core.Pt(8), core.AlignCenter
	bar.Style.BorderCurve = core.BorderCurveContinuous
	if title == nil {
		// Single-surface devices may have no pointer to trigger a hover.
		surface.Children = append(surface.Children, bar)
		return surface
	}

	near := core.NewSignal(cx, false)
	visible := core.NewSignal(cx, false)

	// Observe the surface instead of covering the remote desktop with an
	// invisible hit target. The top edge remains usable for clicks and drags.
	var edge core.Bounds
	var barRef core.Ref
	surface.OnLayout = func(b core.Bounds) {
		edge = core.Bounds{Origin: core.Point{X: b.Size.Width/2 - 96}, Size: core.Size{Width: 192, Height: 14}}
	}
	surface.OnMouseMove = func(e core.MouseEvent) {
		if !desktop.FullScreen(cx) {
			return
		}
		bounds, mounted := barRef.Bounds()
		overBar := mounted && bounds.Contains(e.PagePosition)
		near.Set(overBar || e.PressedButton == core.MouseButtonNone && edge.Contains(e.Position))
	}
	surface.OnMouseLeave = func(core.MouseEvent) { near.Set(false) }
	cx.Effect(func() {
		if !desktop.FullScreen(cx) {
			near.Set(false)
			visible.Set(false)
		} else if cx.Env().Lifecycle() != core.LifecycleActive {
			near.Set(false)
		}
	})
	// Each change cancels the previous timer. Keep the anchor mounted while
	// the pointer is in an overlay or a native menu in another window.
	cx.Effect(func() {
		if popupOpen() {
			return
		}
		show := near.Get()
		if show == visible.Get() {
			return
		}
		delay := toolbarHideDelay
		if show {
			if len(core.MouseButtonsDown(cx)) != 0 {
				near.Set(false)
				return
			}
			delay = toolbarRevealDelay
		}
		cx.AfterFunc(delay, func() { visible.Set(show) })
	})

	bar.Ref, bar.Style.ZIndex = &barRef, 1
	floating := core.Presence{When: visible.Get, Wait: true, Then: func(cx *core.Scope) core.Node {
		enter, exit := core.FadeIn.Spec(), core.FadeOut.Spec()
		enter.Timing.Duration, exit.Timing.Duration = 120*time.Millisecond, 100*time.Millisecond
		motion := core.NewMotion(cx, &enter)
		motion.Exit(exit)
		bar.Style.Animated = motion.Style()
		bar.StyleFunc = func() core.Style {
			if !cx.Present() {
				return core.Style{PointerEvents: core.PointerEventsNone}
			}
			return core.Style{}
		}
		return bar
	}}
	// Swap just the toolbar. The viewport, renderer, and file panel keep
	// their identity, even when the fullscreen toolbar is mid-animation.
	chrome := core.Dynamic(func(cx *core.Scope) core.Node {
		if desktop.FullScreen(cx) {
			return floating
		}
		return title
	})
	surface.Children = append([]core.Node{chrome}, surface.Children...)
	return surface
}

func desktopMenu(id, label string, svg *core.SVG, blur func(), items ...core.Node) base.Menu {
	trigger := toolbarButton(id, label, svg, nil)
	return base.Menu{
		TestID: id, Label: label, Tooltip: trigger.Tooltip, OnOpen: blur,
		Class: trigger.Class + " aria-expanded:bg-surface-hover", Style: trigger.Style, Trigger: core.Group(trigger.Children),
		Offset: 5, Margin: 8, Children: items,
		PopupClass: glassSurface, PopupStyle: glassPopup(5, 10),
	}
}

const menuItemClass = "text-text hover:bg-surface-hover focus-visible:bg-secondary"

func menuItemStyle() core.Style {
	return core.Style{
		Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween,
		Width: core.Pt(176), Padding: core.Symmetric(7, 10), CornerRadius: 5, Cursor: core.CursorPointer,
		Disabled: &core.Style{Opacity: core.Alpha(.45)},
	}
}

func desktopMenuItem(id, label string, action func()) base.MenuItem {
	return base.MenuItem{
		TestID: id, Label: label, OnSelect: action, Children: []core.Node{text(label, 13, ink)},
		Class: menuItemClass, Style: menuItemStyle(),
	}
}

func moreMenu(blur, disconnect func(), display, input core.Group) base.Menu {
	divider := base.MenuSeparator{Class: "bg-border", Style: core.Style{Height: core.Pt(1), Margin: core.Symmetric(4, 6)}}
	end := desktopMenuItem("disconnect", "断开连接", disconnect)
	end.Children = []core.Node{text(end.Label, 13, danger)}
	menu := desktopMenu("more-menu", "更多", lucide.Ellipsis(), blur, display, divider, input, divider, end)
	menu.Align = core.AlignEnd
	return menu
}

func displayActions(cx *core.Scope, s *session.Session, original *core.Signal[bool], feedback *core.Signal[string], prefs *core.Signal[display.Preferences], edit, editAudio *core.Signal[bool], screens core.Node) core.Group {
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
	actions := core.Group{zoom, frameModeMenu(prefs)}
	label := "编码与帧率…"
	if s.Negotiated().AppleHighPerformance() {
		label = "解码与帧率…"
		actions = append(actions, desktopMenuItem("session-audio", "远端声音…", func() { editAudio.Set(true) }))
	}
	settings := desktopMenuItem("session-display", label, func() { edit.Set(true) })
	return append(actions, settings, screens, refresh)
}

func menuCheck(checked func() bool) core.Show {
	return core.Show{When: checked, Then: func(*core.Scope) core.Node {
		return icon(lucide.Check(), 15, teal)
	}}
}

func frameModeMenu(prefs *core.Signal[display.Preferences]) base.Submenu {
	current := func() string { return modeName(prefs.Get().Quality) }
	value := core.Text{ContentFunc: current, Class: muted, Style: core.Style{FontSize: 12}}
	menu := base.Submenu{
		TestID: "frame-mode", LabelFunc: func() string { return "画面模式，" + current() },
		Class: menuItemClass, Style: menuItemStyle(),
		Trigger: core.Group{text("画面模式", 13, ink), row(4, value, icon(lucide.ChevronRight(), 13, muted))},
	}
	for _, choice := range frameModes {
		fps := func() string {
			p := prefs.Get()
			p.Quality = choice.value
			label := strconv.Itoa(p.FPS()) + " FPS"
			if p.Quality == display.Auto && p.FPS() > display.DataSaver.MaxFPS() {
				return strconv.Itoa(display.DataSaver.MaxFPS()) + "–" + label
			}
			return label
		}
		item := desktopMenuItem(choice.id, "", func() {
			p := prefs.Get()
			p.Quality = choice.value
			prefs.Set(p)
		})
		item.LabelFunc = func() string { return choice.name + "（" + fps() + "）" }
		item.Role = core.RoleMenuItemRadio
		item.Checked = func() bool { return prefs.Get().Quality == choice.value }
		item.Children = []core.Node{row(9, text(choice.name, 13, ink), core.Text{ContentFunc: fps, Class: muted, Style: metricType}), menuCheck(item.Checked)}
		menu.Children = append(menu.Children, item)
	}
	return menu
}

func inputActions(input *controls, clip desktopClipboard, readOnly bool, ready func() bool) core.Group {
	send := desktopMenuItem("send-text", "发送文本", clip.send)
	send.Disabled = func() bool { return readOnly || !clip.caps.Send }
	receive := core.Dynamic(func(*core.Scope) core.Node {
		label := "接收文本"
		if clip.waiting.Get() {
			label = "取消接收"
		}
		item := desktopMenuItem("receive-text", label, clip.receive)
		item.Disabled = func() bool { return !clip.caps.Receive }
		return item
	})
	items := core.Group{send, receive}
	if readOnly {
		return items
	}
	sync := core.Dynamic(func(*core.Scope) core.Node {
		label, hint := "自动同步文本", "仅本次连接且此窗口获得焦点时同步，限 32 KiB"
		switch {
		case clip.conflict():
			label, hint = "自动同步已暂停", clipboardWindowHint
		case clip.multiple():
			label, hint = "仅同步此窗口", "仅同步此窗口 32 KiB 以内的新文本，其他会话窗口出现时自动关闭"
		}
		item := desktopMenuItem("auto-clipboard", label, clip.toggle)
		item.Checked = clip.enabled
		item.Tooltip = text(hint, 13, ink)
		item.Children = append(item.Children, menuCheck(item.Checked))
		return item
	})
	shortcuts := base.Submenu{
		Disabled: func() bool { return !ready() },
		TestID:   "shortcuts", Label: "组合键", Class: menuItemClass, Style: menuItemStyle(),
		Trigger: core.Group{text("组合键", 13, ink), icon(lucide.ChevronRight(), 13, muted)},
	}
	for _, label := range []string{"Ctrl+Alt+Delete", "Ctrl+Alt+T", "Ctrl+Shift+Escape", "Ctrl+Escape", "Alt+Tab", "Alt+F4"} {
		shortcuts.Children = append(shortcuts.Children, desktopMenuItem("", label, func() { input.shortcut(label) }))
	}
	if clip.caps.Auto {
		items = append(items, sync)
	}
	return append(items, shortcuts)
}

func filesButton(p *filePanel, readOnly, compact bool) base.Button {
	files := toolbarButton("files", "文件", lucide.Folder(), func() { p.blur(); p.toggle() })
	files.Selected = p.open.Get
	files.Class += " selected:bg-secondary selected:text-accent"
	if readOnly || !p.s.FilesAvailable() {
		files.Disabled = func() bool { return true }
		files.Tooltip = text("请启用文件传输并连接支持 UltraVNC 文件传输的服务器", 13, ink)
		if readOnly {
			files.Tooltip = text("只读模式下无法使用文件传输", 13, ink)
		} else if !p.s.X11VNCFiles() && p.s.Negotiated().CanSelectX11VNCFiles() {
			files.Tooltip = text("若 x11vnc 已开启 -ultrafilexfer，请在高级选项中勾选「"+x11VNCFilesLabel+"」后重连", 13, ink)
		}
	} else {
		if compact {
			files.Tooltip = core.Text{Class: ink, Style: metricType, ContentFunc: func() string {
				if activity := p.activity(); activity != "" {
					return "文件 · " + activity
				}
				return "文件"
			}}
		}
		files.Children = append(files.Children, core.Show{When: func() bool {
			return !p.open.Get() && p.activity() != ""
		}, Then: func(*core.Scope) core.Node {
			if compact {
				return core.View{TestID: "file-activity", Class: "bg-accent", Style: core.Style{
					Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(4), Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3}}
			}
			return core.Text{TestID: "file-activity", ContentFunc: p.activity, Class: "text-accent", Style: core.Style{FontSize: 12}}
		}})
	}
	return files
}

func fileReminder(cx *core.Scope, message string, dismiss, restore func()) core.Node {
	if message == "" {
		return nil
	}
	shown := core.NewSignal(cx, true)
	return core.Show{When: shown.Get, Then: func(*core.Scope) core.Node {
		note := text(message, 13, danger)
		note.Style.FlexGrow, note.Style.FlexBasis = 1, core.Pt(0)
		bar := row(10, note)
		label := "知道了"
		if restore != nil {
			label = "清除记录"
			bar.Children = append(bar.Children, button("open-recovery", "恢复任务…", lucide.RotateCw(), restore))
		}
		bar.Children = append(bar.Children, button("dismiss-reminder", label, nil, func() { dismiss(); shown.Set(false) }))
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
			if clip.prepared.Get() != "" {
				return "已收到远端文本，是否覆盖本机剪贴板？"
			}
			if clip.caps.Pull {
				return "正在接收远端剪贴板文本"
			}
			return "等待远端文本，首次连接可能需要约 15 秒"
		}
		return feedback.Get()
	}
	return core.Show{When: func() bool { return message() != "" }, Then: func(*core.Scope) core.Node {
		card := row(10, core.Text{TestID: "feedback", ContentFunc: message, Style: core.Style{FontSize: 13}},
			core.Show{When: func() bool { return clip.prepared.Get() != "" }, Then: func(*core.Scope) core.Node {
				return button("confirm-receive", "复制到本机", nil, func() { blur(); clip.confirm() })
			}},
			core.Show{When: clip.waiting.Get, Then: func(*core.Scope) core.Node {
				return button("cancel-receive", "取消接收", nil, func() { blur(); clip.cancel() })
			}})
		card.Style.Position, card.Style.Left, card.Style.Bottom = core.Absolute, core.Pt(14), core.Pt(14)
		card.Class = glassSurface
		card.Style.BackdropFilters = []core.Filter{core.Blur(16)}
		card.Style.Padding, card.Style.CornerRadius = core.Symmetric(8, 12), 8
		card.Style.ShadowColor, card.Style.ShadowRadius = core.RGBA(0x000000, .2), 6
		return card
	}}
}
