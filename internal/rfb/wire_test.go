package rfb_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

// Run the client on the other end of the synchronous pipe. Keep all test
// assertions and the peer's reads and writes on the test goroutine.
func async(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func receive(c *rfb.Conn, events ...rfb.Event) <-chan error {
	return async(func() error {
		for _, want := range events {
			got, err := c.Receive()
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(got, want) {
				return fmt.Errorf("received %#v, want %#v", got, want)
			}
		}
		return nil
	})
}

func openWire(t *testing.T, minor int, cfg *rfb.Config) (*rfb.Conn, testpeer.Peer) {
	t.Helper()
	return openBanner(t, 3, minor, cfg)
}

func openBanner(t *testing.T, major, minor int, cfg *rfb.Config) (*rfb.Conn, testpeer.Peer) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	check(t, server.SetDeadline(time.Now().Add(5*time.Second)))
	p := testpeer.New(t, server)
	var c *rfb.Conn
	ready := async(func() error {
		var err error
		c, err = rfb.NewConn(t.Context(), client, cfg)
		return err
	})
	p.Send(fmt.Appendf(nil, "RFB %03d.%03d\n", major, minor))
	if major > 3 {
		minor = 8
	}
	if minor < 7 {
		p.Want([]byte("RFB 003.003\n"))
		p.Send([]byte{0, 0, 0, 1})
	} else {
		p.Want(fmt.Appendf(nil, "RFB 003.%03d\n", min(minor, 8)))
		p.Send([]byte{1, 1})
		p.Want([]byte{1})
		if minor >= 8 {
			p.Send([]byte{0, 0, 0, 0})
		}
	}
	if cfg != nil && cfg.Exclusive {
		p.Want([]byte{0})
	} else {
		p.Want([]byte{1})
	}
	// Offer RGB565. The client must explicitly request little-endian BGRX.
	p.Send([]byte{0, 3, 0, 3, 16, 16, 0, 1, 0, 31, 0, 63, 0, 31, 11, 5, 0, 0, 0, 0, 0, 0, 0, 2, 'V', 'M'})
	if cfg == nil || !cfg.NoFramebuffer {
		p.Want([]byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0})
		p.Want([]byte{2, 0})
		enc := make([]int32, binary.BigEndian.Uint16(p.ReadN(2)))
		check(t, binary.Read(p, binary.BigEndian, enc))
		for _, id := range []int32{0, 1, 2, 5, 6, 7, 16, -239, -223, -224, -308, -312, -313, -250, 0xc0a1e5ce - 1<<32} {
			if !slices.Contains(enc, id) {
				t.Fatalf("encoding %d missing from %v", id, enc)
			}
		}
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 3, 0, 3})
	}
	check(t, <-ready)
	t.Cleanup(func() { c.Close() })
	check(t, client.SetDeadline(time.Now().Add(5*time.Second)))
	return c, p
}

func TestProtocolVersions(t *testing.T) {
	for _, banner := range [][2]int{{4, 0}, {4, 1}, {5, 0}} {
		major, minor := banner[0], banner[1]
		t.Run(fmt.Sprintf("%d.%d", major, minor), func(t *testing.T) {
			c, _ := openBanner(t, major, minor, nil)
			want := rfb.Negotiation{AdvertisedMajor: major, AdvertisedMinor: minor, Minor: 8, SecurityType: 1}
			if got := c.Negotiated(); got != want {
				t.Fatalf("negotiated %+v, expected %+v", got, want)
			}
		})
	}
	for _, minor := range []int{3, 6, 7, 8, 889} {
		t.Run(fmt.Sprint(minor), func(t *testing.T) {
			c, _ := openWire(t, minor, &rfb.Config{Exclusive: minor == 7})
			version := min(8, minor)
			if version < 7 {
				version = 3
			}
			if got := c.Negotiated(); got.Minor != version || got.SecurityType != 1 || got.UltraVNC != (minor == 6) {
				t.Fatalf("unexpected negotiation for banner 3.%d: %+v", minor, got)
			}
			if w, h := c.Size(); w != 3 || h != 3 || c.Name() != "VM" || c.AdvertisedMinor() != minor {
				t.Fatalf("desktop %q %dx%d, advertised 3.%d", c.Name(), w, h, c.AdvertisedMinor())
			}
		})
	}
}

func rect(enc int32, x, y, w, h uint16, data ...byte) []byte {
	var b []byte
	for _, v := range []uint16{x, y, w, h} {
		b = binary.BigEndian.AppendUint16(b, v)
	}
	return append(binary.BigEndian.AppendUint32(b, uint32(enc)), data...)
}

func update(rects ...[]byte) []byte {
	b := binary.BigEndian.AppendUint16([]byte{0, 0}, uint16(len(rects)))
	return append(b, bytes.Join(rects, nil)...)
}

