package rfb

import "image"

// Only the reader updates the region. Keep disjoint patches separate so
// that a lossless overwrite of one patch can shrink the eventual request.
// Limit work on fragmented desktops by conservatively merging to a box.
const maxLossyRects = 64

type lossyRegion []image.Rectangle

func (d lossyRegion) bounds() (r image.Rectangle) {
	for _, p := range d {
		r = r.Union(p)
	}
	return r
}

func (d *lossyRegion) add(r image.Rectangle) {
	if r.Empty() {
		return
	}
	// Most JPEG runs fill the desktop one horizontal band at a time.
	// Merge only when the union is a rectangle with no gaps.
	area := func(p image.Rectangle) int { return p.Dx() * p.Dy() }
	for i := len(*d) - 1; i >= 0; i-- {
		p := (*d)[i]
		if r.In(p) {
			return
		}
		box := r.Union(p)
		if area(box) == area(r)+area(p)-area(r.Intersect(p)) {
			r = box
			d.remove(i)
		}
	}
	if len(*d) == maxLossyRects {
		r = r.Union(d.bounds())
		*d = (*d)[:0]
	}
	*d = append(*d, r)
}

func (d *lossyRegion) remove(i int) {
	last := len(*d) - 1
	(*d)[i] = (*d)[last]
	*d = (*d)[:last]
}

func (d *lossyRegion) erase(r image.Rectangle) {
	for i := len(*d) - 1; i >= 0; i-- {
		p := (*d)[i]
		cut := p.Intersect(r)
		if cut.Empty() {
			continue
		}
		d.remove(i)
		for _, part := range [...]image.Rectangle{
			image.Rect(p.Min.X, p.Min.Y, p.Max.X, cut.Min.Y),
			image.Rect(p.Min.X, cut.Max.Y, p.Max.X, p.Max.Y),
			image.Rect(p.Min.X, cut.Min.Y, cut.Min.X, cut.Max.Y),
			image.Rect(cut.Max.X, cut.Min.Y, p.Max.X, cut.Max.Y),
		} {
			if !part.Empty() {
				*d = append(*d, part)
			}
		}
		if len(*d) > maxLossyRects {
			*d = append((*d)[:0], d.bounds())
			return
		}
	}
}

func (d *lossyRegion) copyRect(dst image.Rectangle, from image.Point) {
	// Capture the source before the destination overwrites it on scroll.
	delta := from.Sub(dst.Min)
	src := dst.Add(delta)
	var copied image.Rectangle
	for _, p := range *d {
		copied = copied.Union(p.Intersect(src))
	}
	d.erase(dst)
	d.add(copied.Sub(delta))
}
