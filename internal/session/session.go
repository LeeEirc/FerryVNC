// Package session owns a desktop session and one reader per RFB connection.
package session

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/LeeEirc/FerryVNC/internal/video"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

var ErrSeparateDownloads = errors.New("建立独立下载连接时桌面已断开，请检查服务端是否允许多个连接")

type Options struct {
	Web            webvnc.Endpoint
	Display        display.Preferences
	Dial           func(context.Context, string, string) (net.Conn, error)
	User, Password string
	Auth           rfb.AuthMode
	// SavedPassword resolves a stored credential only after authentication
	// has been negotiated and the required server identity checks have passed.
	SavedPassword func(rfb.Negotiation) (string, error)
	// PromptUsername supplies a missing username for this connection only.
	// A newly entered account cannot reuse a device's stored password.
	PromptUsername func(context.Context) (string, error)
	// PromptPassword receives the saved credential lookup error, if any.
	// It runs only on the desktop connection, on a password challenge.
	PromptPassword       func(context.Context, error) (string, error)
	RequireTLS, Files    bool
	AppleHighPerformance bool
	AppleDisplays        int // 0 or 1 selects a single virtual display.
	// X11VNCFiles explicitly selects the file dialect of a known x11vnc
	// server with a standard RFB greeting, independent of its login method.
	X11VNCFiles bool
	// ViewOnly allows screen refresh and receiving text, but no input or files.
	ViewOnly          bool
	TLS               *tls.Config
	CertificatePin    *[32]byte
	VerifyRA2         func(context.Context, rfb.RA2Identity) error
	ConfirmUnverified func(context.Context, rfb.Negotiation) error
	// AcceptTLSVNC records explicit consent for app.Dial's initial TLSVNC
	// warning only. It does not select a method or change TLS verification.
	AcceptTLSVNC bool
	Report       func(rfb.Diagnostics)
	// Progress runs on the dialing goroutine for the primary desktop only.
	Progress func(string)
	// SeparateDownloads requires a server that allows concurrent viewers.
	SeparateDownloads bool
}

type Session struct {
	appleFallback        bool
	transport            string
	ctx                  context.Context
	cancel               context.CancelCauseFunc
	conn                 *rfb.Conn
	desktopTraffic       rfb.Traffic
	downloadTraffic      rfb.Traffic
	temporaryTrust       bool
	viewOnly             bool
	workers              sync.WaitGroup
	frames               chan struct{}
	damage               []image.Rectangle
	pendingCost          UpdateCost
	lastPixelBytes       uint64
	combinedUpdates      uint64
	screens              []rfb.Screen
	layoutChanged        chan struct{}
	resizing             *resizeRequest
	mu                   sync.Mutex
	clipboard            string
	clipboardRevision    uint64
	cursor               rfb.CursorEvent
	input                []input
	inputClosed          bool // no new input while the writer drains the final batch
	wantUpdate, wantFull bool
	expedite             bool
	frameInterval        time.Duration
	video                videoControl
	dispatch             sync.Mutex
	buttons              byte
	wake                 chan struct{}
	x11vnc               bool
	files                *uvft.Client
	limits               uvft.Limits
	editTarget, editNote string
	downloadReady        chan struct{} // nil when sharing, closed after the optional handshake publishes its result
	downloadHandshake    atomic.Bool   // a second transport is connected and negotiating RFB
	downloads            *uvft.Client
	stopDownloads        context.CancelCauseFunc
	downloading          bool
	lastRequest          time.Time     // guarded by dispatch
	lastInterval         time.Duration // guarded by dispatch
	requestPacer         display.Pacer // guarded by dispatch
	answerProbe          func()
	probeTimer           *time.Timer
	probeDue             time.Time // deadline of the input that armed the timer
	probeUntil           time.Time // grace period after the download finishes
	slot                 chan struct{}
	pending              []*Task
	queued, changed      chan struct{}
}

