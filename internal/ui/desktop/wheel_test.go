package desktop

import (
	"bytes"
	"image"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/nsgo-dev/nsgo/core"
)

func TestTouchpadAxes(t *testing.T) {
	var masks []byte
	c := controls{
		focused: true, buttons: 1,
		geometry: func() display.Geometry { return (display.Viewport{Width: 10, Height: 10}).Fit(image.Pt(10, 10)) },
		pointer:  func(_, _ int, mask byte) { masks = append(masks, mask) },
	}
	scroll := func(x, y core.Points, phase core.GesturePhase) {
		c.wheel(core.WheelEvent{Touchpad: true, Delta: core.Point{X: x, Y: y}, Phase: phase})
	}
	scroll(39, 26, core.GestureBegan)
	scroll(-2, 14, core.GestureChanged) // X reverses, Y completes a step.
	scroll(-78, -40, core.GestureChanged)
	scroll(40, 0, core.GestureEnded)
	if !bytes.Equal(masks, []byte{9, 1, 17, 1, 65, 1, 65, 1, 33, 1}) {
		t.Fatal("diagonal or reversed drag scroll", masks)
	}
	c.release()
	masks = nil
	c.focused = true
	scroll(39, 0, core.GestureBegan)
	scroll(1, 0, core.GestureBegan)
	scroll(0, 0, core.GestureEnded)
	scroll(39, 0, core.GestureChanged)
	scroll(40, 0, core.GestureCancelled)
	scroll(1, 0, core.GestureChanged)
	c.release()
	c.focused = true
	scroll(39, 0, core.GestureChanged)
	if len(masks) != 0 {
		t.Fatal("carried horizontal movement across gestures or focus changes", masks)
	}
	scroll(-4000, 0, core.GestureChanged)
	if !bytes.Equal(masks, bytes.Repeat([]byte{64, 0}, 4)) {
		t.Fatal("unexpected horizontal scroll burst", masks)
	}
}
