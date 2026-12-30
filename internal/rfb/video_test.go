package rfb_test

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestSetEncodingQuality(t *testing.T) {
	// Negotiate Type 17 so every SetEncodings must retain MonitorInfo too.
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	check(t, server.SetDeadline(time.Now().Add(5*time.Second)))
	p := testpeer.New(t, server)
	var c *rfb.Conn
	done := async(func() error {
		var err error
		c, err = rfb.NewConn(t.Context(), client, &rfb.Config{QueryEncodings: true})
		return err
	})
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{2, 17, 1})
	p.Want([]byte{17})
	p.Send([]byte{255, 255, 255, 255, 1, 1})
	p.Want([]byte{1})
	p.Send(make([]byte, 4))
	p.Want([]byte{1})
	p.Send(append([]byte{0, 3, 0, 3}, make([]byte, 20)...))
	p.ReadN(20) // SetPixelFormat only at startup.
	wantEncodings := func(query bool, hints ...int32) {
		t.Helper()
		p.Want([]byte{2, 0})
		got := make([]int32, binary.BigEndian.Uint16(p.ReadN(2)))
		check(t, binary.Read(p, binary.BigEndian, got))
		base := []int32{7, 16, 6, 5, 1, 2, 0, -239, -223, -308, -1063131698, -224, -312, -313}
		want := append(append(base, hints...), -32763)
		if query {
			want = append(want, -131070)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("SetEncodings %v, want %v", got, want)
		}
	}
	wantEncodings(true, -250)
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 3, 0, 3})
	check(t, <-done)
	lossless := rfb.EncodingQuality{Compression: 6, JPEG: -1}
	if got := c.FrameStats(); got != (rfb.FrameStats{Requested: lossless}) {
		t.Fatalf("unexpected initial stats %+v", got)
	}
	for _, tc := range []struct {
		q     rfb.EncodingQuality
		hints []int32
	}{
		{rfb.EncodingQuality{Compression: 0, JPEG: 9}, []int32{-256, -23}},
		{rfb.EncodingQuality{Compression: 9, JPEG: 0}, []int32{-247, -32}},
		{lossless, []int32{-250}},
	} {
		done = async(func() error { return c.SetEncodingQuality(tc.q) })
		wantEncodings(false, tc.hints...)
		check(t, <-done)
		if got := c.FrameStats(); got != (rfb.FrameStats{Requested: tc.q}) {
			t.Fatalf("request should not imply an observed encoding: %+v", got)
		}
	}
	check(t, p.Close())
	if err := c.SetEncodingQuality(rfb.EncodingQuality{}); err == nil || c.FrameStats().Requested != lossless {
		t.Fatalf("failed write changed requested quality: %v", err)
	}
}

func TestSetEncodingQualityInvalid(t *testing.T) {
	c, _ := openWire(t, 8, nil)
	initial := c.FrameStats()
	for _, q := range []rfb.EncodingQuality{{Compression: -1}, {Compression: 10}, {JPEG: -2}, {JPEG: 10}, {Fine: -1}, {Fine: 101}, {Chroma: "invalid"}, {JPEG: -1, Fine: 1}, {JPEG: -1, Chroma: "4:4:4"}, {Preferred: 255}} {
		if err := c.SetEncodingQuality(q); err == nil || c.FrameStats() != initial {
			t.Fatalf("accepted invalid quality %+v", q)
		}
	}
	files, _ := openWire(t, 8, &rfb.Config{NoFramebuffer: true, QueryEncodings: true})
	if err := files.SetEncodingQuality(rfb.EncodingQuality{}); err == nil {
		t.Fatal("file-only connection accepted video settings")
	}
}

func TestFrameStatsReadAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := openWire(t, 8, &rfb.Config{
			QueueUpdate: func(bool) {},
			JPEG: func(data []byte) (image.Image, error) {
				time.Sleep(4 * time.Millisecond)
				return jpeg.Decode(bytes.NewReader(data))
			},
		})
		var body bytes.Buffer
		full := image.Rect(0, 0, 3, 3)
		check(t, jpeg.Encode(&body, image.NewGray(full), nil))
		// Tight JPEG with every stream-reset flag set and a compact length.
		data := binary.AppendUvarint([]byte{0x9f}, uint64(body.Len()))
		first := update(rect(7, 0, 0, 3, 3, append(data, body.Bytes()...)...))
		// Tight covers the largest combined area despite Raw having the
		// largest single rectangle and JPEG dominating all prior pixels.
		second := update(
			rect(0, 0, 0, 3, 1, make([]byte, 12)...),
			rect(7, 0, 1, 2, 1, 0x80, 1, 2, 3),
			rect(7, 0, 2, 2, 1, 0x80, 1, 2, 3),
			rect(1, 2, 2, 1, 1, 0, 0, 0, 0),
		)
		layout := update(rect(-223, 0, 0, 3, 3))
		done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{full}, Lossy: full, LossyImages: full})
		synctest.Wait()
		time.Sleep(time.Second) // Idle before the message type is not a frame read.
		p.Send(first[:1])
		synctest.Wait()
		time.Sleep(11 * time.Millisecond)
		p.Send(first[1:17])
		synctest.Wait()
		time.Sleep(17 * time.Millisecond)
		p.Send(bytes.Join([][]byte{first[17:], {2}, layout, second, {2}}, nil))
		check(t, <-done)
		s := c.FrameStats()
		if s.Bytes != uint64(len(first)) || s.Receive != 28*time.Millisecond || s.Decode != 4*time.Millisecond {
			t.Fatalf("frame bytes or timing included idle time or later messages: %+v", s)
		}
		if primary, others := s.Encodings(); primary != "Tight JPEG" || len(others) != 0 || s.Requested.JPEG != -1 {
			t.Fatalf("actual vs requested: %q %v, %+v", primary, others, s.Requested)
		}
		check(t, <-receive(c, rfb.BellEvent{}, rfb.LayoutEvent{}))
		if c.FrameStats() != s {
			t.Fatal("non-pixel update changed frame stats")
		}
		check(t, <-receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{
			image.Rect(0, 0, 3, 1), image.Rect(0, 1, 2, 2), image.Rect(0, 2, 2, 3), image.Rect(2, 2, 3, 3),
		}, Lossy: image.Rect(2, 1, 3, 2), LossyImages: image.Rect(2, 1, 3, 2)}, rfb.BellEvent{}))
		s = c.FrameStats()
		if s.Bytes != uint64(len(first)+len(second)) || s.Receive != 0 || s.Decode != 0 {
			t.Fatalf("prefetched update: %+v", s)
		}
		if primary, others := s.Encodings(); primary != "Tight" || !slices.Equal(others, []string{"Raw", "CopyRect", "Tight JPEG"}) {
			t.Fatalf("mixed update: %q %v", primary, others)
		}
	})
}

func TestFrameStatsRejectPartialUpdate(t *testing.T) {
	c, p := openWire(t, 8, nil)
	compress := func(src ...byte) []byte {
		var buf bytes.Buffer
		z := zlib.NewWriter(&buf)
		_, err := z.Write(src)
		check(t, err)
		check(t, z.Close())
		return append(binary.BigEndian.AppendUint32(nil, uint32(buf.Len())), buf.Bytes()...)
	}
	done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{
		image.Rect(0, 0, 2, 2), image.Rect(2, 0, 3, 1), image.Rect(2, 1, 3, 2), image.Rect(0, 2, 1, 3),
	}})
	p.Send(update(
		rect(6, 0, 0, 2, 2, compress(make([]byte, 16)...)...),
		rect(16, 2, 0, 1, 1, compress(1, 2, 3, 4)...),
		rect(5, 2, 1, 1, 1, 2, 1, 2, 3, 0),
		rect(2, 0, 2, 1, 1, 0, 0, 0, 0, 1, 2, 3, 0),
	))
	p.Want(incremental(3, 3))
	check(t, <-done)
	before := c.FrameStats()
	if primary, others := before.Encodings(); primary != "Zlib" || !slices.Equal(others, []string{"RRE", "Hextile", "ZRLE"}) {
		t.Fatalf("mixed update: %q %v", primary, others)
	}
	done = async(func() error { _, err := c.Receive(); return err })
	p.Send(update(rect(0, 0, 0, 1, 1, 1, 2, 3, 0), rect(7, 1, 0, 1, 1, 0x90, 1, 0)))
	if err := <-done; !errors.Is(err, rfb.ErrProtocol) || c.FrameStats() != before {
		t.Fatalf("damaged update: err=%v stats=%+v, want %+v", err, c.FrameStats(), before)
	}
}
