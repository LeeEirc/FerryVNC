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

func tileViews(size image.Point, current func() *display.Frame, geometryOf func() display.Geometry) core.Node {
	var views core.Group
	for i, r := range display.TileRects(size) {
		views = append(views, core.Image{Sampling: core.ImageSamplingSmooth, ResizeMode: core.Stretch,
			SourceFunc: func() core.ImageSource {
				f := current()
				if f == nil || f.Size != size || f.Tiles[i] == nil {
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

func renderFrames(cx *core.Scope, s *session.Session, rescale <-chan display.Viewport, present func(*display.Frame, *core.CustomCursor)) {
	var prev *display.Frame
	var cursor *core.CustomCursor
	var shape *byte
	var view display.Viewport
	var ready bool
	for {
		select {
		case <-s.Done():
			return
		case <-s.Frames():
			ready = true
		case view = <-rescale:
		}
		if cx.Disposed() {
			return
		}
		if !ready || view.Width <= 0 || view.Height <= 0 {
			continue
		}
		// Drain before taking the frame lock. Any newer changes will be
		// included in the next snapshot even if decoding races this one.
		dirty := s.TakeDamage()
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
		prev = frame
		shown := make(chan struct{})
		cx.Post(func() { present(frame, cursor); close(shown) })
		select {
		case <-s.Done():
			return
		case <-shown:
		}
		select {
		case <-s.Done():
			return
		case <-time.After(time.Second/30 - time.Since(start)):
		}
	}
}
