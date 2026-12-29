package rfb_test

import (
	"encoding/binary"
	"errors"
	"image"
	"slices"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

func h264Rect(flags uint32, data []byte) []byte {
	h := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	h = binary.BigEndian.AppendUint32(h, flags)
	return rect(50, 0, 0, 2, 2, append(h, data...)...)
}

func TestOpenH264Wire(t *testing.T) {
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	q := rfb.EncodingQuality{Compression: 6, JPEG: -1, Preferred: video.H264}
	c, p := openWire(t, 8, &rfb.Config{InitialQuality: &q})
	red, split, repeat := testpeer.H264Frames()
	videoRect := image.Rect(0, 0, 2, 2)
	r := image.Rect(0, 0, 1, 1)
	copyTo := image.Rect(2, 2, 3, 3)
	// The first video frame is overwritten by Raw, then the next frame
	// is based on the unmodified reference, followed by a CopyRect.
	done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{videoRect, r, videoRect, copyTo}, Lossy: image.Rect(0, 0, 3, 3)})
	p.Send(update(h264Rect(1, red), rect(0, 0, 0, 1, 1, 1, 2, 3, 0), h264Rect(0x80000000, split), rect(1, 2, 2, 1, 1, 0, 0, 0, 0)))
	p.Want(incremental(3, 3))
	check(t, <-done)
	c.Frame(func(pix []byte, w, h int) {
		for _, i := range []int{0, 1, 3, 4, 8} {
			if pix[i*4] < 240 || pix[i*4+2] > 15 {
				t.Fatalf("missing blue at %d: %x", i, pix)
			}
		}
	})
	st := c.FrameStats()
	var areas video.Areas
	st.AddAreas(&areas)
	primary, others := st.Encodings()
	if st.Updates != 1 || primary != "H.264" || !slices.Contains(others, "Raw") || areas[video.H264] != 8 || areas[video.Raw] != 1 {
		t.Fatalf("wire video accounting %+v, %v", st, areas)
	}

	// A control packet consumes a request, but creates no pixel event.
	done = receive(c, rfb.BellEvent{})
	p.Send(update(h264Rect(2, nil)))
	p.Want(incremental(3, 3))
	p.Send([]byte{2})
	check(t, <-done)
	if c.UpdatesStarted() != 1 || c.FrameStats().Updates != 1 {
		t.Fatal("counted a reset as a picture")
	}

	done = receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{videoRect}, Lossy: image.Rect(0, 0, 3, 3)})
	p.Send(update(h264Rect(3, append(append(red, split...), repeat...))))
	p.Want(incremental(3, 3))
	check(t, <-done)
}

func TestOpenH264RejectsUnnegotiatedOrOversize(t *testing.T) {
	for _, tc := range []struct {
		name string
		q    *rfb.EncodingQuality
		wire []byte
	}{
		{"unsolicited", nil, rect(50, 0, 0, 1, 1)},
		{"oversized", &rfb.EncodingQuality{Compression: 6, JPEG: -1, Preferred: video.H264}, rect(50, 0, 0, 1, 1, 1, 0, 0, 1, 0, 0, 0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := openWire(t, 8, &rfb.Config{InitialQuality: tc.q})
			done := async(func() error { _, err := c.Receive(); return err })
			p.Send(update(tc.wire))
			if err := <-done; !errors.Is(err, rfb.ErrProtocol) {
				t.Fatalf("got %v", err)
			}
			if c.UpdatesStarted() != 0 {
				t.Fatal("counted an invalid rectangle")
			}
		})
	}
}
