package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
	"github.com/nsgo-dev/nsgo/core"
)

// Only the pending desktop can restart with its initial options. No trust
// decision from app.Dial is included. Drop these as soon as pixels arrive.
type pendingLogin struct {
	options             session.Options
	device              *deviceApproval
	remember            bool
	unencryptedFallback bool
}

// Keep progress and diagnostics scoped to one attempt. Credentials supplied
// interactively can be reused for this session's download channel and retries.
func (v *viewer) dial(ctx context.Context, address string, opt *session.Options, device *deviceApproval) (*session.Session, []rfb.Diagnostics, error) {
	attempt := *opt
	// The CLI decision belongs to this dial, never to a retry or reconnect.
	opt.AcceptTLSVNC = false
	var reports []rfb.Diagnostics
	attempt.Report = func(d rfb.Diagnostics) { reports = append(reports, d) }
	attempt.Progress = func(stage string) {
		v.cx.Post(func() {
			if ctx.Err() == nil && v.busy.Get() {
				v.progress.Set(stage)
			}
		})
	}
	if strings.TrimSpace(opt.User) == "" {
		attempt.PromptUsername = func(ctx context.Context) (string, error) {
			// KasmVNC collects its login before the proxy dial. Approving an
			// SSH host key restarts that dial within the same login attempt.
			if opt.Web.Transport == webvnc.KasmVNC && strings.TrimSpace(opt.User) != "" {
				return opt.User, nil
			}
			needPassword := opt.PromptPassword != nil
			login, err := v.promptLogin(ctx, true, needPassword, nil)
			if err != nil {
				return "", err
			}
			opt.User, opt.SavedPassword = login.user, nil
			if needPassword {
				opt.Password, opt.PromptPassword = login.password, nil
			}
			return opt.User, nil
		}
	}
	if opt.PromptPassword != nil {
		attempt.PromptPassword = func(ctx context.Context, lookupErr error) (string, error) {
			if prompt := opt.PromptPassword; prompt != nil {
				if lookupErr != nil {
					opt.SavedPassword = nil
				}
				password, err := prompt(ctx, lookupErr)
				if err != nil {
					return "", err
				}
				opt.Password, opt.PromptPassword = password, nil
			}
			return opt.Password, nil
		}
	}
	s, err := app.Dial(ctx, address, attempt, func(ctx context.Context, w app.TrustRequest) error {
		return v.confirmDevice(ctx, w, device)
	})
	return s, reports, err
}

