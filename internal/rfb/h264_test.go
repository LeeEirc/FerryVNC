package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

func TestSoftwareVideoPreference(t *testing.T) {
	var c, other Conn
	if c.SetSoftwareVideo(false) || !c.SetSoftwareVideo(true) || c.SetSoftwareVideo(true) ||
		other.SetSoftwareVideo(false) || !c.SetSoftwareVideo(false) {
		t.Fatal("expected independent, change-only notifications")
	}
	if !h264.Available() {
		return
	}
	s := &c.h264
	defer s.close()
	red, split, repeat := testpeer.H264Frames()
	var pixels pixelDecoder
	for i, src := range [][]byte{red, split, repeat} {
		c.SetSoftwareVideo(i == 1)
		s.payload = src
		dst, err := s.decode(image.Rect(0, 0, 32, 16), 0, &pixels)
		if err != nil || len(s.contexts) != 1 {
			t.Fatalf("lost the H.264 reference at frame %d: %v", i, err)
		}
		if i > 0 && dst[0] < 240 {
			t.Fatal("inter-predicted blue area missing")
		}
	}
}

func TestH264OptIn(t *testing.T) {
	for _, kasm := range []bool{false, true} {
		c := new(Conn)
		c.negotiated.KasmVNC = kasm
		list := func(codec video.Codec) []int32 {
			b := c.appendEncodings(nil, EncodingQuality{Compression: 6, JPEG: -1, Preferred: codec}, false)
			ids := make([]int32, binary.BigEndian.Uint16(b[2:]))
			if err := binary.Read(bytes.NewReader(b[4:]), binary.BigEndian, ids); err != nil {
				t.Fatal(err)
			}
			return ids
		}
		base := list(video.Default)
		if c.h264.advertised.Load() || slices.Contains(base, 50) || slices.Contains(base, 17) || slices.Contains(base, -1027) || slices.Contains(base, -131070) {
			t.Fatal("video advertised by default")
		}
		got := list(video.H264)
		want := base
		if kasm && h264.Available() {
			want = append(append([]int32{17}, base...), -1027)
		} else if h264.Available() {
			want = append([]int32{50}, base...)
		}
		if !slices.Equal(got, want) || c.h264.advertised.Load() != h264.Available() {
			t.Fatalf("kasm %t: got %v want %v", kasm, got, want)
		}
		if kasm && h264.Available() {
			if images := list(video.Tight); !slices.Equal(images, append(base, -1025)) {
				t.Fatalf("did not restore Kasm image mode: %v", images)
			}
		}
	}
}

func TestH264DesktopLimits(t *testing.T) {
	q := EncodingQuality{Compression: 6, JPEG: -1, Preferred: video.H264}
	for _, kasm := range []bool{false, true} {
		checkImages := func(c *Conn, restoring bool) {
			t.Helper()
			if c.PreferredEncoding(q) == video.H264 {
				t.Fatal("reported video on an oversized desktop")
			}
			b := c.appendEncodings(nil, q, false)
			ids := make([]int32, binary.BigEndian.Uint16(b[2:]))
			if err := binary.Read(bytes.NewReader(b[4:]), binary.BigEndian, ids); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(ids, 50) || slices.Contains(ids, 17) || slices.Contains(ids, -1027) ||
				slices.Contains(ids, -1025) != (kasm && restoring) {
				t.Fatalf("incorrect fallback encodings for Kasm=%t: %v", kasm, ids)
			}
		}
		// Never announce AVC on an 8K canvas, even if manually selected.
		// Avoid allocating a full framebuffer just to inspect the request.
		large := &Conn{width: 7680, height: 4320, negotiated: Negotiation{KasmVNC: kasm}}
		checkImages(large, false)
		if large.h264.advertised.Load() || large.H264Disabled() {
			t.Fatal("oversized startup advertised or permanently disabled video")
		}
		// Without a prior video request a smaller layout can still opt in.
		c := large
		if err := c.resize(8193, 2, nil); err != nil || c.PreferredEncoding(q) == video.H264 {
			t.Fatal("ignored width limit", err)
		}
		if err := c.resize(2, 2, nil); err != nil || c.H264Disabled() {
			t.Fatal("disabled an unused codec", err)
		}
		c.appendEncodings(nil, q, false)
		if !h264.Available() {
			continue
		}
		if !c.h264.advertised.Load() {
			t.Fatal("expected video on the smaller desktop")
		}
		if err := c.resize(2, 8193, nil); err != nil || !c.H264Disabled() {
			t.Fatal("did not disable video after resize", err)
		}
		checkImages(c, true)
		if err := c.resize(2, 2, nil); err != nil {
			t.Fatal(err)
		}
		checkImages(c, true) // stale controller or manual selection
	}
}

