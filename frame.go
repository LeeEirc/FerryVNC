package main

import (
	"image"
	"iter"
	"math"
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
)

// Keep boundaries even so that a 2×2 filter never straddles two tiles.
const tileEdge = 384

func tileRects(size image.Point) iter.Seq2[int, image.Rectangle] {
	return func(yield func(int, image.Rectangle) bool) {
		i := 0
		for y := 0; y < size.Y; y += tileEdge {
			for x := 0; x < size.X; x += tileEdge {
				if !yield(i, image.Rect(x, y, min(x+tileEdge, size.X), min(y+tileEdge, size.Y))) {
					return
				}
				i++
			}
		}
	}
}

// NSGo can retain frozen images after display. Share unchanged tiles and
// always allocate new pixels for changed ones, even across skipped frames.
type screenFrame struct {
	size  image.Point
	half  bool
	tiles []*image.RGBA
}

type renderView struct {
	area     core.Size
	offset   core.Point
	ratio    float32
	original bool
}

// At 100% keep one extra tile around the viewport for smooth scrolling.
// The RFB framebuffer still holds the latest pixels of the entire desktop.
func (v renderView) visible(size image.Point) image.Rectangle {
	if !v.original {
		return image.Rectangle{Max: size}
	}
	w, h := int(v.area.Width), int(v.area.Height)
	x := max(0, min(int(v.offset.X), size.X-w))
	y := max(0, min(int(v.offset.Y), size.Y-h))
	return image.Rect(x, y, x+w, y+h).Inset(-tileEdge)
}

func (prev *screenFrame) update(p []byte, size image.Point, v renderView, dirty []image.Rectangle) *screenFrame {
	scale := float32(fit(v.area, size, v.original).scale) * v.ratio
	half := scale > 0 && scale <= .5
	visible := v.visible(size)
	next := prev
	if prev == nil || prev.size != size || prev.half != half {
		cols, rows := (size.X+tileEdge-1)/tileEdge, (size.Y+tileEdge-1)/tileEdge
		next = &screenFrame{size: size, half: half, tiles: make([]*image.RGBA, cols*rows)}
	}
	for i, r := range tileRects(size) {
		var tile *image.RGBA
		if r.Overlaps(visible) {
			if next.tiles[i] != nil && !slices.ContainsFunc(dirty, r.Overlaps) {
				continue
			}
			tile = rgba(p, size.X, r, half)
		} else if next.tiles[i] == nil {
			continue
		}
		if next == prev {
			next = &screenFrame{size: size, half: half, tiles: slices.Clone(prev.tiles)}
		}
		next.tiles[i] = tile
	}
	return next
}

func rgba(p []byte, width int, r image.Rectangle, half bool) *image.RGBA {
	// Average before minification to preserve thin text strokes.
	if half {
		img := image.NewRGBA(image.Rect(0, 0, (r.Dx()+1)/2, (r.Dy()+1)/2))
		dst := img.Pix
		for y := r.Min.Y; y < r.Max.Y; y += 2 {
			top, bottom := y*width*4, min(y+1, r.Max.Y-1)*width*4
			for x := r.Min.X; x < r.Max.X; x += 2 {
				left, right := x*4, min(x+1, r.Max.X-1)*4
				for c := range 3 {
					a, b := top+c, bottom+c
					sum := int(p[a+left]) + int(p[a+right]) + int(p[b+left]) + int(p[b+right])
					dst[2-c] = byte((sum + 2) / 4)
				}
				dst[3] = 255
				dst = dst[4:]
			}
		}
		return img
	}
	img := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	dst := img.Pix
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := p[(y*width+r.Min.X)*4 : (y*width+r.Max.X)*4]
		for i := 0; i < len(row); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = row[i+2], row[i+1], row[i], 255
		}
		dst = dst[len(row):]
	}
	return img
}

func tileViews(size image.Point, current func() *screenFrame, geometryOf func() geometry, ratio float32) core.Node {
	// Adjacent tiles must share the same physical pixel edge at fractional zoom.
	snap := func(v core.Points) core.Points {
		return core.Points(math.Round(float64(v)*float64(ratio)) / float64(ratio))
	}
	var views core.Group
	for i, r := range tileRects(size) {
		views = append(views, core.Image{Sampling: core.ImageSamplingSmooth, ResizeMode: core.Stretch,
			SourceFunc: func() core.ImageSource {
				f := current()
				if f == nil || f.size != size || f.tiles[i] == nil {
					return core.ImageSource{}
				}
				return core.ImageSource{Pixels: f.tiles[i], Frozen: true}
			},
			StyleFunc: func() core.Style {
				g := geometryOf()
				x := snap(g.left + core.Points(r.Min.X)*g.scale)
				y := snap(g.top + core.Points(r.Min.Y)*g.scale)
				right := snap(g.left + core.Points(r.Max.X)*g.scale)
				bottom := snap(g.top + core.Points(r.Max.Y)*g.scale)
				return core.Style{Position: core.Absolute, Left: core.Pt(x), Top: core.Pt(y),
					Width: core.Pt(right - x), Height: core.Pt(bottom - y)}
			},
		})
	}
	return views
}

func renderFrames(cx *core.Scope, s *session.Session, rescale <-chan renderView, display func(*screenFrame)) {
	var prev *screenFrame
	var view renderView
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
		if !ready || view.area.Width <= 0 || view.area.Height <= 0 {
			continue
		}
		// Drain before taking the frame lock. Any newer changes will be
		// included in the next snapshot even if decoding races this one.
		dirty := s.TakeDamage()
		start := time.Now()
		var frame *screenFrame
		s.Frame(func(p []byte, w, h int) {
			frame = prev.update(p, image.Pt(w, h), view, dirty)
		})
		if frame == prev {
			continue
		}
		prev = frame
		shown := make(chan struct{})
		cx.Post(func() { display(frame); close(shown) })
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
