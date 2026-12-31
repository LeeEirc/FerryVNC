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
		const delay = 550 * time.Millisecond
		s.probeDue = time.Now().Add(delay)
		s.probeTimer = time.AfterFunc(delay, s.answerProbe)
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

// SetFrameInterval limits incremental desktop requests. Zero leaves them
// unpaced. A change only reschedules an already pending request.
func (s *Session) SetFrameInterval(interval time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frameInterval != interval {
		s.frameInterval = interval
		if s.wantUpdate {
			s.wakeWriter()
		}
	}
}

// Refresh upgrades any deferred incremental request and waits for the write.
func (s *Session) Refresh() error {
	s.queueUpdate(true)
	return s.flushInput()
}

func (s *Session) wakeWriter() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Session) sendInput() {
	timer := time.NewTimer(0)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
			timer.Stop()
		case <-timer.C:
		}
		if s.writeBatch(timer) != nil {
			return
		}
	}
}

// Uploads flush before every block. Only the input worker needs to arm a
// timer: queueUpdate always wakes it, even if the upload gets here first.
func (s *Session) flushInput() error { return s.writeBatch(nil) }

// Both the input worker and the uploader can flush one batch. Serialize
// them so a release cannot overtake a press. Never hold mu during I/O.
func (s *Session) writeBatch(timer *time.Timer) error {
	s.dispatch.Lock()
	defer s.dispatch.Unlock()
	if err := context.Cause(s.ctx); err != nil {
		return err
	}
	s.mu.Lock()
	batch := s.input
	s.input = nil
	final := s.inputClosed
	video := s.planVideo()
	request, full := s.wantUpdate, s.wantFull
	probe := !video.on && len(batch) != 0 && s.downloading && time.Since(s.lastRequest) >= 100*time.Millisecond
	// Count network and decoding time toward the interval. Leave the request
	// queued while waiting, so input, a resize or a refresh can go first.
	interval := s.frameInterval
	wakeAt := s.video.regionDeadline
	var due time.Time
	if request && !full && !probe && video.repair.Empty() && interval > 0 {
		now := time.Now()
		wait := s.requestPacer.Delay(now, interval)
		if interval < s.lastInterval {
			// A faster mode should not inherit a slower mode's advance.
			wait = min(wait, interval-now.Sub(s.lastRequest))
		}
		// Borrow part of a pending pull interval for a key, click or drag.
		// Never add an extra request or exceed 60 requests/s. Pay back the
		// advance on the next tick so sustained input respects the mode.
		if wait > 0 && interval > time.Second/60 {
			for _, e := range batch {
				if e.edge || e.move && e.buttons != 0 {
					s.expedite = true
					break
				}
			}
			if s.expedite {
				due = now.Add(wait)
				wait = max(wait-interval/2, time.Second/60-now.Sub(s.lastRequest))
			}
		}
		request = wait <= 0
		if !request && (wakeAt.IsZero() || now.Add(wait).Before(wakeAt)) {
			wakeAt = now.Add(wait)
		}
	}
	if timer != nil && !wakeAt.IsZero() {
		timer.Reset(time.Until(wakeAt))
	}
	if request {
		s.wantUpdate, s.wantFull = false, false
	}
	if !s.wantUpdate {
		s.expedite = false
	}
	s.mu.Unlock()
	if !final {
		if err := video.send(s.conn); err != nil {
			s.cancel(err)
			return err
		}
	}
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
	if request || probe || !video.repair.Empty() {
		region := video.region
		if !full && !video.repair.Empty() {
			region, full = video.repair, true
		}
		if err := s.conn.RequestRegion(region, !full); err != nil {
			s.cancel(err)
			return err
		}
		s.lastRequest, s.lastInterval = time.Now(), interval
		if due.After(s.lastRequest) {
			s.requestPacer.Mark(due, interval)
		} else {
			s.requestPacer.Mark(s.lastRequest, interval)
		}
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

func (s *Session) ClipboardCapabilities() rfb.ClipboardCapabilities {
	caps := s.conn.ClipboardCapabilities()
	if s.viewOnly {
		caps.Send, caps.Auto = false, false
	}
	return caps
}

func (s *Session) SetClipboardMonitoring(enabled bool) error {
	caps := s.ClipboardCapabilities()
	if !caps.Auto {
		return errors.New("当前连接不支持自动同步剪贴板")
	}
	if !caps.Pull {
		return nil
	}
	return s.enqueue(input{send: func() error { return s.conn.SetClipboardMonitoring(enabled) }})
}

// FetchClipboard reads the current remote text on explicit demand. Keep a
// pull behind already queued input without blocking input on its reply.
func (s *Session) FetchClipboard(ctx context.Context) (string, error) {
	if !s.ClipboardCapabilities().Pull {
		return "", errors.New("当前连接不支持主动获取剪贴板")
	}
	if err := s.flushInput(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	return s.conn.FetchClipboard(ctx)
}

func (s *Session) SetClipboard(text string) error {
	if s.viewOnly {
		return errors.New("只读模式下无法发送剪贴板文本")
	}
	if !s.ClipboardCapabilities().Send {
		return errors.New("当前连接不支持发送剪贴板文本")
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
