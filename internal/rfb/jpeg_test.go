package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"net"
	"runtime"
	"testing"
	"testing/synctest"

	"github.com/LeeEirc/FerryVNC/internal/turbojpeg"
)

func grayJPEG(t *testing.T, w, h int, gray byte) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = gray
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func jpegUpdate(t *testing.T, c *Conn, rects ...[]byte) error {
	t.Helper()
	buf := binary.BigEndian.AppendUint16([]byte{0}, uint16(len(rects)))
	buf = append(buf, bytes.Join(rects, nil)...)
	c.input.Reader = bytes.NewReader(buf)
	c.r = bufio.NewReader(&c.input)
	c.queueUpdate = func(bool) {}
	return c.update()
}

func frameRect(code int32, x, y, w, h int, p ...byte) []byte {
	return append(binary.BigEndian.AppendUint32(pair(pair(nil, x, y), w, h), uint32(code)), p...)
}

func grayRect(t *testing.T, x, y, w, h int, gray byte) []byte {
	t.Helper()
	return frameRect(7, x, y, w, h, tightPacket([]byte{0x9f}, grayJPEG(t, w, h, gray))...)
}

func TestJPEGWireOrder(t *testing.T) {
	var c Conn
	defer c.batch.close()
	if err := c.resize(192, 96, nil); err != nil {
		t.Fatal(err)
	}
	// Resetting Tight dictionaries is required even for JPEG rectangles.
	c.decoder.tight[0].history = []byte{42}
	if err := jpegUpdate(t, &c,
		grayRect(t, 0, 0, 64, 64, 30), grayRect(t, 32, 0, 64, 64, 90),
		grayRect(t, 48, 0, 64, 64, 130), grayRect(t, 64, 0, 64, 64, 160),
		grayRect(t, 80, 0, 64, 64, 180),
		frameRect(1, 144, 0, 1, 1, 0, 80, 0, 0),
		grayRect(t, 0, 0, 64, 64, 20), frameRect(7, 0, 0, 1, 1, 0x80, 100, 100, 100),
		grayRect(t, 0, 16, 64, 64, 50), frameRect(-224, 0, 0, 0, 0),
	); err != nil {
		t.Fatal(err)
	}
	if len(c.decoder.tight[0].history) != 0 {
		t.Fatal("ignored JPEG reset flags")
	}
	for _, tc := range [][3]int{{0, 0, 100}, {1, 0, 20}, {64, 0, 160}, {80, 0, 180}, {144, 0, 180}, {191, 0, 0}, {0, 16, 50}} {
		i, v := 4*(tc[0]+tc[1]*192), byte(tc[2])
		if !bytes.Equal(c.frame[i:i+4], []byte{v, v, v, 0}) {
			t.Fatalf("out of order paint at %v: %v", tc, c.frame[i:i+4])
		}
	}
	expected := "Go"
	if dec, err := turbojpeg.New(); err == nil {
		expected = "TurboJPEG"
		dec.Close()
	}
	s := c.FrameStats()
	if s.JPEGDecoder != expected || s.JPEGWorkers != min(4, runtime.GOMAXPROCS(0)) || s.Updates != 1 || c.UpdatesStarted() != 1 {
		t.Fatalf("unexpected decoder stats: %+v", s)
	}
	first := &c.batch.jobs[0]
	if !first.tried || (first.decoder != nil) != (expected == "TurboJPEG") {
		t.Fatal("decoder not retained between updates")
	}
	handle := first.decoder
	// The resize is a barrier. A prior JPEG must not paint the new desktop.
	if err := jpegUpdate(t, &c, grayRect(t, 0, 0, 64, 64, 120), frameRect(-223, 0, 0, 12, 12),
		grayRect(t, 0, 0, 12, 12, 80), grayRect(t, 2, 0, 1, 1, 70)); err != nil {
		t.Fatal(err)
	}
	if len(c.frame) != 12*12*4 || c.frame[0] != 80 || c.frame[8] != 70 || c.frame[12] != 80 {
		t.Fatal("full-frame swap or resize corrupted pixels")
	}
	if first.decoder != handle || c.FrameStats().JPEGWorkers != 1 {
		t.Fatal("did not reuse lane zero for a serial update")
	}
}

