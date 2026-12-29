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
	enabled, paused, multiple, conflict func() bool
	waiting                             *core.Signal[bool]
	send, receive, cancel, toggle       func()
}

const clipboardWindowHint = "多窗口请手动收发文本，最小化其他会话后可重新开启自动同步"
const clipboardUnavailable = "无法确认其他会话窗口状态，请手动收发文本"

// Focus only determines when the selected session may sync. Visible peers,
// including sessions in other processes, still require manual transfers.
func (v *viewer) clipboardConflict() bool {
	if status := v.peerStatus(); status.visible || status.unavailable {
		return true
	}
	if v.center != nil {
		for _, other := range v.center.windows.Get() {
			if other != v && other.window.Visible() && !other.cx.Env().Minimized() {
				return true
			}
		}
	}
	return false
}

func (v *viewer) clipboardActions(cx *core.Scope, s *session.Session, feedback *core.Signal[string]) desktopClipboard {
	var owner *core.Signal[*viewer]
	if v.center != nil {
		owner = v.center.clipboardOwner
	} else {
		owner = core.NewSignal[*viewer](cx, nil)
	}
	enabled := func() bool { return owner.Get() == v }
	// A minimized session closing changes the window map, but should not
	// restart the active poller and discard copies made since the last poll.
	conflict := core.NewMemo(cx, v.clipboardConflict).Get
	cx.Cleanup(func() {
		if owner.GetUntracked() == v {
			owner.Set(nil)
		}
	})
	waiting := core.NewSignal(cx, false)
	manualCopies := core.NewSignal(cx, 0)
	window, life := cx.CurrentWindow(), cx.Context()
	active := func() bool {
		env := cx.Env()
		return life.Err() == nil && !v.disconnecting && s.Err() == nil && env.Lifecycle() == core.LifecycleActive &&
			env.WindowFocused() && !env.Minimized() && (window == nil || window.Visible())
	}
	// Hiding the device center preserves the draft. Pause only while the
	// form is visible, then start with a fresh baseline on either side.
	formOpen := func() bool {
		c := v.center
		return c != nil && c.main != nil && c.page.Get() != libraryPage && c.main.Visible() && !c.cx.Env().Minimized()
	}
	paused := func() bool { return !active() || formOpen() }
	// ReadClipboard answers asynchronously, even if the menu or the window
	// that requested the text has gone away by then.
	var generation int
	var epoch string
	cx.Effect(func() {
		active()
		formOpen()
		conflict()
		owner.Get()
		generation++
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
			if value == "" {
				feedback.Set("本机剪贴板没有可发送的文本")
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
		v.refreshPeers()
		value, revision := s.ClipboardSnapshot()
		switch {
		case value != "":
			copyRemote(value)
		case revision == 0 && s.MayDelayClipboard() && cx.Now().Before(deadline):
			if enabled() {
				feedback.Set("自动同步已开启，首次接收可能需要约 15 秒")
			} else if v.multipleSessions() || conflict() {
				feedback.Set("尚未收到远端文本，请稍后在此窗口手动接收")
			} else {
				epoch = v.peerStatus().epoch
				waiting.Set(true)
			}
		default:
			feedback.Set("尚未收到远端剪贴板文本")
		}
	}
	toggle := func() {
		waiting.Set(false)
		v.refreshPeers()
		switch {
		case enabled():
			owner.Set(nil)
			feedback.Set("已关闭自动同步")
		case v.peerStatus().unavailable:
			feedback.Set(clipboardUnavailable)
		case conflict():
			feedback.Set(clipboardWindowHint)
		case active():
			epoch = v.peerStatus().epoch
			owner.Set(v)
			if v.multipleSessions() {
				feedback.Set("仅同步此窗口的新文本，其他会话窗口出现时自动关闭")
			} else {
				feedback.Set("仅在此窗口获得焦点时双向同步新复制的文本，限 32 KiB")
			}
		}
	}
	const formPaused = "设备面板打开期间，已暂停自动同步"
	cx.Effect(func() {
		if !enabled() && !waiting.Get() {
			return
		}
		status := v.peerStatus()
		if waiting.Get() && (v.multipleSessions() || status.unavailable || status.epoch != epoch) {
			cancel()
			return
		}
		if conflict() || status.epoch != epoch {
			// Never silently resume after another desktop has been visible.
			owner.Set(nil)
			if status.unavailable {
				feedback.Set(clipboardUnavailable)
			} else {
				feedback.Set(clipboardWindowHint)
			}
			return
		}
		if paused() {
			if waiting.Get() {
				cancel()
			} else if formOpen() {
				feedback.Set(formPaused)
			}
			return
		}
		if feedback.GetUntracked() == formPaused {
			feedback.Set("")
		}
		// This effect owns the timers. Native callbacks can arrive after
		// the effect restarts, so check the original lifetime as well.
		ctx := cx.Context()
		current := func() bool { return ctx.Err() == nil && !paused() && !conflict() }
		// Other processes can change between the timer and a native
		// clipboard callback. Recheck immediately before moving any text.
		permitted := func() bool {
			if ctx.Err() != nil {
				return false
			}
			v.refreshPeers()
			status := v.peerStatus()
			return current() && !status.visible && !status.unavailable && status.epoch == epoch
		}
		if waiting.Get() {
			waitForClipboard(cx, s, deadline, func() bool {
				return current() && waiting.Get() && !v.multipleSessions()
			}, func(value, message string) {
				if !permitted() || v.multipleSessions() {
					return
				}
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
			syncClipboard(cx, s, feedback, func() bool { return current() && enabled() }, permitted)
		}
	})
	return desktopClipboard{
		enabled: enabled, paused: paused, multiple: v.multipleSessions, conflict: conflict,
		waiting: waiting, send: send, receive: receive, cancel: cancel, toggle: toggle,
	}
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
func syncClipboard(cx *core.Scope, s *session.Session, feedback *core.Signal[string], active, permitted func() bool) {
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
		if ready && (remoteChanged || localChanged) && !permitted() {
			return
		}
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
