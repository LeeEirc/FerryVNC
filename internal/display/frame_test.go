package display

import (
	"bytes"
	"image"
	"image/draw"
	"testing"
	"time"
)

func TestTilePixels(t *testing.T) {
	// Odd edges and a non-zero screen offset across both seams.
	size := image.Pt(tileEdge+19, tileEdge+15)
	testTilePixels(t, size, image.Rectangle{Max: size})
	testTilePixels(t, size, image.Rect(0, 0, tileEdge+3, tileEdge+1).Add(image.Pt(5, 7)))
}

func testTilePixels(t *testing.T, size image.Point, region image.Rectangle) {
	t.Helper()
	p := make([]byte, size.X*size.Y*4)
	for i := range p {
		p[i] = byte(i*57 + i/31)
	}
	for _, ratio := range []float32{1, 2} {
		v := Viewport{Width: 180, Height: 180, PixelRatio: ratio, Region: region}
		f := (*Frame)(nil).Update(p, size, v, nil)
		half := ratio == 1
		want := referenceRGBA(p, size.X, region, half)
		got := image.NewRGBA(want.Bounds())
		for i, r := range TileRects(region.Size()) {
			at := r.Min
			if half {
				at = at.Div(2)
			}
			tile := f.Tiles[i]
			draw.Draw(got, tile.Bounds().Add(at), tile, image.Point{}, draw.Src)
		}
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("mismatch at ratio %g", ratio)
		}
	}
}

// Independent scalar conversion for checking packed color arithmetic.
func referenceRGBA(p []byte, width int, r image.Rectangle, half bool) *image.RGBA {
	step := 1
	if half {
		step = 2
	}
	out := image.NewRGBA(image.Rect(0, 0, (r.Dx()+step-1)/step, (r.Dy()+step-1)/step))
	dst := out.Pix
	for y := r.Min.Y; y < r.Max.Y; y += step {
		for x := r.Min.X; x < r.Max.X; x += step {
			for c := range 3 {
				total := 0
				for j := range step {
					for i := range step {
						at := min(y+j, r.Max.Y-1)*width + min(x+i, r.Max.X-1)
						total += int(p[4*at+2-c])
					}
				}
				dst[c] = byte((total + step*step/2) / (step * step))
			}
			dst[3] = 255
			dst = dst[4:]
		}
	}
	return out
}

func TestTilePatches(t *testing.T) {
	// Both monitor origin and dimensions are odd. Exercise single pixels,
	// seams, the last row/column and multiple writes inside one tile.
	region := image.Rect(5, 9, tileEdge+24, tileEdge+30)
	size := region.Max.Add(image.Pt(3, 7))
	for _, ratio := range []float32{1, 2} {
		p := make([]byte, size.X*size.Y*4)
		for i := range p {
			p[i] = byte(i*89 + i/17)
		}
		v := Viewport{Width: 180, Height: 180, PixelRatio: ratio, Region: region}
		before := (*Frame)(nil).Update(p, size, v, nil)
		original := bytes.Clone(p)
		seam := region.Min.Add(image.Pt(tileEdge, 7))
		changes := []image.Rectangle{
			image.Rect(-1, -1, 2, 3).Add(seam),
			image.Rect(0, 0, 1, 1).Add(region.Min.Add(image.Pt(5, tileEdge+7))),
			image.Rect(-1, -1, 0, 0).Add(region.Max),
			image.Rect(-3, -9, 0, -8).Add(region.Max),
		}
		for _, r := range changes {
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					p[4*(y*size.X+x)] ^= 255
				}
			}
		}
		after := before.Update(p, size, v, changes)
		for i, r := range TileRects(region.Size()) {
			tile := r.Add(region.Min)
			if !bytes.Equal(after.Tiles[i].Pix, referenceRGBA(p, size.X, tile, ratio == 1).Pix) {
				t.Fatalf("bad patch in tile %d at ratio %g", i, ratio)
			}
			if !bytes.Equal(before.Tiles[i].Pix, referenceRGBA(original, size.X, tile, ratio == 1).Pix) {
				t.Fatalf("mutated previous tile %d at ratio %g", i, ratio)
			}
		}
	}
}

