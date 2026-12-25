package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
)

const maxReconnects = 3

func (p profile) reviewKey() profile {
	p.AutoReconnect = false
	return p
}

// Restrict retries to transport failures.
func networkFailure(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	// x/net wraps both gateway TCP failures and SOCKS login rejections in
	// "socks connect". Only the underlying operation can justify a retry.
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "socks connect" {
		err = op.Err
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.ErrShortWrite) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &op) && (op.Op == "dial" || op.Op == "read" || op.Op == "write")
}

func (v *viewer) startSession(p profile, address string, opt session.Options, retry int) {
	ctx, cancel := context.WithCancel(v.life)
	v.cancel = cancel
	v.busy.Set(true)
	v.msg.Set("")
	reminder := v.reviews[p.reviewKey()].message()
	if reminder != "" {
		reminder = "\n" + reminder
	}
	if retry > 0 {
		v.msg.Set(fmt.Sprintf("连接中断，正在自动重连（%d/%d）", retry, maxReconnects) + reminder)
	}
	go func() {
		if retry > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		s, err := v.dial(ctx, address, opt)
		auto := p.AutoReconnect && (s == nil || !s.TemporaryTrust())
		if !auto {
			opt = session.Options{} // Drop the password and proxy dialer after login.
		}
		v.cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				cancel()
				if retry > 0 && retry < maxReconnects && networkFailure(err) {
					v.startSession(p, address, opt, retry+1)
					return
				}
				v.busy.Set(false)
				v.msg.Set("连接失败，" + err.Error() + reminder)
				return
			}
			v.busy.Set(false)
			v.msg.Set("")
			v.disconnecting = false
			v.active.Set(s)
		})
		if err != nil {
			return
		}
		started := time.Now()
		<-s.Done()
		s.Close()
		v.cx.Post(func() {
			cancel()
			if v.active.Get() != s {
				return
			}
			v.active.Set(nil)
			if !v.disconnecting {
				v.msg.Set(fmt.Sprintf("已断开，%v", s.Err()))
			}
			v.finishFiles(p)
			// Repeated short-lived sessions share one retry budget.
			if time.Since(started) >= 30*time.Second {
				retry = 0
			}
			if auto && !v.disconnecting && retry < maxReconnects && networkFailure(s.Err()) {
				opt.RequireTLS = s.Secure() // Never reconnect a TLS desktop in cleartext.
				v.startSession(p, address, opt, retry+1)
			}
		})
	}()
}

func (v *viewer) disconnect(s *session.Session) {
	// Mark intent before flushing pending key releases, which can also fail.
	v.disconnecting = true
	s.Disconnect()
}

func (v *viewer) finishFiles(p profile) {
	panel := v.panel
	v.panel = nil
	if panel == nil {
		return
	}
	p = p.reviewKey()
	review := v.reviews[p]
	if target, note := panel.s.EditReview(); target != "" {
		review = fileReview{target: target, note: note}
	}
	// An unconfirmed rename stops the file channel. Prefer its destination
	// while retaining earlier temporary files from failures or cancellations.
	for _, task := range slices.Backward(panel.tasks) {
		st := task.Status()
		if len(st.Pending) == 0 && !st.Interrupted && st.State != session.Paused {
			continue
		}
		review.unfinished++
		for _, part := range st.Pending {
			if review.target != "" || part.Temporary != st.Temporary {
				review.others = append(review.others, part)
				continue
			}
			review.target = part.Remote
			review.note = uploadNote(part, st.State == session.Unknown)
		}
	}
	if review.unfinished != 0 || review.target != "" {
		v.reviews[p] = review
		msg := review.message()
		if cause := v.msg.Get(); cause != "" {
			msg = cause + "\n" + msg
		}
		v.msg.Set(msg)
	}
}