func Dial(ctx context.Context, address string, opt Options) (*Session, error) {
	const timeout = 15 * time.Second
	dial, stop := context.WithCancelCause(ctx)
	defer stop(context.Canceled)
	timer := time.AfterFunc(timeout, func() { stop(context.DeadlineExceeded) })
	defer timer.Stop()
	if err := opt.Web.Validate(); err != nil {
		return nil, err
	}
	if err := opt.Display.Validate(); err != nil {
		return nil, err
	}
	opt.Files = opt.Files && !opt.ViewOnly
	s := &Session{
		transport: opt.Web.Transport, temporaryTrust: opt.CertificatePin != nil,
		viewOnly:      opt.ViewOnly,
		layoutChanged: make(chan struct{}, 1),
		frames:        make(chan struct{}, 1), wake: make(chan struct{}, 1),
		slot: make(chan struct{}, 1), queued: make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
	quality := opt.Display.InitialQuality()
	cfg := rfb.Config{
		InitialQuality:       &quality,
		Playback:             opt.Display.Playback,
		AppleHighPerformance: opt.AppleHighPerformance, AppleDisplays: opt.AppleDisplays,
		ViewOnly:       opt.ViewOnly,
		QueryEncodings: opt.Display.Quality == display.Auto && opt.Display.Encoding == "",
		QueueUpdate:    s.queueFrame, AllowCopyRect: s.allowCopyRect,
		Report: opt.Report, Progress: opt.Progress,
		Traffic: &s.desktopTraffic,
		Auth:    opt.Auth,
		TLS:     opt.TLS,
		Dial:    opt.Dial, User: opt.User, RequireTLS: opt.RequireTLS, CertificatePin: opt.CertificatePin,
	}
	// Keep the exact socket while the user reviews the prompt. Only
	// the network timeout pauses. Caller cancellation still applies.
	paused := func(confirm func() error) error {
		if !timer.Stop() {
			return context.DeadlineExceeded
		}
		defer timer.Reset(timeout)
		return confirm()
	}
	if opt.PromptUsername != nil {
		cfg.PromptUsername = func(ctx context.Context) (string, error) {
			err := paused(func() error {
				var err error
				opt.User, err = opt.PromptUsername(ctx)
				return err
			})
			if err == nil && opt.SavedPassword != nil {
				opt.SavedPassword = nil
				if opt.Password == "" && opt.PromptPassword == nil {
					return "", rfb.ErrAuth
				}
			}
			return opt.User, err
		}
	}
	var storedApple bool
	cfg.Password = func(n rfb.Negotiation) (string, error) {
		// A saved SRP password is scoped to that login type. A second
		// handshake must consult the credential store for its own method.
		if storedApple && !n.AppleHighPerformance() {
			opt.Password, storedApple = "", false
		}
		if opt.Password != "" {
			return opt.Password, nil
		}
		var lookupErr error
		if opt.SavedPassword != nil {
			password, err := opt.SavedPassword(n)
			if err == nil {
				// Only reuse the credential accepted on this connection. The
				// background login must not reopen the store or prompt the UI.
				opt.Password = password
				storedApple = n.AppleHighPerformance()
			}
			if err == nil || opt.PromptPassword == nil || dial.Err() != nil {
				return password, err
			}
			// Stay on the verified socket and use only the replacement for
			// any subsequent password requests on this connection.
			opt.SavedPassword = nil
			lookupErr = err
		}
		if opt.PromptPassword == nil {
			return "", nil
		}
		err := paused(func() error {
			var err error
			opt.Password, err = opt.PromptPassword(dial, lookupErr)
			return err
		})
		return opt.Password, err
	}
	if opt.VerifyRA2 != nil {
		cfg.VerifyRA2 = func(ctx context.Context, id rfb.RA2Identity) error {
			return paused(func() error { return opt.VerifyRA2(ctx, id) })
		}
	}
	if opt.ConfirmUnverified != nil {
		cfg.ConfirmUnverified = func(ctx context.Context, n rfb.Negotiation) error {
			return paused(func() error { return opt.ConfirmUnverified(ctx, n) })
		}
	}
	if opt.Web.Transport != "" {
		endpoint, dialTCP, tlsConfig := opt.Web, opt.Dial, opt.TLS
		var header http.Header
		if endpoint.Transport == webvnc.KasmVNC {
			if opt.Auth != rfb.AuthAuto || opt.RequireTLS || opt.CertificatePin != nil || opt.AcceptTLSVNC {
				return nil, rfb.ErrSecurity
			}
			if opt.Progress != nil {
				opt.Progress("正在登录 KasmVNC…")
			}
			if strings.TrimSpace(opt.User) == "" && cfg.PromptUsername != nil {
				if _, err := cfg.PromptUsername(dial); err != nil {
					return nil, err
				}
			}
			if strings.TrimSpace(opt.User) == "" || strings.ContainsAny(opt.User, ":\r\n") {
				return nil, rfb.ErrUsernameRequired
			}
			password, err := cfg.Password(rfb.Negotiation{SecurityType: 2, KasmVNC: true})
			if err != nil {
				return nil, err
			}
			if password == "" {
				return nil, rfb.ErrAuth
			}
			request := http.Request{Header: make(http.Header)}
			request.SetBasicAuth(opt.User, password)
			header = request.Header
			cfg.KasmVNC = true
			// KasmVNC 1.5.2's web client uses an empty value for the
			// legacy RFB challenge after the actual HTTPS login.
			cfg.Password = func(rfb.Negotiation) (string, error) { return "", nil }
			opt.Files = false
		}
		cfg.Dial = func(ctx context.Context, _, address string) (net.Conn, error) {
			conn, err := endpoint.Dial(ctx, address, dialTCP, tlsConfig, header)
			if errors.Is(err, webvnc.ErrLogin) {
				return nil, fmt.Errorf("%w: %w", rfb.ErrAuth, err)
			}
			return conn, err
		}
	}
	if opt.Files {
		cfg.ReadExtension = s.readFileMessage
	}
	conn, err := rfb.Dial(dial, address, &cfg)
	if err != nil {
		if dial.Err() != nil {
			return nil, context.Cause(dial)
		}
		return nil, err
	}
	s.conn = conn
	s.appleFallback = opt.AppleHighPerformance && !conn.Negotiated().AppleHighPerformance()
	initial := conn.FrameStats().Requested
	// Leave unconfigured non-UI consumers unpaced. The viewer sets its
	// own interval as soon as its window is ready.
	if opt.Display != (display.Preferences{}) {
		s.frameInterval = time.Second / time.Duration(opt.Display.FPS())
	}
	s.video = videoControl{allowPush: opt.Display.AllowPush(s.frameInterval), desired: initial, sent: initial}
	n := conn.Negotiated()
	s.x11vnc = x11vncFiles(n, opt.Files && opt.X11VNCFiles)
	unverified := n.AnonymousTLS() || n.MSLogon()
	if _, ok := conn.RA2Identity(); ok || unverified {
		s.temporaryTrust = true
	}
	s.ctx, s.cancel = context.WithCancelCause(ctx)
	if opt.Files && (n.UltraVNC || s.x11vnc) {
		// Limit the amount of file data already queued ahead of a click.
		conn.SetWriteBuffer(uvft.BlockSize)
		s.files = uvft.NewClient(s.ctx, conn, &s.limits, s.flushInput)
		if opt.SeparateDownloads {
			s.downloadReady = make(chan struct{})
			if unverified {
				close(s.downloadReady)
			}
		}
	}
	// Drain the first frame before x11vnc blocks on a full desktop socket.
	s.workers.Go(func() { <-s.ctx.Done(); conn.Close() })
	s.workers.Go(conn.ClipboardWriter(s.ctx, s.cancel))
	s.workers.Go(s.sendInput)
	s.workers.Go(s.receive)
	if s.downloadReady != nil && !unverified {
		// Publish the desktop immediately. Only a download should wait for
		// this optional login. A cancelled dial must not outlive the session.
		cfg.Report, cfg.Progress = nil, nil
		cfg.ConfirmUnverified, cfg.PromptUsername, cfg.VerifyRA2 = nil, nil, nil
		cfg.User = opt.User
		password := opt.Password
		cfg.Password = func(rfb.Negotiation) (string, error) { return password, nil }
		s.workers.Go(func() {
			aux, cancelAux := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancelAux()
			s.openDownloads(aux, address, cfg)
			close(s.downloadReady)
			s.notify()
		})
	}
	s.workers.Go(s.runQueue)
	return s, nil
}

// Only the legacy greeting selects this dialect automatically. Keep the
// negotiated security and monitor capabilities unchanged.
func x11vncFiles(n rfb.Negotiation, explicit bool) bool {
	legacy := n.AdvertisedMajor == 3 && n.AdvertisedMinor == 6 && !n.KasmVNC
	return legacy || explicit && n.CanSelectX11VNCFiles()
}

// Both channels use the desktop's dialect. The auxiliary handshake must
// match its protocol and security type before the connection is used.
func (s *Session) readFileMessage(typ byte, r io.Reader) (rfb.Event, error) {
	if s.files == nil {
		return nil, fmt.Errorf("%w: unexpected message %d", rfb.ErrProtocol, typ)
	}
	if s.x11vnc {
		return uvft.ReadServer(typ, r)
	}
	return uvft.ReadUltraServer(typ, r)
}

// x11vnc streams the whole file after a single acknowledgement. Keep that
// backlog off the desktop socket, without retaining credentials for redials.
func (s *Session) openDownloads(ctx context.Context, address string, cfg rfb.Config) {
	cfg.NoFramebuffer = true
	cfg.Traffic = &s.downloadTraffic
	// A one-time certificate pin already requires TLS and verifies the
	// exact leaf. Preserve strict PKI checks when the caller required them.
	if s.conn.Secure() && cfg.CertificatePin == nil {
		cfg.RequireTLS = true
	}
	match := s.conn.Negotiated()
	cfg.Match = &match
	if pinned, ok := s.conn.RA2Identity(); ok {
		cfg.VerifyRA2 = func(_ context.Context, id rfb.RA2Identity) error {
			if id != pinned {
				return fmt.Errorf("%w: auxiliary RSA-AES key changed", rfb.ErrSecurity)
			}
			return nil
		}
	}
	// A pending dial may still be resolving a host or waiting on a proxy.
	// Only a connected second viewer could displace the desktop.
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		s.downloadHandshake.Store(false) // RFB may redial after negotiation
		socket, err := dial(ctx, network, address)
		s.downloadHandshake.Store(err == nil)
		return socket, err
	}
	conn, err := rfb.Dial(ctx, address, &cfg)
	s.downloadHandshake.Store(false)
	if err != nil {
		return
	}
	if conn.Name() != s.conn.Name() {
		conn.Close()
		return
	}
	life, stop := context.WithCancelCause(s.ctx)
	s.stopDownloads = stop
	s.downloads = uvft.NewClient(life, conn, &s.limits, nil)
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
				if s.x11vnc && msg.Kind == uvft.Header && msg.Size != uvft.Failure {
					s.mu.Lock()
					s.answerProbe = answer
					s.mu.Unlock()
				}
				s.downloads.Deliver(msg)
			}
		}
	})
}