func TestJPEGFailedBatch(t *testing.T) {
	var c Conn
	defer c.batch.close()
	if err := c.resize(256, 128, nil); err != nil {
		t.Fatal(err)
	}
	data := grayJPEG(t, 64, 64, 75)
	for _, bad := range [][]byte{
		frameRect(7, 0, 0, 64, 65, tightPacket([]byte{0x90}, data)...),
		frameRect(7, 0, 0, 64, 64, tightPacket([]byte{0x90}, data[:len(data)-8])...),
		frameRect(7, 0, 0, 64, 64, 0x90, 0xff),
	} {
		if err := jpegUpdate(t, &c, grayRect(t, 0, 0, 64, 64, 60), bad); err == nil {
			t.Fatal("accepted damaged update")
		}
		if c.FrameStats().Updates != 0 || c.batch.count != 0 || c.batch.peak != 0 || c.PendingJPEG() != 0 || len(c.events) > 0 {
			t.Fatal("published or retained incomplete update")
		}
	}
	// A valid header with truncated scan data fails inside a worker. A
	// later successful decode must be joined without painting its pixels.
	broken := frameRect(7, 0, 0, 64, 64, tightPacket([]byte{0x90}, data[:len(data)-8])...)
	if err := jpegUpdate(t, &c, broken, grayRect(t, 128, 0, 64, 64, 200)); !errors.Is(err, ErrProtocol) {
		t.Fatalf("bad first payload: %v", err)
	}
	if c.PendingJPEG() != 0 || c.frame[4*128] != 0 {
		t.Fatal("painted or retained a job following a failed decode")
	}
}

func TestJPEGNativeFallback(t *testing.T) {
	// A closed handle simulates a native decode error, even on a machine
	// without a library. The validated JPEG must still decode in Go.
	j := jpegJob{rect: image.Rect(0, 0, 64, 64), data: grayJPEG(t, 64, 64, 144), tried: true, decoder: &turbojpeg.Decoder{}}
	j.decode()
	if j.err != nil || j.native || j.pixels[0] != 144 {
		t.Fatal("Go fallback failed", j.err)
	}
	j.data = j.data[:len(j.data)-8]
	j.decode()
	if !errors.Is(j.err, ErrProtocol) {
		t.Fatalf("invalid JPEG: %v", j.err)
	}
}

func TestJPEGQueueBound(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("single lane flushes immediately")
	}
	var c Conn
	defer c.batch.close()
	if err := c.resize(256, 128, nil); err != nil {
		t.Fatal(err)
	}
	defer c.batch.finish()
	packet := tightPacket([]byte{0x90}, grayJPEG(t, 64, 64, 90))
	workers := min(runtime.GOMAXPROCS(0), maxJPEGWorkers)
	c.r = bufio.NewReader(bytes.NewReader(bytes.Repeat(packet, workers*2)))
	for i := 1; i <= workers*2; i++ {
		if err := c.queueJPEG(image.Rect(0, 0, 64, 64)); err != nil {
			t.Fatal(err)
		}
		if c.PendingJPEG() != min(i, workers) {
			t.Fatalf("queued %d after %d rectangles", c.PendingJPEG(), i)
		}
	}
	if c.frame[0] != 90 {
		t.Fatal("oldest rectangles were not painted as the queue filled")
	}
	if err := c.flushJPEG(); err != nil || c.PendingJPEG() != 0 {
		t.Fatal("failed to drain decoder queue", err)
	}
}

func TestJPEGDecodeDuringRead(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("single lane decodes synchronously")
	}
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer server.Close()
		c := Conn{nc: client, queueUpdate: func(bool) {}}
		defer c.Close()
		c.input.Reader = client
		c.r = bufio.NewReader(&c.input)
		if err := c.resize(192, 128, nil); err != nil {
			t.Fatal(err)
		}
		// Withhold the second rectangle. No worker should need another
		// socket read (or a full batch) to finish decoding the first.
		done := make(chan error, 1)
		go func() { done <- c.update() }()
		if _, err := server.Write(append([]byte{0, 0, 2}, grayRect(t, 0, 0, 64, 64, 42)...)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		first := &c.batch.jobs[0]
		if c.PendingJPEG() != 1 || len(first.pixels) == 0 || first.pixels[0] != 42 || c.frame[0] != 0 {
			t.Fatal("first block should be decoded but not painted")
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil || c.PendingJPEG() != 0 || c.frame[0] != 0 || first.decoder != nil || first.tried {
			t.Fatal("incomplete frame or decoder retained after close", err)
		}
	})
}

func TestJPEGCloseDuringDecode(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	c := Conn{nc: client}
	defer c.Close()
	defer c.batch.finish()
	if err := c.resize(512, 512, nil); err != nil {
		t.Fatal(err)
	}
	packet := tightPacket([]byte{0x90}, grayJPEG(t, 512, 256, 90))
	c.r = bufio.NewReader(bytes.NewReader(bytes.Repeat(packet, maxJPEGWorkers+1)))
	rect := image.Rect(0, 0, 512, 256)
	for range maxJPEGWorkers {
		if err := c.queueJPEG(rect); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	for i := range c.batch.jobs {
		if j := &c.batch.jobs[i]; j.decoder != nil || j.tried {
			t.Fatal("retained decoder after close")
		}
	}
	if err := c.queueJPEG(rect); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("could start a decoder after close: %v", err)
	}
}
