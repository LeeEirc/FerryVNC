package session

import (
	"image"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
)

func TestVideoRegionPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{ViewOnly: true}, 8, false, nil)
		left, right := image.Rect(0, 0, 1, 2), image.Rect(1, 0, 2, 2)
		s.SetVideoRegion(right) // Geometry is not yet confirmed.
		p.layout(s, 0, 2, 2)
		s.SetVideoRegion(right)
		refresh := []byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2}
		p.Want(refresh)
		s.SetVideoRegion(right)
		pixel := videoPixel()
		pixel[5] = 1
		p.Send(pixel)
		p.Want([]byte{3, 1, 0, 1, 0, 0, 0, 1, 0, 2})

		s.SetFrameInterval(time.Second)
		p.Send(pixel)
		synctest.Wait()
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- s.Refresh() }()
		p.Want(refresh)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		s.SetVideoRegion(left) // Screen ID 0 is valid.
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 2})
		s.SetVideoRegion(image.Rectangle{}) // Hidden pixels need a new base.
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		if time.Since(start) != 0 {
			t.Fatal("manual refresh or monitor switch waited behind frame pacing")
		}
		p.Send(pixel)
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		if time.Since(start) != time.Second {
			t.Fatal("pull interval was not restored")
		}
	})
}

func TestVideoRegionContinuousLayout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		p.layout(s, 0, 2, 2)
		p.Send([]byte{150})
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		s.SetVideoRegion(s.Screens()[1].Rect)
		p.Want([]byte{150, 1, 0, 1, 0, 0, 0, 1, 0, 2})
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2})

		// The selected screen moves, then grows, then disappears. Follow
		// its ID even if the UI has not processed the layout change yet.
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 255, 255, 254, 204, 2, 0, 0, 0,
			0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 2, 0, 0, 0, 0,
			0, 0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 2, 0, 0, 0, 0})
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 1, 0, 2})
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 2})
		s.SetVideoRegion(image.Rect(0, 0, 1, 2))
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 255, 255, 254, 204, 2, 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 0,
			0, 0, 0, 1, 0, 2, 0, 0, 0, 2, 0, 2, 0, 0, 0, 0})
		p.Want([]byte{150, 1, 0, 2, 0, 0, 0, 2, 0, 2})
		p.Want([]byte{3, 0, 0, 2, 0, 0, 0, 2, 0, 2})
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 255, 255, 254, 204, 1, 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 4, 0, 2, 0, 0, 0, 0})
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 4, 0, 2})
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 2})
		if st := s.VideoStatus(); !st.Region.Empty() || st.RegionFallback || !st.Continuous {
			t.Fatalf("unexpected state after removal: %+v", st)
		}
	})
}

func TestVideoRegionCopyRect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		p.layout(s, 0, 2, 2)
		s.SetVideoRegion(s.Screens()[1].Rect)
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2})
		right := videoPixel()
		right[5] = 1
		p.Send(right)
		pull := []byte{3, 1, 0, 1, 0, 0, 0, 1, 0, 2}
		p.Want(pull)
		scroll := []byte{0, 0, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 0, 0, 1, 0, 1, 0, 0}
		p.Send(scroll)
		p.Want(pull)
		synctest.Wait()
		s.TakeDamage()
		// The first copy references the hidden screen. The second uses its
		// destination, even if the writer has already restored the desktop.
		scroll[3], scroll[17] = 2, 0
		p.Send(scroll)
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		p.Send([]byte{0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 1, 0, 1})
		synctest.Wait()
		if st := s.VideoStatus(); !st.RegionFallback || !st.Region.Empty() || len(s.TakeDamage()) != 0 {
			t.Fatalf("unsafe copy was published or did not restore the desktop: %+v", st)
		}
		s.Frame(func(data []byte, _, _ int) {
			if data[12] != 11 {
				t.Errorf("CopyRect copied stale pixels: %v", data)
			}
		})
		s.SetVideoRegion(s.Screens()[1].Rect)
		p.Send(right)
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	})
}

func TestVideoRegionIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		p.SetDeadline(time.Now().Add(3 * regionRefreshTimeout))
		p.layout(s, 0, 2, 2)
		s.SetVideoRegion(s.Screens()[1].Rect)
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2})
		p.Send([]byte{150})
		p.Want([]byte{150, 1, 0, 1, 0, 0, 0, 1, 0, 2})
		p.Send(videoPixel()) // Only the other screen is being pushed.
		time.Sleep(regionRefreshTimeout)
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		if st := s.VideoStatus(); !st.RegionFallback || !st.Continuous {
			t.Fatalf("region timeout disabled healthy extensions: %+v", st)
		}
		s.Close()

		// Reconnecting starts with a clean slate. A peer that delivers
		// visible pixels and then stays idle must not trigger the timeout.
		s, p = modernSession(t, Options{}, 8, false, nil)
		p.SetDeadline(time.Now().Add(3 * regionRefreshTimeout))
		p.layout(s, 0, 2, 2)
		s.SetVideoRegion(s.Screens()[0].Rect)
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 2})
		p.Send(videoPixel())
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 1, 0, 2})
		time.Sleep(2 * regionRefreshTimeout)
		synctest.Wait()
		if st := s.VideoStatus(); st.RegionFallback || st.Region.Empty() {
			t.Fatalf("healthy region unexpectedly disabled: %+v", st)
		}
	})
}

func TestVideoRegionLosslessRepair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		p.layout(s, 0, 2, 2)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		s.SetVideoRegion(s.Screens()[1].Rect)
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2})
		p.Send([]byte{150})
		p.Want([]byte{150, 1, 0, 1, 0, 0, 0, 1, 0, 2})
		left, right := videoJPEG(t), videoJPEG(t)
		left[3], left[5] = 2, 0
		p.Send(append(left, right[4:]...))
		synctest.Wait()
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 1}) // Only the visible JPEG.
		raw := videoPixel()
		raw[5] = 1
		p.Send(raw)
		synctest.Wait()
		p.Send([]byte{150}) // Unsolicited stop resumes pulling the same region.
		p.Want([]byte{3, 1, 0, 1, 0, 0, 0, 1, 0, 2})
	})
}
