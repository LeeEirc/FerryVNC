package desktop

import (
	"hash/crc32"
	"image"
	"sync"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
)

func tileViews(cx *core.Scope, size func() image.Point, current func() *display.Frame, geometryOf func() display.Geometry) core.Node {
	// A window resize only changes tile placement. Rebuild the image nodes
	// when the selected screen or framebuffer changes.
	region := core.NewMemo(cx, func() image.Rectangle { return geometryOf().Region })
	return core.Dynamic(func(*core.Scope) core.Node {
		return regionViews(size(), region.Get(), current, geometryOf)
	})
}

func regionViews(size image.Point, region image.Rectangle, current func() *display.Frame, geometryOf func() display.Geometry) core.Node {
	var views core.Group
	for i, r := range display.TileRects(region.Size()) {
		views = append(views, core.Image{Sampling: core.ImageSamplingSmooth, ResizeMode: core.Stretch,
			SourceFunc: func() core.ImageSource {
				f := current()
				if f == nil || f.Size != size || f.Region != region || f.Tiles[i] == nil {
					return core.ImageSource{}
				}
				return core.ImageSource{Pixels: f.Tiles[i], Frozen: true}
			},
			StyleFunc: func() core.Style {
				x, y, width, height := geometryOf().TileBounds(r)
				return core.Style{Position: core.Absolute, Left: core.Pt(core.Points(x)), Top: core.Pt(core.Points(y)),
					Width: core.Pt(core.Points(width)), Height: core.Pt(core.Points(height))}
			},
		})
	}
	return views
}

// Keep the pointer native so moving it never requires a framebuffer repaint.
func remoteCursor(c rfb.CursorEvent) *core.CustomCursor {
	if len(c.Pix) == 0 {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, c.Width, c.Height))
	for i := 0; i < len(c.Pix); i += 4 {
		if c.Pix[i+3] != 0 { // RichCursor has a one-bit transparency mask.
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.Pix[i+2], c.Pix[i+1], c.Pix[i], 255
		}
	}
	// Native cursor caches can outlive the image's Go allocation.
	return &core.CustomCursor{
		Image:    core.ImageSource{Pixels: img, Frozen: true, Version: uint64(crc32.ChecksumIEEE(c.Pix))},
		Hotspot:  core.Point{X: core.Points(c.HotX), Y: core.Points(c.HotY)},
		Fallback: core.CursorCrosshair,
	}
}

type monitorView struct {
	window *monitorWindow
	view   display.Viewport
}

type monitorImage struct {
	window *monitorWindow
	frame  *display.Frame
}

type renderSettings struct {
	extra []monitorView
	view  display.Viewport
	prefs display.Preferences
	floor time.Duration
}

// A visible but unfocused window may still be used for monitoring. A
// minimized or background surface only needs an occasional fresh snapshot.
func backgroundInterval(life core.Lifecycle, minimized, focused bool) time.Duration {
	switch {
	case minimized || life == core.LifecycleBackground:
		return time.Second / 2
	case life == core.LifecycleInactive || !focused:
		return time.Second / 10
	}
	return 0
}

// Multiple views need one complete subscription. The server must not
// switch between cropped requests as local focus moves between windows.
func (cfg renderSettings) subscription() image.Rectangle {
	if len(cfg.extra) > 0 {
		return image.Rectangle{}
	}
	return cfg.view.Region
}

type submission struct {
	extra           []monitorImage
	frame           *display.Frame
	cursor          *core.CustomCursor
	updated         bool
	merged          uint64
	started, posted time.Time
}

// At most one callback waits for the UI. A newer immutable snapshot already
// includes every earlier patch, so the waiting one can be safely replaced.
// A local zoom or cursor change must preserve an outstanding pixel update.
type frameQueue struct {
	mu    sync.Mutex
	next  submission
	first time.Time
}

func (q *frameQueue) enqueue(s submission, post func(func()), present func(submission)) time.Duration {
	q.mu.Lock()
	if q.next.frame != nil {
		s.merged = q.next.merged
		if q.next.updated && s.updated {
			s.merged++
		}
		s.updated = s.updated || q.next.updated
		q.next = s
		wait := s.posted.Sub(q.first)
		q.mu.Unlock()
		return wait
	}
	q.next, q.first = s, s.posted
	q.mu.Unlock()
	post(func() {
		q.mu.Lock()
		next := q.next
		q.next = submission{}
		q.mu.Unlock()
		present(next)
	})
	return 0
}

