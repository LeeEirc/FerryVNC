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

func clipboardToggle(cx *core.Scope, s *session.Session, blur func(), feedback *core.Signal[string], manualCopies *core.Signal[int]) core.Node {
	enabled := core.NewSignal(cx, false)
	b := button("auto-clipboard", "自动同步文本", lucide.Repeat(), func() {
		blur()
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
			syncClipboard(cx, s, feedback)
		}
	})
	return b
}

// Establish both baselines on opt-in. Poll serially so a slow native clipboard
// never queues up reads. Local changes win if both sides copy at once.
func syncClipboard(cx *core.Scope, s *session.Session, feedback *core.Signal[string]) {
	ctx := cx.Context()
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
		if ctx.Err() != nil || s.Err() != nil {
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
			if ctx.Err() != nil || s.Err() != nil {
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
