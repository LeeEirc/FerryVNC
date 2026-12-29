package rfb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestClipboardReplyOrderAndSnapshot(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	p := testpeer.New(t, server)
	c := &Conn{nc: client}
	failed := make(chan error, 1)
	writer := c.ClipboardWriter(t.Context(), func(err error) { failed <- err })
	// Queue the replies first. Reading the clipboard when writing would
	// return the newer text twice and announce it for the intervening Peek.
	for _, text := range []string{"first\n中文", "first\n中文", "first\n中文", "", "second"} {
		c.clip.text = text
		flags := uint32(clipRequest | clipText)
		if text == "" {
			flags = clipPeek
		}
		if _, err := c.clipMessage(flags, nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 34 {
		if _, err := c.clipMessage(clipNotify|clipText, nil); err != nil {
			t.Fatal(err)
		}
	}
	go writer()
	wantText := func(want string) {
		t.Helper()
		p.Want([]byte{6, 0, 0, 0})
		n := -int32(binary.BigEndian.Uint32(p.ReadN(4)))
		p.Want([]byte{16, 0, 0, 1})
		got, err := unpackText(clipProvide|clipText, p.ReadN(int(n)-4))
		if err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
	for range 3 {
		wantText("first\n中文")
	}
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 0})
	wantText("second")
	p.Want(bytes.Repeat([]byte{6, 0, 0, 0, 255, 255, 255, 252, 2, 0, 0, 1}, 34))

	server.Close()
	if _, err := c.clipMessage(clipNotify|clipText, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-failed:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("missing clipboard write error")
	}
}

func TestClipboardLocalNotifyOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &Conn{nc: client}
		c.clip.extended = true
		writer := c.ClipboardWriter(ctx, func(err error) { t.Error(err) })
		// The peer checked an empty clipboard before the local copy. Its
		// queued reply must not supersede the new announcement on the wire.
		if _, err := c.clipMessage(clipPeek, nil); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			err := c.SetClipboard("new")
			if err == nil {
				err = c.Key('v', true)
			}
			done <- err
		}()
		synctest.Wait()
		go writer()
		p := testpeer.New(t, server)
		p.Want(clipAction(clipNotify, nil))
		p.Want(clipAction(clipNotify|clipText, nil))
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'v'})
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestClipboardProvideWithoutNotify(t *testing.T) {
	// Krfb's LibVNCServer accepts Provide directly. The maximum includes
	// the CR inserted before LF and the final NUL, before compression.
	for _, queued := range []bool{false, true} {
		client, server := net.Pipe()
		client.SetDeadline(time.Now().Add(3 * time.Second))
		server.SetDeadline(time.Now().Add(3 * time.Second))
		p := testpeer.New(t, server)
		c := &Conn{nc: client, negotiated: Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8}}
		ctx, cancel := context.WithCancel(t.Context())
		if queued {
			go c.ClipboardWriter(ctx, func(err error) { t.Error(err) })()
		}
		caps := func(actions, limit uint32) {
			t.Helper()
			done := make(chan error, 1)
			go func() {
				_, err := c.clipMessage(clipCaps|clipText|actions, binary.BigEndian.AppendUint32(nil, limit))
				done <- err
			}()
			p.Want(clipAction(clipCaps|clipRequest|clipPeek|clipNotify|clipProvide|clipText, make([]byte, 4)))
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		const actions = clipRequest | clipPeek | clipProvide
		caps(actions, 9)
		if !c.UTF8Clipboard() || !c.ClipboardFits("中\n文") || !c.ClipboardFits("中\r\n文") ||
			c.ClipboardFits("中\n文!") || c.ClipboardFits("123456789") {
			t.Fatal("wrong direct Provide limit")
		}
		if err := c.SetClipboard("中\n文!"); !errors.Is(err, ErrClipboardUnsupported) {
			t.Fatalf("expected oversize rejection: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- c.SetClipboard("中\n文") }()
		p.Want([]byte{6, 0, 0, 0})
		n := -int32(binary.BigEndian.Uint32(p.ReadN(4)))
		p.Want([]byte{16, 0, 0, 1})
		if got, err := unpackText(clipProvide|clipText, p.ReadN(int(n)-4)); err != nil || got != "中\n文" {
			t.Fatalf("unexpected direct Provide: %q, %v", got, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		caps(actions, 0)
		if c.UTF8Clipboard() || !errors.Is(c.SetClipboard("文"), ErrClipboardUnsupported) {
			t.Fatal("zero limit should disable direct Provide")
		}
		caps(clipPeek, 9)
		if c.UTF8Clipboard() {
			t.Fatal("size alone cannot enable direct Provide")
		}
		cancel()
		client.Close()
		server.Close()
	}
}

func TestClipboardCancelLocalNotify(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Conn{}
		c.clip.extended = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		writer := c.ClipboardWriter(ctx, func(err error) { t.Error(err) })
		done := make(chan error, 1)
		go func() { done <- c.SetClipboard("pending") }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("pending local copy returned %v", err)
		}
		writer()
	})
}

func TestClipboardReplyBacklog(t *testing.T) {
	for _, limit := range []string{"count", "bytes", "write failure"} {
		t.Run(limit, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				client, server := net.Pipe()
				defer client.Close()
				defer server.Close()
				c := &Conn{nc: client}
				var failure error
				writer := c.ClipboardWriter(ctx, func(err error) { failure = err })
				// Fill one budget exactly. Cancellation or a failed write
				// must wake a reader waiting to queue a different response.
				if limit != "bytes" {
					for i := range maxClipboardReplies {
						if err := c.replyClipboard(clipNotify|uint32(i%2), ""); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					for _, ch := range []string{"x", "y", "z", "w"} {
						if err := c.replyClipboard(clipProvide|clipText, strings.Repeat(ch, 8<<20)); err != nil {
							t.Fatal(err)
						}
					}
				}
				done := make(chan error, 1)
				go func() { done <- c.replyClipboard(clipProvide|clipText, "next") }()
				synctest.Wait()
				select {
				case err := <-done:
					t.Fatalf("full queue returned early: %v", err)
				default:
				}
				if limit == "write failure" {
					server.Close()
					writer()
					if !errors.Is(failure, io.ErrClosedPipe) {
						t.Fatalf("write error: %v", failure)
					}
				} else {
					cancel()
				}
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("waiting for space: %v", err)
				}
			})
		})
	}
}

func TestClipboardReplyBacklogDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		c := &Conn{nc: client}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		writer := c.ClipboardWriter(ctx, func(err error) { t.Error(err) })
		done := make(chan error, 1)
		const count = 2*maxClipboardReplies + 1
		go func() {
			for i := range count {
				if err := c.replyClipboard(clipNotify|uint32(i%2), ""); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
		synctest.Wait()
		go writer()
		p := testpeer.New(t, server)
		for i := range count {
			p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, byte(i % 2)})
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
