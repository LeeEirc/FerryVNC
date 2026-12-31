// Package rfb implements the client side of RFB 3.x (RFC 6143).
package rfb

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

var (
	ErrProtocol           = errors.New("rfb: invalid message")
	ErrSecurity           = errors.New("rfb: no supported security type")
	ErrAuth               = errors.New("rfb: login failed")
	ErrUsernameRequired   = fmt.Errorf("%w: username required", ErrAuth)
	ErrTLS                = errors.New("rfb: TLS negotiation failed")
	ErrCertificateChanged = errors.New("rfb: different server certificate")
	ErrResize             = errors.New("rfb: desktop resize unavailable")
	errRetryPlain         = fmt.Errorf("%w: no compatible VeNCrypt subtype", ErrSecurity)
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrProtocol, fmt.Sprintf(format, args...))
}

type JPEGDecoder func([]byte) (image.Image, error)

type Config struct {
	Playback             video.Playback
	AppleHighPerformance bool // Opt in to Apple media on a direct desktop connection.
	AppleDisplays        int  // 0 or 1 for one virtual display, 2 for two.
	ViewOnly             bool
	KasmVNC              bool // HTTPS Basic login was completed by the transport.
	Auth                 AuthMode
	User                 string
	// PromptUsername supplies a missing username only if the negotiated
	// login needs one, after any required server identity checks.
	PromptUsername func(context.Context) (string, error)
	Password       func(Negotiation) (string, error)
	Dial           func(context.Context, string, string) (net.Conn, error)

	TLS            *tls.Config
	RequireTLS     bool
	CertificatePin *[32]byte // Confirmed leaf, valid only for this connection.
	// VerifyRA2 must approve the server key before any RSA-AES credentials
	// can be requested. A nil verifier refuses this authentication method.
	VerifyRA2 func(context.Context, RA2Identity) error
	// ConfirmUnverified authorizes one login to a server without a verifiable
	// identity. Never invoke the password callback before this approval.
	ConfirmUnverified func(context.Context, Negotiation) error
	Report            func(Diagnostics)
	// Progress receives a local status message as each desktop connection
	// stage starts. It runs synchronously, including on protocol retries.
	Progress func(string)
	// Match requires an auxiliary stream to negotiate the same protocol
	// and authentication as the desktop before it can send credentials.
	Match *Negotiation

	Exclusive      bool
	NoFramebuffer  bool             // Auxiliary channel. No backing pixels or regular updates.
	QueryEncodings bool             // Ask for LibVNCServer's encoding list at desktop startup.
	InitialQuality *EncodingQuality // nil starts with the default lossless request.
	JPEG           JPEGDecoder
	Traffic        *Traffic // Optional counters shared by the session's streams.
	// QueueUpdate schedules the next framebuffer request without blocking
	// Receive. It can run before the first pixel payload has arrived.
	// If nil the reader writes synchronously after decoding the update.
	QueueUpdate func(full bool)
	// AllowCopyRect can reject a copy from pixels outside the client's
	// subscription. The caller must arrange a refresh on rejection.
	AllowCopyRect func(dst, src image.Rectangle) bool
	// Called after the message type has been consumed. Read exactly one body.
	ReadExtension func(byte, io.Reader) (Event, error)
}

func (cfg *Config) tlsOnly() bool {
	return cfg.RequireTLS || cfg.CertificatePin != nil || cfg.Auth == AuthVeNCrypt
}

func (cfg *Config) progress(message string) {
	if cfg.Progress != nil && !cfg.NoFramebuffer {
		cfg.Progress(message)
	}
}

type Event any
type UpdateEvent struct {
	Rects       []image.Rectangle
	Lossy       image.Rectangle // Bounds of lossy pixels remaining after this entire update.
	LossyImages image.Rectangle // Remaining JPEG and lossy WebP pixels, excluding H.264.
}
type ResizeEvent struct{ Width, Height int }

// Screen is a server-identified viewport in framebuffer coordinates.
type Screen struct {
	ID    uint32
	Rect  image.Rectangle
	Flags uint32
}

// LayoutEvent follows ResizeEvent if the framebuffer dimensions changed.
// Screens describes the active layout, including on a failed request. A nil
// slice means only the full framebuffer is available. Status is meaningful
// for requests from this client (Reason == 1).
type LayoutEvent struct {
	Screens        []Screen
	Reason, Status int
}

