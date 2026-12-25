package session

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

type input struct {
	send       func() error
	move, edge bool
	buttons    byte
}

// The UI never waits on a network write. Coalesce only adjacent moves with
// identical button state. Preserve both edges of clicks and keystrokes.
func (s *Session) enqueue(e input) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inputClosed || s.ctx.Err() != nil {
		return context.Canceled
	}
	if e.move && e.buttons != s.buttons {
		// The first position with a new mask is a button edge, not a move.
		s.buttons = e.buttons
		e.move, e.edge = false, true
	}
	// x11vnc may still be measuring the auxiliary connection after a
	// download finishes. Normal file transfers can delay scans by 500 ms.
	if e.edge && s.answerProbe != nil && s.probeTimer == nil && (s.downloading || time.Now().Before(s.probeUntil)) {
		s.probeTimer = time.AfterFunc(550*time.Millisecond, s.answerProbe)
	}
	n := len(s.input)
	if e.move && n > 0 && s.input[n-1].move && s.input[n-1].buttons == e.buttons {
		s.input[n-1] = e
		return nil
	}
	s.input = append(s.input, e)
	s.wakeWriter()
	return nil
}

// Never make the reader wait behind an upload. Coalesce requests, keeping
// a full refresh after a resize even if another update arrives first.
func (s *Session) queueUpdate(full bool) {
	s.mu.Lock()
	s.wantUpdate = true
	s.wantFull = s.wantFull || full
	s.mu.Unlock()
	s.wakeWriter()
}

func (s *Session) wakeWriter() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Session) sendInput() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		}
		if s.flushInput() != nil {
			return
		}
	}
}

// Both the input worker and the uploader can flush one batch. Serialize
// them so a release cannot overtake a press. Never hold mu during I/O.
func (s *Session) flushInput() error {
	s.dispatch.Lock()
	defer s.dispatch.Unlock()
	s.mu.Lock()
	batch := s.input
	s.input = nil
	final := s.inputClosed
	request, full := s.wantUpdate, s.wantFull
	s.wantUpdate, s.wantFull = false, false
	probe := len(batch) != 0 && s.downloading && time.Since(s.lastRequest) >= 100*time.Millisecond
	s.mu.Unlock()
	for _, e := range batch {
		if err := e.send(); err != nil {
			s.cancel(err)
			return err
		}
	}
	if final {
		s.cancel(context.Canceled)
		return context.Cause(s.ctx)
	}
	// During a separate download the last frame may still be in flight.
	// Ask for changes after input without waiting for that round trip.
	if request || probe {
		send := s.conn.RequestChanges
		if full {
			send = s.conn.Refresh
		}
		if err := send(); err != nil {
			s.cancel(err)
			return err
		}
		s.lastRequest = time.Now()
	}
	return context.Cause(s.ctx)
}

func (s *Session) Key(sym uint32, down bool) {
	if s.viewOnly {
		return
	}
	s.enqueue(input{edge: true, send: func() error { return s.conn.Key(sym, down) }})
}
func (s *Session) Pointer(x, y int, buttons byte) {
	if s.viewOnly {
		return
	}
	s.enqueue(input{move: true, buttons: buttons, send: func() error { return s.conn.Pointer(x, y, buttons) }})
}
func (s *Session) SetClipboard(text string) error {
	if s.viewOnly {
		return errors.New("只读模式下无法发送剪贴板文本")
	}
	if !s.conn.ClipboardFits(text) {
		return errors.New("剪贴板内容过长")
	}
	if !s.conn.UTF8Clipboard() && strings.IndexFunc(text, func(r rune) bool { return r > 255 }) >= 0 {
		return errors.New("当前只能发送 Latin-1，未发送剪贴板")
	}
	return s.enqueue(input{send: func() error {
		err := s.conn.SetClipboard(text)
		// The peer can change capabilities while the text is queued.
		if errors.Is(err, rfb.ErrClipboardUnsupported) {
			return nil
		}
		return err
	}})
}

// Disconnect stops accepting input immediately. Snapshot the flag and batch
// under the same lock so an earlier flush cannot skip the UI's releases.
func (s *Session) Disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.inputClosed {
		s.inputClosed = true
		s.wakeWriter()
	}
}
