package rfb_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

const (
	appleVersion = "RFB 003.889\n"
	rfb38Version = "RFB 003.008\n"
)

type appleDialResult struct {
	c   *rfb.Conn
	err error
}

// A custom Config.Dial is deliberately ineligible for direct UDP media.
// Use a real loopback listener and check the version on each TCP stream.
func appleDial(t *testing.T, cfg rfb.Config) (*net.TCPListener, <-chan appleDialResult) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	t.Cleanup(func() { ln.Close() })
	deadline := time.Now().Add(5 * time.Second)
	check(t, ln.SetDeadline(deadline))
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	t.Cleanup(cancel)
	done := make(chan appleDialResult, 1)
	go func() {
		c, err := rfb.Dial(ctx, ln.Addr().String(), &cfg)
		done <- appleDialResult{c, err}
	}()
	return ln, done
}

func applePeer(t *testing.T, ln *net.TCPListener, offer, reply string) testpeer.Peer {
	t.Helper()
	server, err := ln.Accept()
	check(t, err)
	t.Cleanup(func() { server.Close() })
	check(t, server.SetDeadline(time.Now().Add(5*time.Second)))
	p := testpeer.New(t, server)
	p.Send([]byte(offer))
	p.Want([]byte(reply))
	return p
}

func TestAppleDialStandardFramebuffer(t *testing.T) {
	autoCase := "HEVC unavailable"
	if h264.HEVCAvailable() {
		autoCase = "3.889 without Type 36"
	}
	for _, tc := range []struct {
		name, version   string
		enabled, redial bool
	}{
		{"ordinary 3.8", rfb38Version, true, false},
		{"disabled", appleVersion, false, false},
		{autoCase, appleVersion, true, h264.HEVCAvailable()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompts := 0
			cfg := rfb.Config{
				AppleHighPerformance: tc.enabled,
				PromptUsername:       func(context.Context) (string, error) { prompts++; return "", rfb.ErrAuth },
				Password:             func(rfb.Negotiation) (string, error) { prompts++; return "", rfb.ErrAuth },
			}
			ln, done := appleDial(t, cfg)
			if tc.redial {
				p := applePeer(t, ln, appleVersion, appleVersion)
				p.Send([]byte{1, 1})
				var b [1]byte
				if n, err := p.Read(b[:]); n != 0 || !errors.Is(err, io.EOF) {
					t.Fatalf("expected fresh socket before standard login, got %d bytes, %v", n, err)
				}
			}
			// The server keeps announcing 3.889 even on reconnect.
			// With HEVC unavailable the first socket goes straight to 3.8.
			p := applePeer(t, ln, tc.version, rfb38Version)
			check(t, ln.Close())
			if !tc.redial && tc.version == appleVersion {
				p.Send([]byte{2, 36, 1}) // Disabled or no HEVC, even if offered.
			} else {
				p.Send([]byte{1, 1})
			}
			p.Want([]byte{1})
			p.Send(make([]byte, 4))
			p.Want([]byte{1})
			p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
			p.ReadN(20)
			p.Want([]byte{2, 0})
			p.ReadN(4 * int(binary.BigEndian.Uint16(p.ReadN(2))))
			p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
			result := <-done
			check(t, result.err)
			c := result.c
			defer c.Close()
			if n := c.Negotiated(); n.AppleHighPerformance() || n.Minor != 8 || n.SecurityType != 1 || prompts != 0 {
				t.Fatalf("unexpected standard negotiation %+v, prompts %d", n, prompts)
			}
			pixel := []byte{11, 22, 33, 0}
			received := receive(c, rfb.UpdateEvent{Rects: []image.Rectangle{image.Rect(1, 0, 2, 1)}})
			p.Send(update(rect(0, 1, 0, 1, 1, pixel...)))
			p.Want(incremental(2, 2))
			check(t, <-received)
			c.Frame(func(b []byte, w, h int) {
				if w != 2 || h != 2 || !bytes.Equal(b[4:8], pixel) {
					t.Fatal("standard framebuffer missing raw pixel")
				}
			})
		})
	}
}

func TestAppleDialPreservesTLSRequirement(t *testing.T) {
	ln, done := appleDial(t, rfb.Config{AppleHighPerformance: true, RequireTLS: true})
	p := applePeer(t, ln, appleVersion, rfb38Version)
	check(t, ln.Close())
	p.Send([]byte{2, 36, 1})
	if result := <-done; !errors.Is(result.err, rfb.ErrSecurity) {
		t.Fatalf("expected refusal without VeNCrypt, got %v", result.err)
	}
}

func TestAppleDialAuthFailureStopsRedial(t *testing.T) {
	if !h264.HEVCAvailable() {
		t.Skip("Apple media requires HEVC")
	}
	var prompts []rfb.Negotiation
	cfg := rfb.Config{AppleHighPerformance: true, User: "test", Password: func(n rfb.Negotiation) (string, error) {
		prompts = append(prompts, n)
		return "synthetic", nil
	}}
	ln, done := appleDial(t, cfg)
	p := applePeer(t, ln, appleVersion, appleVersion)
	// Closing the listener makes an accidental retry return a dial error.
	check(t, ln.Close())
	p.Send([]byte{2, 36, 1})
	p.Want([]byte{36})
	p.Want([]byte{0, 0, 0, 15, 0, 0, 0, 11, 0, 0, 0, 4, 't', 'e', 's', 't', 0, 0, 0})
	p.Send([]byte{0, 0, 0, 4, 0, 0, 0, 0}) // Empty SRP challenge must fail closed.
	result := <-done
	if !errors.Is(result.err, rfb.ErrAuth) || len(prompts) != 1 || !prompts[0].AppleHighPerformance() {
		t.Fatalf("error %v, prompts %+v", result.err, prompts)
	}
}
