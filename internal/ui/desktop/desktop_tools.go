package desktop

import (
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
)

func (input *controls) shortcut(label string) {
	var keys []uint32
	for name := range strings.SplitSeq(label, "+") {
		keys = append(keys, keysym(core.KeyEvent{Key: name}))
	}
	for _, key := range keys {
		input.key(key, true)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		input.key(keys[i], false)
	}
}

// Clipboard messages share the ordered RFB stream with keyboard and mouse input.
const maxAutoClipboard = 32 << 10

// These effects belong to the session. Closing the menu must not cancel a
// pending receive or start a second clipboard poll on the next open.
type desktopClipboard struct {
	enabled, waiting              *core.Signal[bool]
	send, receive, cancel, toggle func()
}

func (v *viewer) clipboardActions(cx *core.Scope, s *session.Session, feedback *core.Signal[string]) desktopClipboard {
	enabled := core.NewSignal(cx, false)
	waiting := core.NewSignal(cx, false)
	manualCopies := core.NewSignal(cx, 0)
	window := cx.CurrentWindow()
	active := func() bool {
		return !v.disconnecting && s.Err() == nil && cx.Env().Lifecycle() == core.LifecycleActive &&
			!cx.Env().Minimized() && (window == nil || window.Visible())
	}
	// The device form can contain credentials for a different computer.
	formOpen := func() bool {
		return v.center != nil && v.center.main != nil && v.center.page.Get() != libraryPage
	}
	// ReadClipboard answers asynchronously, even if the menu or the window
	// that requested the text has gone away by then.
	var generation int
	cx.Effect(func() {
		if !active() || v.multipleSessions() || formOpen() {
			generation++
		}
	})
	send := func() {
		waiting.Set(false)
		if !active() {
			return
		}
		started := generation
		cx.ReadClipboard(func(value string) {
			if started != generation || !active() {
				return
			}
			if err := s.SetClipboard(value); err != nil {
				feedback.Set(err.Error())
			} else {
				manualCopies.Set(manualCopies.Get() + 1)
				feedback.Set("剪贴板文本已加入发送队列")
			}
		})
	}

	// x11vnc 0.9.17 can defer selection polling for 15 seconds after
	// the first connection. Only wait during startup and on explicit demand.
	deadline := cx.Now().Add(25 * time.Second)
	copyRemote := func(value string) {
		cx.SetClipboard(value)
		manualCopies.Set(manualCopies.Get() + 1)
		feedback.Set("已复制到本机剪贴板")
	}
	cancel := func() {
		waiting.Set(false)
		feedback.Set("已取消接收")
	}
	receive := func() {
		if !active() {
			return
		}
		if waiting.Get() {
			cancel()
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
				waiting.Set(true)
			}
		default:
			feedback.Set("尚未收到远端剪贴板文本")
		}
	}
	toggle := func() {
		waiting.Set(false)
		enabled.Set(!enabled.Get())
		if enabled.Get() {
			feedback.Set("仅在应用处于前台时双向同步新复制的文本，限 32 KiB")
		} else {
			feedback.Set("已关闭自动同步")
		}
	}
	const paused = "设备面板打开期间，已暂停自动同步"
	cx.Effect(func() {
		if !enabled.Get() && !waiting.Get() {
			return
		}
		// NSGo reports all visible windows as active while the app has
		// focus. Never choose an automatic clipboard owner by guessing.
		if v.multipleSessions() {
			enabled.Set(false)
			waiting.Set(false)
			feedback.Set("多个远程窗口同时打开时，请手动发送或接收文本")
			return
		}
		if !active() || formOpen() {
			if waiting.Get() {
				cancel()
			} else if formOpen() {
				feedback.Set(paused)
			}
			return
		}
		if feedback.GetUntracked() == paused {
			feedback.Set("")
		}
		// This effect owns the timers. Native callbacks can arrive after
		// the effect restarts, so check the original lifetime as well.
		ctx := cx.Context()
		current := func() bool { return ctx.Err() == nil && active() && !v.multipleSessions() && !formOpen() }
		if waiting.Get() {
			waitForClipboard(cx, s, deadline, current, func(value, message string) {
				waiting.Set(false)
				if value != "" {
					copyRemote(value)
				} else {
					feedback.Set(message)
				}
			})
		} else {
			// Start fresh after activation and every explicit transfer.
			manualCopies.Get()
			syncClipboard(cx, s, feedback, current)
		}
	})
	return desktopClipboard{enabled: enabled, waiting: waiting, send: send, receive: receive, cancel: cancel, toggle: toggle}
}

func waitForClipboard(cx *core.Scope, s *session.Session, deadline time.Time, active func() bool, finish func(value, message string)) {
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
func syncClipboard(cx *core.Scope, s *session.Session, feedback *core.Signal[string], active func() bool) {
	var local string
	var sequence int64
	var remoteRevision uint64
	var ready bool
	var poll func()
	next := func(n int64) {
		if !active() {
			return
		}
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
		if !active() {
			return
		}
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