// ChannelTraffic counts RFB bytes on a connection, including control messages.
type ChannelTraffic struct{ Received, Sent uint64 }

// TrafficByChannel keeps the final counters after a download connection closes.
// A transfer on the desktop connection always contributes to desktop traffic.
func (s *Session) TrafficByChannel() (desktop, download ChannelTraffic) {
	desktop.Received, desktop.Sent = s.desktopTraffic.Bytes()
	download.Received, download.Sent = s.downloadTraffic.Bytes()
	return desktop, download
}

// Traffic includes the desktop and any separate file download stream.
func (s *Session) Traffic() (received, sent uint64) {
	desktop, download := s.TrafficByChannel()
	return desktop.Received + download.Received, desktop.Sent + download.Sent
}

func (s *Session) FenceRTT() (time.Duration, bool)      { return s.conn.FenceRTT() }
func (s *Session) TCPRTT() (time.Duration, bool)        { return s.conn.TCPRTT() }
func (s *Session) Negotiated() rfb.Negotiation          { return s.conn.Negotiated() }
func (s *Session) RA2Identity() (rfb.RA2Identity, bool) { return s.conn.RA2Identity() }
func (s *Session) LastFrameTime() time.Duration         { return s.conn.LastFrameTime() }

func (s *Session) Done() <-chan struct{} { return s.ctx.Done() }
func (s *Session) Err() error            { return context.Cause(s.ctx) }
func (s *Session) Close() {
	s.cancel(context.Canceled)
	s.workers.Wait()
	// Synchronize with a file operation that may still be closing its disk file.
	s.slot <- struct{}{}
	<-s.slot
}