// A login can span several attempts. Only its first displayed desktop can
// save the entered password, even if the retry counter resets later.
func (v *viewer) startSession(p app.Profile, address string, opt session.Options, retry app.Retry, remember bool) {
	opt.Display = v.displayPrefs.GetUntracked()
	ctx, cancel := context.WithCancel(v.life)
	v.cancel = cancel
	v.target = p
	v.progress.Set("")
	v.busy.Set(true)
	v.msg.Set("")
	v.diagnostic.Set("")
	device := v.deviceApproval(p)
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
		hadSaved := opt.SavedPassword != nil
		s, reports, err := v.dial(ctx, address, &opt, device)
		lookupFailed := hadSaved && opt.SavedPassword == nil
		rejected := (hadSaved || retry > 0) && errors.Is(err, rfb.ErrAuth)
		if opt.User != p.User {
			p.User = opt.User
			p.RememberPassword, p.PasswordPending = false, false
		} else if lookupFailed || rejected {
			// Recovery can reuse the password entered before the first frame.
			// Do not offer it again after a rejection or a failed lookup.
			p.PasswordPending = p.RememberPassword
		}
		p.Identity = app.ServerIdentity{}
		if device != nil {
			p.Identity = device.approved
		}
		diagnostic := formatDiagnostic(reports, opt.Auth, opt.RequireTLS)
		var auto bool
		var pending *pendingLogin
		if err == nil {
			pending = &pendingLogin{
				options: opt, device: device, remember: remember && p.RememberPassword && opt.Password != "",
				unencryptedFallback: unencryptedFallback(reports),
			}
			opt, auto = p.ReconnectOptions(s, opt)
		}
		v.cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if !p.RememberPassword || lookupFailed || rejected {
				v.passwordSaved = nil
			}
			v.target = p
			if v.window != nil && device != nil && v.deviceOrigin == nil && device.saved.User != p.User {
				v.deviceOrigin = &device.saved
			}
			v.diagnostic.Set(diagnostic)
			v.progress.Set("")
			if err != nil {
				cancel()
				if next := retry.AfterFailure(err); next != 0 {
					v.startSession(p, address, opt, next, remember)
					return
				}
				v.busy.Set(false)
				v.retryWithoutFiles.Set(errors.Is(err, session.ErrSeparateDownloads))
				v.msg.Set("连接失败，" + negotiationError(err, p.Auth, reports) + reminder)
				return
			}
			v.busy.Set(false)
			v.msg.Set("")
			v.disconnecting = false
			v.pending = pending
			v.active.Set(activeDesktop{session: s, profile: p})
		})
		if err != nil {
			return
		}
		<-s.Done()
		ended := v.cx.Now()
		s.Close()
		v.cx.Post(func() {
			cancel()
			if v.active.Get().session != s {
				return
			}
			// Neither waiting for pixels nor tearing down a connection
			// counts toward the stable desktop interval.
			readyAt := v.readyAt.Get()
			ready := !readyAt.IsZero()
			var uptime time.Duration
			if ready {
				uptime = ended.Sub(readyAt)
			}
			v.readyAt.Set(time.Time{})
			v.active.Set(activeDesktop{})
			restart := v.pending
			v.pending = nil
			if !v.disconnecting {
				v.retryWithoutFiles.Set(p.Files && !p.ViewOnly && (s.Negotiated().UltraVNC || s.X11VNCFiles()))
				if errors.Is(s.Err(), session.ErrSeparateDownloads) {
					v.msg.Set(session.ErrSeparateDownloads.Error())
				} else if !ready && (errors.Is(s.Err(), io.EOF) || errors.Is(s.Err(), io.ErrUnexpectedEOF)) {
					v.msg.Set("服务器已断开，未收到桌面画面。请检查远程桌面是否可用。")
				} else {
					v.msg.Set(fmt.Sprintf("已断开，%v", s.Err()))
				}
			}
			v.finishFiles(p)
			if v.retryRequested && restart != nil {
				v.retryRequested = false
				v.startSession(p, address, restart.options, 0, remember)
				return
			}
			if next := retry.AfterDisconnect(s.Err(), uptime); auto && !v.disconnecting && next != 0 {
				v.startSession(p, address, opt, next, remember && !ready)
				return
			}
			// A failed connection keeps its own window and diagnostics. Close
			// only after a deliberate disconnect with no file review pending.
			if v.window != nil && v.msg.Get() == "" {
				v.window.Close()
			}
		})
	}()
}

// The first submitted pixel update, not ServerInit, makes a device live.
func (v *viewer) markReady(s *session.Session, p app.Profile, feedback *core.Signal[string]) {
	if v.active.Get().session != s || v.disconnecting || v.ready() {
		return
	}
	login := v.pending
	v.pending = nil
	v.readyAt.Set(v.cx.Now())
	if login != nil && login.unencryptedFallback {
		feedback.Set("GnuTLS 不可用，本次 VNC 画面未加密")
	}
	c := v.center
	if v.external || c == nil || p.ID == "" {
		return
	}
	var device *deviceApproval
	if login != nil {
		device = login.device
	}
	// The device may have changed while the connection was in progress.
	// Never save credentials for an old login or a revoked preference.
	current, ok := c.savedDevice(p.ID)
	if !ok || (device != nil && !current.SameLogin(device.saved)) {
		return
	}
	if !current.SameLogin(p) {
		if device != nil {
			c.connected(current, device)
		}
		return
	}
	if login == nil || !login.remember || !current.RememberPassword {
		c.connected(current, device)
		return
	}
	n := s.Negotiated()
	if !n.UsesPassword() {
		if login.unencryptedFallback {
			feedback.Set("GnuTLS 不可用，VNC 画面未加密。免登录连接未保存密码")
		} else {
			feedback.Set("本次连接未使用密码，未保存输入的密码")
		}
		c.connected(current, device)
		return
	}
	// The store can finish after this socket closes. Share only the result
	// with automatic retries. A new login or rejection detaches it.
	saved := core.NewSignal(v.cx, false)
	v.passwordSaved = saved
	store := v.cx.Secrets()
	go func(password string) {
		err := p.SavePassword(store, password, n)
		c.cx.Post(func() {
			c.connected(p, device)
			if !v.cx.Disposed() && v.passwordSaved == saved {
				saved.Set(err == nil)
				if err != nil && v.active.Get().session == s {
					feedback.Set(err.Error())
				}
			}
		})
	}(login.options.Password)
}