type CursorEvent struct {
	Width, Height, HotX, HotY int
	Pix                       []byte // BGRA, with the mask expanded to alpha.
}
type ClipboardEvent struct{ Text string }
type BellEvent struct{}

// Negotiation keeps the original greeting separate from the selected
// protocol. SecurityType is the final method (or VeNCrypt subtype).
type Negotiation struct {
	KasmVNC                bool
	AdvertisedMajor        int
	AdvertisedMinor, Minor int
	SecurityType           uint32
	RA2Subtype             byte // 1: username and password, 2: password only, 0: not RA2
	VeNCrypt               bool // true even for ordinary RFB subtypes without TLS
	Tight                  bool // Tight security type, independent of pixel encoding
	UltraVNC               bool // legacy 3.6 or completed Type 17 / AuthContinue
}

// A Conn has one Receive loop. Input and snapshots may run concurrently.
type Conn struct {
	updateExtensions
	apple       *appleDesktop
	video       videoStats
	preferred   video.Codec
	input       videoReader
	nc          net.Conn
	r           *bufio.Reader
	traffic     *Traffic
	tx          sync.Mutex
	txErr       error // a partial write permanently loses message boundaries
	name        string
	negotiated  Negotiation
	ra2         RA2Identity
	tlsActive   bool
	filesOnly   bool
	extension   func(byte, io.Reader) (Event, error)
	queueUpdate func(bool)
	allowCopy   func(dst, src image.Rectangle) bool

	display       sync.RWMutex
	width, height int
	frame         []byte
	layout        []Screen
	ultraMonitors int
	clip          clipboard
	compression   atomic.Bool
	probeUpdates  atomic.Int32

	// Only the reader schedules decode work. Close releases native handles.
	decoder     pixelDecoder
	h264        h264Stream
	lossyImages lossyRegion
	lossyVideo  lossyRegion
	jpeg        JPEGDecoder
	batch       jpegBatch
	events      []Event
}

// Secure reports X.509 TLS, which auxiliary connections must also require.
// For RSA-AES sessions use RA2Identity.FullEncryption.
func (c *Conn) Secure() bool                     { return c.tlsActive }
func (c *Conn) Name() string                     { return c.name }
func (c *Conn) AdvertisedMinor() int             { return c.negotiated.AdvertisedMinor }
func (c *Conn) Negotiated() Negotiation          { return c.negotiated }
func (c *Conn) RA2Identity() (RA2Identity, bool) { return c.ra2, c.ra2.SecurityType != 0 }

func (c *Conn) Close() error {
	err := c.nc.Close()
	if c.apple != nil {
		c.apple.close()
	}
	c.batch.close()
	c.h264.close()
	return err
}

// x11vnc can use zlib for file transfers once it has advertised its
// compression support by sending a Tight, Zlib or ZRLE rectangle.
func (c *Conn) ZlibEncodingSeen() bool { return c.compression.Load() }

// LastFrameTime includes reading and decoding the most recent pixel
// update. Waiting for the server to announce the next update is excluded.
func (c *Conn) LastFrameTime() time.Duration {
	stats := c.FrameStats()
	return stats.Receive + stats.Decode
}

func (c *Conn) SetWriteBuffer(n int) {
	if socket, ok := c.transport().(interface{ SetWriteBuffer(int) error }); ok {
		_ = socket.SetWriteBuffer(n)
	}
}

func (c *Conn) Size() (int, int) {
	c.display.RLock()
	defer c.display.RUnlock()
	return c.width, c.height
}

// Frame borrows the BGRX pixels for the duration of visit. Do not reenter Conn.
func (c *Conn) Frame(visit func([]byte, int, int)) {
	c.display.RLock()
	defer c.display.RUnlock()
	visit(c.frame, c.width, c.height)
}

