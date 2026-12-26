// Package session owns a desktop session and one reader per RFB connection.
package session

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net"
	"sync"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

type Options struct {
	Dial              func(context.Context, string, string) (net.Conn, error)
	User, Password    string
	RequireTLS, Files bool
	// ViewOnly allows screen refresh and receiving text, but no input or files.
	ViewOnly       bool
	CertificatePin *[32]byte
	// SeparateDownloads requires an x11vnc server configured with -shared.
	SeparateDownloads bool
}

type Session struct {
	ctx                  context.Context
	cancel               context.CancelCauseFunc
	conn                 *rfb.Conn
	traffic              rfb.Traffic
	temporaryTrust       bool
	viewOnly             bool
	workers              sync.WaitGroup
	frames               chan struct{}
	damage               []image.Rectangle
	mu                   sync.Mutex
	clipboard            string
	clipboardRevision    uint64
	cursor               rfb.CursorEvent
	input                []input
	inputClosed          bool // no new input while the writer drains the final batch
	wantUpdate, wantFull bool
	frameInterval        time.Duration
	dispatch             sync.Mutex
	buttons              byte
	wake                 chan struct{}
	files                *uvft.Client
	editTarget, editNote string
	separate             bool
	downloads            *uvft.Client
	stopDownloads        context.CancelCauseFunc
	downloading          bool
	lastRequest          time.Time     // guarded by dispatch
	requestPacer         display.Pacer // guarded by dispatch
	answerProbe          func()
	probeTimer           *time.Timer
	probeUntil           time.Time
	slot                 chan struct{}
	pending              []*Task
	queued, changed      chan struct{}
}

func Dial(ctx context.Context, address string, opt Options) (*Session, error) {
	dial, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	opt.Files = opt.Files && !opt.ViewOnly
	s := &Session{
		temporaryTrust: opt.CertificatePin != nil,
		viewOnly:       opt.ViewOnly,
		frames:         make(chan struct{}, 1), wake: make(chan struct{}, 1),
		slot: make(chan struct{}, 1), queued: make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
	cfg := rfb.Config{
		QueueUpdate: s.queueUpdate,
		Traffic:     &s.traffic,
		Dial:        opt.Dial, User: opt.User, RequireTLS: opt.RequireTLS, CertificatePin: opt.CertificatePin,
		Password: func() (string, error) { return opt.Password, nil },
	}
	if opt.Files {
		cfg.ReadExtension = uvft.ReadServer
	}
	conn, err := rfb.Dial(dial, address, &cfg)
	if err != nil {
		return nil, err
	}
	s.conn = conn
	s.ctx, s.cancel = context.WithCancelCause(ctx)
	if opt.Files && conn.AdvertisedMinor() == 6 {
		// Limit the amount of file data already queued ahead of a click.
		conn.SetWriteBuffer(uvft.BlockSize)
		s.files = uvft.NewClient(s.ctx, conn, s.flushInput)
	}
	// Drain the first frame before x11vnc blocks on a full desktop socket.
	s.workers.Go(func() { <-s.ctx.Done(); conn.Close() })
	s.workers.Go(conn.ClipboardWriter(s.ctx, s.cancel))
	s.workers.Go(s.sendInput)
	s.workers.Go(s.receive)
	if s.files != nil && opt.SeparateDownloads {
		// An optional channel must never take down a working desktop. Keep
		// the original authenticated connection if the second dial fails.
		s.separate = true
		aux, cancelAux := context.WithTimeout(dial, 5*time.Second)
		s.openDownloads(aux, address, cfg)
		cancelAux()
		if err := s.Err(); err != nil {
			s.Close()
			return nil, fmt.Errorf("建立独立下载连接时桌面已断开，请检查服务端 -shared 设置：%w", err)
		}
	}
	s.workers.Go(s.runQueue)
	return s, nil
}

// x11vnc streams the whole file after a single acknowledgement. Keep that
// backlog off the desktop socket, without retaining credentials for redials.
func (s *Session) openDownloads(ctx context.Context, address string, cfg rfb.Config) {
	cfg.NoFramebuffer = true
	cfg.RequireTLS = cfg.RequireTLS || s.conn.Secure()
	conn, err := rfb.Dial(ctx, address, &cfg)
	if err != nil {
		return
	}
	if conn.AdvertisedMinor() != 6 || conn.Name() != s.conn.Name() {
		conn.Close()
		return
	}
	life, stop := context.WithCancelCause(s.ctx)
	s.stopDownloads = stop
	s.downloads = uvft.NewClient(life, conn, nil)
	answer := func() {
		if life.Err() != nil {
			return
		}
		if err := conn.AnswerRateProbe(); err != nil {
			stop(err)
		}
	}
	s.workers.Go(func() { <-life.Done(); conn.Close() })
	s.workers.Go(func() {
		for {
			event, err := conn.Receive()
			if err != nil {
				stop(err)
				s.notify()
				return
			}
			if msg, ok := event.(uvft.Message); ok {
				if msg.Kind == uvft.Header && msg.Size != uvft.Failure {
					s.mu.Lock()
					s.answerProbe = answer
					s.mu.Unlock()
				}
				s.downloads.Deliver(msg)
			}
		}
	})
}

// Traffic includes the desktop and any separate file download stream.
func (s *Session) Traffic() (received, sent uint64) { return s.traffic.Bytes() }
func (s *Session) TCPRTT() (time.Duration, bool)    { return s.conn.TCPRTT() }
func (s *Session) LastFrameTime() time.Duration     { return s.conn.LastFrameTime() }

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
func (s *Session) TemporaryTrust() bool           { return s.temporaryTrust }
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
	// Keep a fired timer in place so we probe at most once per connection.
	if len(rects) > 0 && s.probeTimer != nil && s.probeTimer.Stop() {
		s.probeTimer = nil
	}
	if len(rects) > 0 && !s.downloading {
		s.answerProbe = nil
	}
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
	text, _ := s.ClipboardSnapshot()
	return text
}
func (s *Session) ClipboardSnapshot() (string, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clipboard, s.clipboardRevision
}

