package session

import (
	"context"
	"errors"
	"image"
	"slices"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

type resizeRequest struct {
	target image.Point
	reply  chan int
}

// LayoutChanges is independent of pixel damage. A monitor can move or be
// unplugged without changing the framebuffer dimensions or its contents.
func (s *Session) LayoutChanges() <-chan struct{} { return s.layoutChanged }

func (s *Session) notifyLayout() {
	select {
	case s.layoutChanged <- struct{}{}:
	default:
	}
}

func (s *Session) Screens() []rfb.Screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.screens)
}

func (s *Session) updateLayout(e rfb.LayoutEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.screens, e.Screens) {
		s.screens = e.Screens
		if s.video.selected != nil {
			// A screen can move or disappear without a framebuffer resize.
			s.wakeWriter()
		}
		s.notifyLayout()
	}
	if req := s.resizing; e.Reason == 1 && req != nil {
		// A previously forwarded request can complete after the user has
		// asked for a different size. A success must echo our requested layout.
		if e.Status == 0 && (len(e.Screens) != 1 || e.Screens[0].Rect != (image.Rectangle{Max: req.target})) {
			return
		}
		req.reply <- e.Status
		s.resizing = nil
	}
}

func (s *Session) UltraMonitors() int { return s.conn.UltraMonitors() }

// SetMonitor changes WinVNC's capture source. Queue behind any pending key
// and mouse releases. Refresh even if the next screen has the same size.
func (s *Session) SetMonitor(index int) error {
	count := s.UltraMonitors()
	s.mu.Lock()
	unavailable := s.viewOnly || len(s.screens) > 1
	s.mu.Unlock()
	if unavailable || count < 2 || index < 0 || index >= count {
		return rfb.ErrMonitor
	}
	return s.enqueue(input{send: func() error {
		if err := s.conn.SetMonitor(index); err != nil {
			if errors.Is(err, rfb.ErrMonitor) {
				return nil // The layout changed while queued. Keep the desktop open.
			}
			return err
		}
		s.queueUpdate(true)
		return nil
	}})
}

// Resize waits for the reply to this client's SetDesktopSize. RFB has no
// request IDs. Keep a timed-out request reserved until its late reply arrives.
func (s *Session) Resize(ctx context.Context, size image.Point) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w, h := s.conn.Size()
	monitors := s.UltraMonitors()
	s.mu.Lock()
	if s.viewOnly || len(s.screens) != 1 || monitors > 1 {
		s.mu.Unlock()
		return rfb.ErrResize
	}
	if s.resizing != nil {
		s.mu.Unlock()
		return errors.New("仍在等待服务器确认上一次分辨率调整")
	}
	if size == image.Pt(w, h) {
		s.mu.Unlock()
		return nil
	}
	req := &resizeRequest{target: size, reply: make(chan int, 1)}
	s.resizing = req
	s.mu.Unlock()
	if err := s.conn.SetSize(size.X, size.Y); err != nil {
		s.mu.Lock()
		if s.resizing == req {
			s.resizing = nil
		}
		s.mu.Unlock()
		return err
	}
	select {
	case <-s.Done():
		return s.Err()
	case <-ctx.Done():
		return ctx.Err()
	case status := <-req.reply:
		switch status {
		case 0, 4: // Accepted, or forwarded to a guest that may resize later.
			return nil
		case 1:
			return errors.New("服务器不允许调整分辨率")
		case 2:
			return errors.New("服务器资源不足，无法调整分辨率")
		case 3:
			return errors.New("服务器不支持此分辨率")
		default:
			return errors.New("服务器拒绝调整分辨率")
		}
	}
}
