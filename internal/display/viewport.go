// Package display prepares immutable desktop tiles and maps between viewport
// coordinates and remote pixels independently of a particular UI toolkit.
package display

import (
	"image"
	"math"
)

// Viewport is measured in logical points. PixelRatio converts points to
// physical pixels for filtering and for rounding adjacent tile edges.
type Viewport struct {
	Width, Height    float32
	ScrollX, ScrollY float32
	PixelRatio       float32
	Original         bool
	Region           image.Rectangle // Remote pixels. Empty selects the entire desktop.
}

type Geometry struct {
	CanvasWidth, CanvasHeight float32
	Scale                     float32
	left, top, ratio          float32
	Region                    image.Rectangle
}

func (v Viewport) Fit(remote image.Point) Geometry {
	// Layout and framebuffer changes can arrive separately. Fall back to
	// the full desktop while a previously selected screen is out of bounds.
	region := image.Rectangle{Max: remote}
	if !v.Region.Empty() && v.Region.In(region) {
		region = v.Region
	}
	g := Geometry{CanvasWidth: v.Width, CanvasHeight: v.Height, Region: region, ratio: v.PixelRatio}
	if region.Empty() {
		return g
	}
	w, h := float32(region.Dx()), float32(region.Dy())
	g.Scale = min(v.Width/w, v.Height/h)
	if v.Original {
		g.Scale = 1
	}
	g.CanvasWidth = max(v.Width, w*g.Scale)
	g.CanvasHeight = max(v.Height, h*g.Scale)
	g.left = max(0, (v.Width-w*g.Scale)/2)
	g.top = max(0, (v.Height-h*g.Scale)/2)
	return g
}

// Locate maps local coordinates on the scrolled canvas to global remote
// pixels. Clamp drags and releases to the selected screen.
func (g Geometry) Locate(px, py float32) (x, y int, inside bool) {
	if g.Scale <= 0 {
		return 0, 0, false
	}
	dx, dy := (px-g.left)/g.Scale, (py-g.top)/g.Scale
	inside = dx >= 0 && dy >= 0 && dx < float32(g.Region.Dx()) && dy < float32(g.Region.Dy())
	x = g.Region.Min.X + min(g.Region.Dx()-1, max(0, int(dx)))
	y = g.Region.Min.Y + min(g.Region.Dy()-1, max(0, int(dy)))
	return x, y, inside
}

// TileBounds takes a tile relative to the selected region and snaps both edges
// to the physical pixel grid to avoid seams at fractional zoom.
func (g Geometry) TileBounds(r image.Rectangle) (x, y, width, height float32) {
	snap := func(v float32) float32 {
		if g.ratio <= 0 {
			return v
		}
		return float32(math.Round(float64(v)*float64(g.ratio)) / float64(g.ratio))
	}
	x = snap(g.left + float32(r.Min.X)*g.Scale)
	y = snap(g.top + float32(r.Min.Y)*g.Scale)
	right := snap(g.left + float32(r.Max.X)*g.Scale)
	bottom := snap(g.top + float32(r.Max.Y)*g.Scale)
	return x, y, right - x, bottom - y
}
