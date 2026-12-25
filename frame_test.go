package main

import (
	"bytes"
	"image"
	"image/draw"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestTilePixels(t *testing.T) {
	// Odd edges, a non-zero source offset and a change across both seams.
	size := image.Pt(tileEdge+3, tileEdge+1)
	p := make([]byte, size.X*size.Y*4)
	for i := range p {
		p[i] = byte(i*57 + i/31)
	}
	for _, ratio := range []float32{1, 2} {
		v := renderView{area: core.Size{Width: 180, Height: 180}, ratio: ratio}
		f := (*screenFrame)(nil).update(p, size, v, nil)
		half := ratio == 1
		want := rgba(p, size.X, image.Rectangle{Max: size}, half)
		got := image.NewRGBA(want.Bounds())
		for i, r := range tileRects(size) {
			at := r.Min
			if half {
				at = at.Div(2)
			}
			tile := f.tiles[i]
			draw.Draw(got, tile.Bounds().Add(at), tile, image.Point{}, draw.Src)
		}
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("mismatch at ratio %g", ratio)
		}
	}
}

func TestTileUpdates(t *testing.T) {
	size := image.Pt(3840, 2160)
	p := make([]byte, size.X*size.Y*4)
	v := renderView{area: core.Size{Width: 1120, Height: 640}, ratio: 1}
	a := (*screenFrame)(nil).update(p, size, v, nil)
	if !a.half || a.update(p, size, v, nil) != a {
		t.Fatal("unexpected resampling or idle redraw")
	}
	p[2] = 252
	b := a.update(p, size, v, []image.Rectangle{image.Rect(0, 0, 1, 1)})
	if b.tiles[0].Pix[0] != 63 || a.tiles[0].Pix[0] != 0 {
		t.Fatal("wrong pixel or mutated frozen frame")
	}
	for i := 1; i < len(a.tiles); i++ {
		if b.tiles[i] != a.tiles[i] {
			t.Fatalf("unchanged tile %d replaced", i)
		}
	}
	edge := image.Rect(tileEdge-1, tileEdge-1, tileEdge+1, tileEdge+1)
	c := b.update(p, size, v, []image.Rectangle{edge})
	for i, r := range tileRects(size) {
		if (c.tiles[i] != b.tiles[i]) != r.Overlaps(edge) {
			t.Fatal("seam update", r)
		}
	}

	v.original = true
	d := c.update(p, size, v, nil)
	last := len(d.tiles) - 1
	if d.half || d.tiles[0].Pix[0] != 252 || d.tiles[last] != nil {
		t.Fatal("original viewport")
	}
	p[len(p)-2] = 42
	if d.update(p, size, v, []image.Rectangle{image.Rectangle{Min: size.Sub(image.Pt(1, 1)), Max: size}}) != d {
		t.Fatal("offscreen damage should not be submitted")
	}
	v.offset = core.Point{X: 2720, Y: 1520}
	e := d.update(p, size, v, nil)
	tail := e.tiles[last].Pix
	if e.tiles[0] != nil || tail[len(tail)-4] != 42 {
		t.Fatal("missing latest pixels after scrolling")
	}
	small := e.update(p, image.Pt(1, 1), v, nil)
	if len(small.tiles) != 1 || small.tiles[0].Pix[0] != 252 {
		t.Fatal("stale tiles after resize")
	}
}

func BenchmarkFrame4K(b *testing.B) {
	size := image.Pt(3840, 2160)
	p := make([]byte, size.X*size.Y*4)
	view := renderView{area: core.Size{Width: 1120, Height: 640}, ratio: 1}
	for _, tc := range []struct {
		name string
		rect image.Rectangle
	}{
		{"full", image.Rectangle{Max: size}},
		{"scroll", image.Rect(580, 412, 1450, 1010)},
		{"caret", image.Rect(32, 32, 34, 48)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			frame := (*screenFrame)(nil).update(p, size, view, nil)
			b.ReportAllocs()
			for b.Loop() {
				frame = frame.update(p, size, view, []image.Rectangle{tc.rect})
			}
		})
	}
}
