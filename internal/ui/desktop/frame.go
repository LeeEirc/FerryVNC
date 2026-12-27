package desktop

import (
	"hash/crc32"
	"image"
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

type renderSettings struct {
	view display.Viewport
	mode display.Mode
}

func renderFrames(cx *core.Scope, s *session.Session, settings <-chan renderSettings, direct bool, present func(*display.Frame, *core.CustomCursor, bool, time.Time, time.Time)) {
	var prev *display.Frame
	var cursor *core.CustomCursor
	var shape *byte
	var cfg renderSettings
	var ready bool
	var pacer display.Pacer
	var lastBytes uint64
	var nextRTT time.Time
	var tcp time.Duration
	var hasTCP bool
	rate := display.NewFrameRate(display.Auto)
	quality := display.NewQualityController(display.Auto)
	idle := time.NewTimer(0)
	idle.Stop()
	defer idle.Stop()
	apply := func(q display.Quality) {
		// Push has no wire-level frame cap. Pull at 15 FPS for data
		// saver and under sustained automatic overload.
		s.SetVideoPolicy(q, rate.Interval() < time.Second/15)
		if cfg.mode == display.Auto && q.JPEG >= 0 {
			idle.Reset(display.QualityIdle)
		} else {
			idle.Stop()
		}
	}
	s.SetFrameInterval(rate.Interval())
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
			changed := next.mode != cfg.mode
			cfg = next
			if changed {
				rate = display.NewFrameRate(next.mode)
				quality = display.NewQualityController(next.mode)
				s.SetFrameInterval(rate.Interval())
				apply(next.mode.Quality())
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
		if delay := pacer.Delay(time.Now(), rate.Interval()); delay > 0 {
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
		dirty, updates := s.TakeUpdates()
		if prev == nil && len(dirty) == 0 {
			continue // An initial pointer shape alone is not the first frame.
		}
		start := time.Now()
		var frame *display.Frame
		s.Frame(func(p []byte, w, h int) {
			frame = prev.Update(p, image.Pt(w, h), view, dirty)
		})
		// Each cursor event has a new immutable pixel buffer. A cursor-only
		// update can arrive while every desktop tile stays unchanged.
		cur := s.Cursor()
		var pixels *byte
		if len(cur.Pix) != 0 {
			pixels = &cur.Pix[0]
		}
		if pixels != shape {
			shape, cursor = pixels, remoteCursor(cur)
		} else if frame == prev {
			continue
		}
		// Only count remote pixel updates presented to the UI. A local zoom,
		// scroll or cursor-only update can also require a presentation.
		updated := frame != prev && updates > 0
		prev = frame
		shown := make(chan struct{})
		posted := time.Now()
		cx.Post(func() { present(frame, cursor, updated, start, posted); close(shown) })
		select {
		case <-s.Done():
			return
		case <-shown:
		}
		pacer.Mark(start, rate.Interval())
		if updated && cfg.mode == display.Auto {
			now := time.Now()
			status := s.VideoStatus()
			rtt, hasRTT := status.FenceRTT, status.HasFenceRTT
			if !hasRTT && direct {
				if !now.Before(nextRTT) {
					tcp, hasTCP = s.TCPRTT()
					nextRTT = now.Add(time.Second)
				}
				rtt, hasRTT = tcp, hasTCP
			}
			// A continuous stream does not wait a round trip per frame.
			// Keep latency as an input to compression, not a cap on push FPS.
			work := max(now.Sub(start), status.Receive+status.Decode)
			before := rate.Interval()
			rate.Observe(now, work, func() (time.Duration, bool) { return rtt, hasRTT && !status.Continuous })
			if rate.Interval() != before {
				s.SetFrameInterval(rate.Interval())
			}
			var pixels int
			for _, r := range dirty {
				pixels += r.Dx() * r.Dy()
			}
			area := frame.Size.X * frame.Size.Y
			apply(quality.Observe(now, display.QualitySample{
				RTT: rtt, Work: work, Bytes: status.Bytes - lastBytes, Pixels: min(area, pixels), DesktopPixels: area,
			}))
			lastBytes = status.Bytes
		}
	}
}
