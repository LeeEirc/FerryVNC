package display

import (
	"bytes"
	"image"
	"image/draw"
	"testing"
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
		want := rgba(p, size.X, region, half)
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
	view := Viewport{Width: 1120, Height: 640, PixelRatio: 1}
	for _, tc := range []struct {
		name string
		rect image.Rectangle
	}{
		{"full", image.Rectangle{Max: size}},
		{"scroll", image.Rect(580, 412, 1450, 1010)},
		{"caret", image.Rect(32, 32, 34, 48)},
	} {
		b.Run(tc.name, func(b *testing.B) {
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
		got := rgba(p, 3, image.Rect(0, 0, 3, 2), true)
		if !bytes.Equal(got.Pix, []byte{128, 128, 128, 255, 255, 255, 255, 255}) {
			t.Fatal(got.Pix)
		}
	}
}

func TestFrozenPixels(t *testing.T) {
	b := []byte{11, 22, 33, 0}
	img := rgba(b, 1, image.Rect(0, 0, 1, 1), false)
	b[0] = 99
	if !bytes.Equal(img.Pix, []byte{33, 22, 11, 255}) {
		t.Fatal(img.Pix)
	}
}
