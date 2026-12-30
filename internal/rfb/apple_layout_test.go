package rfb

import (
	"image"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/apple/control"
)

func TestAppleLayoutAndFrames(t *testing.T) {
	a := &appleDesktop{changed: make(chan struct{}, 1)}
	c := &Conn{apple: a}
	frame := func(w, h int) {
		c.display.Lock()
		defer c.display.Unlock()
		c.width, c.height = w, h
		c.updateAppleLayout()
	}
	publish := func(w, h int, first, second image.Rectangle) {
		t.Helper()
		if err := c.appleLayout(w, h, []control.Screen{{ID: 1, Rect: first}, {ID: 2, Rect: second}}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(first image.Rectangle, changed bool) {
		t.Helper()
		if r := c.ScreenRegion(1); r != first {
			t.Fatalf("screen 1 = %v, want %v", r, first)
		}
		select {
		case <-a.changed:
			if !changed {
				t.Fatal("unexpected layout change")
			}
		default:
			if changed {
				t.Fatal("missing layout change")
			}
		}
	}
	left, right := image.Rect(0, 0, 90, 50), image.Rect(90, 0, 150, 50)
	publish(150, 50, left, right)
	check(image.Rectangle{}, false)
	frame(150, 50)
	check(left, true)
	publish(150, 50, right, left)
	check(right, true)
	publish(150, 50, right, left)
	check(right, false)
	top, bottom := image.Rect(0, 0, 90, 50), image.Rect(0, 50, 90, 120)
	publish(90, 120, top, bottom)
	check(right, false)
	frame(90, 120)
	check(top, true)
	// A new frame arriving first must not use obsolete coordinates.
	frame(150, 50)
	check(image.Rectangle{}, true)
	publish(150, 50, left, right)
	check(left, true)
	if err := c.appleLayout(150, 50, []control.Screen{{ID: 1, Rect: image.Rect(0, 0, 150, 50)}}); err != nil {
		t.Fatal(err)
	}
	check(image.Rectangle{}, true)
}
