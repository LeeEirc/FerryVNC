package desktop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
)

func (v *viewer) startSession(p app.Profile, address string, opt session.Options, retry app.Retry) {
	ctx, cancel := context.WithCancel(v.life)
	v.cancel = cancel
	v.busy.Set(true)
	v.msg.Set("")
	v.diagnostic.Set("")
	store := v.cx.Secrets()
	reminder := v.reviews[p.ReviewKey()].message()
	if reminder != "" {
		reminder = "\n" + reminder
	}
	if retry > 0 {
		v.msg.Set(fmt.Sprintf("连接中断，正在自动重连（%d/%d）", retry, app.MaxReconnects) + reminder)
	}
	go func() {
		if err := retry.Wait(ctx); err != nil {
			return
		}
		var reports []rfb.Diagnostics
		opt.Report = func(d rfb.Diagnostics) { reports = append(reports, d) }
		s, err := app.Dial(ctx, address, opt, v.confirm)
		opt.Report = nil
		diagnostic := formatDiagnostic(reports, opt.Auth, opt.RequireTLS)
		var auto bool
		var notice string
		if err == nil {
			if retry == 0 && ctx.Err() == nil && p.RememberPassword && opt.Password != "" {
				if !s.Negotiated().UsesPassword() {
					notice = "本次连接未使用密码，未保存输入的密码"
				} else if e := p.SavePassword(store, opt.Password, s.Negotiated()); e != nil {
					notice = e.Error()
				}
			}
			opt, auto = p.ReconnectOptions(s, opt)
		}
		v.cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			v.diagnostic.Set(diagnostic)
			if err != nil {
				cancel()
				if next := retry.AfterFailure(err); next != 0 {
					v.startSession(p, address, opt, next)
					return
				}
				v.busy.Set(false)
				v.retryWithoutFiles.Set(errors.Is(err, session.ErrSeparateDownloads))
				v.msg.Set("连接失败，" + loginError(err, p.Auth) + reminder)
				v.returnToCenter(p)
				return
			}
			v.busy.Set(false)
			v.msg.Set("")
			v.disconnecting = false
			v.loginNotice = notice
			v.active.Set(activeDesktop{session: s, profile: p})
			if v.center != nil && v.direct == nil {
				v.center.connected(p)
			}
		})
		if err != nil {
			return
		}
		started := time.Now()
		<-s.Done()
		s.Close()
		v.cx.Post(func() {
			cancel()
			if v.active.Get().session != s {
				return
			}
			v.active.Set(activeDesktop{})
			if !v.disconnecting {
				v.retryWithoutFiles.Set(p.Files && s.Negotiated().UltraVNC)
				v.msg.Set(fmt.Sprintf("已断开，%v", s.Err()))
			}
			v.finishFiles(p)
			if next := retry.AfterDisconnect(s.Err(), time.Since(started)); auto && !v.disconnecting && next != 0 {
				v.startSession(p, address, opt, next)
				return
			}
			v.returnToCenter(p)
		})
	}()
}

func (v *viewer) disconnect(s *session.Session) {
	// Mark intent before flushing pending key releases, which can also fail.
	if v.disconnecting {
		return
	}
	v.disconnecting = true
	if v.releaseInput != nil {
		v.releaseInput()
	}
	s.Disconnect()
	if v.window != nil {
		// A blocked socket must not leave the native close button stuck.
		v.cx.AfterFunc(2*time.Second, func() {
			if v.active.Get().session == s {
				v.cancel()
			}
		})
	}
}

func (v *viewer) finishFiles(p app.Profile) {
	panel := v.panel
	v.panel = nil
	if panel == nil {
		return
	}
	p = p.ReviewKey()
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
