package session

import (
	"context"
	"errors"
	"image"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

// Split the test desktop into equal-width screens, without sending pixels.
func (p peer) layout(s *Session, reason, width, count byte) {
	p.t.Helper()
	b := []byte{0, 0, 0, 1, 0, reason, 0, 0, 0, width, 0, 2, 255, 255, 254, 204, count, 0, 0, 0}
	w := width / count
	for i := range count {
		b = append(b, 0, 0, 0, i, 0, i*w, 0, 0, 0, w, 0, 2, 0, 0, 0, 0)
	}
	p.Send(b)
	if p.ReadN(10)[0] != 3 {
		p.t.Fatal("expected frame request")
	}
	select {
	case <-s.LayoutChanges():
		if got := s.Screens(); len(got) != int(count) || got[count-1].Rect.Max.X != int(width) {
			p.t.Fatalf("unexpected screens: %v", got)
		}
	case <-time.After(time.Second):
		p.t.Fatal("missing layout notification")
	}
}

func TestResizeReply(t *testing.T) {
	s, p := connect(t, false, 6)
	p.layout(s, 0, 2, 1)
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	request := func(ctx context.Context, width int) <-chan error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- s.Resize(ctx, image.Pt(width, 2)) }()
		if b := p.ReadN(24); b[0] != 251 || int(b[3]) != width {
			t.Fatalf("unexpected resize request: %x", b)
		}
		return done
	}
	wantBusy := func() {
		t.Helper()
		if err := s.Resize(ctx, image.Pt(6, 2)); err == nil || ctx.Err() != nil {
			t.Fatalf("concurrent resize should fail immediately: %v", err)
		}
	}
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	done := request(first, 4)
	p.layout(s, 2, 3, 1) // Another client's resize cannot complete ours.
	wantBusy()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	wantBusy()
	// A late rejection belongs to the canceled call. The next frame
	// synchronizes with the receiver before we submit a new request.
	p.Send([]byte{0, 0, 0, 1, 0, 1, 0, 3, 0, 0, 0, 0, 255, 255, 254, 204, 0, 0, 0, 0})
	p.ReadN(10)
	p.frame(s)
	done = request(ctx, 6)
	p.layout(s, 1, 6, 1)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// A guest may finish the forwarded resize while a new one is pending.
	done = request(ctx, 8)
	p.Send([]byte{0, 0, 0, 1, 0, 1, 0, 4, 0, 0, 0, 0, 255, 255, 254, 204, 0, 0, 0, 0})
	p.ReadN(10)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	done = request(ctx, 10)
	p.layout(s, 1, 8, 1)
	wantBusy()
	p.layout(s, 1, 10, 1)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestResizeUnavailable(t *testing.T) {
	for _, viewOnly := range []bool{true, false} {
		s, p := connectWith(t, Options{ViewOnly: viewOnly}, 6)
		count := byte(2)
		if viewOnly {
			count = 1
		}
		p.layout(s, 0, 2, count)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := s.Resize(ctx, image.Pt(4, 2))
		cancel()
		if !errors.Is(err, rfb.ErrResize) {
			t.Fatalf("viewOnly=%t, screens=%d: %v", viewOnly, count, err)
		}
		p.frame(s) // No SetDesktopSize may precede this frame request.
	}
}