func renderFrames(cx *core.Scope, s *session.Session, settings <-chan renderSettings, direct bool, present func(submission)) {
	var queue frameQueue
	var prev *display.Frame
	var others []monitorImage
	var cursor *core.CustomCursor
	var shape *byte
	var cfg renderSettings
	var ready, initialized bool
	var pacer display.Pacer
	var nextRTT time.Time
	var tcp time.Duration
	var hasTCP bool
	var rate display.FrameRate
	var quality display.QualityController
	idle := time.NewTimer(0)
	idle.Stop()
	defer idle.Stop()
	interval := func() time.Duration { return max(cfg.floor, rate.Interval()) }
	apply := func(q display.Quality) {
		s.SetVideoPolicy(q, cfg.prefs.AllowPush(interval()))
		if cfg.prefs.Quality == display.Auto && (q.JPEG >= 0 || cfg.prefs.Encoding == "" && q.Preferred != 0) {
			idle.Reset(display.QualityIdle)
		} else {
			idle.Stop()
		}
	}
	frames := s.Frames()
	timer := time.NewTimer(0)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-s.Done():
			return
		case <-frames:
			ready = true
		case <-idle.C:
			apply(quality.Idle(time.Now()))
			continue
		case next := <-settings:
			regionChanged := next.subscription() != cfg.subscription()
			if regionChanged {
				s.SetVideoRegion(next.subscription())
			}
			if !initialized || next.prefs.Playback != cfg.prefs.Playback {
				s.SetPlayback(next.prefs.Playback)
				cfg.prefs.Playback = next.prefs.Playback
			}
			changed := !initialized || next.prefs != cfg.prefs || next.floor != cfg.floor || regionChanged
			cfg = next
			if changed {
				initialized = true
				rate = cfg.prefs.FrameRate()
				quality.Reset(cfg.prefs)
				s.SetFrameInterval(interval())
				apply(cfg.prefs.InitialQuality())
			}
		case <-timer.C:
		}
		if cx.Disposed() {
			return
		}
		view := cfg.view
		if !ready || view.Width <= 0 || view.Height <= 0 {
			continue
		}
		// Coalesce early updates, but keep accepting settings so a switch
		// to a faster mode can shorten a pending wait. Idle time costs nothing.
		if delay := pacer.Delay(time.Now(), interval()); delay > 0 {
			frames = nil
			timer.Reset(delay)
			continue
		}
		if frames == nil {
			timer.Stop()
			frames = s.Frames()
		}
		// Drain before taking the frame lock. Any newer changes will be
		// included in the next snapshot even if decoding races this one.
		select {
		case <-frames:
		default:
		}
		dirty, cost := s.TakeFrameUpdates()
		if prev == nil && len(dirty) == 0 {
			continue // An initial pointer shape alone is not the first frame.
		}
		start := time.Now()
		frame := prev.Snapshot(s, view, dirty)
		// Take damage once. Every viewport gets the same updates, even if
		// the owning window is on a different monitor or is minimized.
		changed := frame != prev
		var extra []monitorImage
		for _, target := range cfg.extra {
			var old *display.Frame
			for _, part := range others {
				if part.window == target.window {
					old = part.frame
					break
				}
			}
			if target.view.Width <= 0 || target.view.Height <= 0 {
				continue
			}
			current := old.Snapshot(s, target.view, dirty)
			if current.Region != target.view.Region {
				continue
			}
			extra = append(extra, monitorImage{target.window, current})
			changed = changed || current != old
		}
		others = extra
		// Each cursor event has a new immutable pixel buffer. A cursor-only
		// update can arrive while every desktop tile stays unchanged.
		cur := s.Cursor()
		var pixels *byte
		if len(cur.Pix) != 0 {
			pixels = &cur.Pix[0]
		}
		if pixels != shape {
			shape, cursor = pixels, remoteCursor(cur)
		} else if !changed {
			continue
		}
		// Only count remote pixel updates presented to the UI. A local zoom,
		// scroll or cursor-only update can also require a presentation.
		updated := changed && cost.Updates > 0
		prev = frame
		wait := queue.enqueue(submission{frame: frame, extra: extra, cursor: cursor, updated: updated, started: start, posted: time.Now()}, cx.Post, present)
		pacer.Mark(start, interval())
		if updated && cfg.prefs.Quality == display.Auto && cfg.floor == 0 {
			now := time.Now()
			status := s.VideoStatus()
			rtt, hasRTT := status.FenceRTT, status.HasFenceRTT
			if !hasRTT && direct && !status.AppleHighPerformance {
				if !now.Before(nextRTT) {
					tcp, hasTCP = s.TCPRTT()
					nextRTT = now.Add(time.Second)
				}
				rtt, hasRTT = tcp, hasTCP
			}
			if !hasRTT {
				rtt = 0
			}
			wire := (cost.Receive + cost.Decode) / time.Duration(cost.Updates)
			before := rate.Interval()
			rate.ConstrainNetwork(status.AppleHighPerformance && status.Media.Network.Degraded)
			rate.Observe(now, max(now.Sub(start), wire, wait), rtt, status.AppleHighPerformance || status.CanPush && cfg.prefs.AllowPush(0))
			if rate.Interval() != before {
				s.SetFrameInterval(interval())
			}
			if status.AppleHighPerformance {
				continue
			}
			view.Region = cfg.subscription()
			pixels, area := view.Motion(frame.Size, dirty)
			apply(quality.Observe(now, display.QualitySample{
				RTT: rtt, Work: wire, Bytes: cost.Bytes, Pixels: pixels, DesktopPixels: area,
				Updates: cost.Updates, Areas: cost.Areas, Receive: cost.Receive, Decode: cost.Decode,
				CanH264: cfg.prefs.Encoding == "" && status.CanTryH264(frame.Size),
				Behind:  cost.Updates > 1 && start.Sub(cost.FirstReady) > before && cost.Receive+cost.Decode >= before/2,
			}))
		}
	}
}