func incremental(w, h byte) []byte { return []byte{3, 1, 0, 0, 0, 0, 0, w, 0, h} }

func TestOverlappingCopyRect(t *testing.T) {
	c, p := openWire(t, 8, nil)
	raw := make([]byte, 3*3*4)
	for i := range 9 {
		raw[4*i] = byte(i + 1)
	}
	for _, step := range []struct {
		rect []byte
		area image.Rectangle
		blue []byte
	}{
		{rect(0, 0, 0, 3, 3, raw...), image.Rect(0, 0, 3, 3), []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}},
		{rect(1, 1, 1, 2, 2, 0, 0, 0, 0), image.Rect(1, 1, 3, 3), []byte{1, 2, 3, 4, 1, 2, 7, 4, 5}},
		{rect(1, 0, 0, 2, 2, 0, 1, 0, 1), image.Rect(0, 0, 2, 2), []byte{1, 2, 3, 4, 5, 2, 7, 4, 5}},
	} {
		done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{step.area}})
		p.Send(update(step.rect))
		p.Want(incremental(3, 3))
		check(t, <-done)
		c.Frame(func(pix []byte, w, h int) {
			for i, want := range step.blue {
				if pix[4*i] != want {
					t.Fatalf("pixel %d blue = %d, want %d", i, pix[4*i], want)
				}
			}
		})
	}
}

func TestCursorAndPixels(t *testing.T) {
	c, p := openWire(t, 8, nil)
	done := receive(c,
		rfb.CursorEvent{HotX: 1, Width: 2, Height: 1, Pix: []byte{0, 0, 0, 0, 5, 6, 7, 255}},
		rfb.UpdateEvent{Rects: []image.Rectangle{image.Rect(2, 1, 3, 2)}},
		rfb.BellEvent{},
	)
	// LastRect ends an update whose count was unknown to the server.
	packet := update(
		rect(-239, 1, 0, 2, 1, 0, 0, 0, 0, 5, 6, 7, 0, 0x40),
		rect(0, 2, 1, 1, 1, 1, 2, 3, 0),
		rect(-224, 0, 0, 0, 0),
	)
	packet[2], packet[3] = 255, 255
	p.Send(packet)
	p.Want(incremental(3, 3))
	p.Send([]byte{2})
	check(t, <-done)
}

func TestDesktopSize(t *testing.T) {
	c, p := openWire(t, 8, nil)
	if err := c.SetSize(5, 6); !errors.Is(err, rfb.ErrResize) {
		t.Fatalf("unadvertised resize returned %v", err)
	}
	done := receive(c, rfb.ResizeEvent{Width: 4, Height: 2}, rfb.LayoutEvent{})
	p.Send(update(rect(-223, 0, 0, 4, 2)))
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 2})
	check(t, <-done)
}

func TestExtendedDesktopSize(t *testing.T) {
	c, p := openWire(t, 8, nil)
	layout := func(reason uint16, w, h byte) []byte {
		return rect(-308, reason, 0, uint16(w), uint16(h),
			1, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 0, 0, w, 0, h, 0, 0, 0, 1)
	}
	// The initial layout advertises support without changing the size.
	screen := rfb.Screen{ID: 9, Rect: image.Rect(0, 0, 3, 3), Flags: 1}
	done := receive(c, rfb.LayoutEvent{Screens: []rfb.Screen{screen}}, rfb.BellEvent{})
	p.Send(update(layout(0, 3, 3)))
	p.Want(incremental(3, 3))
	p.Send([]byte{2})
	check(t, <-done)
	done = async(func() error { return c.SetSize(5, 6) })
	// Both the screen identifier and its flags must survive SetDesktopSize.
	p.Want([]byte{251, 0, 0, 5, 0, 6, 1, 0, 0, 0, 0, 9, 0, 0, 0, 0, 0, 5, 0, 6, 0, 0, 0, 1})
	check(t, <-done)
	screen.Rect = image.Rect(0, 0, 5, 6)
	done = receive(c, rfb.ResizeEvent{Width: 5, Height: 6}, rfb.LayoutEvent{Screens: []rfb.Screen{screen}, Reason: 1})
	p.Send(update(layout(1, 5, 6)))
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 5, 0, 6})
	check(t, <-done)
	if w, h := c.Size(); w != 5 || h != 6 {
		t.Fatalf("size = %dx%d", w, h)
	}
}