// Transport is the outer channel. Secure reports RFB TLS separately so
// reconnects never make the gateway stand in for the VNC server.
func (s *Session) Transport() string              { return s.transport }
func (s *Session) Secure() bool                   { return s.conn.Secure() }
func (s *Session) TemporaryTrust() bool           { return s.temporaryTrust }
func (s *Session) Frames() <-chan struct{}        { return s.frames }
func (s *Session) Frame(f func([]byte, int, int)) { s.conn.Frame(f) }
func (s *Session) Size() (int, int)               { return s.conn.Size() }

// TakeDamage returns all changes since the renderer's last snapshot.
// Frames coalesces notifications, so retaining just the last update would
// lose rectangles whenever the decoder runs ahead of the display.
func (s *Session) TakeDamage() []image.Rectangle {
	dirty, _ := s.TakeUpdates()
	return dirty
}

// TakeUpdates counts pixel messages separately from cursor/resize events.
func (s *Session) TakeUpdates() ([]image.Rectangle, uint64) {
	dirty, cost := s.TakeFrameUpdates()
	return dirty, cost.Updates
}

// UpdateCost covers exactly the pixel updates associated with a damage batch.
// The reader may already be decoding a later update by the time the UI runs.
type UpdateCost struct {
	Updates, Bytes  uint64
	Areas           video.Areas
	Receive, Decode time.Duration
	FirstReady      time.Time
}