// Dial owns the socket. A failed optional Apple media attempt can retry
// in standard RFB. A VeNCrypt subtype retry remains scoped to that path.
func Dial(ctx context.Context, address string, cfg *Config) (*Conn, error) {
	if cfg == nil {
		cfg = &Config{}
	}
	if err := cfg.validateAuth(); err != nil {
		return nil, err
	}
	open := cfg.Dial
	if open == nil {
		open = (&net.Dialer{}).DialContext
	}
	host, _, _ := net.SplitHostPort(address)
	var retry loginRetry
	var standard bool
	for {
		cfg.progress("正在建立连接…")
		socket, err := open(ctx, "tcp", address)
		if err != nil {
			if cfg.Report != nil {
				cfg.Report(Diagnostics{Stage: "建立连接", Failure: failureReason(err)})
			}
			return nil, err
		}
		h := handshake{ctx: ctx, conn: socket, host: host, cfg: cfg, retry: retry, standard: standard}
		c, err := h.start()
		if err == nil {
			return c, nil
		}
		socket.Close()
		if !standard && errors.Is(err, errAppleUnavailable) && ctx.Err() == nil {
			standard = true
			cfg.progress("高性能模式不可用，正在连接标准 VNC…")
			if h.negotiated.AppleHighPerformance() {
				// Never offer a Mac account password to a different login
				// family after establishing the authenticated control stream.
				fallback := *cfg
				fallback.Auth, fallback.User = AuthApple, h.appleUser
				cfg = &fallback
			}
			continue
		}
		if retry.method != 0 || h.retry.method == 0 || cfg.tlsOnly() || !errors.Is(err, errRetryPlain) {
			return nil, err
		}
		retry = h.retry
	}
}

// NewConn negotiates an existing stream. The caller closes it on failure.
func NewConn(ctx context.Context, socket net.Conn, cfg *Config) (*Conn, error) {
	if cfg == nil {
		cfg = &Config{}
	}
	if err := cfg.validateAuth(); err != nil {
		return nil, err
	}
	h := handshake{ctx: ctx, conn: socket, cfg: cfg}
	return h.start()
}

// A VeNCrypt redial must replay the same viewer declaration and select
// the direct login that was actually offered alongside VeNCrypt.
type loginRetry struct {
	method uint32
	type17 bool
}

// Keep credentials and the dial context out of the long-lived Conn.
type handshake struct {
	ctx                   context.Context
	conn                  net.Conn
	cfg                   *Config
	host                  string
	version, major, minor int
	retry                 loginRetry
	standard              bool
	appleUser             string
	secure                bool
	negotiated            Negotiation
	diag                  Diagnostics
	ra2                   RA2Identity
}

func (h *handshake) deadline() error {
	return h.limitHandshake(30 * time.Second)
}

func (h *handshake) limitHandshake(timeout time.Duration) error {
	limit := time.Now().Add(timeout)
	if end, ok := h.ctx.Deadline(); ok && end.Before(limit) {
		limit = end
	}
	if err := h.conn.SetDeadline(limit); err != nil {
		return err
	}
	// Check after arming the socket: cancellation may have already fired.
	return h.ctx.Err()
}

func (h *handshake) password() (string, error) {
	if h.cfg.Password == nil {
		return "", ErrAuth
	}
	password, err := h.cfg.Password(h.negotiated)
	if err != nil {
		return "", err
	}
	if err := h.deadline(); err != nil {
		return "", err
	}
	return password, nil
}

func (h *handshake) reason() string {
	var size [4]byte
	if _, err := io.ReadFull(h.conn, size[:]); err != nil {
		return ""
	}
	s, _ := readString(h.conn, binary.BigEndian.Uint32(size[:]))
	return s
}