func TestClientMessages(t *testing.T) {
	c, p := openWire(t, 8, nil)
	done := async(func() error {
		return errors.Join(c.Key(0x01004e2d, true), c.Key(0x01004e2d, false),
			c.Pointer(2, 1, 5), c.Refresh(), c.RequestChanges(), c.SetClipboard("é"))
	})
	p.Want([]byte{4, 1, 0, 0, 1, 0, 0x4e, 0x2d})
	p.Want([]byte{4, 0, 0, 0, 1, 0, 0x4e, 0x2d})
	p.Want([]byte{5, 5, 0, 2, 0, 1})
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 3, 0, 3})
	p.Want(incremental(3, 3))
	p.Want([]byte{6, 0, 0, 0, 0, 0, 0, 1, 0xe9})
	check(t, <-done)
	done = receive(c, rfb.ClipboardEvent{Text: "é"})
	p.Send([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0xe9})
	check(t, <-done)
}

func TestExtensionOnly(t *testing.T) {
	c, p := openWire(t, 6, &rfb.Config{NoFramebuffer: true, ReadExtension: func(kind byte, r io.Reader) (rfb.Event, error) {
		b := []byte{kind, 0}
		_, err := io.ReadFull(r, b[1:])
		return b, err
	}})
	done := async(func() error { return c.SendExtension([]byte{7, 8}) })
	p.Want([]byte{7, 8})
	check(t, <-done)
	done = receive(c, []byte{7, 9}, rfb.BellEvent{})
	p.Send([]byte{7, 9, 2})
	check(t, <-done)
}

func TestClipboardLocalAndWireErrors(t *testing.T) {
	c, p := openWire(t, 3, nil)
	check(t, p.Close())
	if err := c.SetClipboard("中文"); !errors.Is(err, rfb.ErrClipboardUnsupported) {
		t.Fatalf("lossy Latin-1 conversion: %v", err)
	}
	if err := c.SetClipboard("ok"); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected a write failure: %v", err)
	}
}

func TestExtendedClipboard(t *testing.T) {
	const request, notify, provide = 2, 8, 16
	text := func(kind, action byte, data ...byte) []byte {
		// A negative CutText length includes the four-byte flags field.
		b := binary.BigEndian.AppendUint32([]byte{kind, 0, 0, 0}, uint32(-4-len(data)))
		return append(append(b, action, 0, 0, 1), data...)
	}
	c, p := openWire(t, 8, nil)
	done := receive(c, rfb.BellEvent{})
	p.Send(text(3, 0x1f, 0, 0, 0, 0))
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248})
	caps := p.ReadN(8)
	p.Send([]byte{2})
	check(t, <-done)
	if !c.UTF8Clipboard() || caps[0]&0x1b != 0x1b || caps[3] != 1 {
		t.Fatalf("clipboard caps = %x", caps)
	}

	done = async(func() error { return c.SetClipboard("中\n文") })
	p.Want(text(6, notify))
	check(t, <-done)
	done = receive(c, rfb.BellEvent{})
	p.Send(text(3, request))
	p.Want([]byte{6, 0, 0, 0})
	n := -int32(binary.BigEndian.Uint32(p.ReadN(4)))
	if n < 4 || n > 1024 {
		t.Fatalf("bad Provide length %d", n)
	}
	p.Want([]byte{provide, 0, 0, 1})
	payload := p.ReadN(int(n) - 4)
	p.Send([]byte{2})
	check(t, <-done)
	z, err := zlib.NewReader(bytes.NewReader(payload))
	check(t, err)
	plain, err := io.ReadAll(z)
	check(t, err)
	check(t, z.Close())
	if string(plain) != "\x00\x00\x00\x09中\r\n文\x00" {
		t.Fatalf("Provide contained %q", plain)
	}

	done = receive(c, rfb.ClipboardEvent{Text: "中\n文"})
	p.Send(text(3, notify))
	p.Want(text(6, request))
	p.Send(text(3, provide, payload...))
	check(t, <-done)
}

func TestMalformedMessages(t *testing.T) {
	for name, msg := range map[string][]byte{
		"unknown":     {201},
		"encoding":    update(rect(12345, 0, 0, 1, 1)),
		"outside":     update(rect(0, 2, 2, 2, 1)),
		"copy source": update(rect(1, 0, 0, 1, 1, 0, 3, 0, 0)),
		"desktop":     update(rect(-223, 0, 0, 0, 1)),
		"cursor":      update(rect(-239, 0, 0, 65535, 65535)),
		"clipboard":   {3, 0, 0, 0, 0x7f, 255, 255, 255},
	} {
		t.Run(name, func(t *testing.T) {
			c, p := openWire(t, 8, nil)
			done := async(func() error { _, err := c.Receive(); return err })
			p.Send(msg)
			if err := <-done; !errors.Is(err, rfb.ErrProtocol) {
				t.Fatalf("Receive returned %v", err)
			}
		})
	}
}