func (s *Session) TakeFrameUpdates() ([]image.Rectangle, UpdateCost) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dirty, cost := s.damage, s.pendingCost
	if cost.Updates > 1 {
		s.combinedUpdates += cost.Updates - 1
	}
	s.damage, s.pendingCost = nil, UpdateCost{}
	return dirty, cost
}

func (s *Session) redraw(rects []image.Rectangle) {
	s.invalidate(rfb.UpdateEvent{Rects: rects}, len(rects) > 0)
}

func (s *Session) invalidate(update rfb.UpdateEvent, pixels bool) {
	rects := update.Rects
	var stats rfb.FrameStats
	if pixels && s.conn != nil {
		stats = s.conn.FrameStats()
	}
	s.mu.Lock()
	if pixels {
		s.notePixels(update)
		if s.pendingCost.Updates == 0 {
			s.pendingCost.FirstReady = time.Now()
		}
		s.pendingCost.Updates++
		stats.AddAreas(&s.pendingCost.Areas)
		s.pendingCost.Bytes += stats.Bytes - s.lastPixelBytes
		s.lastPixelBytes = stats.Bytes
		s.pendingCost.Receive += stats.Receive
		s.pendingCost.Decode += stats.Decode
	}
	if len(rects) > 0 && s.answerProbe != nil {
		s.noteDownloadFrame(rects, pixels)
	}
	s.damage = appendDamage(s.damage, rects)
	s.mu.Unlock()
	select {
	case s.frames <- struct{}{}:
	default:
	}
}

// Called with mu held, only after a valid x11vnc download header.
func (s *Session) noteDownloadFrame(rects []image.Rectangle, pixels bool) {
	// x11vnc's rates.c marks this exact rectangle while waiting for the
	// file connection to request pixels. A queued desktop frame can arrive
	// just before it and cancel the timer. Keep the original input deadline
	// in either order. A marker alone never initiates a probe.
	if pixels && len(rects) == 1 && rects[0] == image.Rect(0, 0, 16, 16) {
		if wait := time.Until(s.probeDue); s.probeTimer == nil && wait > 0 {
			s.probeTimer = time.AfterFunc(wait, s.answerProbe)
		}
		return
	}
	s.stopDownloadProbe()
}

// Called with mu held. A download in progress may still need to answer
// a measurement immediately following this frame.
func (s *Session) stopDownloadProbe() {
	// Keep a fired timer in place so we probe at most once per connection.
	if s.probeTimer != nil && s.probeTimer.Stop() {
		s.probeTimer = nil
	}
	if !s.downloading {
		s.answerProbe = nil
		s.probeDue = time.Time{}
	}
}

// Bound the backlog without joining sparse changes on distant screens into
// a single full-desktop repaint. Bucket by origin and retain the entire
// rectangle in its bucket, including any part that spans other cells.
func appendDamage(pending, incoming []image.Rectangle) []image.Rectangle {
	if len(pending)+len(incoming) <= 256 {
		return append(pending, incoming...)
	}
	// After compaction leave room for another burst before bucketing again.
	const side = 12
	var cells [side * side]image.Rectangle
	var bounds image.Rectangle
	batches := [2][]image.Rectangle{pending, incoming}
	for _, batch := range batches {
		for _, r := range batch {
			bounds = bounds.Union(r)
		}
	}
	w, h := (bounds.Dx()+side-1)/side, (bounds.Dy()+side-1)/side
	for _, batch := range batches {
		for _, r := range batch {
			if r.Empty() {
				continue
			}
			p := r.Min.Sub(bounds.Min)
			i := p.Y/h*side + p.X/w
			cells[i] = cells[i].Union(r)
		}
	}
	pending = pending[:0]
	for _, r := range cells {
		if !r.Empty() {
			pending = append(pending, r)
		}
	}
	return pending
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

// X11VNCFiles reports the x11vnc dialect, independently of file permissions.
func (s *Session) X11VNCFiles() bool { return s.x11vnc }

// x11vnc can delay clipboard polling even when file access is disabled.
func (s *Session) MayDelayClipboard() bool { return s.x11vnc }

func (s *Session) FilesAvailable() bool {
	return s.files != nil && !s.files.Disabled()
}

// SetTransferLimits applies to all file tasks in this session, in KiB/s.
func (s *Session) SetTransferLimits(upload, download int) {
	s.limits.Set(upload, download)
}

func (s *Session) CheckFileName(name string) error {
	if s.files == nil {
		return uvft.ErrDisabled
	}
	return s.files.CheckName(name)
}

func (s *Session) CanDelete(item uvft.Entry) bool {
	return s.FilesAvailable() && s.files.CanDelete(item)
}

// DownloadPending reports whether the optional connection is still starting.
func (s *Session) DownloadPending() bool {
	if s.downloadReady == nil {
		return false
	}
	select {
	case <-s.downloadReady:
		return false
	default:
		return true
	}
}

// WaitForDownloads waits for a route decision, including fallback. Cancelling
// one queued download does not cancel the shared handshake.
func (s *Session) WaitForDownloads(ctx context.Context) error {
	if s.downloadReady != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return s.Err()
		case <-s.downloadReady:
		}
	}
	return ctx.Err()
}

