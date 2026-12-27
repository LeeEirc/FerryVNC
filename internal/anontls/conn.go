// Package anontls provides VeNCrypt's anonymous TLS transport. Go crypto/tls
// handles all X.509 connections but does not implement anonymous key exchange.
// Bind GnuTLS lazily so other RFB methods never require a native dependency.
package anontls

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var ErrUnavailable = errors.New("未找到支持匿名 TLS 的 GnuTLS 运行库")

// Keep user-facing diagnostics independent of native loader errors, which
// may include local paths. Callers can still match ErrUnavailable.
type unavailable string

func (e unavailable) Error() string { return string(e) }
func (unavailable) Unwrap() error   { return ErrUnavailable }

// UnavailableMessage returns only a known GnuTLS diagnostic, without details
// from the surrounding connection error.
func UnavailableMessage(err error) string {
	var detail unavailable
	if errors.As(err, &detail) {
		return detail.Error()
	}
	return ErrUnavailable.Error()
}

type library struct {
	init                                  func(*uintptr, uint32) int32
	deinit                                func(uintptr)
	allocate                              func(*uintptr) int32
	free                                  func(uintptr)
	credentials                           func(uintptr, int32, uintptr) int32
	priority                              func(uintptr, string, uintptr) int32
	transport, setPush, setPull, setErrno func(uintptr, uintptr)
	handshake                             func(uintptr) int32
	recv, send                            func(uintptr, *byte, uintptr) int
	strerror                              func(int32) string
	push, pull, errno                     uintptr
}

var open = sync.OnceValues(func() (*library, error) {
	lookup, err := load()
	if err != nil {
		return nil, err
	}
	g := &library{}
	var globalInit func() int32
	for name, dst := range map[string]any{
		"global_init": &globalInit, "init": &g.init, "deinit": &g.deinit,
		"anon_allocate_client_credentials": &g.allocate,
		"anon_free_client_credentials":     &g.free, "credentials_set": &g.credentials,
		"priority_set_direct": &g.priority, "transport_set_ptr": &g.transport,
		"transport_set_push_function": &g.setPush, "transport_set_pull_function": &g.setPull,
		"transport_set_errno_function": &g.setErrno, "handshake": &g.handshake,
		"record_recv": &g.recv, "record_send": &g.send, "strerror": &g.strerror,
	} {
		sym, err := lookup("gnutls_" + name)
		if err != nil {
			return nil, unavailable("GnuTLS 缺少匿名 TLS 所需接口，请更新运行库")
		}
		purego.RegisterFunc(dst, sym)
	}
	if globalInit() < 0 {
		return nil, unavailable("GnuTLS 初始化失败，请检查运行库及系统配置")
	}
	// Register process-wide callbacks once. No Go pointer is kept by C.
	g.push = purego.NewCallback(push)
	g.pull = purego.NewCallback(pull)
	g.errno = purego.NewCallback(func(uintptr) uintptr { return 5 }) // EIO, not a retryable transport error
	return g, nil
})

// Check loads the native library once and reports why it is unavailable.
// It never opens a network connection.
func Check() error {
	_, err := open()
	return err
}

func Available() bool {
	return Check() == nil
}

// The key is the native session pointer. Close removes it only after both
// directions have returned from GnuTLS.
var sessions sync.Map

type Conn struct {
	net.Conn
	g                 *library
	session, creds    uintptr
	readMu, writeMu   sync.Mutex
	readErr, writeErr error
}

func pull(key uintptr, p *byte, size uintptr) uintptr {
	v, _ := sessions.Load(key)
	c := v.(*Conn)
	if c.readErr == nil {
		n, err := c.Conn.Read(unsafe.Slice(p, size))
		c.readErr = err
		if n > 0 {
			return uintptr(n)
		}
	}
	if c.readErr == io.EOF {
		return 0
	}
	return ^uintptr(0)
}

func push(key uintptr, p *byte, size uintptr) uintptr {
	v, _ := sessions.Load(key)
	c := v.(*Conn)
	if c.writeErr == nil {
		n, err := c.Conn.Write(unsafe.Slice(p, size))
		c.writeErr = err
		if n > 0 {
			return uintptr(n)
		}
	}
	return ^uintptr(0)
}

// Client runs over the supplied net.Conn, including SSH and SOCKS tunnels.
// Deadlines and cancellation are managed by the caller on that transport.
func Client(raw net.Conn) (*Conn, error) {
	g, err := open()
	if err != nil {
		return nil, err
	}
	c := &Conn{Conn: raw, g: g}
	const client = 2 // GNUTLS_CLIENT
	if rc := g.init(&c.session, client); rc < 0 {
		return nil, errors.New(g.strerror(rc))
	}
	s := c.session
	sessions.Store(s, c)
	g.transport(s, s)
	g.setPush(s, g.push)
	g.setPull(s, g.pull)
	g.setErrno(s, g.errno)
	// Anonymous suites are defined for TLS 1.2 only among modern versions.
	const policy = "NORMAL:-VERS-ALL:+VERS-TLS1.2:-KX-ALL:+ANON-ECDH:+ANON-DH"
	const anonymous = 2 // GNUTLS_CRD_ANON
	rc := g.priority(s, policy, 0)
	if rc >= 0 {
		rc = g.allocate(&c.creds)
	}
	if rc >= 0 {
		rc = g.credentials(s, anonymous, c.creds)
	}
	if rc >= 0 {
		rc = g.handshake(s)
	}
	if rc < 0 {
		c.release()
		return nil, fmt.Errorf("GnuTLS: %s", g.strerror(rc))
	}
	return c, nil
}

func (c *Conn) release() {
	sessions.Delete(c.session)
	c.g.deinit(c.session)
	c.session = 0
	if c.creds != 0 {
		c.g.free(c.creds)
	}
}

func (c *Conn) Close() error {
	err := c.Conn.Close() // unblock a pending callback before waiting for it
	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.session != 0 {
		c.release()
	}
	return err
}

func (c *Conn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.session == 0 {
		return 0, net.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	n := c.g.recv(c.session, &p[0], uintptr(len(p)))
	if n > 0 {
		return n, nil
	}
	if n == 0 {
		return 0, io.EOF
	}
	if c.readErr != nil {
		return 0, c.readErr
	}
	return 0, errors.New(c.g.strerror(int32(n)))
}

func (c *Conn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.session == 0 {
		return 0, net.ErrClosed
	}
	var sent int
	for len(p) > 0 {
		n := c.g.send(c.session, &p[0], uintptr(len(p)))
		if n <= 0 {
			if c.writeErr != nil {
				return sent, c.writeErr
			}
			return sent, errors.New(c.g.strerror(int32(n)))
		}
		p = p[n:]
		sent += n
	}
	return sent, nil
}