func readString(r io.Reader, n uint32) (string, error) {
	if n > 1<<20 {
		return "", invalid("string length %d", n)
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return string(b), err
}

func (h *handshake) start() (result *Conn, err error) {
	// Once the TLS handshake completes, the native session must also be
	// released if a later login or desktop initialization step fails.
	defer func() {
		if c, ok := h.conn.(*anontls.Conn); ok && result == nil {
			c.Close()
		}
	}()
	h.diag.Stage = "协议版本"
	if h.cfg.Report != nil {
		defer func() {
			h.diag.Negotiated = h.negotiated
			h.diag.Failure = failureReason(err)
			h.cfg.Report(h.diag)
		}()
	}
	if err := h.deadline(); err != nil {
		return nil, err
	}
	raw := h.conn // authentication may wrap h.conn in TLS or RSA-AES
	stop := context.AfterFunc(h.ctx, func() { raw.SetDeadline(time.Now()) })
	c, err := h.negotiate()
	if !stop() || h.ctx.Err() != nil {
		if c != nil && c.apple != nil {
			c.Close()
		}
		return nil, h.ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		if c != nil && c.apple != nil {
			c.Close()
		}
		return nil, err
	}
	if c.apple != nil {
		c.apple.control.StartStreaming()
	}
	return c, nil
}

func (h *handshake) negotiate() (*Conn, error) {
	h.cfg.progress("正在协商协议…")
	var greeting [12]byte
	if _, err := io.ReadFull(h.conn, greeting[:]); err != nil {
		return nil, err
	}
	// Some RealVNC servers allow a standard 3.8 handshake in reply to
	// a newer greeting. Only offer 3.8, never assume a proprietary dialect.
	switch string(greeting[:8]) {
	case "RFB 003.", "RFB 004.", "RFB 005.":
		h.major = int(greeting[6] - '0')
	default:
		return nil, invalid("unexpected RFB greeting")
	}
	if greeting[11] != '\n' {
		return nil, invalid("expected newline after RFB version")
	}
	for _, ch := range greeting[8:11] {
		if ch < '0' || ch > '9' {
			return nil, invalid("non-numeric version")
		}
		h.minor = h.minor*10 + int(ch-'0')
	}
	h.negotiated.AdvertisedMajor, h.negotiated.AdvertisedMinor = h.major, h.minor
	switch {
	case h.major == 4 && h.minor <= 1, h.major == 5 && h.minor == 0:
		h.version = 8
	case h.major != 3:
		return nil, invalid("unsupported version %d.%d", h.major, h.minor)
	case h.minor >= 8:
		// Apple's 003.889 banner also uses the 3.8 security list.
		h.version = 8
	case h.minor == 7:
		h.version = 7
	case h.minor >= 3:
		h.version = 3 // Includes x11vnc's UltraVNC-compatible 3.6 banner.
	default:
		return nil, invalid("unsupported version 3.%d", h.minor)
	}
	if h.cfg.AppleHighPerformance && !h.cfg.NoFramebuffer && h.canUseApple() {
		return h.openApple()
	}
	if _, err := fmt.Fprintf(h.conn, "RFB 003.%03d\n", h.version); err != nil {
		return nil, err
	}
	h.cfg.progress("正在进行身份认证…")
	if err := h.authenticate(); err != nil {
		return nil, err
	}
	h.diag.Stage = "桌面初始化"
	h.cfg.progress("正在初始化桌面…")
	shared := byte(1)
	if h.cfg.Exclusive {
		shared = 0
	}
	if _, err := h.conn.Write([]byte{shared}); err != nil {
		return nil, err
	}

	var init [24]byte
	if _, err := io.ReadFull(h.conn, init[:]); err != nil {
		return nil, err
	}
	name, err := readString(h.conn, binary.BigEndian.Uint32(init[20:]))
	if err != nil {
		return nil, err
	}
	var preferred video.Codec
	if h.negotiated.Tight {
		preferred, err = readTightCapabilities(h.conn)
		if err != nil {
			return nil, err
		}
	}
	var src io.Reader = h.conn
	if h.cfg.Traffic != nil {
		src = trafficReader{h.conn, h.cfg.Traffic}
	}
	c := &Conn{
		nc: h.conn, name: name, traffic: h.cfg.Traffic,
		preferred:  preferred,
		negotiated: h.negotiated, ra2: h.ra2, tlsActive: h.secure, filesOnly: h.cfg.NoFramebuffer,
		extension: h.cfg.ReadExtension, jpeg: h.cfg.JPEG, queueUpdate: h.cfg.QueueUpdate,
		allowCopy: h.cfg.AllowCopyRect,
	}
	c.SetSoftwareVideo(h.cfg.Playback.SoftwareOnly)
	c.decoder.kasm = c.negotiated.KasmVNC
	c.input.Reader = src
	c.r = bufio.NewReaderSize(&c.input, 64<<10)
	// Some servers start with no active screen and announce its size later.
	if w, h := u16(init[:]), u16(init[2:]); w != 0 || h != 0 {
		if err := c.resize(w, h, nil); err != nil {
			return nil, err
		}
	}
	if !c.filesOnly {
		// Choose 32-bit little-endian true colour, 8 bits per component.
		format := []byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0}
		c.video.stats.Requested = EncodingQuality{Compression: 6, JPEG: -1}
		if initial := h.cfg.InitialQuality; initial != nil {
			if !validQuality(*initial) {
				return nil, errors.New("rfb: invalid initial framebuffer encoding settings")
			}
			c.video.stats.Requested = *initial
		}
		setup := c.appendEncodings(format, c.video.stats.Requested, h.cfg.QueryEncodings)
		if _, err := h.conn.Write(setup); err != nil {
			return nil, err
		}
		if _, err := h.conn.Write(c.updateRequest(false)); err != nil {
			return nil, err
		}
	}
	h.diag.Stage = "已连接"
	return c, nil
}
