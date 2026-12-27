package display

import (
	"image"
	"iter"
	"slices"
)

// Keep boundaries even so that a 2×2 filter never straddles two tiles.
const tileEdge = 384

func TileRects(size image.Point) iter.Seq2[int, image.Rectangle] {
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

// A Frame shares read-only tiles with its predecessor. Changed tiles
// always get new pixel storage, even across skipped frames.
type Frame struct {
	Size   image.Point     // Full framebuffer size.
	Region image.Rectangle // Tile positions are relative to Region.Min.
	half   bool
	Tiles  []*image.RGBA
}

// At 100% keep one extra tile around the viewport for smooth scrolling.
// The RFB framebuffer still holds the latest pixels of the entire desktop.
func (v Viewport) visible(size image.Point) image.Rectangle {
	if !v.Original {
		return image.Rectangle{Max: size}
	}
	w, h := int(v.Width), int(v.Height)
	x := max(0, min(int(v.ScrollX), size.X-w))
	y := max(0, min(int(v.ScrollY), size.Y-h))
	return image.Rect(x, y, x+w, y+h).Inset(-tileEdge)
}

// Update consumes a borrowed BGRX buffer and the accumulated damage since
// the previous frame. A nil receiver creates the first frame.
func (prev *Frame) Update(p []byte, size image.Point, v Viewport, dirty []image.Rectangle) *Frame {
	g := v.Fit(size)
	scale := g.Scale * v.PixelRatio
	half := scale > 0 && scale <= .5
	extent := g.Region.Size()
	visible := v.visible(extent)
	next := prev
	if prev == nil || prev.Size != size || prev.Region != g.Region || prev.half != half {
		cols, rows := (extent.X+tileEdge-1)/tileEdge, (extent.Y+tileEdge-1)/tileEdge
		next = &Frame{Size: size, Region: g.Region, half: half, Tiles: make([]*image.RGBA, cols*rows)}
	}
	for i, local := range TileRects(extent) {
		var tile *image.RGBA
		if local.Overlaps(visible) {
			// Damage and source pixels use global framebuffer coordinates.
			r := local.Add(g.Region.Min)
			if next.Tiles[i] != nil && !slices.ContainsFunc(dirty, r.Overlaps) {
				continue
			}
			tile = rgba(p, size.X, r, half)
		} else if next.Tiles[i] == nil {
			continue
		}
		if next == prev {
			next = &Frame{Size: size, Region: g.Region, half: half, Tiles: slices.Clone(prev.Tiles)}
		}
		next.Tiles[i] = tile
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