// MayDelayClipboard identifies the RFB 3.6 banner used by x11vnc in
// UltraVNC mode, even when file transfer is disabled on the client.
func (s *Session) MayDelayClipboard() bool { return s.conn.AdvertisedMinor() == 6 }

func (s *Session) FilesAvailable() bool {
	return s.files != nil && !s.files.Disabled()
}

// DownloadFallback reports a failed or retired auxiliary channel. Subsequent
// downloads use the desktop stream. Never replay an interrupted transfer.
func (s *Session) DownloadFallback() bool {
	return s.separate && (s.downloads == nil || s.downloads.Disabled())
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
			s.redraw(nil)
		case rfb.ClipboardEvent:
			s.mu.Lock()
			s.clipboard = e.Text
			s.clipboardRevision++
			s.mu.Unlock()
		case uvft.Message:
			if s.files != nil && s.files.Deliver(e) {
				s.notify()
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
		if !s.FilesAvailable() {
			s.release()
			return uvft.ErrDisabled
		}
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
	if s.downloads == nil || s.downloads.Disabled() {
		return s.files.Download(ctx, remote, local, progress)
	}
	if !s.files.Allowed() {
		return uvft.ErrDisabled
	}
	err := s.downloads.Open(ctx)
	if err == nil {
		s.mu.Lock()
		s.downloading = true
		s.mu.Unlock()
		err = s.downloads.Download(ctx, remote, local, progress)
		s.mu.Lock()
		s.downloading = false
		// A short transfer can finish before x11vnc starts its rate probe.
		// Allow one last input until pixels resume, never after a long idle.
		s.probeUntil = time.Now().Add(time.Second)
		if err != nil {
			s.answerProbe = nil
		}
		s.mu.Unlock()
	}
	if s.downloads.Disabled() {
		s.stopDownloads(err)
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return ctx.Err()
		}
	}
	return err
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