func TestScreenSwitchAndDamage(t *testing.T) {
	left := image.Rect(0, 0, tileEdge+3, 17)
	right := left.Add(image.Pt(left.Dx(), 3))
	size := right.Max
	p := make([]byte, size.X*size.Y*4)
	setRed := func(x, y int, value byte) { p[(y*size.X+x)*4+2] = value }
	setRed(0, 0, 20)
	setRed(right.Min.X, right.Min.Y, 90)
	v := Viewport{Width: 640, Height: 480, PixelRatio: 1, Region: left}
	a := (*Frame)(nil).Update(p, size, v, nil)
	v.Region = right
	b := a.Update(p, size, v, nil)
	if b.Size != size || b.Region != right || len(b.Tiles) != 2 || b.Tiles[0].Pix[0] != 90 || a.Tiles[0].Pix[0] != 20 {
		t.Fatal("switching same-size screens should rebuild from the existing framebuffer")
	}
	if b.Update(p, size, v, []image.Rectangle{left}) != b {
		t.Fatal("damage on another screen should not cause a redraw")
	}
	x, y := right.Min.X+tileEdge, right.Min.Y
	setRed(x, y, 110)
	c := b.Update(p, size, v, []image.Rectangle{image.Rect(x, y, x+1, y+1)})
	if c.Tiles[0] != b.Tiles[0] || c.Tiles[1].Pix[0] != 110 || b.Tiles[1].Pix[0] != 0 {
		t.Fatal("global damage should replace only the affected tile")
	}
	v.Region = image.Rectangle{}
	full := c.Update(p, size, v, nil)
	if full.Region != (image.Rectangle{Max: size}) || full.Tiles[0].Pix[0] != 20 || len(full.Tiles) != 3 {
		t.Fatal("returning to the full desktop should restore all tiles")
	}
}

func TestScreenScroll(t *testing.T) {
	screen := image.Rect(1201, 50, 1201+4*tileEdge, 60)
	size := screen.Max
	p := make([]byte, size.X*size.Y*4)
	v := Viewport{Width: tileEdge, Height: 100, Original: true, Region: screen}
	a := (*Frame)(nil).Update(p, size, v, nil)
	if a.Tiles[0] == nil || a.Tiles[3] != nil {
		t.Fatal("initial tiles should be local to the selected screen")
	}
	p[len(p)-2] = 17
	v.ScrollX = 3 * tileEdge
	b := a.Update(p, size, v, nil)
	tail := b.Tiles[3].Pix
	if b.Tiles[0] != nil || tail[len(tail)-4] != 17 {
		t.Fatal("scrolling should reveal current pixels of the selected screen")
	}
}

func TestTileUpdates(t *testing.T) {
	size := image.Pt(3840, 2160)
	p := make([]byte, size.X*size.Y*4)
	v := Viewport{Width: 1120, Height: 640, PixelRatio: 1}
	a := (*Frame)(nil).Update(p, size, v, nil)
	if !a.half || a.Update(p, size, v, nil) != a {
		t.Fatal("unexpected resampling or idle redraw")
	}
	p[2] = 252
	b := a.Update(p, size, v, []image.Rectangle{image.Rect(0, 0, 1, 1)})
	if b.Tiles[0].Pix[0] != 63 || a.Tiles[0].Pix[0] != 0 {
		t.Fatal("wrong pixel or mutated frozen frame")
	}
	for i := 1; i < len(a.Tiles); i++ {
		if b.Tiles[i] != a.Tiles[i] {
			t.Fatalf("unchanged tile %d replaced", i)
		}
	}
	edge := image.Rect(tileEdge-1, tileEdge-1, tileEdge+1, tileEdge+1)
	c := b.Update(p, size, v, []image.Rectangle{edge})
	for i, r := range TileRects(size) {
		if (c.Tiles[i] != b.Tiles[i]) != r.Overlaps(edge) {
			t.Fatal("seam update", r)
		}
	}

	v.Original = true
	d := c.Update(p, size, v, nil)
	last := len(d.Tiles) - 1
	if d.half || d.Tiles[0].Pix[0] != 252 || d.Tiles[last] != nil {
		t.Fatal("original viewport")
	}
	p[len(p)-2] = 42
	if d.Update(p, size, v, []image.Rectangle{image.Rectangle{Min: size.Sub(image.Pt(1, 1)), Max: size}}) != d {
		t.Fatal("offscreen damage should not be submitted")
	}
	v.ScrollX, v.ScrollY = 2720, 1520
	e := d.Update(p, size, v, nil)
	tail := e.Tiles[last].Pix
	if e.Tiles[0] != nil || tail[len(tail)-4] != 42 {
		t.Fatal("missing latest pixels after scrolling")
	}
	small := e.Update(p, image.Pt(1, 1), v, nil)
	if len(small.Tiles) != 1 || small.Tiles[0].Pix[0] != 252 {
		t.Fatal("stale tiles after resize")
	}
}

func BenchmarkFrame4K(b *testing.B) {
	size := image.Pt(3840, 2160)
	p := make([]byte, size.X*size.Y*4)
	for _, tc := range []struct {
		name  string
		ratio float32
		rect  image.Rectangle
	}{
		{"full", 1, image.Rectangle{Max: size}},
		{"scroll", 1, image.Rect(580, 412, 1450, 1010)},
		{"caret", 1, image.Rect(32, 32, 34, 48)},
		{"full2x", 2, image.Rectangle{Max: size}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			view := Viewport{Width: 1120, Height: 640, PixelRatio: tc.ratio}
			frame := (*Frame)(nil).Update(p, size, view, nil)
			b.ReportAllocs()
			for b.Loop() {
				frame = frame.Update(p, size, view, []image.Rectangle{tc.rect})
			}
		})
	}
}