func TestH264ContextBudget(t *testing.T) {
	// The server resized from 3840 to 4096 and resets only the new
	// rectangle. Both frames fit individually but exceed the total limit.
	old := image.Rect(0, 0, 3840, 2160)
	next := image.Rect(0, 0, 4096, 2160)
	d := &failingAVC{}
	c := &Conn{width: next.Dx(), height: next.Dy()}
	c.h264.advertised.Store(true)
	c.h264.contexts = []h264Context{{rect: old, decoder: d}}
	c.h264.area = old.Dx() * old.Dy()
	var refreshes int
	c.queueUpdate = func(full bool) {
		if full {
			refreshes++
		}
	}
	frame := []byte{0, 0, 0, 1, 0, 0, 0, 0, 16, 0, 8, 112, 0, 0, 0, 50, 0, 0, 0, 2, 0, 0, 0, 1, 11, 22}
	c.r = bufio.NewReader(bytes.NewReader(append(frame, 2))) // Bell
	if ev, err := c.Receive(); err != nil || ev != (BellEvent{}) {
		t.Fatal("lost stream framing after context budget exhaustion", ev, err)
	}
	if !d.closed || !c.H264Disabled() || c.h264.area != 0 || refreshes != 1 || cap(c.decoder.pixels) != 0 {
		t.Fatalf("failed to release the old decoder before pixel allocation: refreshes=%d", refreshes)
	}
	// In-flight rectangles still have to fit the desktop and be complete.
	c.width = 8193
	binary.BigEndian.PutUint16(frame[8:], 8193)
	c.r = bufio.NewReader(bytes.NewReader(frame[:len(frame)-1]))
	if _, err := c.Receive(); !errors.Is(err, io.EOF) {
		t.Fatal("accepted a truncated in-flight payload", err)
	}
	binary.BigEndian.PutUint16(frame[8:], 8194)
	c.r = bufio.NewReader(bytes.NewReader(frame))
	if _, err := c.Receive(); !errors.Is(err, ErrProtocol) {
		t.Fatal("accepted video outside the framebuffer", err)
	}
}

func TestKasmH264Support(t *testing.T) {
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	c := &Conn{negotiated: Negotiation{KasmVNC: true}, queueUpdate: func(bool) {}}
	defer c.h264.close()
	c.h264.advertised.Store(true)
	if err := c.resize(2, 2, nil); err != nil {
		t.Fatal(err)
	}
	red, _, _ := testpeer.H264Frames()
	header := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 17}
	packet := append(header, 0, 0, 2) // skipped frame, then Bell
	packet = append(packet, header...)
	packet = append(packet, 0, 0x10, 0, 1, byte(len(red)))
	c.input.Reader = bytes.NewReader(append(packet, red...))
	c.r = bufio.NewReader(&c.input)
	if event, err := c.Receive(); err != nil || event != (BellEvent{}) {
		t.Fatal(event, err)
	}
	if ok, known := c.H264Support(); ok || known {
		t.Fatal("a Kasm skip is not an AVC frame")
	}
	if _, err := c.Receive(); err != nil {
		t.Fatal(err)
	}
	if ok, known := c.H264Support(); !ok || !known || c.UpdatesStarted() != 1 {
		t.Fatalf("Kasm AVC support = %t, %t after %d updates", ok, known, c.UpdatesStarted())
	}
}

type failingAVC struct {
	err    error
	closed bool
}

func (d *failingAVC) Decode(_, dst []byte) error { dst[0] = 255; return d.err }
func (d *failingAVC) Close()                     { d.closed = true }

func TestKasmDecoderFallback(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	p := testpeer.New(t, server)
	p.SetDeadline(time.Now().Add(5 * time.Second))
	c := &Conn{nc: client, negotiated: Negotiation{KasmVNC: true}}
	if err := c.resize(2, 2, nil); err != nil {
		t.Fatal(err)
	}
	c.video.stats.Requested = EncodingQuality{Compression: 6, JPEG: -1, Preferred: video.H264}
	c.h264.advertised.Store(true)
	d := &failingAVC{err: h264.ErrUnavailable}
	c.h264.contexts = []h264Context{{rect: image.Rect(0, 0, 2, 2), screen: 1, decoder: d}}
	avc := []byte{0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 17, 0, 0x10, 0, 1, 1, 42}
	copyRect := []byte{0, 1, 0, 1, 0, 1, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0}
	// A copy in the same update depends on missing pixels. A second
	// video update was already queued before the image mode request.
	wire := append([]byte{0, 0, 0, 2}, avc...)
	wire = append(wire, copyRect...)
	wire = append(wire, 0, 0, 0, 1)
	wire = append(wire, avc...)
	c.r = bufio.NewReader(bytes.NewReader(append(wire, 2)))
	done := make(chan error, 1)
	go func() {
		ev, err := c.Receive()
		if err == nil && ev != (BellEvent{}) {
			err = errors.New("unexpected damage after decoder failure")
		}
		done <- err
	}()
	p.Want([]byte{2, 0})
	ids := make([]int32, binary.BigEndian.Uint16(p.ReadN(2)))
	if err := binary.Read(p, binary.BigEndian, ids); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ids, -1025) || slices.Contains(ids, 17) || slices.Contains(ids, -1027) || slices.Contains(ids, 50) {
		t.Fatal("did not restore Kasm image mode", ids)
	}
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	if err := <-done; err != nil || !d.closed || !c.H264Disabled() || c.frame[0] != 0 || c.FrameStats().Updates != 0 {
		t.Fatal("expected a single recovery with no partial pixels", err)
	}
	// In-flight packets still need a valid header and all payload bytes.
	c.r = bufio.NewReader(bytes.NewReader(append([]byte{0, 0, 0, 1}, avc[:len(avc)-1]...)))
	if _, err := c.Receive(); !errors.Is(err, io.EOF) {
		t.Fatal("accepted truncated in-flight video", err)
	}
}

