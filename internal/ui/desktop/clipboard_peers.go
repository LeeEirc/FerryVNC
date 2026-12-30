package desktop

import (
	"time"

	"github.com/LeeEirc/FerryVNC/internal/clipguard"
	"github.com/nsgo-dev/nsgo/core"
)

// CLI and URL launches can have their own NSGo instance. Publish presence
// from window creation (even while logging in), independently of focus.
type clipboardPeers struct {
	guard  *clipguard.Guard
	open   *core.Signal[bool]
	status *core.Signal[peerStatus]
}

type peerStatus struct {
	visible, unavailable bool
	epoch                string
}

// A split desktop has a single clipboard owner. A visible secondary
// window still counts even when its main window has been minimized.
func (v *viewer) hasDesktopWindow(requireFocus bool) bool {
	matches := func(cx *core.Scope) bool {
		env, w := cx.Env(), cx.CurrentWindow()
		return !env.Minimized() && (w == nil || w.Visible()) &&
			(!requireFocus || env.WindowFocused() && env.Lifecycle() == core.LifecycleActive)
	}
	if matches(v.cx) {
		return true
	}
	for _, win := range v.detached.Get() {
		if !win.w.Closed() && matches(win.cx) {
			return true
		}
	}
	return false
}

func (c *deviceCenter) watchClipboardPeers() {
	cx := c.cx
	p := &c.clipboardPeers
	p.open = core.NewSignal(cx, false)
	p.status = core.NewSignal(cx, peerStatus{})
	cx.Cleanup(p.close)
	cx.Effect(func() {
		windows := c.windows.Get()
		inPlace := c.active.Get().session != nil
		if len(windows) == 0 && !inPlace {
			p.close()
			return
		}
		visible := inPlace && c.hasDesktopWindow(false)
		for _, v := range windows {
			if v.hasDesktopWindow(false) {
				visible = true
				break
			}
		}
		var poll func()
		poll = func() {
			if p.guard == nil {
				p.guard, _ = clipguard.Open(cx.CacheDir(), visible)
			} else if err := p.guard.SetVisible(visible); err != nil {
				p.close()
			}
			p.refresh()
			cx.AfterFunc(500*time.Millisecond, poll)
		}
		poll()
	})
}

func (p *clipboardPeers) close() {
	if p.guard != nil {
		p.guard.Close()
		p.guard = nil
	}
}

func (p *clipboardPeers) refresh() {
	if p.guard != nil {
		if peers, err := p.guard.Peers(); err == nil {
			// A minimized peer closing changes the menu, not the active
			// clipboard baseline. Track this separately from visibility.
			p.open.Set(peers.Open)
			p.status.Set(peerStatus{visible: peers.Visible, epoch: peers.Epoch})
			return
		}
		// The OS can purge a cache directory. Stay manual while the
		// registration is unavailable, then reacquire on the next poll.
		p.close()
	}
	p.status.Set(peerStatus{unavailable: true})
}

func (v *viewer) peerStatus() peerStatus {
	if v.center == nil || v.center.clipboardPeers.status == nil {
		return peerStatus{}
	}
	return v.center.clipboardPeers.status.Get()
}

func (v *viewer) refreshPeers() {
	if v.center != nil && v.center.clipboardPeers.status != nil {
		v.center.clipboardPeers.refresh()
	}
}
