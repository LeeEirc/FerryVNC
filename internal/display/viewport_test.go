package display

import (
	"image"
	"math"
	"testing"
)

func TestGeometry(t *testing.T) {
	for _, w := range []float32{1000, 640, 320} {
		g := (Viewport{Width: w, Height: 500}).Fit(image.Pt(1920, 1080))
		for _, x := range []int{0, 1919} {
			for _, y := range []int{0, 1079} {
				gotX, gotY, in := g.Locate(g.left+(float32(x)+.5)*g.Scale, g.top+(float32(y)+.5)*g.Scale)
				if !in || gotX != x || gotY != y {
					t.Fatal(gotX, gotY, in)
				}
			}
		}
		if _, _, ok := g.Locate(0, 0); ok {
			t.Fatal("letterbox")
		}
	}
}

func TestScreenGeometry(t *testing.T) {
	screen := image.Rect(1281, 101, 1921, 421)
	v := Viewport{Width: 320, Height: 320, Region: screen}
	g := v.Fit(image.Pt(2560, 1080))
	if g.Region != screen || g.Scale != .5 || g.CanvasWidth != 320 || g.CanvasHeight != 320 {
		t.Fatal("fit should use only the selected screen", g)
	}
	if x, y, w, h := g.TileBounds(image.Rectangle{Max: screen.Size()}); x != 0 || y != 80 || w != 320 || h != 160 {
		t.Fatal("screen placement", x, y, w, h)
	}
	if x, y, ok := g.Locate(0, 80); !ok || x != 1281 || y != 101 {
		t.Fatal("wrong screen origin", x, y, ok)
	}
	if x, y, ok := g.Locate(320, 240); ok || x != 1920 || y != 420 {
		t.Fatal("drag should clamp to selected screen", x, y, ok)
	}
	v.Original, v.ScrollX = true, 30
	g = v.Fit(image.Pt(2560, 1080))
	if x, y, ok := g.Locate(32, 1); !ok || x != 1313 || y != 102 || g.CanvasWidth != 640 {
		t.Fatal("scroll offset applied twice", x, y, ok)
	}
	if shrunk := v.Fit(image.Pt(1600, 900)); shrunk.Region != image.Rect(0, 0, 1600, 900) {
		t.Fatal("unavailable screen should fall back to entire desktop", shrunk.Region)
	}
}

func TestTileBoundsAtFractionalZoom(t *testing.T) {
	g := (Viewport{Width: 963, Height: 600, PixelRatio: 1.25}).Fit(image.Pt(3840, 2160))
	x, y, w, h := g.TileBounds(image.Rect(0, 0, tileEdge, tileEdge))
	nextX, nextY, _, _ := g.TileBounds(image.Rect(tileEdge, tileEdge, tileEdge*2, tileEdge*2))
	// Recombining the rounded float32 origin and extent can cost one ULP.
	if math.Abs(float64(x+w-nextX)) > .0001 || math.Abs(float64(y+h-nextY)) > .0001 {
		t.Fatal("tiles do not share an edge")
	}
	for _, edge := range []float32{x, y, nextX, nextY} {
		pixels := float64(edge * g.ratio)
		if math.Abs(math.Round(pixels)-pixels) > .0001 {
			t.Fatal("edge falls between physical pixels", pixels)
		}
	}
}

func TestOriginalCoordinates(t *testing.T) {
	v := Viewport{Width: 375, Height: 800, Original: true, ScrollX: 40, PixelRatio: 2}
	g := v.Fit(image.Pt(640, 480))
	if g.CanvasWidth != 640 || g.CanvasHeight != 800 {
		t.Fatal("only the wider dimension should scroll")
	}
	if x, y, ok := g.Locate(42, 160); !ok || x != 42 || y != 0 {
		t.Fatal("local canvas positions should not be scrolled twice", x, y, ok)
	}
	if x, y, ok := g.Locate(-1, 700); ok || x != 0 || y != 479 {
		t.Fatal("out-of-bounds drop should clamp", x, y, ok)
	}
}