func TestAVCFailureRequiresCompletePayloadAndLocalError(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		err  error
		want error
	}{
		{"truncated", []byte{1}, h264.ErrUnavailable, io.ErrUnexpectedEOF},
		{"malformed", []byte{1, 2}, errors.New("invalid picture"), ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Conn
			defer c.h264.close()
			r := image.Rect(0, 0, 2, 2)
			c.h264.contexts = []h264Context{{rect: r, decoder: &failingAVC{err: tc.err}}}
			c.r = bufio.NewReader(bytes.NewReader(tc.data))
			if err := c.readH264(r, 2, 0); !errors.Is(err, tc.want) || c.H264Disabled() {
				t.Fatal("expected fatal error", err)
			}
		})
	}
}

func TestKasmH264Header(t *testing.T) {
	for _, tc := range []struct {
		name         string
		header       []byte
		size, screen int
		invalid      bool
	}{
		{"skip", []byte{3, 0}, 0, 0, false},
		{"key", []byte{0, 0x10, 0, 1, 0xff, 1}, 255, 1, false},
		{"predictive", []byte{255, 0x10, 1, 0, 0x80, 0x80, 1}, 16384, 256, false},
		{"unknown", []byte{1, 0x20}, 0, 0, true},
		{"truncated", []byte{1, 0x10, 0}, 0, 0, true},
		{"bad flag", []byte{1, 0x10, 0, 2, 5}, 0, 0, true},
		{"empty", []byte{1, 0x10, 0, 1, 0}, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s h264Stream
			r := bufio.NewReader(bytes.NewReader(tc.header))
			if _, _, err := s.kasmHeader(r); err == nil {
				t.Fatal("accepted unadvertised Kasm video")
			}
			s.advertised.Store(true)
			size, screen, err := s.kasmHeader(r)
			if (err != nil) != tc.invalid || !tc.invalid && (size != tc.size || screen != tc.screen || r.Buffered() != 0) {
				t.Fatalf("length %d, screen %d, error %v", size, screen, err)
			}
		})
	}
}

func TestKasmH264MovingScreens(t *testing.T) {
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	var s h264Stream
	defer s.close()
	red, split, _ := testpeer.H264Frames()
	s.payload = red
	for _, id := range []int{1, 2} {
		if _, err := s.decode(image.Rect(0, 0, 2, 2), id, &pixelDecoder{}); err != nil {
			t.Fatal(err)
		}
	}
	s.payload = split
	if _, err := s.decode(image.Rect(0, 2, 2, 4), 1, &pixelDecoder{}); err != nil {
		t.Fatal(err)
	}
	s.payload = red
	if _, err := s.decode(image.Rect(0, 2, 4, 5), 1, &pixelDecoder{}); err != nil {
		t.Fatal(err)
	}
	if len(s.contexts) != 2 || s.area != 16 {
		t.Fatal("moving or resizing a Kasm screen leaked its decoder")
	}
}

func TestH264ContextLifetime(t *testing.T) {
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	var s h264Stream
	s.advertised.Store(true)
	defer s.close()
	red, split, _ := testpeer.H264Frames()
	area := func(i int) image.Rectangle { return image.Rect(i, 0, i+2, 2) }
	decode := func(i int, src []byte) {
		t.Helper()
		s.payload = src
		if _, err := s.decode(area(i), 0, &pixelDecoder{}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 64 {
		decode(i, red)
	}
	decode(0, split)
	decode(64, red)
	if len(s.contexts) != 64 || s.contexts[0].rect != area(2) || s.contexts[62].rect != area(0) || s.area != 64*4 {
		t.Fatal("expected LRU eviction of rectangle 1")
	}
	reset := func(i int, flags byte) {
		t.Helper()
		_, err := s.header(bytes.NewReader([]byte{0, 0, 0, 0, 0, 0, 0, flags}), area(i))
		if err != nil {
			t.Fatal(err)
		}
	}
	reset(0, 1)
	if len(s.contexts) != 63 || s.area != 63*4 {
		t.Fatal("context reset did not remove exactly one rectangle")
	}
	decode(2, split)
	reset(2, 2)
	if len(s.contexts) != 0 || s.area != 0 {
		t.Fatal("reset all kept native decoders")
	}
	decode(0, red)
	s.close()
	if _, err := s.decode(area(0), 0, &pixelDecoder{}); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
