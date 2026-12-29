// Package webvnc adapts binary WebSocket gateways to a bidirectional RFB stream.
package webvnc

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

const KasmVNC = "kasmvnc"

type Endpoint struct {
	Transport string
	Path      string // Escaped path, not a URL.
	Query     string // Transient. Never include in errors or display addresses.
}

var (
	ErrLogin              = errors.New("KasmVNC 登录失败，请检查用户名、密码和访问权限")
	ErrCertificate        = errors.New("WSS 网关证书验证失败，请核对主机名或导入受信任的 CA")
	ErrHandshake          = errors.New("WebSocket 握手失败")
	ErrGatewayUnavailable = fmt.Errorf("%w，网关暂时不可用", ErrHandshake)
	errInvalidUpgrade     = fmt.Errorf("%w，请检查网关地址和路径", ErrHandshake)
	ErrBinary             = errors.New("网关必须支持二进制 WebSocket 数据")
)

func DefaultPort(transport string) string {
	switch transport {
	case "ws":
		return "80"
	case "wss", KasmVNC:
		return "443"
	default:
		return "5900"
	}
}

func (e Endpoint) EscapedPath() string {
	if e.Transport == KasmVNC && (e.Path == "" || e.Path == "/") {
		return "/websockify"
	}
	if e.Path == "" {
		return "/"
	}
	return e.Path
}

func (e Endpoint) Validate() error {
	switch e.Transport {
	case "":
		if e.Path == "" && e.Query == "" {
			return nil
		}
		return errors.New("TCP 直连不能设置 WebSocket 路径")
	case KasmVNC:
		if e.Query != "" {
			return errors.New("KasmVNC 地址不支持查询参数")
		}
	case "ws", "wss":
	default:
		return errors.New("不支持的连接协议")
	}
	path := e.EscapedPath()
	decoded, err := url.PathUnescape(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.ContainsAny(path, "?#") || strings.Contains(decoded, "\\") || !utf8.ValidString(decoded) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return errors.New("请填写以 / 开头的有效 WebSocket 路径，不含查询参数或片段")
	}
	if strings.Contains(e.Query, "#") || strings.IndexFunc(e.Query, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return errors.New("WebSocket 查询参数无效")
	}
	return nil
}

func (e Endpoint) URL(address string) string {
	decoded, _ := url.PathUnescape(e.EscapedPath())
	return (&url.URL{Scheme: e.Transport, Host: address, Path: decoded, RawPath: e.EscapedPath(), RawQuery: e.Query}).String()
}

type DialFunc func(context.Context, string, string) (net.Conn, error)

// Dial upgrades the same TCP connection chosen by the profile (including
// SSH/SOCKS). Never follow redirects or consult process-wide proxy settings.
func (e Endpoint) Dial(ctx context.Context, address string, dial DialFunc, config *tls.Config, header http.Header) (net.Conn, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	var stop func() bool
	d := websocket.Dialer{
		Subprotocols: []string{"binary"}, TLSClientConfig: config,
		HandshakeTimeout: 15 * time.Second,
		NetDialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			c, err := dial(dialCtx, network, addr)
			if err == nil {
				// Session cancellation during the HTTP upgrade must interrupt a
				// silent gateway too. The dial context ends after RFB initialization.
				stop = context.AfterFunc(ctx, func() { c.Close() })
			}
			return c, err
		},
	}
	if e.Transport == KasmVNC {
		e.Path = e.EscapedPath()
		e.Transport = "wss"
		if header.Get("Authorization") == "" {
			return nil, ErrLogin
		}
		header = header.Clone()
		header.Set("Origin", (&url.URL{Scheme: "https", Host: address}).String())
	}
	ws, resp, err := d.DialContext(ctx, e.URL(address), header)
	if stop != nil {
		stop()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return nil, ErrCertificate
		}
		if resp != nil {
			resp.Body.Close()
			reason := errInvalidUpgrade
			switch resp.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				if header.Get("Authorization") != "" {
					return nil, ErrLogin
				}
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				reason = ErrGatewayUnavailable
			}
			return nil, fmt.Errorf("%w（HTTP %d）", reason, resp.StatusCode)
		}
		// A gateway can drop the connection before writing the upgrade
		// response. Preserve that transport failure for the retry policy.
		var op *net.OpError
		if errors.As(err, &op) || stop == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
		return nil, errInvalidUpgrade
	}
	if ws.Subprotocol() != "" && ws.Subprotocol() != "binary" {
		ws.Close()
		return nil, ErrBinary
	}
	return &stream{Conn: ws.UnderlyingConn(), ws: ws}, nil
}

// WebSocket messages and RFB records have unrelated boundaries. Stream
// through a reader, including fragmented frames, without buffering an image.
type stream struct {
	net.Conn
	ws              *websocket.Conn
	reader          io.Reader
	readMu, writeMu sync.Mutex
	deadline        atomic.Pointer[time.Time]
}

func (s *stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	for {
		if s.reader == nil {
			typ, r, err := s.ws.NextReader()
			if err != nil {
				return 0, streamError(err)
			}
			if typ != websocket.BinaryMessage {
				return 0, ErrBinary
			}
			s.reader = r
		}
		n, err := s.reader.Read(p)
		if err != io.EOF {
			return n, streamError(err)
		}
		s.reader = nil
		if n > 0 {
			return n, nil
		}
	}
}

// CloseError keeps the status code but never the gateway's free-form reason.
type CloseError struct {
	Code int
}

func (e *CloseError) Error() string {
	reason := "连接已关闭"
	switch e.Code {
	case websocket.CloseNormalClosure:
		reason = "正常关闭"
	case websocket.CloseGoingAway:
		reason = "服务暂时离线"
	case websocket.CloseProtocolError:
		reason = "协议错误"
	case websocket.CloseUnsupportedData:
		reason = "不支持的数据类型"
	case websocket.CloseNoStatusReceived:
		reason = "网关未提供关闭状态"
	case websocket.CloseAbnormalClosure:
		reason = "连接意外中断"
	case websocket.CloseInvalidFramePayloadData:
		reason = "数据格式无效"
	case websocket.ClosePolicyViolation:
		reason = "网关策略拒绝连接"
	case websocket.CloseMessageTooBig:
		reason = "消息过大"
	case websocket.CloseMandatoryExtension:
		reason = "缺少所需的扩展"
	case websocket.CloseInternalServerErr:
		reason = "网关内部错误"
	case websocket.CloseServiceRestart:
		reason = "服务正在重启"
	case websocket.CloseTryAgainLater:
		reason = "请稍后重试"
	}
	return fmt.Sprintf("WebSocket %s（关闭码 %d）", reason, e.Code)
}

// Retry only temporary outages. A clean or unrecognized close ends recovery.
func (e *CloseError) Retryable() bool {
	switch e.Code {
	case websocket.CloseGoingAway, websocket.CloseAbnormalClosure,
		websocket.CloseInternalServerErr, websocket.CloseServiceRestart, websocket.CloseTryAgainLater:
		return true
	}
	return false
}

func streamError(err error) error {
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return &CloseError{Code: closeErr.Code}
	}
	return err
}

func (s *stream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if d := s.deadline.Load(); d != nil {
		s.ws.SetWriteDeadline(*d)
	}
	if err := s.ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, streamError(err)
	}
	return len(p), nil
}

func (s *stream) SetDeadline(t time.Time) error {
	s.deadline.Store(&t)
	return s.Conn.SetDeadline(t)
}
func (s *stream) SetWriteDeadline(t time.Time) error {
	s.deadline.Store(&t)
	return s.Conn.SetWriteDeadline(t)
}
