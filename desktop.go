package main

import (
	"fmt"
	"image"
	"path"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (v *viewer) desktop(cx *core.Scope, s *session.Session) core.Node {
	size := core.NewSignal(cx, image.Point{})
	area := core.NewSignal(cx, core.Size{})
	frame := core.NewSignal[*screenFrame](cx, nil)
	original := core.NewSignal(cx, false)
	feedback := core.NewSignal(cx, "")
	scrollX := core.NewSignal(cx, core.Points(0))
	scrollY := core.NewSignal(cx, core.Points(0))
	rescale := make(chan renderView, 1)
	go renderFrames(cx, s, rescale, func(img *screenFrame) {
		size.Set(img.size)
		frame.Set(img)
	})
	input := &controls{key: s.Key, pointer: s.Pointer, held: make(map[uint32]bool),
		geometry: func() geometry { return fit(area.Get(), size.Get(), original.Get()) }}
	core.Watch(cx, func() renderView {
		return renderView{area: area.Get(), original: original.Get(), ratio: cx.Env().PixelRatio(),
			offset: core.Point{X: scrollX.Get(), Y: scrollY.Get()}}
	}, func(view renderView) {
		select {
		case <-rescale:
		default:
		}
		rescale <- view
	})
	cx.Cleanup(input.release)
	canvas := core.View{TestID: "canvas", Ref: &input.ref, Focusable: func() bool { return true },
		OnFocus: func() { input.focused = true }, OnBlur: input.release,
		OnKeyDown:   func(e core.KeyEvent) bool { return input.onKey(e, true) },
		OnKeyUp:     func(e core.KeyEvent) { input.onKey(e, false) },
		OnMouseDown: func(e core.MouseButtonEvent) { input.mouse(e, true) },
		OnMouseUp:   func(e core.MouseButtonEvent) { input.mouse(e, false) },
		OnMouseMove: input.move, OnWheel: input.wheel,
		StyleFunc: func() core.Style {
			g := input.geometry()
			return core.Style{Width: core.Pt(max(area.Get().Width, core.Points(g.width)*g.scale)),
				Height: core.Pt(max(area.Get().Height, core.Points(g.height)*g.scale)), Cursor: core.CursorCrosshair}
		},
		Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			return tileViews(size.Get(), frame.Get, input.geometry, cx.Env().PixelRatio())
		})},
	}
	viewport := core.Scroll{TestID: "viewport-y", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Background: core.RGB(0x101921)}, OnLayout: func(b core.Bounds) { area.Set(b.Size) },
		OnScroll: func(e core.ScrollEvent) { scrollY.Set(e.Offset.Y) },
		Children: []core.Node{core.Scroll{TestID: "viewport-x", Horizontal: true, OnScroll: func(e core.ScrollEvent) { scrollX.Set(e.Offset.X) }, StyleFunc: func() core.Style {
			g := input.geometry()
			return core.Style{Height: core.Pt(max(area.Get().Height, core.Points(g.height)*g.scale))}
		}, Children: []core.Node{canvas}}}}
	key := v.profile()
	address, _ := key.address()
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
	host := core.Text{TestID: "address", Content: address, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 14, FontWeight: core.FontWeightSemibold, Color: ink}}
	identity := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Gap: 3}, Children: []core.Node{host, text("已连接 · "+security, 11, muted)}}
	zoom := core.Dynamic(func(*core.Scope) core.Node {
		label := "原始比例"
		if original.Get() {
			label = "适应窗口"
		}
		return button("zoom", label, lucide.Scaling(), func() { input.blur(); original.Set(!original.Get()) })
	})
	full := button("fullscreen", "全屏", lucide.Maximize(), func() { input.blur(); desktop.ToggleFullScreen(cx) })
	send := button("send-text", "发送文本", lucide.ClipboardPaste(), func() {
		input.blur()
		cx.ReadClipboard(func(value string) {
			if err := s.SetClipboard(value); err != nil {
				feedback.Set(err.Error())
			} else {
				feedback.Set("剪贴板文本已加入发送队列")
			}
		})
	})
	receive := button("receive-text", "接收文本", lucide.ClipboardCopy(), func() {
		input.blur()
		value := s.Clipboard()
		if value == "" {
			feedback.Set("尚未收到远端剪贴板文本")
			return
		}
		cx.SetClipboard(value)
		feedback.Set("已复制到本机剪贴板")
	})
	disconnect := button("disconnect", "断开", lucide.Unplug(), func() { input.blur(); s.Disconnect() })
	disconnect.Style.Color = danger
	p := newPanel(cx, s, input.blur)
	v.panel = p
	// Show the previous destination only on a matching file-enabled reconnect.
	if review, ok := v.reviews[key]; ok && s.FilesAvailable() {
		p.review = review
		cx.Post(func() {
			p.dir.Set(path.Dir(review.target))
			p.open.Set(true)
			p.load(p.dir.Get(), "")
			delete(v.reviews, key)
		})
	}
	files := button("files", "文件", lucide.PanelRight(), func() { input.blur(); p.toggle() })
	files.Selected = p.open.Get
	files.Style.Selected = &core.Style{Background: mint, Color: teal}
	if !s.FilesAvailable() {
		files.Disabled = func() bool { return true }
		files.Tooltip = text("请启用文件传输并连接 RFB 3.6 的 x11vnc", 13, ink)
	}
	toolbar := row(8, icon(lucide.Monitor(), 21, teal), identity, zoom, full, send, receive, files, disconnect)
	toolbar.Style.Padding = core.Symmetric(11, 16)
	status := row(14, core.Text{TestID: "dimensions", Style: core.Style{FontSize: 12, Color: muted}, ContentFunc: func() string {
		p := size.Get()
		if p.X == 0 {
			return "等待首帧"
		}
		return fmt.Sprintf("%d × %d   ·   %.0f%%", p.X, p.Y, input.geometry().scale*100)
	}}, core.Text{Style: core.Style{FontSize: 12, Color: teal}, ContentFunc: func() string {
		if feedback.Get() != "" {
			return feedback.Get()
		}
		return "点击画面操作远程桌面"
	}})
	status.Style.Padding = core.Symmetric(7, 16)
	content := core.View{Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{viewport, core.Show{When: p.open.Get, Then: p.view}}}
	return core.View{Style: core.Style{FlexGrow: 1, Background: white}, Children: []core.Node{toolbar, content, status}}
}
