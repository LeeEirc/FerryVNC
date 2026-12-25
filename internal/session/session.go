// Package session owns one RFB reader and the lifetime of a desktop connection.
package session

import (
	"context"
	"errors"
	"image"
	"sync"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

type Options struct {
	User, Password    string
	RequireTLS, Files bool
}

type Session struct {
	ctx             context.Context
	cancel          context.CancelCauseFunc
	conn            *rfb.Conn
	workers         sync.WaitGroup
	frames          chan struct{}
	damage          []image.Rectangle
	mu              sync.Mutex
	clipboard       string
	cursor          rfb.CursorEvent
	input           []input
	dispatch        sync.Mutex
	buttons         byte
	wake            chan struct{}
	files           *uvft.Client
	slot            chan struct{}
	pending         []*Task
	queued, changed chan struct{}
}

func Dial(ctx context.Context, address string, opt Options) (*Session, error) {
	dial, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	cfg := rfb.Config{User: opt.User, RequireTLS: opt.RequireTLS, Password: func() (string, error) { return opt.Password, nil }}
	if opt.Files {
		cfg.ReadExtension = uvft.ReadServer
	}
	conn, err := rfb.Dial(dial, address, &cfg)
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancelCause(ctx)
	s := &Session{
		ctx: life, cancel: cancel, conn: conn,
		frames: make(chan struct{}, 1), wake: make(chan struct{}, 1),
		slot: make(chan struct{}, 1), queued: make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
	if opt.Files && conn.AdvertisedMinor() == 6 {
		// Limit the amount of file data already queued ahead of a click.
		conn.SetWriteBuffer(32 << 10)
		s.files = uvft.NewClient(life, conn, s.flushInput)
	}
	s.workers.Go(func() { <-life.Done(); conn.Close() })
	s.workers.Go(s.receive)
	s.workers.Go(s.sendInput)
	s.workers.Go(s.runQueue)
	return s, nil
}

func (s *Session) Done() <-chan struct{} { return s.ctx.Done() }
func (s *Session) Err() error            { return context.Cause(s.ctx) }
func (s *Session) Close() {
	s.cancel(context.Canceled)
	s.workers.Wait()
	// Synchronize with a file operation that may still be closing its disk file.
	s.slot <- struct{}{}
	<-s.slot
}
func (s *Session) Secure() bool                   { return s.conn.Secure() }
func (s *Session) Frames() <-chan struct{}        { return s.frames }
func (s *Session) Frame(f func([]byte, int, int)) { s.conn.Frame(f) }

// TakeDamage returns all changes since the renderer's last snapshot.
// Frames coalesces notifications, so retaining just the last update would
// lose rectangles whenever the decoder runs ahead of the display.
func (s *Session) TakeDamage() []image.Rectangle {
	s.mu.Lock()
	defer s.mu.Unlock()
	dirty := s.damage
	s.damage = nil
	return dirty
}

func (s *Session) redraw(rects []image.Rectangle) {
	s.mu.Lock()
	// Bound the backlog even if no renderer is attached.
	if len(s.damage)+len(rects) > 256 {
		var bounds image.Rectangle
		for _, r := range s.damage {
			bounds = bounds.Union(r)
		}
		for _, r := range rects {
			bounds = bounds.Union(r)
		}
		s.damage = []image.Rectangle{bounds}
	} else {
		s.damage = append(s.damage, rects...)
	}
	s.mu.Unlock()
	select {
	case s.frames <- struct{}{}:
	default:
	}
}

func (s *Session) Cursor() rfb.CursorEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}
func (s *Session) Clipboard() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clipboard
}
func (s *Session) FilesAvailable() bool {
	return s.files != nil && !s.files.Disabled() && s.ctx.Err() == nil
}

func (s *Session) receive() {
	for {
		event, err := s.conn.Receive()
		if err != nil {
			s.cancel(err)
			return
		}
		switch e := event.(type) {
		case rfb.UpdateEvent:
			s.redraw(e.Rects)
		case rfb.ResizeEvent:
			s.redraw([]image.Rectangle{image.Rect(0, 0, e.Width, e.Height)})
		case rfb.CursorEvent:
			s.mu.Lock()
			s.cursor = e
			s.mu.Unlock()
		case rfb.ClipboardEvent:
			s.mu.Lock()
			s.clipboard = e.Text
			s.mu.Unlock()
		case uvft.Message:
			if s.files != nil {
				s.files.Deliver(e)
			}
		}
	}
}

func (s *Session) acquire(ctx context.Context) error {
	if s.files == nil {
		return errors.New("需要启用文件传输并连接声明 RFB 3.6 的 x11vnc")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return s.Err()
	case s.slot <- struct{}{}:
		return nil
	}
}
func (s *Session) release() { <-s.slot }

func (s *Session) List(ctx context.Context, dir string) ([]uvft.Entry, error) {
	if err := s.acquire(ctx); err != nil {
		return nil, err
	}
	defer s.release()
	if err := s.files.Open(ctx); err != nil {
		return nil, err
	}
	return s.files.List(ctx, dir)
}

func (s *Session) Download(ctx context.Context, remote, local string, progress uvft.Progress) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	return s.files.Download(ctx, remote, local, progress)
}

func (s *Session) Mkdir(ctx context.Context, dir, child string) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	return s.files.Mkdir(ctx, dir, child)
}

func (s *Session) Upload(ctx context.Context, local, remote string, h uvft.UploadHooks) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	return s.files.Upload(ctx, local, remote, h)
}