func (v *viewer) retryConnection(s *session.Session) {
	if v.active.Get().session != s || v.disconnecting || v.pending == nil {
		return
	}
	v.retryRequested = true
	v.disconnect(s)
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

// Mounting a new desktop does not acknowledge a reminder. A later
// interruption in another window sharing this key supersedes it.
func (v *viewer) restoreFileReview(key app.Profile, panel *filePanel) core.Node {
	review := v.reviews[key]
	if review == nil {
		return nil
	}
	if !panel.s.FilesAvailable() && (review.target != "" || len(review.recoveries) > 0) {
		return fileReminder(panel.cx, "上次文件操作待核对，请在支持文件传输的连接中查看。", panel.blur, nil)
	}
	acknowledge := func() {
		if v.reviews[key] == review {
			delete(v.reviews, key)
		}
	}
	var recovery core.Node
	if len(review.recoveries) > 0 {
		recovery, acknowledge = v.recoveryView(key, panel, review)
	}
	if review.target == "" {
		if recovery != nil {
			return recovery
		}
		return fileReminder(panel.cx, review.message(), func() { panel.blur(); acknowledge() }, nil)
	}
	// Only the file panel can acknowledge a review with remote paths.
	panel.review = *review
	panel.onReviewed = acknowledge
	panel.cx.Post(func() {
		panel.dir.Set(path.Dir(review.target))
		panel.open.Set(true)
		panel.load(panel.dir.Get(), nil)
	})
	return recovery
}

func (v *viewer) finishFiles(p app.Profile) {
	panel := v.panel
	v.panel = nil
	if panel == nil {
		return
	}
	p = p.ReviewKey()
	var review fileReview
	if previous := v.reviews[p]; previous != nil {
		review = *previous
		review.others = slices.Clone(review.others)
	}
	unfinished := review.unfinished
	target, note := panel.s.EditReview()
	if target != "" {
		review.target, review.note = target, note
	}
	// An unconfirmed rename stops the file channel. Prefer its destination
	// while retaining earlier temporary files from failures or cancellations.
	var interrupted []session.Recovery
	for _, task := range slices.Backward(panel.tasks) {
		st := task.Status()
		if len(st.Pending) == 0 && !st.Interrupted && st.State != session.Paused {
			continue
		}
		review.unfinished++
		if item, ok := task.Recovery(); ok {
			interrupted = append(interrupted, item)
		}
		for _, part := range st.Pending {
			if review.target != "" || part.Temporary != st.Temporary {
				review.others = append(review.others, part)
				continue
			}
			review.target = part.Remote
			review.note = uploadNote(part, st.State == session.Unknown)
		}
	}
	if len(interrupted) > 0 {
		slices.Reverse(interrupted)
		review.recoveries = slices.Concat(review.recoveries, interrupted)
	}
	if target != "" || review.unfinished != unfinished {
		v.reviews[p] = &review
	} else if review.target == "" && (v.disconnecting || unfinished == 0) {
		// A previous reminder alone should not block an explicit close.
		return
	}
	msg := review.message()
	if cause := v.msg.Get(); cause != "" {
		msg = cause + "\n" + msg
	}
	v.msg.Set(msg)
}
