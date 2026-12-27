package rfb_test

import (
	"errors"
	"image"
	"testing"
	"testing/synctest"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func TestRegionRequestBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := openWire(t, 8, &rfb.Config{QueueUpdate: func(bool) {}})
		area := image.Rect(257, 258, 516, 518)
		if err := c.SetContinuousRegion(true, area); !errors.Is(err, rfb.ErrUpdateUnsupported) {
			t.Fatal("enabled an unconfirmed extension", err)
		}
		done := receive(c, rfb.UpdateSupportEvent{}, rfb.ResizeEvent{Width: 600, Height: 600}, rfb.LayoutEvent{})
		p.Send(append([]byte{150}, update(rect(-223, 0, 0, 600, 600))...))
		check(t, <-done)
		done = async(func() error { return c.SetContinuousRegion(true, area) })
		p.Want([]byte{150, 1, 1, 1, 1, 2, 1, 3, 1, 4})
		check(t, <-done)
		done = async(func() error { return c.RequestRegion(area, true) })
		p.Want([]byte{3, 1, 1, 1, 1, 2, 1, 3, 1, 4})
		check(t, <-done)

		// The old region still overlaps the new desktop, but can no longer
		// serve as a valid subscription or lossless repair.
		done = receive(c, rfb.ResizeEvent{Width: 300, Height: 400}, rfb.LayoutEvent{})
		p.Send(update(rect(-223, 0, 0, 300, 400)))
		check(t, <-done)
		done = async(func() error { return c.SetContinuousRegion(true, area) })
		p.Want([]byte{150, 1, 0, 0, 0, 0, 1, 44, 1, 144})
		check(t, <-done)
		done = async(func() error { return c.RefreshRegion(area) })
		p.Want([]byte{3, 0, 0, 0, 0, 0, 1, 44, 1, 144})
		check(t, <-done)
	})
}