// DownloadFallback reports a failed or retired auxiliary channel. Subsequent
// downloads use the desktop stream. Never replay an interrupted transfer.
func (s *Session) DownloadFallback() bool {
	return s.downloadReady != nil && !s.DownloadPending() && (s.downloads == nil || s.downloads.Disabled())
}

func desktopDisconnected(err error) bool {
	var op *net.OpError
	var closed *webvnc.CloseError
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		errors.As(err, &op) && op.Op == "read" && !op.Timeout() ||
		errors.As(err, &closed) && closed.Retryable()
}

func (s *Session) receive() {
	for {
		event, err := s.conn.Receive()
		if err != nil {
			if s.downloadHandshake.Load() && desktopDisconnected(err) {
				err = fmt.Errorf("%w：%w", ErrSeparateDownloads, err)
			}
			s.cancel(err)
			return
		}
		switch e := event.(type) {
		case rfb.UpdateSupportEvent:
			s.wakeWriter()
		case rfb.FenceRequestEvent:
			if err := s.queueFence(e); err != nil {
				s.cancel(err)
				return
			}
		case rfb.ContinuousEndEvent:
			s.continuousEnded()
		case rfb.UpdateEvent:
			s.invalidate(e, true)
		case rfb.ResizeEvent:
			s.invalidate(rfb.UpdateEvent{Rects: []image.Rectangle{image.Rect(0, 0, e.Width, e.Height)}}, false)
		case rfb.LayoutEvent:
			s.updateLayout(e)
		case rfb.MonitorInfoEvent:
			s.notifyLayout()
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
		return errors.New("请启用文件传输并连接支持 UltraVNC 文件传输的服务器")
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
	return s.download(ctx, remote, local, nil, progress)
}

func (s *Session) download(ctx context.Context, remote, local string, expectedSize *int64, progress uvft.Progress) error {
	if err := s.WaitForDownloads(ctx); err != nil {
		return err
	}
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	// A download may be the first file operation after login. Always
	// confirm desktop access before asking an auxiliary channel for data.
	if err := s.files.Open(ctx); err != nil {
		return err
	}
	// Unicode paths require an affirmative directory response on that
	// channel. An auxiliary connection normally has no directory traffic.
	if s.downloads == nil || s.downloads.Disabled() || s.downloads.CheckPath(remote) != nil {
		return s.files.Download(ctx, remote, local, expectedSize, progress)
	}
	err := s.downloads.Open(ctx)
	if err == nil {
		s.mu.Lock()
		s.downloading = true
		s.mu.Unlock()
		err = s.downloads.Download(ctx, remote, local, expectedSize, progress)
		s.mu.Lock()
		s.downloading = false
		// A short transfer can finish before x11vnc starts its rate probe.
		// Allow one last input until pixels resume, never after a long idle.
		s.probeUntil = time.Now().Add(time.Second)
		if err != nil {
			s.stopDownloadProbe()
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
	// An explicitly restored upload may be the first operation since login.
	if err := s.files.Open(ctx); err != nil {
		return err
	}
	return s.files.Upload(ctx, local, remote, h)
}

// UTF8Clipboard reports the negotiated text capability without reading clipboard contents.
func (s *Session) UTF8Clipboard() bool { return s.conn.UTF8Clipboard() }
