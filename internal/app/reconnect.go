package app

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

const MaxReconnects = 3

// Retry is zero on first login and 1..MaxReconnects during recovery.
type Retry int

func (r Retry) Wait(ctx context.Context) error {
	if r > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return ctx.Err()
}

// AfterFailure never retries an unsuccessful initial login.
func (r Retry) AfterFailure(err error) Retry {
	if r == 0 {
		return 0
	}
	return r.AfterDisconnect(err, 0)
}

// AfterDisconnect shares a single budget between short-lived sessions.
// Uptime starts at the first displayed frame and is zero if none arrived.
// A zero result means no more retries.
func (r Retry) AfterDisconnect(err error, uptime time.Duration) Retry {
	if uptime >= 30*time.Second {
		r = 0
	}
	if r < MaxReconnects && networkFailure(err) {
		return r + 1
	}
	return 0
}

// ReconnectOptions drops credentials and the proxy dialer immediately unless
// the user opted in and the session did not rely on one-time trust.
func (p Profile) ReconnectOptions(s *session.Session, opt session.Options) (session.Options, bool) {
	if !p.AutoReconnect || s.TemporaryTrust() {
		return session.Options{}, false
	}
	opt.RequireTLS = s.Secure()
	opt.Auth = reconnectAuth(opt, s.Negotiated())
	return opt, true
}

// A reconnect may reuse an interactively entered Mac account password.
// Keep both SRP and its standard Apple fallback (type 30) in the Apple
// login family even if the next server greeting or security list changes.
func reconnectAuth(opt session.Options, n rfb.Negotiation) rfb.AuthMode {
	if opt.Auth == rfb.AuthAuto && (n.AppleHighPerformance() || opt.AppleHighPerformance && n.SecurityType == 30) {
		return rfb.AuthApple
	}
	return opt.Auth
}

// Restrict retries to transport failures.
func networkFailure(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, session.ErrSeparateDownloads) {
		return false
	}
	var closed *webvnc.CloseError
	if errors.As(err, &closed) {
		return closed.Retryable()
	}
	// x/net wraps both gateway TCP failures and SOCKS login rejections in
	// "socks connect". Only the underlying operation can justify a retry.
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "socks connect" {
		err = op.Err
	}
	return errors.Is(err, webvnc.ErrGatewayUnavailable) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.ErrShortWrite) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &op) && (op.Op == "dial" || op.Op == "read" || op.Op == "write")
}
