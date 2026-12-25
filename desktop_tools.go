package main

import (
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func shortcutMenu(input *controls) core.Node {
	trigger := button("", "组合键", lucide.Keyboard(), nil)
	menu := base.Menu{TestID: "shortcuts", Label: "组合键", OnOpen: input.blur, Style: trigger.Style,
		Trigger: core.Group(trigger.Children), Offset: 6,
		PopupStyle: core.Style{Background: white, Padding: core.All(5), CornerRadius: 8, BorderWidth: 1, BorderColor: line}}
	for _, label := range []string{"Ctrl+Alt+Delete", "Ctrl+Alt+T", "Ctrl+Shift+Escape", "Ctrl+Escape", "Alt+Tab", "Alt+F4"} {
		var keys []uint32
		for name := range strings.SplitSeq(label, "+") {
			keys = append(keys, keysym(core.KeyEvent{Key: name}))
		}
		item := base.MenuItem{Label: label, Children: []core.Node{text(label, 13, ink)},
			Style: core.Style{Width: core.Pt(168), Padding: core.Symmetric(9, 11), CornerRadius: 5,
				Cursor: core.CursorPointer, Hover: &core.Style{Background: soft}, FocusVisible: &core.Style{Background: mint}},
			OnSelect: func() {
				for _, key := range keys {
					input.key(key, true)
				}
				for i := len(keys) - 1; i >= 0; i-- {
					input.key(keys[i], false)
				}
			}}
		menu.Children = append(menu.Children, item)
	}
	return menu
}

// Clipboard messages share the ordered RFB stream with keyboard and mouse input.
const maxAutoClipboard = 32 << 10

func (v *viewer) clipboardButtons(cx *core.Scope, s *session.Session, blur func(), feedback *core.Signal[string]) (base.Button, core.Node, core.Node) {
	enabled := core.NewSignal(cx, false)
	waiting := core.NewSignal(cx, false)
	manualCopies := core.NewSignal(cx, 0)
	send := button("send-text", "发送文本", lucide.ClipboardPaste(), func() {
		blur()
		waiting.Set(false)
		cx.ReadClipboard(func(value string) {
			if err := s.SetClipboard(value); err != nil {
				feedback.Set(err.Error())
			} else {
				manualCopies.Set(manualCopies.Get() + 1)
				feedback.Set("剪贴板文本已加入发送队列")
			}
		})
	})

	// x11vnc 0.9.17 can defer selection polling for 15 seconds after
	// the first connection. Only wait during startup and on explicit demand.
	deadline := cx.Now().Add(25 * time.Second)
	copyRemote := func(value string) {
		cx.SetClipboard(value)
		manualCopies.Set(manualCopies.Get() + 1)
		feedback.Set("已复制到本机剪贴板")
	}
	receive := core.Dynamic(func(*core.Scope) core.Node {
		if waiting.Get() {
			return button("receive-text", "取消接收", lucide.X(), func() {
				blur()
				waiting.Set(false)
				feedback.Set("已取消接收")
			})
		}
		return button("receive-text", "接收文本", lucide.ClipboardCopy(), func() {
			blur()
			if v.disconnecting || s.Err() != nil {
				return
			}
			value, revision := s.ClipboardSnapshot()
			switch {
			case value != "":
				copyRemote(value)
			case revision == 0 && s.MayDelayClipboard() && cx.Now().Before(deadline):
				if enabled.Get() {
					feedback.Set("自动同步已开启，首次接收可能需要约 15 秒")
				} else {
					feedback.Set("等待远端文本，首次连接可能需要约 15 秒")
					waiting.Set(true)
				}
			default:
				feedback.Set("尚未收到远端剪贴板文本")
			}
		})
	})
	cx.Effect(func() {
		if waiting.Get() {
			v.waitForClipboard(cx, s, deadline, func(value, message string) {
				waiting.Set(false)
				if value != "" {
					copyRemote(value)
				} else {
					feedback.Set(message)
				}
			})
		}
	})

	b := button("auto-clipboard", "自动同步文本", lucide.Repeat(), func() {
		blur()
		waiting.Set(false)
		enabled.Set(!enabled.Get())
		if enabled.Get() {
			feedback.Set("本次连接将双向同步新复制的文本，限 32 KiB")
		} else {
			feedback.Set("已关闭自动同步")
		}
	})
	b.Style.Padding = core.Symmetric(4, 8)
	b.Selected = enabled.Get
	b.Style.Selected = &core.Style{Background: mint, Color: teal}
	b.Tooltip = text("仅本次连接，自动同步 32 KiB 以内的新复制文本", 13, ink)
	cx.Effect(func() {
		if enabled.Get() {
			// A manual copy already transferred this change. Reset both baselines.
			manualCopies.Get()
			v.syncClipboard(cx, s, feedback)
		}
	})
	return send, receive, b
}

// The effect owns both the timer and the native requests. Cancelling a
// receive invalidates its callbacks even if another wait starts immediately.
func (v *viewer) waitForClipboard(cx *core.Scope, s *session.Session, deadline time.Time, finish func(value, message string)) {
	ctx := cx.Context()
	active := func() bool {
		return ctx.Err() == nil && s.Err() == nil && !v.disconnecting
	}
	cx.AfterFunc(deadline.Sub(cx.Now()), func() {
		if active() {
			finish("", "尚未收到远端剪贴板文本")
		}
	})
	// Do not read the user's clipboard or overwrite a newer local copy.
	cx.ClipboardChangeCount(func(initial int64) {
		receive := func(current int64) {
			if !active() || !cx.Now().Before(deadline) {
				return
			}
			value := s.Clipboard()
			switch {
			case value == "":
				finish("", "远端剪贴板为空")
			case initial < 0 || current != initial:
				finish("", "已保留本机剪贴板，点击「接收文本」可复制远端文本")
			default:
				finish(value, "")
			}
		}
		var poll func()
		poll = func() {
			if !active() {
				return
			}
			if _, revision := s.ClipboardSnapshot(); revision == 0 {
				cx.AfterFunc(250*time.Millisecond, poll)
				return
			}
			cx.ClipboardChangeCount(receive)
		}
		poll()
	})
}

// Establish both baselines on opt-in. Poll serially so a slow native clipboard
// never queues up reads. Local changes win if both sides copy at once.
func (v *viewer) syncClipboard(cx *core.Scope, s *session.Session, feedback *core.Signal[string]) {
	ctx := cx.Context()
	// The session can still be draining input after the disconnect click.
	active := func() bool {
		return ctx.Err() == nil && s.Err() == nil && !v.disconnecting
	}
	var local string
	var sequence int64
	var remoteRevision uint64
	var ready bool
	var poll func()
	next := func(n int64) {
		sequence = n
		cx.AfterFunc(500*time.Millisecond, poll)
	}
	update := func(value string, n int64) {
		if !active() {
			return
		}
		remote, revision := s.ClipboardSnapshot()
		localChanged := value != local || (n >= 0 && sequence >= 0 && n != sequence)
		remoteChanged := revision != remoteRevision
		local, remoteRevision = value, revision
		switch {
		case !ready:
			ready = true
		case localChanged:
			if value != "" && (!remoteChanged || value != remote) {
				if len(value) > maxAutoClipboard {
					feedback.Set("本机文本超过 32 KiB，请手动发送")
				} else if err := s.SetClipboard(value); err != nil {
					feedback.Set(err.Error())
				}
			}
		case remoteChanged && remote != "" && remote != local:
			if len(remote) > maxAutoClipboard {
				feedback.Set("远端文本超过 32 KiB，请手动接收")
			} else {
				cx.SetClipboard(remote)
				local = remote
				// Baseline our own write so a later copy of the same text still counts.
				cx.ClipboardChangeCount(next)
				return
			}
		}
		next(n)
	}
	poll = func() {
		cx.ClipboardChangeCount(func(n int64) {
			if !active() {
				return
			}
			if ready && n >= 0 && n == sequence {
				update(local, n)
				return
			}
			cx.ReadClipboard(func(value string) { update(value, n) })
		})
	}
	poll()
}
