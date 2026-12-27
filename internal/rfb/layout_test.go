package rfb_test

import (
	"encoding/binary"
	"errors"
	"image"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func extendedSize(reason, status, w, h uint16, screens ...rfb.Screen) []byte {
	data := []byte{byte(len(screens)), 0, 0, 0}
	for _, screen := range screens {
		data = binary.BigEndian.AppendUint32(data, screen.ID)
		r := screen.Rect
		for _, v := range []int{r.Min.X, r.Min.Y, r.Dx(), r.Dy()} {
			data = binary.BigEndian.AppendUint16(data, uint16(v))
		}
		data = binary.BigEndian.AppendUint32(data, screen.Flags)
	}
	return rect(-308, reason, status, w, h, data...)
}

func TestLayoutWithoutResize(t *testing.T) {
	c, p := openWire(t, 8, nil)
	done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{image.Rect(2, 2, 3, 3)}})
	p.Send(update(rect(0, 2, 2, 1, 1, 11, 22, 33, 0)))
	p.Want(incremental(3, 3))
	check(t, <-done)

	// IDs need not match screen order. Partially overlapping screens are legal.
	screens := []rfb.Screen{
		{ID: 0xf0000001, Rect: image.Rect(1, 1, 3, 3), Flags: 0x80000001},
		{ID: 0, Rect: image.Rect(0, 0, 2, 3)},
	}
	done = receive(c, rfb.LayoutEvent{Screens: screens, Reason: 2})
	p.Send(update(extendedSize(2, 0, 3, 3, screens...)))
	p.Want(incremental(3, 3))
	check(t, <-done)
	c.Frame(func(pix []byte, w, h int) {
		if pix[4*(w*h-1)] != 11 {
			t.Error("screen layout change discarded framebuffer")
		}
	})
	if err := c.SetSize(5, 6); !errors.Is(err, rfb.ErrResize) {
		t.Fatalf("multi-screen resize returned %v", err)
	}
}

func TestLayoutRejection(t *testing.T) {
	c, p := openWire(t, 8, nil)
	screen := rfb.Screen{ID: 9, Rect: image.Rect(0, 0, 3, 3), Flags: 1}
	var ev rfb.Event
	done := async(func() error {
		var err error
		ev, err = c.Receive()
		return err
	})
	p.Send(update(extendedSize(0, 0, 3, 3, screen)))
	p.Want(incremental(3, 3))
	check(t, <-done)
	layout, ok := ev.(rfb.LayoutEvent)
	if !ok || len(layout.Screens) != 1 {
		t.Fatalf("initial layout: %#v", ev)
	}
	layout.Screens[0].ID = 100 // event must not alias the connection
	for _, size := range []image.Point{{X: 0, Y: 1}, {X: 65536, Y: 1}, {X: 65535, Y: 65535}} {
		if err := c.SetSize(size.X, size.Y); !errors.Is(err, rfb.ErrResize) {
			t.Fatalf("invalid resize %v returned %v", size, err)
		}
	}
	for _, status := range []uint16{1, 4, 99} {
		done = async(func() error { return c.SetSize(5, 6) })
		p.Want([]byte{251, 0, 0, 5, 0, 6, 1, 0, 0, 0, 0, 9, 0, 0, 0, 0, 0, 5, 0, 6, 0, 0, 0, 1})
		check(t, <-done)
		// On failure the dimensions and all screen records are undefined.
		done = receive(c, rfb.LayoutEvent{Screens: []rfb.Screen{screen}, Reason: 1, Status: int(status)}, rfb.BellEvent{})
		p.Send(update(extendedSize(1, status, 0, 0, rfb.Screen{}, rfb.Screen{})))
		p.Want(incremental(3, 3))
		p.Send([]byte{2})
		check(t, <-done)
	}
}

func TestInvalidateLayout(t *testing.T) {
	screen := rfb.Screen{ID: 9, Rect: image.Rect(0, 0, 3, 3)}
	for name, change := range map[string][]byte{
		"legacy":       rect(-223, 0, 0, 3, 3),
		"no screens":   extendedSize(0, 0, 3, 3),
		"duplicate ID": extendedSize(0, 0, 3, 3, screen, screen),
		"empty":        extendedSize(0, 0, 3, 3, rfb.Screen{}, screen),
		"out of frame": extendedSize(0, 0, 3, 3, screen, rfb.Screen{ID: 8, Rect: image.Rect(2, 0, 4, 3)}),
	} {
		t.Run(name, func(t *testing.T) {
			c, p := openWire(t, 8, nil)
			done := receive(c, rfb.LayoutEvent{Screens: []rfb.Screen{screen}}, rfb.LayoutEvent{}, rfb.BellEvent{})
			p.Send(update(extendedSize(0, 0, 3, 3, screen), change))
			p.Want(incremental(3, 3))
			p.Send([]byte{2})
			check(t, <-done)
			if err := c.SetSize(5, 6); !errors.Is(err, rfb.ErrResize) {
				t.Fatalf("stale layout allowed resize: %v", err)
			}
		})
	}
}