func TestFrameWhileWaitingForPixels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := openWire(t, 8, nil)
		done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{image.Rect(0, 0, 1, 1)}})
		time.Sleep(time.Second) // idle before the first byte
		p.Send(update(rect(0, 0, 0, 1, 1, 1, 2)))
		synctest.Wait()
		c.Frame(func(pix []byte, w, h int) {
			if len(pix) != 3*3*4 || w != 3 || h != 3 {
				t.Fatalf("bad frame, %dx%d with %d bytes", w, h, len(pix))
			}
			if pix[0] != 0 || pix[1] != 0 {
				t.Fatal("partial pixel published before the read finished")
			}
		})
		time.Sleep(25 * time.Millisecond)
		p.Send([]byte{3, 0})
		p.Want(incremental(3, 3))
		check(t, <-done)
		if elapsed := c.LastFrameTime(); elapsed != 25*time.Millisecond {
			t.Fatalf("reading the frame took %v, want only the wait for pixels", elapsed)
		}
	})
}

func TestCancelDuringGreeting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer peer.Close()
		defer client.Close()
		ctx, cancel := context.WithCancel(t.Context())
		done := async(func() error { _, err := rfb.NewConn(ctx, client, nil); return err })
		synctest.Wait()
		now := time.Now()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || time.Since(now) != 0 {
			t.Fatalf("NewConn returned %v after %v", err, time.Since(now))
		}
	})
}

// A negotiated subtype with no supported transport may require reconnecting.
// A pinned or strict connection must never take that plaintext path.
func TestDialFallback(t *testing.T) {
	for _, mode := range []string{"auto", "strict", "pinned", "vencrypt"} {
		t.Run(mode, func(t *testing.T) {
			const target = "desktop.invalid:5900"
			cfg := &rfb.Config{RequireTLS: mode == "strict", NoFramebuffer: true}
			if mode == "vencrypt" {
				cfg.Auth = rfb.AuthVeNCrypt
			}
			if mode == "pinned" {
				cfg.CertificatePin = new([32]byte)
			}
			var peers []testpeer.Peer
			var clients []net.Conn
			for range 2 {
				client, server := net.Pipe()
				t.Cleanup(func() { client.Close(); server.Close() })
				check(t, server.SetDeadline(time.Now().Add(3*time.Second)))
				peers = append(peers, testpeer.New(t, server))
				clients = append(clients, client)
			}
			attempts := 0
			cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != target || attempts >= len(clients) {
					return nil, fmt.Errorf("unexpected dial %s %s", network, address)
				}
				attempts++
				return clients[attempts-1], nil
			}
			done := async(func() error {
				c, err := rfb.Dial(t.Context(), target, cfg)
				if err != nil {
					return err
				}
				defer c.Close()
				if c.Secure() || c.Name() != "vm" {
					return errors.New("unexpected fallback session")
				}
				return nil
			})
			begin := func(p testpeer.Peer, method byte) {
				p.Send([]byte("RFB 003.008\n"))
				p.Want([]byte("RFB 003.008\n"))
				p.Send([]byte{2, 19, 1})
				p.Want([]byte{method})
			}
			begin(peers[0], 19)
			peers[0].Send([]byte{0, 2})
			peers[0].Want([]byte{0, 2})
			peers[0].Send([]byte{0, 1, 0, 0, 1, 1}) // TLSNone without X.509
			if mode != "auto" {
				if err := <-done; !errors.Is(err, rfb.ErrSecurity) || attempts != 1 {
					t.Fatalf("attempts %d, error %v", attempts, err)
				}
				return
			}
			begin(peers[1], 1)
			peers[1].Send(make([]byte, 4))
			peers[1].Want([]byte{1})
			// No screen yet. A zero-size ServerInit is valid for an auxiliary link.
			msg := make([]byte, 24)
			msg[23] = 2
			peers[1].Send(append(msg, "vm"...))
			check(t, <-done)
		})
	}
}

func TestCompressionSignal(t *testing.T) {
	c, p := openWire(t, 6, nil)
	if c.ZlibEncodingSeen() {
		t.Fatal("must wait for evidence of compression support")
	}
	for i := range 3 {
		data := []byte{0x80, 20, 30, byte(i)}
		done := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{image.Rect(0, 0, 3, 3)}})
		p.Send(update(rect(7, 0, 0, 3, 3, data...)))
		p.Want(incremental(3, 3))
		check(t, <-done)
		c.Frame(func(b []byte, w, h int) {
			if !bytes.Equal(b, bytes.Repeat([]byte{byte(i), 30, 20, 0}, w*h)) {
				t.Fatal("full-screen buffer exchange")
			}
		})
	}
	if !c.ZlibEncodingSeen() {
		t.Fatal("missed Tight capability")
	}
}