func TestSmallText(t *testing.T) {
	// A one-pixel black stroke on white must survive minification,
	// regardless of which source column contains the stroke.
	for _, column := range []int{0, 1} {
		p := bytes.Repeat([]byte{255, 255, 255, 0}, 6)
		clear(p[column*4 : column*4+4])
		clear(p[(column+3)*4 : (column+3)*4+4])
		got := (*Frame)(nil).Update(p, image.Pt(3, 2), Viewport{Width: 1, Height: 1, PixelRatio: 1}, nil).Tiles[0]
		if !bytes.Equal(got.Pix, []byte{128, 128, 128, 255, 255, 255, 255, 255}) {
			t.Fatal(got.Pix)
		}
	}
}

func TestFrozenPixels(t *testing.T) {
	b := []byte{11, 22, 33, 0}
	img := (*Frame)(nil).Update(b, image.Pt(1, 1), Viewport{Width: 1, Height: 1, PixelRatio: 1}, nil).Tiles[0]
	b[0] = 99
	if !bytes.Equal(img.Pix, []byte{33, 22, 11, 255}) {
		t.Fatal(img.Pix)
	}
}

type snapshotSource struct {
	size, actual image.Point
	buf          []byte
	reads        int
	held         time.Duration
}

func (s *snapshotSource) Size() (int, int) { return s.size.X, s.size.Y }
func (s *snapshotSource) Frame(f func([]byte, int, int)) {
	s.reads++
	start := time.Now()
	f(s.buf, s.actual.X, s.actual.Y)
	s.held += time.Since(start)
}

func TestSnapshotResizeAndReuse(t *testing.T) {
	v := Viewport{Width: 1200, Height: 900, PixelRatio: 2}
	size := image.Pt(2*tileEdge+1, tileEdge+3)
	source := &snapshotSource{size: image.Pt(17, 29), actual: size, buf: make([]byte, 4*size.X*size.Y)}
	source.buf[len(source.buf)-2] = 33
	first := (*Frame)(nil).Snapshot(source, v, nil)
	if first.Size != size || len(first.Tiles) != 6 || first.Tiles[5].Pix[8] != 33 || source.reads != 1 {
		t.Fatal("racing resize reused the stale dimensions")
	}
	source.size = size
	if first.Snapshot(source, v, nil) != first || source.reads != 1 {
		t.Fatal("borrowed pixels for an idle presentation")
	}
	source.buf[2] = 21
	patch := first.Snapshot(source, v, []image.Rectangle{image.Rect(0, 0, 1, 1)})
	if patch.Tiles[0].Pix[0] != 21 || first.Tiles[0].Pix[0] != 0 || patch.Tiles[5] != first.Tiles[5] || source.reads != 2 {
		t.Fatal("patch damaged the frozen snapshot or touched unrelated tiles")
	}
}

func BenchmarkSnapshot4K(b *testing.B) {
	size := image.Pt(3840, 2160)
	src := &snapshotSource{size: size, actual: size, buf: make([]byte, 4*size.X*size.Y)}
	v := Viewport{Width: 1120, Height: 640, PixelRatio: 2}
	for _, tc := range []struct {
		name string
		r    image.Rectangle
	}{
		{"retina", image.Rectangle{Max: size}},
		{"scroll", image.Rect(580, 412, 1450, 1010)},
		{"caret", image.Rect(32, 32, 34, 48)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			frame := (*Frame)(nil).Snapshot(src, v, nil)
			src.held = 0
			dirty := []image.Rectangle{tc.r}
			b.ReportAllocs()
			for b.Loop() {
				frame = frame.Snapshot(src, v, dirty)
			}
			b.ReportMetric(float64(src.held.Nanoseconds())/float64(b.N), "borrow-ns/op")
		})
	}
}

func TestFullRGBARowBoundaries(t *testing.T) {
	const width = 106
	p := make([]byte, 4*width*5)
	for i := range p {
		p[i] = byte(i*7 + i/13)
	}
	original := bytes.Clone(p)
	for w := 1; w <= 99; w++ {
		for offset := range 4 {
			r := image.Rect(offset, 1, w+offset, 4)
			stride := 4*w + 5
			dst := bytes.Repeat([]byte{0x5a}, 2+stride*r.Dy())
			want := bytes.Clone(dst)
			ref := referenceRGBA(p, width, r, false)
			for y := range r.Dy() {
				copy(want[1+y*stride:], ref.Pix[y*ref.Stride:(y+1)*ref.Stride])
			}
			fullRGBA(dst[1:], stride, p, width, r)
			if !bytes.Equal(want, dst) || !bytes.Equal(original, p) {
				t.Fatalf("incorrect conversion or touched row padding at width %d offset %d", w, offset)
			}
		}
	}
}
