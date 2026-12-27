package display

import (
	"encoding/binary"
	"image"
	"iter"
	"math/bits"
	"runtime"
	"slices"
	"sync"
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
	work := tileWork.Get().(*[]tileChange)
	changes := (*work)[:0]
	for i, local := range TileRects(extent) {
		onScreen := local.Overlaps(visible)
		if onScreen {
			// Damage and source pixels use global framebuffer coordinates.
			r := local.Add(g.Region.Min)
			area := r
			if next.Tiles[i] != nil {
				area = tileDamage(r, dirty)
				if area.Empty() {
					continue
				}
			}
			changes = append(changes, tileChange{i, r, area})
		} else if next.Tiles[i] == nil {
			continue
		}
		if next == prev {
			next = &Frame{Size: size, Region: g.Region, half: half, Tiles: slices.Clone(prev.Tiles)}
		}
		if !onScreen {
			next.Tiles[i] = nil
		}
	}
	if len(changes) != 0 {
		next.convert(p, changes)
	}
	*work = changes
	tileWork.Put(work)
	return next
}

func tileDamage(tile image.Rectangle, dirty []image.Rectangle) image.Rectangle {
	var area image.Rectangle
	for _, d := range dirty {
		if d.Overlaps(tile) {
			area = area.Union(d.Intersect(tile))
			if area == tile {
				break
			}
		}
	}
	return area
}

type tileChange struct {
	index      int
	tile, area image.Rectangle
}

// Only the short-lived list of coordinates is reusable. The native UI
// may keep any of the frozen images after Update returns.
var tileWork = sync.Pool{New: func() any { return new([]tileChange) }}

// Conversion runs under the framebuffer read lock. Use the caller for one
// lane and join all helpers before returning the borrowed pixels.
func (f *Frame) convert(p []byte, changes []tileChange) {
	workers := min(4, runtime.GOMAXPROCS(0), len(changes))
	if workers == 1 {
		f.convertTiles(p, changes, 1)
		return
	}
	var wg sync.WaitGroup
	for i := 1; i < workers; i++ {
		wg.Go(func() { f.convertTiles(p, changes[i:], workers) })
	}
	f.convertTiles(p, changes, workers)
	wg.Wait()
}

func (f *Frame) convertTiles(p []byte, changes []tileChange, step int) {
	for i := 0; i < len(changes); i += step {
		c := changes[i]
		f.Tiles[c.index] = c.convert(p, f.Size.X, f.half, f.Tiles[c.index])
	}
}

func (c tileChange) convert(p []byte, width int, half bool, old *image.RGBA) *image.RGBA {
	r := c.tile
	size := r.Size()
	if half {
		size = size.Add(image.Pt(1, 1)).Div(2)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	// The UI can still hold the previous tile. Copy its unchanged pixels
	// for small patches instead of converting the entire tile again.
	if old != nil && 2*c.area.Dx()*c.area.Dy() < r.Dx()*r.Dy() {
		copy(img.Pix, old.Pix)
		r = c.area
	}
	if half {
		// Align to the tile's filter grid, even on odd monitor origins.
		origin := r.Min.Sub(c.tile.Min).Div(2)
		r.Min = c.tile.Min.Add(origin.Mul(2))
		r.Max.X = min(c.tile.Max.X, r.Max.X+r.Dx()%2)
		r.Max.Y = min(c.tile.Max.Y, r.Max.Y+r.Dy()%2)
		offset := img.PixOffset(origin.X, origin.Y)
		halfRGBA(img.Pix[offset:], img.Stride, p, width, r)
	} else {
		origin := r.Min.Sub(c.tile.Min)
		offset := img.PixOffset(origin.X, origin.Y)
		fullRGBA(img.Pix[offset:], img.Stride, p, width, r)
	}
	return img
}

func fullRGBA(dst []byte, stride int, p []byte, width int, r image.Rectangle) {
	for y := range r.Dy() {
		at := 4 * ((r.Min.Y+y)*width + r.Min.X)
		row := p[at : at+4*r.Dx()]
		out := dst[y*stride : y*stride+len(row)]
		// Reverse bytes within each BGRX pixel, ignoring both X bytes.
		// Swap the two halves to keep pixel order across the endian change.
		for len(row) >= 8 {
			pair := bits.RotateLeft64(binary.LittleEndian.Uint64(row), 32)
			binary.BigEndian.PutUint64(out, pair<<8&0xffffff00ffffff00|0x000000ff000000ff)
			row, out = row[8:], out[8:]
		}
		if len(row) != 0 {
			pixel := binary.LittleEndian.Uint32(row)
			binary.BigEndian.PutUint32(out, pixel<<8|255)
		}
	}
}

// Average each 2×2 source block before minification to preserve thin strokes.
// Replicate the last row/column when the selected screen has an odd edge.
func halfRGBA(dst []byte, stride int, p []byte, width int, r image.Rectangle) {
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		a := 4 * (y*width + r.Min.X)
		b := 4 * (min(y+1, r.Max.Y-1)*width + r.Min.X)
		top, bottom := p[a:a+4*r.Dx()], p[b:b+4*r.Dx()]
		start := (y - r.Min.Y) / 2 * stride
		out := dst[start : start+4*((r.Dx()+1)/2)]
		for len(top) >= 8 {
			pixel := average(binary.LittleEndian.Uint64(top), binary.LittleEndian.Uint64(bottom))
			binary.BigEndian.PutUint32(out, pixel)
			top, bottom, out = top[8:], bottom[8:], out[4:]
		}
		if len(top) != 0 {
			x, y := uint64(binary.LittleEndian.Uint32(top)), uint64(binary.LittleEndian.Uint32(bottom))
			binary.BigEndian.PutUint32(out, average(x|x<<32, y|y<<32))
		}
	}
}

// Each input packs two BGRX pixels. Separate red/blue and green into
// 16-bit lanes so additions and rounding never carry into adjacent colors.
func average(a, b uint64) uint32 {
	const rb = 0x00ff00ff00ff00ff
	const g = 0x0000ff000000ff00
	x := (a & rb) + (b & rb)
	y := (a & g) + (b & g)
	redBlue := (uint32(x) + uint32(x>>32) + 0x20002) >> 2 & 0xff00ff
	green := (uint32(y) + uint32(y>>32) + 0x200) >> 2 & 0x00ff00
	return (redBlue|green)<<8 | 255
}
